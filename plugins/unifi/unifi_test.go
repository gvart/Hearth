// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/unifi/unifimock"
)

func noPace() *pacer { return &pacer{} }

// via makes requests with hc, as the hub's http host function does: no
// redirect followed, at most maxAnswer read, each header's first value but
// every Set-Cookie, one a line. The hub, not the plugin, checks the
// certificate; a test server's client trusts its own.
func via(hc *http.Client) doer {
	return func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		for k, v := range r.Header {
			req.Header.Set(k, v)
		}
		c := *hc
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := c.Do(req)
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
		if err != nil {
			return sdk.HTTPResponse{}, err
		}
		if len(body) > maxAnswer {
			return sdk.HTTPResponse{}, errors.New("http: response larger than 8388608 bytes")
		}
		h := map[string]string{}
		for k := range resp.Header {
			h[k] = resp.Header.Get(k)
		}
		if c := resp.Header.Values("Set-Cookie"); len(c) > 1 {
			h["Set-Cookie"] = strings.Join(c, "\n")
		}
		return sdk.HTTPResponse{Status: resp.StatusCode, Header: h, Body: body}, nil
	}
}

// mode is how an instance reaches the mock: its kind, and a key or a login.
type mode struct {
	kind string
	key  bool
}

var modes = map[string]mode{
	"unifi os, key":      {kind: unifimock.UniFiOS, key: true},
	"unifi os, password": {kind: unifimock.UniFiOS},
	"classic, password":  {kind: unifimock.Classic},
}

func connOf(m mode, rawURL string) conn {
	c, err := newConn(rawURL, m.kind, "", keyOf(m), userOf(m), passOf(m))
	if err != nil {
		panic(err)
	}
	return c
}

func keyOf(m mode) string {
	if m.key {
		return unifimock.APIKey
	}
	return ""
}

func userOf(m mode) string {
	if m.key {
		return ""
	}
	return unifimock.Username
}

func passOf(m mode) string {
	if m.key {
		return ""
	}
	return unifimock.Password
}

// mockController serves a fake controller of m's kind over https.
func mockController(t *testing.T, m mode) (*httptest.Server, *unifimock.Server) {
	t.Helper()
	mock := unifimock.New(m.kind)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	return srv, mock
}

func newMockClient(t *testing.T, m mode) (*client, *unifimock.Server) {
	t.Helper()
	srv, mock := mockController(t, m)
	return newClient(connOf(m, srv.URL), via(srv.Client()), noPace()), mock
}

