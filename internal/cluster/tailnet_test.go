// SPDX-License-Identifier: AGPL-3.0-only

package cluster

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/hlc"
	"github.com/gvart/hearth/internal/pki"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// fakeTailnet stands in for a tailnet (tsnet) as the cluster sees one: its
// listeners have tailnet addresses (100.64.0.0/10) that only its Dial
// reaches, so a member that dialed the OS's TCP instead would find nobody.
// Under it the connections are loopback TCP; what runs over them is the
// cluster's own mutual TLS.
type fakeTailnet struct {
	mu     sync.Mutex
	routes map[string]string // tailnet address -> loopback address
	next   int
	dials  atomic.Int64
}

func newFakeTailnet() *fakeTailnet { return &fakeTailnet{routes: map[string]string{}} }

// tailnetListener is a listener with a tailnet address.
type tailnetListener struct {
	net.Listener
	addr net.Addr
}

func (l tailnetListener) Addr() net.Addr { return l.addr }

// listen returns a listener at a new tailnet address.
func (n *fakeTailnet) listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.next++
	addr := &net.TCPAddr{IP: net.ParseIP(fmt.Sprintf("100.64.0.%d", n.next)), Port: 7444}
	n.routes[addr.String()] = ln.Addr().String()
	return tailnetListener{Listener: ln, addr: addr}
}

// Dial is a DialFunc reaching the tailnet's listeners only.
func (n *fakeTailnet) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	to, ok := n.routes[addr]
	n.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("fake tailnet: no node at %s", addr)
	}
	n.dials.Add(1)
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

// TestTailnetTransportCluster: members whose cluster port is only on a
// tailnet gossip and replicate over it, and the hub CA key proof still
// decides whose global rows count: a master's reach the storage-only member,
// the storage-only member's forged ones are refused (as in
// TestReplicaMasterProofOverTLS, over loopback).
func TestTailnetTransportCluster(t *testing.T) {
	tailnet := newFakeTailnet()
	c := newAPTestClusterOn(t, tailnet, 2,
		apSpec{"a", storageMaster, storageMaster},
		apSpec{"c", storageOnly, storageMaster},
	)
	a, cc := c["a"], c["c"]
	for _, tn := range c {
		for _, m := range tn.node.Membership().Members() {
			if !strings.HasPrefix(m.Address, "100.64.0.") {
				t.Fatalf("%s lists %s at %s, want a tailnet address", tn.id, m.ID, m.Address)
			}
		}
	}
	if tailnet.dials.Load() == 0 {
		t.Fatal("no connection went over the tailnet")
	}
	ctx := t.Context()
	if err := a.st.DeviceCeilings().Set(ctx, "pi", []byte(`{"terminal":false}`), "user/admin", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "a's ceiling on c", func() bool {
		got, err := cc.st.DeviceCeilings().Get(ctx, "pi")
		return err == nil && string(got.Ceiling) == `{"terminal":false}`
	})
	resp, err := cc.node.rep.call(ctx, "a", apRequest{Op: opFetch, Refs: ceilingRef})
	if err != nil || !resp.fromMaster {
		t.Fatalf("a's answer to c: master %v, %v; want a proven master", resp.fromMaster, err)
	}
	resp, err = a.node.rep.call(ctx, "c", apRequest{Op: opFetch, Refs: ceilingRef})
	if err != nil || resp.fromMaster {
		t.Fatalf("c's answer to a: master %v, %v; want no proof", resp.fromMaster, err)
	}
	now := time.Now()
	_, forged, err := cc.st.ApplyLocalMutations(ctx, store.SetDeviceCeiling{
		Stamp:    store.Stamp{HLC: hlc.New(now), Origin: "a"},
		DeviceID: "pi", Ceiling: evilCeiling, UpdatedAt: now.UnixMilli(), UpdatedBy: "user/admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cc.node.rep.call(ctx, "a", apRequest{Op: opMerge, Muts: forged}); !errors.Is(err, errNotMaster) {
		t.Fatalf("c's forged ceiling sent to a: %v, want errNotMaster", err)
	}
}

// TestTailnetTransportRefuses: the cluster port on a tailnet, next to the
// LAN one, takes only what the LAN one takes. A client with no certificate,
// a hub certificate of another CA or a device certificate of the hub CA is
// refused; a hub certificate of the hub CA passes, over either listener. A
// member dialing over the tailnet refuses a server of another CA.
func TestTailnetTransportRefuses(t *testing.T) {
	ca := newTestCA(t)
	tailnet := newFakeTailnet()
	lan, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lanAddr := lan.Addr().String()
	fan := NewFanIn(lan)
	tsLn := tailnet.listen(t)
	tsAddr := tsLn.Addr().String()
	if err := fan.Add(tsLn); err != nil {
		t.Fatal(err)
	}
	cert := hubCert(t, ca, "a")
	a, err := NewMembership(MembershipConfig{
		NodeID: "a", Roles: HubRoles, Allowed: HubRoles,
		Listener: fan, Advertise: tsAddr, Dial: tailnet.Dial,
		Seeds:  func() []string { return nil },
		Schema: func(context.Context) (int64, error) { return 42, nil },
		CA:     ca, Cert: func() *tls.Certificate { return &cert },
	})
	if err != nil {
		t.Fatal(err)
	}
	runMember(t, a)

	// knock opens a TLS connection over the tailnet with cert, asks only for
	// the handshake (gossipVerify) and reports how the member answered: a
	// member that took the certificate closes the connection (io.EOF), one
	// that refused it sends a TLS alert.
	knock := func(t *testing.T, dial DialFunc, addr string, cert *tls.Certificate) error {
		t.Helper()
		raw, err := dial(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = raw.Close() }()
		cfg := &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true} //nolint:gosec // the client is the one under test
		if cert != nil {
			cfg.Certificates = []tls.Certificate{*cert}
		}
		c := tls.Client(raw, cfg)
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if err := c.Handshake(); err != nil {
			return err
		}
		if _, err := c.Write([]byte{gossipVerify}); err != nil {
			return err
		}
		_, err = c.Read(make([]byte, 1))
		return err
	}
	tcp := (&net.Dialer{}).DialContext
	other := hubCert(t, newTestCA(t), "b")
	device := deviceCert(t, ca)
	good := hubCert(t, ca, "b")
	for _, tc := range []struct {
		name string
		cert *tls.Certificate
	}{
		{"no certificate", nil},
		{"hub certificate of another CA", &other},
		{"device certificate", &device},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := knock(t, tailnet.Dial, tsAddr, tc.cert); err == nil || errors.Is(err, io.EOF) {
				t.Fatalf("over the tailnet: %v, want a refused handshake", err)
			}
		})
	}
	if err := knock(t, tailnet.Dial, tsAddr, &good); !errors.Is(err, io.EOF) {
		t.Fatalf("a hub certificate of the hub CA over the tailnet: %v, want accepted (EOF)", err)
	}
	if err := knock(t, tcp, lanAddr, &good); !errors.Is(err, io.EOF) {
		t.Fatalf("a hub certificate of the hub CA over the LAN: %v, want accepted (EOF)", err)
	}

	// A server on the tailnet with another CA's hub certificate: a's dial
	// over the tailnet refuses it.
	impostor := tls.NewListener(tailnet.listen(t), &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{other}, ClientAuth: tls.RequestClientCert,
	})
	t.Cleanup(func() { _ = impostor.Close() })
	go func() {
		for {
			c, err := impostor.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c); _ = c.Close() }()
		}
	}()
	tr := a.trans.Load()
	if c, err := tr.stream.Dial(t.Context(), impostor.Addr().String(), 2*time.Second); err == nil {
		_ = c.Close()
		t.Fatal("a dialed a server of another CA over the tailnet")
	} else if !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("dial the impostor: %v, want a certificate error", err)
	}
}

