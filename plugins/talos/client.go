// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// Read methods of machine.MachineService, the only ones the client calls.
// Each takes google.protobuf.Empty.
const (
	methodVersion     = "Version"
	methodHostname    = "Hostname"
	methodServiceList = "ServiceList"
	methodMemory      = "Memory"
	methodLoadAvg     = "LoadAvg"
	methodSystemStat  = "SystemStat"
)

// readMethods is the allowlist of the client; call refuses any other, so
// nothing in this plugin can upgrade, reboot or otherwise change a node,
// even with an os:admin certificate.
var readMethods = map[string]bool{
	methodVersion: true, methodHostname: true, methodServiceList: true,
	methodMemory: true, methodLoadAvg: true, methodSystemStat: true,
}

const (
	// apidPort is the port of the Talos API when an endpoint names none.
	apidPort = "50000"
	// attemptTimeout bounds a read through one endpoint: its six calls.
	attemptTimeout = 10 * time.Second
	// maxResponse caps a response the plugin reads.
	maxResponse = 8 << 20
	// maxHeaderBytes caps a response's headers and trailers: gRPC's are a
	// few hundred bytes.
	maxHeaderBytes = 64 << 10
	// dialGap spaces the plugin's dials and closes, across every instance:
	// the hub stops a WASM plugin that makes more than 10 host calls in a
	// second, and each is one.
	dialGap = 150 * time.Millisecond
	// idleTimeout closes a connection unused for this long, before the
	// hub's own 5 minutes do.
	idleTimeout = 2 * time.Minute
	// readErrWait is how long a failed request waits to learn why its
	// connection's read failed.
	readErrWait = 250 * time.Millisecond
)

// Client certificate fields of an instance's settings: secrets the hub
// presents in the TLS handshake. The plugin only names them.
const (
	fieldCrt = "crt"
	fieldKey = "key"
)

// errNotRead is returned for a method outside readMethods.
var errNotRead = errors.New("not a read method of the Talos API")

// dialFunc dials addr with TLS as cfg says: the SDK's DialTLS, through the
// hub; tests dial on their own.
type dialFunc func(ctx context.Context, addr string, cfg sdk.TLSConfig) (net.Conn, error)

// pacer spaces calls at least gap apart, across every instance: they share
// the module and its host-call budget.
type pacer struct {
	mu   sync.Mutex
	gap  time.Duration
	last time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := time.Until(p.last.Add(p.gap)); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.last = time.Now()
	return nil
}

// pacedConn is a connection whose Close waits its turn: a close is a host
// call too. It tells its client why a read failed: HTTP/2 keeps only that
// the connection could not be set up.
type pacedConn struct {
	net.Conn
	pace   *pacer
	failed func(error)
	once   sync.Once
}

func (c *pacedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && c.failed != nil {
		c.failed(err)
	}
	return n, err
}

func (c *pacedConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.pace.wait(context.Background())
		err = c.Conn.Close()
	})
	return err
}

// client reads Talos nodes through the first of its endpoints that
// answers, with HTTP/2 over a connection the hub dials and secures: its CA
// checks the API, and the instance's client certificate is presented.
type client struct {
	instance  string
	endpoints []string
	nodes     []string
	ca        string
	http      *http.Client
	// attempt is attemptTimeout; tests shorten it.
	attempt time.Duration

	mu sync.Mutex
	// first is the endpoint that answered last: tried first.
	first int
	// readErr is why a connection's read failed last, at readErrAt: such
	// as a TLS 1.3 API refusing the client certificate, which the client
	// reads only after its side of the handshake is done.
	readErr   error
	readErrAt time.Time
}

// noteReadErr records why a connection's read failed.
func (c *client) noteReadErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readErr, c.readErrAt = err, time.Now()
}