// serving is a plugin of instances, each the controller of mode m at its
// URL.
func serving(t *testing.T, do doer, m mode, urls map[string]string) *unifi {
	t.Helper()
	u := newPlugin(do)
	u.pace = noPace()
	for id, rawURL := range urls {
		b, _ := json.Marshal(map[string]string{"url": rawURL, "kind": m.kind, "username": userOf(m)})
		secrets := map[string]string{}
		if m.key {
			secrets["api_key"] = unifimock.APIKey
		} else {
			secrets["password"] = unifimock.Password
		}
		if err := u.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: secrets}); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func TestReadsDevicesClientsAndHealth(t *testing.T) {
	for name, m := range modes {
		t.Run(name, func(t *testing.T) {
			c, mock := newMockClient(t, m)
			r, err := c.read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, d := range r.devices {
				names = append(names, d.Name+":"+d.Kind+":"+d.State)
			}
			if got := strings.Join(names, ","); got != "Dream Machine:gateway:connected,Rack switch:switch:connected,"+
				"Living room AP:access_point:connected,Office AP:access_point:disconnected" {
				t.Errorf("devices = %s", got)
			}
			if d := r.devices[0]; d.Model != "UDMPRO" || d.Version != "4.0.21.9965" || d.Uptime != 1728000 || d.Clients != 6 {
				t.Errorf("gateway = %+v", d)
			}
			byMAC := map[string]Client{}
			for _, cl := range r.clients {
				byMAC[cl.MAC] = cl
			}
			if len(byMAC) != 5 {
				t.Fatalf("clients = %+v", r.clients)
			}
			if p := byMAC["a4:5e:60:00:00:11"]; p.Wired || p.Hostname != "Ana's phone" || p.IP != "192.168.1.23" ||
				p.Uplink != "Living room AP" || p.SSID != "home" || p.Signal != -58 || p.Vendor != "Google" {
				t.Errorf("phone = %+v: want its alias, its AP and SSID", p)
			}
			if n := byMAC["2c:cf:67:00:00:10"]; !n.Wired || n.Uplink != "Rack switch" || n.Port != 3 || n.SSID != "" {
				t.Errorf("nas = %+v: want its switch and port", n)
			}
			if e := byMAC["de:ad:be:00:00:14"]; e.IP != "" || e.Wired {
				t.Errorf("client without address = %+v", e)
			}
			if r.clients[len(r.clients)-1].Hostname != "" {
				t.Errorf("clients without a name sort last: %+v", r.clients)
			}
			var wan Health
			for _, h := range r.health {
				if h.Subsystem == "wan" {
					wan = h
				}
			}
			if len(r.health) != 5 || wan.Status != "ok" || wan.WANIP != "203.0.113.7" || wan.ISP != "Example Fiber" || wan.RxRate != 2400000 {
				t.Errorf("health = %+v", r.health)
			}
			if len(r.missing) != 0 {
				t.Errorf("missing = %v", r.missing)
			}
			if _, err := c.read(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := 1
			if m.key {
				want = 0
			}
			if mock.Logins() != want {
				t.Errorf("logins after two reads = %d, want %d: the session is kept", mock.Logins(), want)
			}
			for _, req := range mock.Requests() {
				if m.key && (req.APIKey != unifimock.APIKey || req.Session != "") {
					t.Errorf("an API key request carried %+v", req)
				}
				if !m.key && req.APIKey != "" {
					t.Errorf("a login request carried an API key: %+v", req)
				}
				if !m.key && strings.Contains(req.Path, "/stat/") && req.Session == "" {
					t.Errorf("a read without the session cookie: %+v", req)
				}
			}
		})
	}
}

// The classic login sets two cookies, the session one second: both go
// back.
func TestClassicCookies(t *testing.T) {
	c, _ := newMockClient(t, modes["classic, password"])
	if _, err := c.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.cookie, "csrf_token=") || !strings.Contains(c.cookie, "; unifises=") {
		t.Errorf("cookie header = %q, want both cookies", c.cookie)
	}
	for _, tc := range []struct{ in, want string }{
		{"TOKEN=abc; path=/; secure; httponly", "TOKEN=abc"},
		{"a=1; Path=/\nb=2; Expires=Wed, 21 Oct 2015 07:28:00 GMT", "a=1; b=2"},
		{"bad\n=x\nc d=1\nok=2", "ok=2"},
		{"", ""},
	} {
		if got := cookieHeader(tc.in); got != tc.want {
			t.Errorf("cookieHeader(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBadCredentials(t *testing.T) {
	for name, m := range modes {
		t.Run(name, func(t *testing.T) {
			c, mock := newMockClient(t, m)
			mock.SetPassword("another password")
			mock.SetAPIKey("another key")
			_, err := c.read(t.Context())
			if !errors.Is(err, errBadLogin) {
				t.Fatalf("read = %v, want errBadLogin", err)
			}
			if strings.Contains(err.Error(), unifimock.Password) || strings.Contains(err.Error(), unifimock.APIKey) {
				t.Errorf("the error quotes a credential: %v", err)
			}
			if n := len(mock.Requests()); n != 1 {
				t.Errorf("requests after a refused login = %d, want 1", n)
			}
		})
	}
}

// A session the controller forgot logs in once again; a 401 right after a
// fresh login is a refusal, not a loop.
func TestSessionExpiry(t *testing.T) {
	for _, name := range []string{"unifi os, password", "classic, password"} {
		t.Run(name, func(t *testing.T) {
			c, mock := newMockClient(t, modes[name])
			if _, err := c.read(t.Context()); err != nil {
				t.Fatal(err)
			}
			mock.Expire()
			r, err := c.read(t.Context())
			if err != nil {
				t.Fatalf("read after the session expired = %v, want a new login", err)
			}
			if len(r.devices) != 4 || len(r.clients) != 5 {
				t.Errorf("read after re-login = %+v", r)
			}
			if mock.Logins() != 2 {
				t.Errorf("logins = %d, want 2", mock.Logins())
			}
		})
	}
	// A controller that takes the login, then answers 401 to everything.
	mock := unifimock.New(unifimock.UniFiOS)
	var logins atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/login") {
			logins.Add(1)
			mock.ServeHTTP(w, r)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	c := newClient(connOf(modes["unifi os, password"], srv.URL), via(srv.Client()), noPace())
	if _, err := c.read(t.Context()); err == nil || !strings.Contains(err.Error(), "fresh session") {
		t.Errorf("read = %v, want the fresh session refused", err)
	}
	if n := logins.Load(); n != 1 {
		t.Errorf("logins = %d, want one: a 401 right after a login is a refusal", n)
	}
}

// An account that may not read a part: it shows as not read, the rest is
// read, and it is no reason to log in again.
func TestDeniedEndpointIsMissing(t *testing.T) {
	for name, m := range modes {
		t.Run(name, func(t *testing.T) {
			c, mock := newMockClient(t, m)
			mock.Deny("stat/health")
			for range 3 {
				r, err := c.read(t.Context())
				if err != nil {
					t.Fatalf("read = %v, want the health missing only", err)
				}
				if len(r.missing) != 1 || !strings.Contains(r.missing[0], "health") || !strings.Contains(r.missing[0], "403") {
					t.Errorf("missing = %v", r.missing)
				}
				if len(r.health) != 0 || len(r.devices) != 4 || len(r.clients) != 5 {
					t.Errorf("read = %+v", r)
				}
			}
			if m.key && mock.Logins() != 0 || !m.key && mock.Logins() != 1 {
				t.Errorf("logins = %d", mock.Logins())
			}
		})
	}
	c, mock := newMockClient(t, modes["classic, password"])
	mock.Deny("stat/device")
	if _, err := c.read(t.Context()); !errors.Is(err, errDenied) {
		t.Errorf("read = %v, want the devices refused", err)
	}
}

func TestUnknownSiteAndWrongKind(t *testing.T) {
	srv, _ := mockController(t, modes["classic, password"])
	cn := connOf(modes["classic, password"], srv.URL)
	cn.site = "attic"
	if _, err := newClient(cn, via(srv.Client()), noPace()).read(t.Context()); err == nil || !strings.Contains(err.Error(), `no site "attic"`) {
		t.Errorf("read = %v, want no site attic", err)
	}
	for name, tc := range map[string]struct{ serve, conn string }{
		"a classic controller added as unifi os": {unifimock.Classic, unifimock.UniFiOS},
		"a unifi os console added as classic":    {unifimock.UniFiOS, unifimock.Classic},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := mockController(t, mode{kind: tc.serve})
			c := newClient(connOf(mode{kind: tc.conn}, srv.URL), via(srv.Client()), noPace())
			if _, err := c.read(t.Context()); err == nil || !strings.Contains(err.Error(), "?") {
				t.Errorf("read = %v, want a hint at the controller kind", err)
			}
		})
	}
}

// What a server that is not a controller, or not well, answers fails the
// read with a reason, never a panic or a wrong reading.
func TestMalformedAnswers(t *testing.T) {
	for _, c := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"no API", "", http.StatusNotFound, "not on this controller"},
		{"server error", "", http.StatusInternalServerError, "answered 500"},
		{"not JSON", "<html>UniFi</html>", 200, "not the JSON"},
		{"error envelope", `{"meta":{"rc":"error","msg":"api.err.Weird"},"data":[]}`, 200, "api.err.Weird"},
		{"wrong form", `{"meta":{"rc":"ok"},"data":{"a":1}}`, 200, "unexpected form"},
		{"redirect", "", http.StatusFound, "redirect"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(srv.Close)
			cl := newClient(connOf(modes["unifi os, key"], srv.URL), via(srv.Client()), noPace())
			if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("read = %v, want %q", err, c.want)
			}
		})
	}
	// A login that sets no cookie is no session.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	cl := newClient(connOf(modes["classic, password"], srv.URL), via(srv.Client()), noPace())
	if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), "no session cookie") {
		t.Errorf("read = %v, want no session", err)
	}
}

