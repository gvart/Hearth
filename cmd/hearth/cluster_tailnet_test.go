// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/cluster"
	"github.com/gvart/hearth/internal/pki"
)

func TestTailnetHost(t *testing.T) {
	for host, want := range map[string]bool{
		"100.64.0.1":                  true,
		"100.127.255.254":             true,
		"100.63.255.255":              false,
		"100.128.0.1":                 false,
		"fd7a:115c:a1e0::1":           true,
		"fd7a:115c:a1e1::1":           false,
		"::ffff:100.100.1.2":          true,
		"192.168.1.20":                false,
		"hearth.tail1234.ts.net":      true,
		"Hearth.Tail1234.TS.NET.":     true,
		"hub.lan":                     false,
		"ts.net.example.com":          false,
		"evil-ts.net":                 false,
		"hub-a.tail1234.ts.net.local": false,
	} {
		if got := isTailnetHost(host); got != want {
			t.Errorf("isTailnetHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// A --join at a MagicDNS name adds no gossip seed, which the OS could not
// resolve; one at a LAN name or a tailnet IP does.
func TestTailnetJoinSeed(t *testing.T) {
	for url, want := range map[string]string{
		"https://hub-a.lan:7443":                "hub-a.lan:7444",
		"https://100.64.0.7:7443":               "100.64.0.7:7444",
		"https://hearth-a.tail1234.ts.net:7443": "",
	} {
		got, err := joinSeed(url, ":7444")
		if (want == "") != (err != nil) || got != want {
			t.Errorf("joinSeed(%s) = %q, %v; want %q", url, got, err, want)
		}
	}
}

func TestTailnetClusterAddr(t *testing.T) {
	addrs := func(s ...string) []netip.Addr {
		var out []netip.Addr
		for _, a := range s {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	for _, tc := range []struct {
		ips     []netip.Addr
		want    string
		wantErr bool
	}{
		// IPv4 first, whatever the order: every node reaches it.
		{ips: addrs("fd7a:115c:a1e0::7", "100.64.0.7"), want: "100.64.0.7:7444"},
		{ips: addrs("100.101.102.103"), want: "100.101.102.103:7444"},
		{ips: addrs("fd7a:115c:a1e0::7"), want: "[fd7a:115c:a1e0::7]:7444"},
		// Only tailnet addresses: never a LAN one.
		{ips: addrs("192.168.1.20", "100.64.0.9"), want: "100.64.0.9:7444"},
		{ips: addrs("192.168.1.20"), wantErr: true},
		{ips: nil, wantErr: true},
	} {
		got, err := tailnetClusterAddr(tc.ips, "7444")
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("tailnetClusterAddr(%v) = %q, %v; want %q (error %v)", tc.ips, got, err, tc.want, tc.wantErr)
		}
	}
}

// TestTailnetClusterDialer: tailnet addresses and MagicDNS names go through
// the node, the others over TCP; without a node the cluster dials itself.
func TestTailnetClusterDialer(t *testing.T) {
	if clusterDialer(nil) != nil {
		t.Fatal("a dialer without a tailnet node")
	}
	node := &fakeNode{}
	ts, err := node.Listen(":7444")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ts.Close() }()
	lan, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lan.Close() }()
	dial := clusterDialer(node)
	for _, addr := range []string{"100.64.0.7:7444", lan.Addr().String()} {
		c, err := dial(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatalf("dial %s: %v", addr, err)
		}
		_ = c.Close()
	}
	// The MagicDNS name goes to the node too, which knows no such node here.
	if _, err := dial(t.Context(), "tcp", "hub-b.tail1234.ts.net:7444"); err == nil {
		t.Fatal("dialed a MagicDNS name the fake tailnet does not have")
	}
	want := []string{"100.64.0.7:7444", "hub-b.tail1234.ts.net:7444"}
	if !slices.Equal(node.dialed, want) {
		t.Fatalf("the node dialed %v, want %v", node.dialed, want)
	}

	// A tailnet address the node cannot reach (a peer behind the host's own
	// tailscaled, or another 100.64.0.0/10 network) is tried over the OS.
	var osDialed []string
	osDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		osDialed = append(osDialed, addr)
		return (&net.Dialer{}).DialContext(ctx, network, lan.Addr().String())
	}
	c, err := tailnetDialer(node, osDial)(t.Context(), "tcp", "100.64.0.8:7444")
	if err != nil {
		t.Fatalf("fallback to the OS: %v", err)
	}
	_ = c.Close()
	if !slices.Equal(osDialed, []string{"100.64.0.8:7444"}) {
		t.Fatalf("the OS dialed %v, want the tailnet address the node failed", osDialed)
	}
}

// TestTailnetClusterAdvertise: a first start waits for the node and keeps
// its address; a restart advertises the kept one without the tailnet.
func TestTailnetClusterAdvertise(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	dir := t.TempDir()
	down := &clusterTailnet{node: &fakeNode{upErr: errors.New("control unreachable")}, dir: dir, cluster: true}
	if _, err := down.advertise(t.Context(), "7444", log); err == nil || !strings.Contains(err.Error(), "--cluster-tailscale") {
		t.Fatalf("first start with the tailnet down: %v, want an error", err)
	}
	up := &clusterTailnet{node: &fakeNode{}, dir: dir, cluster: true}
	got, err := up.advertise(t.Context(), "7444", log)
	if err != nil || got != "100.64.0.7:7444" {
		t.Fatalf("first start = %q, %v; want 100.64.0.7:7444", got, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, tailnetClusterFile)); err != nil || string(b) != "100.64.0.7\n" {
		t.Fatalf("kept address = %q, %v", b, err)
	}
	if got, err := down.advertise(t.Context(), "7555", log); err != nil || got != "100.64.0.7:7555" {
		t.Fatalf("restart with the tailnet down = %q, %v; want the kept address", got, err)
	}
	// A kept address that is not on a tailnet is not used.
	if err := os.WriteFile(filepath.Join(dir, tailnetClusterFile), []byte("192.168.1.20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := down.advertise(t.Context(), "7444", log); err == nil {
		t.Fatal("advertised a kept address off the tailnet")
	}
}

// TestTailnetClusterPort: a hub with --cluster-tailscale advertises its
// tailnet address and takes the cluster port's connections over the
// tailnet, with the same mutual TLS as the LAN: a hub certificate of its
// CA passes, no certificate or another CA's does not.
func TestTailnetClusterPort(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log := slog.New(slog.DiscardHandler)
	node := &fakeNode{}
	ts := &clusterTailnet{node: node, dir: t.TempDir(), cluster: true}
	opts := hubOptions{dataDir: t.TempDir(), cluster: clusterOptions{listen: "127.0.0.1:0"}}
	st, ca, member, err := startClusterNode(ctx, opts, cluster.HubRoles, "", ts, log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if !strings.HasPrefix(ts.advertised, "100.64.0.7:") || ts.port == "0" {
		t.Fatalf("advertised %q port %q, want the tailnet address at the bound port", ts.advertised, ts.port)
	}
	done := make(chan struct{})
	go func() { _ = member.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if err := ts.serve(ctx, log); err != nil {
		t.Fatal(err)
	}
	if node.addr(":"+ts.port) == "" {
		t.Fatalf("nothing listens on the tailnet at :%s", ts.port)
	}

	knock := func(cert *tls.Certificate) error { return knockCluster(ctx, node.Dial, ts.advertised, cert) }
	good := testHubCert(t, ca, "hub-b")
	otherCA, err := pki.LoadOrCreateCA(t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	other := testHubCert(t, otherCA, "hub-b")
	// The gossip may take a moment to listen after Run starts.
	deadline := time.Now().Add(10 * time.Second)
	for err := knock(&good); !errors.Is(err, io.EOF); err = knock(&good) {
		if time.Now().After(deadline) {
			t.Fatalf("a hub certificate of the hub CA over the tailnet: %v, want accepted (EOF)", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for name, cert := range map[string]*tls.Certificate{"no certificate": nil, "another CA": &other} {
		if err := knock(cert); err == nil || errors.Is(err, io.EOF) {
			t.Errorf("%s over the tailnet: %v, want refused", name, err)
		}
	}
}

// knockCluster opens a TLS connection to a member's cluster port at addr
// with dial, presenting cert, asks for the handshake only (the gossip's
// 'v') and returns how the member answered: io.EOF when it took the
// certificate and closed the connection, a TLS alert when it refused it.
func knockCluster(ctx context.Context, dial cluster.DialFunc, addr string, cert *tls.Certificate) error {
	raw, err := dial(ctx, "tcp", addr)
	if err != nil {
		return err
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
	if _, err := c.Write([]byte{'v'}); err != nil {
		return err
	}
	_, err = c.Read(make([]byte, 1))
	return err
}

// testHubCert issues a hub node certificate for id with ca.
func testHubCert(t *testing.T, ca *pki.CA, id string) tls.Certificate {
	t.Helper()
	key, err := pki.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	csr, err := pki.NewCSR(key, id)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ca.SignHubCSR(csr, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{c.Raw}, PrivateKey: key, Leaf: c}
}