// readFailure is why a connection's read failed since start, waiting up to
// readErrWait for it: the read that fails runs beside the request.
func (c *client) readFailure(ctx context.Context, start time.Time) error {
	deadline := time.Now().Add(readErrWait)
	for {
		c.mu.Lock()
		err, at := c.readErr, c.readErrAt
		c.mu.Unlock()
		if err != nil && !at.Before(start) {
			return err
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// newClient checks an instance's settings and returns its client. nodes
// empty reads the first endpoint's host.
func newClient(instance string, endpoints, nodes []string, ca string, dial dialFunc, pace *pacer) (*client, error) {
	c := &client{instance: instance, attempt: attemptTimeout}
	for _, e := range endpoints {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		hp, err := withPort(e)
		if err != nil {
			return nil, err
		}
		c.endpoints = append(c.endpoints, hp)
	}
	if len(c.endpoints) == 0 {
		return nil, errors.New("endpoint is required: a control-plane node's address, as host or host:port")
	}
	caPEM, err := normalizeCA(ca)
	if err != nil {
		return nil, err
	}
	c.ca = caPEM
	for _, n := range nodes {
		n = strings.TrimSpace(n)
		switch {
		case n == "":
			continue
		case len(n) > 253 || strings.ContainsAny(n, " \t\r\n,"):
			return nil, fmt.Errorf("node %.64q: want an address or a hostname", n)
		}
		c.nodes = append(c.nodes, n)
	}
	if len(c.nodes) == 0 {
		host, _, _ := net.SplitHostPort(c.endpoints[0])
		c.nodes = []string{host}
	}
	if len(c.nodes) > maxNodes {
		return nil, fmt.Errorf("at most %d nodes", maxNodes)
	}
	tls := sdk.TLSConfig{CA: c.ca, ALPN: []string{"h2"}, Instance: instance, ClientCert: fieldCrt, ClientKey: fieldKey}
	var protocols http.Protocols
	// The hub does TLS: the module speaks h2 with prior knowledge over the
	// connection it hands back.
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{
		Protocols:              &protocols,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        idleTimeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if err := pace.wait(ctx); err != nil {
				return nil, err
			}
			conn, err := dial(ctx, addr, tls)
			if err != nil {
				return nil, err
			}
			if p := sdk.ALPN(conn); p != "h2" {
				_ = conn.Close()
				return nil, fmt.Errorf("%s does not speak HTTP/2 (ALPN %q): is it the Talos API?", addr, p)
			}
			return &pacedConn{Conn: conn, pace: pace, failed: c.noteReadErr}, nil
		},
	}
	c.http = &http.Client{Transport: tr}
	return c, nil
}

// withPort is endpoint as host:port, the Talos API's port when it names
// none.
func withPort(e string) (string, error) {
	host, port, err := net.SplitHostPort(e)
	if err != nil {
		host, port = strings.Trim(e, "[]"), apidPort
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || host == "" || strings.ContainsAny(host, " /@?#") {
		return "", fmt.Errorf("endpoint %.64q: want host or host:port", e)
	}
	return net.JoinHostPort(strings.ToLower(host), port), nil
}

// normalizeCA is ca as PEM: the talosconfig's ca as it is (the base64 of
// PEM), or PEM. It must hold a certificate.
func normalizeCA(ca string) (string, error) {
	b := pemOrBase64(ca)
	pool := x509.NewCertPool()
	if len(b) == 0 || !pool.AppendCertsFromPEM(b) {
		return "", errors.New("ca: want the talosconfig's ca, or a PEM certificate")
	}
	return string(b), nil
}

// pemOrBase64 is s as PEM: s itself, or what it decodes to when it is the
// base64 of PEM.
func pemOrBase64(s string) []byte {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----") {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			if blk, _ := pem.Decode(b); blk != nil {
				return b
			}
		}
	}
	return []byte(s)
}

// target names what the client reads: its first endpoint.
func (c *client) target() string { return c.endpoints[0] }

// grpcError is a call the API answered with a gRPC status other than OK.
type grpcError struct {
	code    string
	message string
}

func (e *grpcError) Error() string {
	name := grpcCodes[e.code]
	if name == "" {
		name = "gRPC code " + e.code
	}
	if e.message == "" {
		return name
	}
	return name + ": " + e.message
}