// Odd values in a well formed answer are dropped or kept in range: a
// multicast MAC, an IPv6 address, a name of 300 characters, a state that
// is no number, a flag that is no boolean.
func TestOddFieldsDropped(t *testing.T) {
	mock := unifimock.New(unifimock.UniFiOS)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stat/sta") {
			_, _ = w.Write([]byte(`{"meta":{"rc":"ok"},"data":[
				{"mac":"2c:cf:67:00:00:01","ip":"192.168.1.10","hostname":"` + strings.Repeat("é", 300) + `","is_wired":"yes","signal":"x"},
				{"mac":"01:00:5e:00:00:01","ip":"192.168.1.11"},
				{"mac":"2c:cf:67:00:00:02","ip":"fd00::1","hostname":"a\u0000b"},
				{"mac":42,"ip":"192.168.1.12"},
				{"mac":"2c:cf:67:00:00:03","ip":"300.1.1.1","last_seen":1e300}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/stat/device") {
			_, _ = w.Write([]byte(`{"meta":{"rc":"ok"},"data":[{"mac":"74:ac:b9:00:00:09","type":"uap","state":"on","num_sta":-4}]}`))
			return
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	r, err := newClient(connOf(modes["unifi os, key"], srv.URL), via(srv.Client()), noPace()).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.clients) != 3 {
		t.Fatalf("clients = %+v, want the three unicast ones", r.clients)
	}
	for _, cl := range r.clients {
		if len(cl.Hostname) > maxFieldLength || strings.ContainsRune(cl.Hostname, 0) || cl.Wired || cl.LastSeen != 0 && cl.LastSeen > 1e15 {
			t.Errorf("client %+v not kept in range", cl)
		}
		if cl.MAC == "2c:cf:67:00:00:02" && (cl.IP != "" || cl.Hostname != "ab") {
			t.Errorf("client %+v: want no IPv6 address, no control character", cl)
		}
	}
	if d := r.devices[0]; d.State != "disconnected" || d.Clients != 0 || d.Name != "74:ac:b9:00:00:09" {
		t.Errorf("device = %+v", d)
	}
}

// An answer over the plugin's 8 MiB names the cap; a controller that does not
// answer says so; neither quotes the login.
func TestOversizeAndTimeout(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"oversize", errors.New("http: response larger than 8388608 bytes"), "larger than the 8 MiB"},
		{"timeout", errors.New("http GET 10.0.0.1:443: no answer within 10s"), "cannot reach"},
	} {
		do := func(context.Context, sdk.HTTPRequest) (sdk.HTTPResponse, error) { return sdk.HTTPResponse{}, c.err }
		cn, _ := newConn("https://10.0.0.1", "classic", "", "", "hearth", "s3cret-pass")
		_, err := newClient(cn, do, noPace()).read(t.Context())
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret-pass") {
			t.Errorf("%s: read = %v, want %q", c.name, err, c.want)
		}
	}
	big := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), maxAnswer+10))
	}))
	t.Cleanup(big.Close)
	if _, err := newClient(connOf(modes["unifi os, key"], big.URL), via(big.Client()), noPace()).read(t.Context()); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Errorf("read = %v, want the cap named", err)
	}
}

// A part that does not answer fails the whole read: it is no refusal.
func TestStalledPartFailsTheRead(t *testing.T) {
	srv, _ := mockController(t, modes["unifi os, key"])
	inner := via(srv.Client())
	do := func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.HasSuffix(r.URL, pathHealth) {
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, r)
	}
	if _, err := newClient(connOf(modes["unifi os, key"], srv.URL), do, noPace()).read(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Errorf("read = %v, want the stall to fail it", err)
	}
}

func TestSettings(t *testing.T) {
	for _, tc := range []struct {
		url, kind, site, key, user, pass, want string
	}{
		{"https://192.168.1.1", "", "", "", "u", "p", "https://192.168.1.1:443"},
		{"https://unifi.lan:8443/manage/", "classic", "", "", "u", "p", "https://unifi.lan:8443"},
		{"https://192.168.1.1/network", "unifi_os", "lab-2", "k", "", "", "https://192.168.1.1:443"},
		{"https://[fd00::1]", "unifi_os", "", "k", "", "", "https://[fd00::1]:443"},
		{"http://192.168.1.1", "", "", "", "u", "p", ""},
		{"ftp://192.168.1.1", "", "", "", "u", "p", ""},
		{"https://u:p@192.168.1.1", "", "", "", "u", "p", ""},
		{"https://192.168.1.1/admin", "", "", "", "u", "p", ""},
		{"https://192.168.1.1?x=1", "", "", "", "u", "p", ""},
		{"https://192.168.1.1", "edge", "", "", "u", "p", ""},
		{"https://192.168.1.1", "", "a/b", "", "u", "p", ""},
		{"https://192.168.1.1", "classic", "", "k", "", "", ""},
		{"https://192.168.1.1", "unifi_os", "", "k", "u", "p", ""},
		{"https://192.168.1.1", "unifi_os", "", "k3y sp4ce", "", "", ""},
		{"https://192.168.1.1", "", "", "", "", "p", ""},
		{"https://192.168.1.1", "", "", "", "u", "", ""},
		{"https://192.168.1.1", "", "", "", "us3r n4me", "p", ""},
	} {
		c, err := newConn(tc.url, tc.kind, tc.site, tc.key, tc.user, tc.pass)
		if (err != nil) != (tc.want == "") || (err == nil && c.root != tc.want) {
			t.Errorf("newConn(%+v) = %+v, %v", tc, c, err)
		}
		if err != nil && (strings.Contains(err.Error(), "k3y") || strings.Contains(err.Error(), "us3r")) {
			t.Errorf("the error quotes a credential: %v", err)
		}
	}
	if c, _ := newConn("https://x", "", "", "k", "", ""); c.site != "default" || c.kind != "unifi_os" {
		t.Errorf("defaults = %+v", c)
	}
	if _, err := newConn("http://192.168.1.1", "", "", "", "u", "p"); err == nil || !strings.Contains(err.Error(), "in the clear") {
		t.Errorf("plain http = %v, want it refused for the login's sake", err)
	}
}

// The plugin reads each controller as a device, answers the import with
// its clients, and its views from the last read.
func TestPluginDevicesHostsAndViews(t *testing.T) {
	m := modes["unifi os, password"]
	srv, mock := mockController(t, m)
	u := serving(t, via(srv.Client()), m, map[string]string{"home": srv.URL})
	devs, err := u.discover(t.Context())
	if err != nil || len(devs) != 1 {
		t.Fatalf("discover = %+v, %v", devs, err)
	}
	d := devs[0]
	states := map[string]any{}
	for _, e := range d.Entities {
		states[e.ID] = e.State
	}
	if d.ID != "home" || d.Instance != "home" || d.Name != "UniFi 127.0.0.1" || d.Kind != "controller" || d.Links["ip"] != "127.0.0.1" ||
		states["status"] != "online" || states["clients"] != 5 || states["devices"] != 4 || states["access_points"] != 2 ||
		states["devices_offline"] != 1 || states["wan"] != "ok" || states["wan_ip"] != "203.0.113.7" || states["isp"] != "Example Fiber" ||
		states["latency"] != int64(12) || states["error"] != nil {
		t.Errorf("device = %+v, states %v", d, states)
	}
	hosts, err := u.hosts(t.Context(), "home")
	if err != nil || len(hosts) != 4 {
		t.Fatalf("hosts = %+v, %v; want the four clients with an address", hosts, err)
	}
	for _, h := range hosts {
		if h.MAC == "a4:5e:60:00:00:11" && (h.Name != "Ana's phone" || h.Vendor != "Google" || h.Seen != 1764200010 || h.Lease) {
			t.Errorf("phone host = %+v", h)
		}
	}
	calls := len(mock.Requests())
	_, _ = u.hosts(t.Context(), "home")
	if len(mock.Requests()) != calls {
		t.Errorf("hosts read the controller again within %v", hostsFresh)
	}
	rowsOf := func(r sdk.Result) []map[string]any { return r.Data.(map[string]any)["rows"].([]map[string]any) } //nolint:forcetypeassert // the plugin's own
	res, err := u.handle(t.Context(), sdk.Command{Name: "network_devices", Instance: "home"})
	if err != nil || len(rowsOf(res)) != 4 {
		t.Fatalf("network_devices = %+v, %v", res, err)
	}
	for _, r := range rowsOf(res) {
		if (r["kind"] == "Access point") != (r["restartable"] == true) {
			t.Errorf("row %v: only access points restart", r)
		}
	}
	res, err = u.handle(t.Context(), sdk.Command{Name: "clients", Instance: "home"})
	if err != nil || len(rowsOf(res)) != 5 {
		t.Fatalf("clients = %+v, %v", res, err)
	}
	for _, r := range rowsOf(res) {
		if r["mac"] == "a4:5e:60:00:00:11" && (r["link"] != "Wi-Fi · Living room AP · home" || r["signal"] != "-58 dBm") {
			t.Errorf("phone row = %v", r)
		}
		if r["mac"] == "2c:cf:67:00:00:10" && r["link"] != "Wired · Rack switch · port 3" {
			t.Errorf("nas row = %v", r)
		}
	}
	res, err = u.handle(t.Context(), sdk.Command{Name: "health", Instance: "home"})
	if err != nil || len(rowsOf(res)) != 5 {
		t.Fatalf("health = %+v, %v", res, err)
	}
	for _, r := range rowsOf(res) {
		if r["id"] == "wan" && (r["name"] != "WAN" || r["detail"] != "203.0.113.7 · Example Fiber · ↓ 19.2 Mbit/s ↑ 960 kbit/s") {
			t.Errorf("wan row = %v", r)
		}
	}
	res, err = u.handle(t.Context(), sdk.Command{Name: "controller", Device: "home"})
	if err != nil || !strings.Contains(res.Output, "is connected") {
		t.Errorf("controller = %+v, %v", res, err)
	}
	res, err = u.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil || res.Data.(map[string]any)["state"] != stateConnected || !strings.Contains(res.Output, "5 clients") { //nolint:forcetypeassert // the plugin's own
		t.Errorf("status = %+v, %v", res, err)
	}
	if _, err := u.handle(t.Context(), sdk.Command{Name: "reboot"}); err == nil {
		t.Error("an undeclared command ran")
	}
	if _, err := u.hosts(t.Context(), "nope"); err == nil {
		t.Error("hosts of an unknown instance answered")
	}
	// Neither the session nor the password is in any answer.
	b, _ := json.Marshal([]any{devs, hosts, res})
	for _, s := range append(mock.Secrets(), unifimock.Password) {
		if strings.Contains(string(b), s) {
			t.Errorf("an answer shows a credential")
		}
	}
}

// restart_ap restarts an access point the last read listed, once; it
// refuses a gateway, a switch, an unknown MAC and bad args without asking
// the controller; when the controller does not answer, whether it acted is
// unknown.
func TestRestartAP(t *testing.T) {
	m := modes["unifi os, password"]
	srv, mock := mockController(t, m)
	u := serving(t, via(srv.Client()), m, map[string]string{"home": srv.URL})
	args := func(s string) json.RawMessage { return json.RawMessage(s) }
	if _, err := u.handle(t.Context(), sdk.Command{Name: "restart_ap", Instance: "home", Args: args(`{"mac":"74:ac:b9:00:00:03"}`)}); err == nil {
		t.Fatal("restarted on a controller never read")
	}
	if _, err := u.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"mac":"74:ac:b9:00:00:01"}`, // the gateway
		`{"mac":"74:ac:b9:00:00:02"}`, // the switch
		`{"mac":"74:ac:b9:00:00:99"}`, // not on the site
		`{"mac":"01:00:5e:00:00:01"}`, // multicast
		`{"mac":42}`, `[]`, `{}`, ``,
	} {
		if _, err := u.handle(t.Context(), sdk.Command{Name: "restart_ap", Instance: "home", Args: args(bad)}); err == nil {
			t.Errorf("restart %s ran", bad)
		}
	}
	for _, r := range mock.Requests() {
		if strings.HasSuffix(r.Path, "/cmd/devmgr") {
			t.Fatal("a refused restart reached the controller")
		}
	}
	res, err := u.handle(t.Context(), sdk.Command{Name: "restart_ap", Instance: "home", Args: args(`{"mac":"74:AC:B9:00:00:03"}`)})
	if err != nil || strings.Join(mock.Restarts(), ",") != "74:ac:b9:00:00:03" || !strings.HasPrefix(res.Output, "Living room AP is restarting") {
		t.Fatalf("restart = %+v, %v; restarts %v", res, err, mock.Restarts())
	}
	// A UniFi OS console wants the CSRF token on a POST: a stale one is
	// refused.
	in, _ := u.find("home", "")
	in.c.mu.Lock()
	in.c.csrf = "stale"
	in.c.mu.Unlock()
	if _, err := u.handle(t.Context(), sdk.Command{Name: "restart_ap", Instance: "home", Args: args(`{"mac":"74:ac:b9:00:00:04"}`)}); !errors.Is(err, errDenied) {
		t.Errorf("restart with a stale CSRF token = %v, want refused", err)
	}
	if len(mock.Restarts()) != 1 {
		t.Errorf("restarts = %v", mock.Restarts())
	}

	// The controller stops answering after a read.
	srv3, _ := mockController(t, m)
	inner := via(srv3.Client())
	var down atomic.Bool
	flaky := func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if down.Load() {
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, req)
	}
	u3 := serving(t, flaky, m, map[string]string{"home": srv3.URL})
	if _, err := u3.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	res, err = u3.handle(t.Context(), sdk.Command{Name: "restart_ap", Instance: "home", Args: args(`{"mac":"74:ac:b9:00:00:03"}`)})
	if err == nil || res.Outcome != sdk.OutcomeUnknown {
		t.Errorf("restart without an answer = %+v, %v; want outcome unknown", res, err)
	}
}

