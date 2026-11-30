// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// A static host's dial is checked by the address it reaches: never
// loopback, link-local (cloud metadata), unspecified, multicast, nor this
// machine's own addresses at the hub's ports. LAN and the internet are
// allowed.
func TestDialGuard(t *testing.T) {
	g := newDialGuard(Options{HubAddrs: []string{":8443", "127.0.0.1:7444", "", ":0"}})
	g.local = func(ip netip.Addr) bool { return ip == netip.MustParseAddr("192.168.1.20") }
	for _, c := range []struct {
		addr string
		want string
	}{
		{"127.0.0.1:80", "loopback"},
		{"127.8.9.1:80", "loopback"},
		{"[::1]:80", "loopback"},
		{"[::ffff:127.0.0.1]:80", "loopback"},
		{"169.254.169.254:80", "link-local"},
		{"[fe80::1%en0]:80", "link-local"},
		{"[fe80::1]:443", "link-local"},
		{"0.0.0.0:80", "unspecified"},
		{"[::]:80", "unspecified"},
		{"239.1.2.3:80", "multicast"},
		{"[ff02::1]:80", "link-local"},
		{"192.168.1.20:8443", "the hub's own"},
		{"192.168.1.20:7444", "the hub's own"},
		{"not an address", "address"},
		{"192.168.1.20:80", ""},
		{"192.168.1.21:8443", ""},
		{"10.0.0.5:80", ""},
		{"1.1.1.1:443", ""},
		{"[2606:4700::1111]:443", ""},
	} {
		err := g.check(c.addr)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v, want allowed", c.addr, err)
		case c.want != "" && (!errors.Is(err, errDialRefused) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want refused: %s", c.addr, err, c.want)
		}
	}
}

// A static host that resolves to loopback is refused at the dial, by the
// address it reaches, as a rebinding name would be: net.dial, tls.dial and
// http alike, each refusal audited. The instance's host, which an admin
// typed, still reaches loopback.
func TestProtocol2StaticHostRefusedAtDial(t *testing.T) {
	const secret = "s3cret-guard-token"
	srv, other := newStreamServer(t, secret), newStreamServer(t, secret)
	_, port, _ := net.SplitHostPort(other.addr())
	byName := "localhost:" + port
	man := v2Manifest(t, srv.addr())
	man.Host.HTTP = &HTTPGrant{Allow: []string{byName, other.addr()}}
	o := v2Options()
	o.allowLocalStatic = false
	r := startV2(t, secret, o, man)
	waitFor(t, "the instance's stream flowing", func() bool { return srv.auths() == 1 })
	for _, c := range []struct{ command, addr string }{
		{"dial", byName}, {"dial", other.addr()}, {"tls", byName}, {"http", byName},
	} {
		_, err := v2Command(t, r.m, c.command, map[string]string{"addr": c.addr, "fingerprint": strings.Repeat("ab", 32)})
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("%s %s: %v, want refused as loopback", c.command, c.addr, err)
		}
	}
	if n := other.accepts.Load(); n != 0 {
		t.Fatalf("%d connections reached the static host's loopback address", n)
	}
	refused := auditDetails(r.audit.find(string(policy.PluginHostCall), "deny"))
	if len(refused) != 4 {
		t.Fatalf("%d audited refusals, want 4: %v", len(refused), refused)
	}
	for _, f := range []string{"net.dial", "tls.dial", "http"} {
		if !strings.Contains(strings.Join(refused, "\n"), `"function":"`+f+`"`) {
			t.Errorf("no audited refusal of %s: %v", f, refused)
		}
	}
	if _, err := v2Command(t, r.m, "dial", map[string]string{"addr": srv.addr()}); err != nil {
		t.Fatalf("dial to the instance's host: %v", err)
	}
}

// A host the manifest grants stays static, its dial checked, even when an
// instance's setting names it too (a Bot API server set to the fixed
// host); a host only a setting grants is not.
func TestHostGrantStaticFirst(t *testing.T) {
	p := &plugin{m: Manifest{
		Host:      HostGrants{HTTP: &HTTPGrant{Allow: []string{"api.telegram.org:443"}}},
		Instances: []RunInstance{{ID: "a", Hosts: []string{"api.telegram.org:443", "10.0.0.5:8081"}}},
	}}
	for _, c := range []struct {
		host            string
		allowed, static bool
	}{
		{"api.telegram.org:443", true, true},
		{"10.0.0.5:8081", true, false},
		{"evil.example:443", false, false},
	} {
		if ok, static := p.hostGrant(c.host); ok != c.allowed || static != c.static {
			t.Errorf("%s: allowed %v static %v, want %v %v", c.host, ok, static, c.allowed, c.static)
		}
	}
}