// grpcCodes name the gRPC status codes apid answers with.
var grpcCodes = map[string]string{
	"1": "canceled", "2": "unknown", "3": "invalid argument", "4": "deadline exceeded", "5": "not found",
	"7": "permission denied", "8": "resource exhausted", "12": "unimplemented", "13": "internal",
	"14": "unavailable", "16": "unauthenticated",
}

// statusOf is the gRPC status the header h carries, if any: nil for OK
// or none.
func statusOf(h http.Header) error {
	code := h.Get("Grpc-Status")
	if code == "" || code == "0" {
		return nil
	}
	msg, err := url.PathUnescape(h.Get("Grpc-Message"))
	if err != nil {
		msg = h.Get("Grpc-Message")
	}
	if len(msg) > maxField {
		msg = msg[:maxField]
	}
	if len(code) > 3 {
		code = code[:3]
	}
	return &grpcError{code: code, message: strings.ToValidUTF8(msg, "?")}
}

// callAt calls a read method at endpoint for every node: one unary gRPC
// call, its request google.protobuf.Empty, and returns the bytes of the
// answer's message. The nodes go in the "nodes" metadata, so apid proxies
// the call to each and tags every reply with the node it came from.
func (c *client) callAt(ctx context.Context, endpoint, method string) ([]byte, error) {
	if !readMethods[method] {
		return nil, fmt.Errorf("%s: %w", method, errNotRead)
	}
	// One frame: not compressed, empty.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+endpoint+"/machine.MachineService/"+method,
		bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc+proto")
	req.Header.Set("Te", "trailers")
	for _, n := range c.nodes {
		req.Header.Add("nodes", n)
	}
	start := time.Now()
	res, err := c.http.Do(req)
	if err != nil {
		// HTTP/2 says only that the connection failed: say why, such as
		// "remote error: tls: bad certificate" for a client certificate
		// the API refuses.
		if ctx.Err() == nil {
			if why := c.readFailure(ctx, start); why != nil && !strings.Contains(err.Error(), why.Error()) {
				return nil, fmt.Errorf("%w (%w)", why, err)
			}
		}
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: not a gRPC answer", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/grpc") {
		return nil, fmt.Errorf("content type %.64q: not a gRPC answer", ct)
	}
	// A status alone, without a message.
	if err := statusOf(res.Header); err != nil {
		return nil, err
	}
	var hdr [5]byte
	if _, err := io.ReadFull(res.Body, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) {
			if err := statusOf(res.Trailer); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: no message", errMalformed)
		}
		return nil, fmt.Errorf("%w: %w", errMalformed, err)
	}
	size := binary.BigEndian.Uint32(hdr[1:])
	switch {
	case hdr[0] != 0:
		return nil, fmt.Errorf("%w: a compressed message, which the plugin did not ask for", errMalformed)
	case size > maxResponse:
		return nil, fmt.Errorf("the answer is larger than %d MiB", maxResponse>>20)
	}
	msg := make([]byte, size)
	if _, err := io.ReadFull(res.Body, msg); err != nil {
		return nil, fmt.Errorf("%w: the message is cut short: %w", errMalformed, err)
	}
	// A unary answer holds one message, then the trailers.
	if n, _ := io.ReadFull(res.Body, hdr[:1]); n > 0 {
		return nil, fmt.Errorf("%w: more than one message", errMalformed)
	}
	if err := statusOf(res.Trailer); err != nil {
		return nil, err
	}
	if res.Trailer.Get("Grpc-Status") != "0" {
		return nil, fmt.Errorf("%w: no gRPC status", errMalformed)
	}
	return msg, nil
}

// order is the endpoints, the one that answered last first.
func (c *client) order() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Concat(c.endpoints[c.first:], c.endpoints[:c.first])
}

func (c *client) answered(endpoint string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.endpoints {
		if e == endpoint {
			c.first = i
		}
	}
}