// A controller that cannot be read is an offline device with the reason,
// its clients gone, and the others carry on.
func TestUnavailableController(t *testing.T) {
	m := modes["classic, password"]
	srv, mock := mockController(t, m)
	u := serving(t, via(srv.Client()), m, map[string]string{"home": srv.URL, "lab": "https://127.0.0.1:1"})
	devs, _ := u.discover(t.Context())
	if len(devs) != 2 {
		t.Fatalf("devices = %+v", devs)
	}
	for _, d := range devs {
		if status := d.Entities[0].State; (d.ID == "home") != (status == "online") {
			t.Errorf("%s: status %v", d.ID, status)
		}
	}
	if _, err := u.hosts(t.Context(), "lab"); err == nil {
		t.Error("an unreachable controller answered hosts")
	}
	mock.SetPassword("changed")
	mock.Expire()
	devs, _ = u.discover(t.Context())
	for _, d := range devs {
		if d.ID == "home" && (d.Entities[0].State != "offline" || !strings.Contains(d.Entities[len(d.Entities)-1].State.(string), "refused")) { //nolint:forcetypeassert // the plugin's own
			t.Errorf("bad login = %+v", d.Entities)
		}
	}
	if res, _ := u.handle(t.Context(), sdk.Command{Name: "clients", Instance: "home"}); len(res.Data.(map[string]any)["rows"].([]map[string]any)) != 0 { //nolint:forcetypeassert // the plugin's own
		t.Error("an unavailable controller still lists the clients of an earlier read")
	}
	// Settings that are wrong are an instance that says why, and makes no
	// request with the login.
	calls := len(mock.Requests())
	for _, set := range []string{`{"url":"http://127.0.0.1","username":"u"}`, `{"url":"ftp://x","username":"u"}`, `{"url":"https://127.0.0.1"}`} {
		if err := u.configure(t.Context(), sdk.Instance{ID: "bad", Settings: []byte(set), Secrets: map[string]string{"password": "p"}}); err == nil {
			t.Errorf("%s configured", set)
		}
		if _, err := u.handle(t.Context(), sdk.Command{Name: "status", Instance: "bad"}); err == nil {
			t.Error("status of a bad instance answered")
		}
	}
	if len(mock.Requests()) != calls {
		t.Error("a bad instance made a request")
	}
}

