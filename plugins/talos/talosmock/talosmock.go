// SPDX-License-Identifier: AGPL-3.0-only

// Package talosmock is a fake Talos API (apid) for tests: the read methods
// of machine.MachineService over gRPC, behind mutual TLS with certificates
// of its own CA, as a Talos cluster serves them. It answers for the nodes
// named in the "nodes" metadata, as apid proxying to them does, and can
// play a node that is down, a stalled API, a malformed answer, an oversize
// one and a broken gRPC frame. Any other method fails the test.
package talosmock

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
)

// ReadMethods are the methods the fake serves: the only ones a client may call.
var ReadMethods = []string{"Version", "Hostname", "ServiceList", "Memory", "LoadAvg", "SystemStat"}

// Field numbers of the Talos API messages (api/machine/machine.proto,
// api/common/common.proto) the fake writes.
const (
	fMessages      = 1
	fMetadata      = 1
	fMetaHostname  = 1
	fMetaError     = 2
	fVersionInfo   = 2
	fPlatformInfo  = 3
	fVersionTag    = 1
	fVersionArch   = 6
	fPlatformName  = 1
	fHostname      = 2
	fServices      = 2
	fServiceID     = 1
	fServiceState  = 2
	fServiceHealth = 4
	fHealthUnknown = 1
	fHealthHealthy = 2
	fHealthMessage = 3
	fMemInfo       = 2
	fMemTotal      = 1
	fMemAvailable  = 3
	fLoad1         = 2
	fLoad5         = 3
	fLoad15        = 4
	fBootTime      = 2
)

// BootTime is the boot time every node reports.
var BootTime = time.Unix(bootSeconds, 0).UTC()

const bootSeconds = 1778351076

// PKI is a Talos cluster's CA, which signs both the API's certificate and
// the clients', as Talos does. Keys are Ed25519, as Talos makes them.
type PKI struct {
	cert *x509.Certificate
	key  ed25519.PrivateKey
	// CAPEM is the CA certificate, PEM.
	CAPEM []byte
}

// NewPKI makes a CA.
func NewPKI() (*PKI, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{Organization: []string{"talos"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &PKI{cert: cert, key: key, CAPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}, nil
}

var serial = struct {
	sync.Mutex
	n int64
}{n: 1}

func nextSerial() *big.Int {
	serial.Lock()
	defer serial.Unlock()
	serial.n++
	return big.NewInt(serial.n)
}

// issue signs a certificate for the template's use, valid until notAfter:
// it and its key, PEM. The key is an "ED25519 PRIVATE KEY" block, as a
// talosconfig holds it.
func (p *PKI) issue(tmpl *x509.Certificate) (crt, key []byte, err error) {
	pub, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl.SerialNumber = nextSerial()
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.cert, pub, p.key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: kd}), nil
}

// Client issues a client certificate with the role os:reader, valid until
// notAfter (in the past for an expired one): it and its key, PEM.
func (p *PKI) Client(notAfter time.Time) (crt, key []byte, err error) {
	return p.issue(clientTemplate(notAfter))
}

// ClientRSA is Client with an RSA key of 3072 bits, as a CA other than
// Talos's own may issue: its key's PEM is some 2.4 KB, its base64 3.3 KB.
func (p *PKI) ClientRSA(notAfter time.Time) (crt, key []byte, err error) {
	k, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return nil, nil, err
	}
	tmpl := clientTemplate(notAfter)
	tmpl.SerialNumber = nextSerial()
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.cert, &k.PublicKey, p.key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), nil
}