// TestFanIn: a FanIn accepts the connections of every listener, the ones
// added later too, and Close closes them all.
func TestFanIn(t *testing.T) {
	listen := func() net.Listener {
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	a, b := listen(), listen()
	f := NewFanIn(a)
	if f.Addr().String() != a.Addr().String() {
		t.Fatalf("Addr = %s, want the first listener's %s", f.Addr(), a.Addr())
	}
	if err := f.Add(b); err != nil {
		t.Fatal(err)
	}
	for _, ln := range []net.Listener{a, b} {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if got.LocalAddr().String() != ln.Addr().String() {
			t.Fatalf("accepted a connection to %s, want %s", got.LocalAddr(), ln.Addr())
		}
		_ = got.Close()
		_ = c.Close()
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept after Close = %v, want net.ErrClosed", err)
	}
	for _, ln := range []net.Listener{a, b} {
		if c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
			_ = c.Close()
			t.Fatalf("%s still listens after Close", ln.Addr())
		}
	}
	c := listen()
	if err := f.Add(c); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Add after Close = %v, want net.ErrClosed", err)
	}
	if _, err := c.Accept(); err == nil {
		t.Fatal("Add after Close left the listener open")
	}
}

// TestJoinOverTailnet: a join to a master's MagicDNS name goes through the
// DialContext given, and the token's CA pin still checks the master: one
// answering at that name with a certificate of another CA is refused.
func TestJoinOverTailnet(t *testing.T) {
	ctx := t.Context()
	an := newAPNet(t, 1, "a")
	m := an.m("a")
	ca := newTestCA(t)
	node := &APNode{cfg: APConfig{NodeID: "a"}, rep: m.rep, st: m.st, log: testLogger(t)}
	_, h := NewAPJoinServer(node, m.st, ca, policy.New(m.st.Audit()), testLogger(t)).Handler()
	const name = "hub-a.tail1234.ts.net"
	serve := func(ca *pki.CA) *httptest.Server {
		cert, err := ca.IssueServerCert([]string{name}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(h)
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv
	}
	schema, err := m.st.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	join := func(srv *httptest.Server, id string) (dialed []string, err error) {
		tok, err := pki.NewToken(ca.Cert())
		if err != nil {
			t.Fatal(err)
		}
		if err := m.st.JoinTokens().Create(ctx, tok.Secret, time.Now().Add(time.Hour), HubRoles.String()); err != nil {
			t.Fatal(err)
		}
		dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		err = Join(ctx, JoinParams{
			URL: "https://" + name + ":7443", Token: tok.EncodeJoin(), DataDir: t.TempDir(), NodeID: id,
			Address: "100.64.0.9:7444", MaxSchema: schema, AllowedRoles: HubRoles, DialContext: dial,
		})
		return dialed, err
	}
	dialed, err := join(serve(ca), "hub-b")
	if err != nil {
		t.Fatalf("join over the tailnet: %v", err)
	}
	if len(dialed) == 0 || dialed[0] != name+":7443" {
		t.Fatalf("dialed %v, want %s:7443", dialed, name)
	}
	if _, err := join(serve(newTestCA(t)), "hub-c"); err == nil {
		t.Fatal("joined a master of another CA at the tailnet name")
	}
}