// Controllers that never answer cannot make a discover outlast its budget:
// reads start only in its first startBy, and those that failed go last.
func TestDiscoverBudget(t *testing.T) {
	const stallFor = 300 * time.Millisecond
	m := modes["unifi os, key"]
	srv, _ := mockController(t, m)
	inner := via(srv.Client())
	var stalled atomic.Int32
	u := serving(t, func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.Contains(req.URL, "stalled") {
			stalled.Add(1)
			time.Sleep(stallFor) // the hub's http timeout, shortened
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, req)
	}, m, map[string]string{"a1": "https://stalled-1", "a2": "https://stalled-2", "a3": "https://stalled-3", "lab": srv.URL})
	u.startBy = 100 * time.Millisecond
	for i := 1; i <= 5; i++ {
		start := time.Now()
		devs, err := u.discover(t.Context())
		if took := time.Since(start); err != nil || took > u.startBy+stallFor+300*time.Millisecond {
			t.Fatalf("discover %d took %v: %v; want under its budget", i, took, err)
		}
		online := 0
		for _, d := range devs {
			if d.Entities[0].State == "online" {
				online++
			}
		}
		if want := map[bool]int{true: 1, false: 0}[i >= 4]; online != want {
			t.Errorf("discover %d: %d online; want %d", i, online, want)
		}
	}
	if n := stalled.Load(); n != 5 {
		t.Errorf("%d stalled reads; want one a discover", n)
	}
}