func clientTemplate(notAfter time.Time) *x509.Certificate {
	return &x509.Certificate{
		Subject:   pkix.Name{Organization: []string{"os:reader"}},
		NotBefore: notAfter.Add(-48 * time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
}

// serverCert is the API's certificate, for 127.0.0.1 and localhost.
func (p *PKI) serverCert() (tls.Certificate, error) {
	crt, key, err := p.issue(&x509.Certificate{
		Subject:   pkix.Name{CommonName: "apid"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, DNSNames: []string{"localhost"},
	})
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(crt, key)
}

// Base64 is b as a talosconfig holds its ca, crt and key.
func Base64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// Server is the fake API.
type Server struct {
	srv *httptest.Server

	mu    sync.Mutex
	calls []string
	nodes [][]string
	down  map[string]bool
	// versions are the Talos version of each node; v1.12.7 if unset.
	versions map[string]string
	// unhealthy are the nodes whose etcd fails its health check.
	unhealthy map[string]bool
	stall     bool
	malformed bool
	badFrame  bool
	oversize  bool
	fail      func(string)
}

// Options are what New starts the fake with.
type Options struct {
	// PKI signs the API's certificate and is the only CA its clients'
	// certificates may come from.
	PKI *PKI
	// ServerPKI, if set, signs the API's certificate instead: one the
	// client's CA does not trust.
	ServerPKI *PKI
	// Fail reports a method outside the read methods, such as t.Errorf;
	// nil ignores it.
	Fail func(string)
	// Addr is where it listens; 127.0.0.1 on a free port if empty.
	Addr string
}

// New starts the fake: TLS 1.3, h2, a client certificate of PKI required.
func New(o Options) (*Server, error) {
	s := &Server{down: map[string]bool{}, versions: map[string]string{}, unhealthy: map[string]bool{"10.0.0.2": true}, fail: o.Fail}
	signer := o.PKI
	if o.ServerPKI != nil {
		signer = o.ServerPKI
	}
	cert, err := signer.serverCert()
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(o.PKI.cert)
	mux := http.NewServeMux()
	for _, m := range ReadMethods {
		path := "/machine.MachineService/" + m
		h := connect.NewUnaryHandler(path, func(ctx context.Context, req *connect.Request[empty]) (*connect.Response[raw], error) {
			return s.serve(ctx, m, req.Header().Values("nodes"))
		}, connect.WithCodec(serverCodec{}))
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			bad := s.badFrame
			s.mu.Unlock()
			if bad {
				// A gRPC frame whose length runs past the end of the body.
				w.Header().Set("Content-Type", "application/grpc")
				w.WriteHeader(http.StatusOK)
				var hdr [5]byte
				binary.BigEndian.PutUint32(hdr[1:], 1<<20)
				_, _ = w.Write(append(hdr[:], 1, 2, 3))
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.fail != nil {
			s.fail("client called " + r.URL.Path + ": not a read method")
		}
		http.NotFound(w, r)
	})
	s.srv = httptest.NewUnstartedServer(mux)
	if o.Addr != "" {
		l, err := net.Listen("tcp", o.Addr)
		if err != nil {
			return nil, err
		}
		_ = s.srv.Listener.Close()
		s.srv.Listener = l
	}
	s.srv.EnableHTTP2 = true
	// Refused handshakes are what tests ask for.
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots,
		MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"},
	}
	s.srv.StartTLS()
	return s, nil
}

// Endpoint is the fake's host:port.
func (s *Server) Endpoint() string { return strings.TrimPrefix(s.srv.URL, "https://") }

// Close stops the fake.
func (s *Server) Close() { s.srv.Close() }

// Calls are the methods called, in order, and the "nodes" metadata of each.
func (s *Server) Calls() ([]string, [][]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls), slices.Clone(s.nodes)
}

// SetDown makes apid unable to reach node, or able again.
func (s *Server) SetDown(node string, down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down[node] = down
}

// SetVersion makes node run version.
func (s *Server) SetVersion(node, version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions[node] = version
}

// SetUnhealthy makes node's etcd fail its health check, or pass it.
func (s *Server) SetUnhealthy(node string, bad bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unhealthy[node] = bad
}

// SetStall makes every call wait until its client gives up.
func (s *Server) SetStall(on bool) { s.set(&s.stall, on) }

// SetMalformed makes every answer a message that does not decode.
func (s *Server) SetMalformed(on bool) { s.set(&s.malformed, on) }

// SetBadFrame makes every answer a gRPC frame cut short.
func (s *Server) SetBadFrame(on bool) { s.set(&s.badFrame, on) }

// SetOversize makes every answer a message of 9 MiB.
func (s *Server) SetOversize(on bool) { s.set(&s.oversize, on) }

func (s *Server) set(f *bool, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*f = on
}

func (s *Server) serve(ctx context.Context, m string, nodes []string) (*connect.Response[raw], error) {
	s.mu.Lock()
	s.calls = append(s.calls, m)
	s.nodes = append(s.nodes, nodes)
	stall, malformed, oversize := s.stall, s.malformed, s.oversize
	s.mu.Unlock()
	switch {
	case stall:
		<-ctx.Done()
		return nil, connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
	case malformed:
		return connect.NewResponse(&raw{b: []byte{0x0a, 0x05, 0x01}}), nil
	case oversize:
		b := protowire.AppendTag(nil, 99, protowire.BytesType)
		return connect.NewResponse(&raw{b: protowire.AppendBytes(b, make([]byte, 9<<20))}), nil
	}
	if len(nodes) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("no nodes"))
	}
	var b []byte
	for _, n := range nodes {
		b = protowire.AppendTag(b, fMessages, protowire.BytesType)
		b = protowire.AppendBytes(b, s.reply(m, n))
	}
	return connect.NewResponse(&raw{b: b}), nil
}