// largeSite writes a site of n clients and d devices as a controller sends
// them: about 2 KiB a client, most of it fields Hearth does not read.
func largeSite(n, d int) (sta, dev string) {
	pad := strings.Repeat("x", 1500)
	var b strings.Builder
	b.WriteString(`{"meta":{"rc":"ok"},"data":[`)
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"mac":"02:00:00:%02x:%02x:%02x","ip":"10.0.%d.%d","hostname":"host-%d-in-the-big-office","name":"Desk %d, second floor, east wing","oui":"Some Vendor, Inc.",`+
			`"is_wired":false,"ap_mac":"74:ac:b9:00:%02x:%02x","essid":"office","signal":-61,"rssi":35,"last_seen":%d,"tx_bytes":123456789,"rx_bytes":987654321,"_unused":"%s"}`,
			i>>16&0xff, i>>8&0xff, i&0xff, i/250, i%250+1, i, i, (i%d)>>8, (i%d)&0xff, 1764200000+i, pad)
	}
	b.WriteString(`]}`)
	sta = b.String()
	b.Reset()
	b.WriteString(`{"meta":{"rc":"ok"},"data":[`)
	for i := range d {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"_id":"d%d","mac":"74:ac:b9:00:%02x:%02x","ip":"10.250.%d.%d","name":"AP %d","model":"U6LR","type":"uap",`+
			`"version":"6.6.77.15402","state":1,"adopted":true,"uptime":860000,"num_sta":7,"_unused":"%s"}`,
			i, i>>8, i&0xff, i>>8, i&0xff+1, i, strings.Repeat("y", 3000))
	}
	b.WriteString(`]}`)
	return sta, b.String()
}

// A large site, 2,000 clients and 300 devices, is discovered in full: the
// hosts answer holds every client with an address, and the SDK pages it for
// the hub (pkg/sdk/hostpages.go). A view is cut and says how many it left
// out.
func TestLargeSiteHosts(t *testing.T) {
	sta, dev := largeSite(2000, 300)
	mock := unifimock.New(unifimock.UniFiOS)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/stat/sta"):
			_, _ = w.Write([]byte(sta))
		case strings.HasSuffix(r.URL.Path, "/stat/device"):
			_, _ = w.Write([]byte(dev))
		default:
			mock.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u := serving(t, via(srv.Client()), modes["unifi os, key"], map[string]string{"home": srv.URL})
	hosts, err := u.hosts(t.Context(), "home")
	if err != nil || len(hosts) != 2000 {
		t.Fatalf("hosts = %d, %v; want 2000", len(hosts), err)
	}
	i := slices.IndexFunc(hosts, func(h sdk.NetworkHost) bool { return h.MAC == "02:00:00:00:07:cf" })
	if i < 0 || hosts[i].IP != "10.0.7.250" || hosts[i].Name != "Desk 1999, second floor, east wing" || hosts[i].Seen != 1764201999 {
		t.Errorf("host 1999 = %+v", hosts[i])
	}
	if b, _ := json.Marshal(hosts); len(b) <= maxAnswerData {
		t.Errorf("the answer is %d bytes: no larger than one result, so it tests no paging", len(b))
	}
	for view, cut := range map[string]bool{"clients": true, "network_devices": false} {
		res, err := u.handle(t.Context(), sdk.Command{Name: view, Instance: "home"})
		data := res.Data.(map[string]any) //nolint:forcetypeassert // the plugin's own
		b, _ := json.Marshal(res.Data)
		if err != nil || len(b) > maxAnswerData || (data["not_shown"].(int) > 0) != cut { //nolint:forcetypeassert // the plugin's own
			t.Errorf("%s view of %d bytes, %v not shown: %v", view, len(b), data["not_shown"], err)
		}
	}
}

func TestBitRate(t *testing.T) {
	for in, want := range map[int64]string{0: "0 bit/s", 100: "800 bit/s", 120000: "960 kbit/s", 2400000: "19.2 Mbit/s", 200000000: "1.6 Gbit/s"} {
		if got := bitRate(in); got != want {
			t.Errorf("bitRate(%d) = %q, want %q", in, got, want)
		}
	}
}