// reply is the reply of node n to method m, as apid proxies it: metadata
// first, with the node as hostname.
func (s *Server) reply(m, n string) []byte {
	s.mu.Lock()
	down, version, unhealthy := s.down[n], s.versions[n], s.unhealthy[n]
	s.mu.Unlock()
	if version == "" {
		version = "v1.12.7"
	}
	if down {
		return sub(fMetadata, msg(str(fMetaHostname, n), str(fMetaError, "dial tcp "+n+":50000: connect: no route to host")))
	}
	md := sub(fMetadata, str(fMetaHostname, n))
	// An unknown field of every kind, which the client must skip.
	unknown := msg(varint(99, 7), str(98, "x"), double(97, 1))
	switch m {
	case "Version":
		return msg(md, sub(fVersionInfo, msg(str(fVersionTag, version), str(fVersionArch, "amd64"))),
			sub(fPlatformInfo, str(fPlatformName, "metal")), unknown)
	case "Hostname":
		return msg(md, str(fHostname, "talos-"+strings.ReplaceAll(n, ".", "-")))
	case "ServiceList":
		svc := func(id, state string, health []byte) []byte {
			b := msg(str(fServiceID, id), str(fServiceState, state))
			if health != nil {
				b = msg(b, sub(fServiceHealth, health))
			}
			return sub(fServices, b)
		}
		etcd := msg(varint(fHealthHealthy, 1))
		if unhealthy {
			etcd = msg(varint(fHealthHealthy, 0), str(fHealthMessage, "context deadline exceeded"))
		}
		return msg(md,
			svc("apid", "Running", msg(varint(fHealthHealthy, 1))),
			svc("dashboard", "Running", msg(varint(fHealthUnknown, 1))),
			svc("etcd", "Running", etcd),
			svc("kubelet", "Running", msg(varint(fHealthHealthy, 1))),
			unknown)
	case "Memory":
		return msg(md, sub(fMemInfo, msg(varint(fMemTotal, 16144744), varint(2, 2044628), varint(fMemAvailable, 11955304))))
	case "LoadAvg":
		return msg(md, double(fLoad1, 1.5), double(fLoad5, 0.75), double(fLoad15, 0.25))
	case "SystemStat":
		return msg(md, varint(fBootTime, bootSeconds), sub(3, double(1, 12.5)))
	}
	return md
}

// empty is google.protobuf.Empty; raw a message kept as its bytes.
type (
	empty struct{}
	raw   struct{ b []byte }
)

// serverCodec reads empty requests and writes raw responses.
type serverCodec struct{}

func (serverCodec) Name() string { return "proto" }

func (serverCodec) Marshal(v any) ([]byte, error) {
	r, ok := v.(*raw)
	if !ok {
		return nil, fmt.Errorf("cannot marshal %T", v)
	}
	return r.b, nil
}

func (serverCodec) Unmarshal(b []byte, v any) error {
	if _, ok := v.(*empty); !ok || len(b) != 0 {
		return fmt.Errorf("want an empty request, got %d bytes into %T", len(b), v)
	}
	return nil
}

func msg(fields ...[]byte) []byte {
	var b []byte
	for _, f := range fields {
		b = append(b, f...)
	}
	return b
}

func str(num protowire.Number, s string) []byte {
	return protowire.AppendString(protowire.AppendTag(nil, num, protowire.BytesType), s)
}

func sub(num protowire.Number, m []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), m)
}

func varint(num protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, num, protowire.VarintType), v)
}

func double(num protowire.Number, v float64) []byte {
	return protowire.AppendFixed64(protowire.AppendTag(nil, num, protowire.Fixed64Type), math.Float64bits(v))
}
