// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/openwrt/openwrtmock"
)

func noPace() *pacer { return &pacer{} }

// newMockClient is a client of a fake router.
func newMockClient(t *testing.T) (*client, *openwrtmock.Server) {
	t.Helper()
	mock := openwrtmock.New(openwrtmock.Username, openwrtmock.Password)
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL, openwrtmock.Username, openwrtmock.Password, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	return c, mock
}

// serving is a plugin of instances, each the router at its URL.
func serving(t *testing.T, do doer, urls map[string]string) *openwrt {
	t.Helper()
	ow := newPlugin(do)
	ow.pace = noPace()
	for id, u := range urls {
		b, _ := json.Marshal(map[string]string{"url": u, "username": openwrtmock.Username})
		if err := ow.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: map[string]string{"password": openwrtmock.Password}}); err != nil {
			t.Fatal(err)
		}
	}
	return ow
}

func mockRouter(t *testing.T) (string, *openwrtmock.Server) {
	t.Helper()
	mock := openwrtmock.New(openwrtmock.Username, openwrtmock.Password)
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	return srv.URL, mock
}

func TestReadsSystemInterfacesAndClients(t *testing.T) {
	c, mock := newMockClient(t)
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sys := r.system
	if sys.Hostname != "gateway" || sys.Model != "GL.iNet GL-MT6000" || sys.Release != "OpenWrt 24.10.0 r28427-6df0e3d02a" ||
		sys.Target != "mediatek/filogic" || sys.Uptime != 864000 || sys.Load != [3]float64{0.3, 0.2, 0.1} ||
		sys.MemTotal != 1031000064 || sys.MemAvailable != 780000000 {
		t.Errorf("system = %+v", sys)
	}
	var names []string
	for _, i := range r.interfaces {
		names = append(names, i.Name)
	}
	if strings.Join(names, ",") != "br-lan,eth1,lan2,phy0-ap0" {
		t.Errorf("interfaces = %v, want loopback left out", names)
	}
	if eth := r.interfaces[1]; eth.RxBytes != 912000000000 || eth.TxBytes != 81000000000 || !eth.Up || eth.MAC != "94:83:c4:00:00:10" {
		t.Errorf("eth1 = %+v", eth)
	}
	byMAC := map[string]Client{}
	for _, cl := range r.clients {
		byMAC[cl.MAC] = cl
	}
	if len(byMAC) != 5 {
		t.Fatalf("clients = %+v, want 4 leases and 1 wireless-only client", r.clients)
	}
	phone := byMAC["a4:5e:60:00:00:02"]
	if !phone.Lease || !phone.Wireless || phone.IP != "192.168.1.23" || phone.Hostname != "pixel-8" ||
		phone.Radio != "phy0-ap0" || phone.Signal != -62 || phone.Inactive != 1200 {
		t.Errorf("phone = %+v: want its lease and its association merged, signal -62 dBm", phone)
	}
	if odd := byMAC["de:ad:be:00:00:04"]; odd.Hostname != "" || odd.IP != "192.168.1.77" {
		t.Errorf("client without a name = %+v, want dnsmasq's * dropped", odd)
	}
	if w := byMAC["f0:99:b6:00:00:05"]; !w.Wireless || w.Lease || w.IP != "" || w.Signal != -71 {
		t.Errorf("wireless-only client = %+v", w)
	}
	if p := byMAC["00:1b:a9:00:00:03"]; !p.Lease || p.LeaseExpires != 0 {
		t.Errorf("static lease = %+v", p)
	}
	if r.clients[len(r.clients)-1].Hostname != "" {
		t.Errorf("clients without a name sort last: %+v", r.clients)
	}
	if len(r.missing) != 0 {
		t.Errorf("missing = %v, want none", r.missing)
	}
	if _, err := c.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	if mock.Logins() != 1 {
		t.Errorf("logins after a second read = %d, want the session reused", mock.Logins())
	}
}

func TestBadCredentials(t *testing.T) {
	c, mock := newMockClient(t)
	mock.SetPassword("another password")
	_, err := c.read(t.Context())
	if !errors.Is(err, errBadLogin) {
		t.Fatalf("read = %v, want errBadLogin", err)
	}
	if strings.Contains(err.Error(), openwrtmock.Password) {
		t.Errorf("the error quotes the password: %v", err)
	}
	for _, call := range mock.Calls() {
		if call.Object != "session" {
			t.Errorf("a call after a refused login: %+v", call)
		}
	}
}

func TestSessionExpiryLogsInAgain(t *testing.T) {
	c, mock := newMockClient(t)
	if _, err := c.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	mock.Expire()
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatalf("read after the session expired = %v, want a new login", err)
	}
	if len(r.clients) == 0 || len(r.missing) != 0 || mock.Logins() != 2 {
		t.Errorf("read after re-login = %+v, %d logins", r, mock.Logins())
	}
}

func TestACLDeniedIsMissingWithoutLoginLoop(t *testing.T) {
	c, mock := newMockClient(t)
	if _, err := c.read(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The ACL changes under a live session: two calls are refused.
	mock.Deny("luci-rpc", "getDHCPLeases")
	mock.Deny("iwinfo", "devices")
	for range 3 {
		r, err := c.read(t.Context())
		if err != nil {
			t.Fatalf("read = %v, want the leases and wireless clients missing only", err)
		}
		if len(r.missing) != 2 || !strings.Contains(r.missing[0], "DHCP leases") || !strings.Contains(r.missing[0], "ACL") ||
			!strings.Contains(r.missing[1], "wireless clients") || !strings.Contains(r.missing[1], "ACL") {
			t.Errorf("missing = %v", r.missing)
		}
		if len(r.clients) != 0 || r.system.Hostname != "gateway" || len(r.interfaces) == 0 {
			t.Errorf("read = %+v", r)
		}
	}
	// The first denial logs in once more, in case the session expired; the
	// second denial of that read, and every later read, log in no more.
	if mock.Logins() != 2 {
		t.Errorf("logins = %d, want 2", mock.Logins())
	}
}

func TestMissingPackage(t *testing.T) {
	c, mock := newMockClient(t)
	mock.Remove("iwinfo")
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.missing) != 1 || !strings.Contains(r.missing[0], "not on this router") || len(r.clients) != 4 {
		t.Errorf("read = %+v", r)
	}
}

func TestRequiredReadDenied(t *testing.T) {
	c, mock := newMockClient(t)
	mock.Deny("system", "info")
	if _, err := c.read(t.Context()); !errors.Is(err, errDenied) {
		t.Errorf("read = %v, want a denial of system info", err)
	}
}

// What a router that is not one, or not well, answers fails the read with
// a reason, never a panic or a wrong reading.
func TestMalformedAnswers(t *testing.T) {
	for _, c := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"no ubus", "", http.StatusNotFound, "uhttpd-mod-ubus"},
		{"server error", "", http.StatusInternalServerError, "answered 500"},
		{"not JSON", "<html>LuCI</html>", 200, "not valid JSON-RPC"},
		{"no result", `{"jsonrpc":"2.0","id":1}`, 200, "not valid JSON-RPC"},
		{"status not a number", `{"jsonrpc":"2.0","id":1,"result":["x"]}`, 200, "not valid JSON-RPC"},
		{"empty session", `{"jsonrpc":"2.0","id":1,"result":[0,{"ubus_rpc_session":""}]}`, 200, "not valid JSON-RPC"},
		{"long session", `{"jsonrpc":"2.0","id":1,"result":[0,{"ubus_rpc_session":"` + strings.Repeat("a", 65) + `"}]}`, 200, "not valid JSON-RPC"},
		{"odd status", `{"jsonrpc":"2.0","id":1,"result":[9]}`, 200, "ubus status 9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(srv.Close)
			cl, err := newClient(srv.URL, "root", "x", sdk.HTTP, noPace())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("read = %v, want %q", err, c.want)
			}
		})
	}
	// A call whose data is not what it should be fails only that call.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(string(req.Params[1]), "session") {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[0,{"ubus_rpc_session":"abc"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[0,["not","an","object"]]}`))
	}))
	t.Cleanup(srv.Close)
	cl, _ := newClient(srv.URL, "root", "x", sdk.HTTP, noPace())
	if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), "unexpected form") {
		t.Errorf("read = %v, want an unexpected form", err)
	}
}

// Odd values in an answer that is well formed are dropped or kept in range:
// a multicast MAC, an IPv6 lease, a bad address, a name of control
// characters, a huge number.
func TestOddFieldsDropped(t *testing.T) {
	c, mock := newMockClient(t)
	mock.SetLeases([]map[string]any{
		{"expires": 100, "hostname": "ok", "macaddr": "2c:cf:67:00:00:01", "ipaddr": "192.168.1.10"},
		{"expires": 100, "hostname": "multicast", "macaddr": "01:00:5e:00:00:01", "ipaddr": "192.168.1.11"},
		{"expires": 100, "hostname": "v6", "macaddr": "2c:cf:67:00:00:02", "ipaddr": "fd00::1"},
		{"expires": 100, "hostname": "bad", "macaddr": "2c:cf:67:00:00:03", "ipaddr": "300.1.1.1"},
		{"expires": -5, "hostname": strings.Repeat("é", 300), "macaddr": "2c:cf:67:00:00:04", "ipaddr": "192.168.1.14"},
	})
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var leased []Client
	for _, cl := range r.clients {
		if cl.Lease {
			leased = append(leased, cl)
		}
	}
	if len(leased) != 2 {
		t.Fatalf("leases = %+v, want the two good ones", leased)
	}
	for _, cl := range leased {
		if len(cl.Hostname) > maxFieldLength || cl.LeaseExpires < 0 || !strings.HasPrefix(cl.MAC, "2c:cf:67") {
			t.Errorf("client %+v not kept in range", cl)
		}
	}
}

func TestRedirectToHTTPS(t *testing.T) {
	srv := httptest.NewServer(http.RedirectHandler("https://192.0.2.1/ubus", http.StatusMovedPermanently))
	t.Cleanup(srv.Close)
	// sdk.HTTP follows no redirect in WASM; outside, a plain client would:
	// answer the redirect as the hub does.
	do := func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		return sdk.HTTPResponse{Status: http.StatusMovedPermanently}, nil
	}
	c, err := newClient(srv.URL, "root", "x", do, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(t.Context()); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Errorf("read = %v, want use an https:// URL", err)
	}
}

// An answer over the hub's 1 MiB names the cap; a router that does not
// answer says so; neither quotes the password.
func TestOversizeAndTimeout(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"oversize", errors.New("http: response larger than 1048576 bytes"), "larger than the 1 MiB"},
		{"timeout", errors.New("http POST 10.0.0.1:80: no answer within 10s"), "cannot reach"},
	} {
		do := func(context.Context, sdk.HTTPRequest) (sdk.HTTPResponse, error) { return sdk.HTTPResponse{}, c.err }
		cl, _ := newClient("http://10.0.0.1", "root", "s3cret-pass", do, noPace())
		_, err := cl.read(t.Context())
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret-pass") {
			t.Errorf("%s: read = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestSettings(t *testing.T) {
	for _, tc := range []struct {
		url, user, pass, want string
	}{
		{"http://192.168.1.1", "hearth", "pw", "http://192.168.1.1:80"},
		{"https://router.lan/cgi-bin/luci/", "hearth", "pw", "https://router.lan:443"},
		{"http://192.168.1.1:8080/ubus", "hearth", "pw", "http://192.168.1.1:8080"},
		{"https://[fd00::1]", "hearth", "pw", "https://[fd00::1]:443"},
		{"ftp://192.168.1.1", "hearth", "pw", ""},
		{"http://root:pw@192.168.1.1", "hearth", "pw", ""}, //nolint:gosec // a URL that must be refused
		{"http://192.168.1.1/admin", "hearth", "pw", ""},
		{"http://192.168.1.1?x=1", "hearth", "pw", ""},
		{"http://192.168.1.1", "a b", "pw", ""},
		{"http://192.168.1.1", "", "pw", ""},
		{"http://192.168.1.1", "hearth", "", ""},
	} {
		c, err := newClient(tc.url, tc.user, tc.pass, sdk.HTTP, noPace())
		if (err != nil) != (tc.want == "") || (err == nil && c.base != tc.want) {
			t.Errorf("newClient(%q, %q) = %+v, %v", tc.url, tc.user, c, err)
		}
	}
}

// The plugin reads each router as a device, answers the import with its
// clients, and its views from the last read.
func TestPluginDevicesHostsAndViews(t *testing.T) {
	u, mock := mockRouter(t)
	ow := serving(t, sdk.HTTP, map[string]string{"gw": u})
	devs, err := ow.discover(t.Context())
	if err != nil || len(devs) != 1 {
		t.Fatalf("discover = %+v, %v", devs, err)
	}
	d := devs[0]
	states := map[string]any{}
	for _, e := range d.Entities {
		states[e.ID] = e.State
	}
	if d.ID != "gw" || d.Instance != "gw" || d.Name != "gateway" || d.Links["ip"] != "127.0.0.1" ||
		states["status"] != "online" || states["clients"] != 5 || states["wireless"] != 2 || states["uptime"] != int64(864000) ||
		states["memory"] != 24.3 {
		t.Errorf("device = %+v, states %v", d, states)
	}
	hosts, err := ow.hosts(t.Context(), "gw")
	if err != nil || len(hosts) != 4 {
		t.Fatalf("hosts = %+v, %v; want the four clients with an address", hosts, err)
	}
	for _, h := range hosts {
		if !h.Lease {
			t.Errorf("host %+v is a lease", h)
		}
		if h.MAC == "a4:5e:60:00:00:02" && (h.Seen == 0 || time.Since(time.Unix(h.Seen, 0)) > time.Minute) {
			t.Errorf("wireless host seen %d, want when the radio heard it", h.Seen)
		}
	}
	logins := mock.Logins()
	if _, err := ow.hosts(t.Context(), "gw"); err != nil || mock.Logins() != logins || len(mock.Calls()) == 0 {
		t.Errorf("a fresh read was not reused: %v", err)
	}
	calls := len(mock.Calls())
	_, _ = ow.hosts(t.Context(), "gw")
	if len(mock.Calls()) != calls {
		t.Errorf("hosts read the router again within %v", hostsFresh)
	}
	res, err := ow.handle(t.Context(), sdk.Command{Name: "clients", Instance: "gw"})
	rowsOf := func(r sdk.Result) []map[string]any { return r.Data.(map[string]any)["rows"].([]map[string]any) } //nolint:forcetypeassert // the plugin's own
	if err != nil || len(rowsOf(res)) != 5 || rowsOf(res)[0]["via"] == "" {
		t.Errorf("clients = %+v, %v", res, err)
	}
	res, err = ow.handle(t.Context(), sdk.Command{Name: "interfaces", Instance: "gw"})
	if err != nil || len(rowsOf(res)) != 4 || rowsOf(res)[1]["rx_bytes"] != int64(912000000000) {
		t.Errorf("interfaces = %+v, %v", res, err)
	}
	res, err = ow.handle(t.Context(), sdk.Command{Name: "router", Device: "gw"})
	if err != nil || !strings.Contains(res.Output, "gateway is connected") {
		t.Errorf("router = %+v, %v", res, err)
	}
	res, err = ow.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil || res.Data.(map[string]any)["state"] != stateConnected || !strings.Contains(res.Output, "5 clients") { //nolint:forcetypeassert // the plugin's own
		t.Errorf("status = %+v, %v", res, err)
	}
	if _, err := ow.handle(t.Context(), sdk.Command{Name: "reboot"}); err == nil {
		t.Error("an undeclared command ran")
	}
	if _, err := ow.hosts(t.Context(), "nope"); err == nil {
		t.Error("hosts of an unknown instance answered")
	}
}

// restart_dnsmasq restarts it once; on a router that is unavailable it is
// refused; when the router does not answer, whether it acted is unknown.
func TestRestartDNSMasq(t *testing.T) {
	u, mock := mockRouter(t)
	ow := serving(t, sdk.HTTP, map[string]string{"gw": u})
	if _, err := ow.handle(t.Context(), sdk.Command{Name: "restart_dnsmasq", Device: "gw"}); err == nil {
		t.Fatal("restarted on a router never read")
	}
	if _, err := ow.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	res, err := ow.handle(t.Context(), sdk.Command{Name: "restart_dnsmasq", Device: "gw"})
	if err != nil || mock.Restarts() != 1 || res.Output != "dnsmasq restarted on gateway" {
		t.Fatalf("restart = %+v, %v; %d restarts", res, err, mock.Restarts())
	}
	mock.Deny("rc", "init")
	mock.Expire()
	res, err = ow.handle(t.Context(), sdk.Command{Name: "restart_dnsmasq", Device: "gw"})
	if err == nil || !errors.Is(err, errDenied) || res.Outcome == sdk.OutcomeUnknown || mock.Restarts() != 1 {
		t.Errorf("denied restart = %+v, %v", res, err)
	}

	// The router stops answering after a read.
	var down atomic.Bool
	flaky := func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if down.Load() {
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return sdk.HTTP(ctx, req)
	}
	u2, _ := mockRouter(t)
	ow2 := serving(t, flaky, map[string]string{"gw": u2})
	if _, err := ow2.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	res, err = ow2.handle(t.Context(), sdk.Command{Name: "restart_dnsmasq", Device: "gw"})
	if err == nil || res.Outcome != sdk.OutcomeUnknown {
		t.Errorf("restart without an answer = %+v, %v; want outcome unknown", res, err)
	}
}

// A router that cannot be read is an offline device with the reason, its
// clients gone, and the others carry on.
func TestUnavailableRouter(t *testing.T) {
	u, mock := mockRouter(t)
	ow := serving(t, sdk.HTTP, map[string]string{"gw": u, "attic": "http://127.0.0.1:1"})
	devs, _ := ow.discover(t.Context())
	if len(devs) != 2 {
		t.Fatalf("devices = %+v", devs)
	}
	for _, d := range devs {
		status := d.Entities[0].State
		if (d.ID == "gw") != (status == "online") {
			t.Errorf("%s: status %v", d.ID, status)
		}
	}
	if _, err := ow.hosts(t.Context(), "attic"); err == nil {
		t.Error("an unreachable router answered hosts")
	}
	mock.SetPassword("changed")
	mock.Expire()
	devs, _ = ow.discover(t.Context())
	for _, d := range devs {
		if d.ID == "gw" && (d.Entities[0].State != "offline" || !strings.Contains(d.Entities[len(d.Entities)-1].State.(string), "refused")) { //nolint:forcetypeassert // the plugin's own
			t.Errorf("bad login = %+v", d.Entities)
		}
	}
	if res, _ := ow.handle(t.Context(), sdk.Command{Name: "clients", Instance: "gw"}); len(res.Data.(map[string]any)["rows"].([]map[string]any)) != 0 { //nolint:forcetypeassert // the plugin's own
		t.Error("an unavailable router still lists the clients of an earlier read")
	}
	// Settings that are wrong are an instance that says why.
	b, _ := json.Marshal(map[string]string{"url": "ftp://x", "username": "root"})
	if err := ow.configure(t.Context(), sdk.Instance{ID: "bad", Settings: b}); err == nil {
		t.Error("a bad URL configured")
	}
	if _, err := ow.handle(t.Context(), sdk.Command{Name: "status", Instance: "bad"}); err == nil {
		t.Error("status of a bad instance answered")
	}
}

// Routers that never answer cannot make a discover outlast its budget:
// reads start only in its first startBy, and those that failed go last.
func TestDiscoverBudget(t *testing.T) {
	const stallFor = 300 * time.Millisecond
	lab, _ := mockRouter(t)
	var stalled atomic.Int32
	ow := serving(t, func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.Contains(req.URL, "stalled") {
			stalled.Add(1)
			time.Sleep(stallFor) // the hub's http timeout, shortened
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return sdk.HTTP(ctx, req)
	}, map[string]string{"a1": "http://stalled-1", "a2": "http://stalled-2", "a3": "http://stalled-3", "lab": lab})
	ow.startBy = 100 * time.Millisecond
	for i := 1; i <= 5; i++ {
		start := time.Now()
		devs, err := ow.discover(t.Context())
		if took := time.Since(start); err != nil || took > ow.startBy+stallFor+300*time.Millisecond {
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
	// One stalled read a discover: the first three each try a new one, the
	// lab's read then leaves time for one more.
	if n := stalled.Load(); n != 5 {
		t.Errorf("%d stalled reads; want one a discover", n)
	}
}

// A hosts answer that would not fit the hub's result is an error naming the
// cap, never a cut list.
func TestHostsAnswerCap(t *testing.T) {
	u, mock := mockRouter(t)
	leases := make([]map[string]any, 0, 4000)
	for i := range 4000 {
		leases = append(leases, map[string]any{
			"expires": 100, "hostname": "host-with-a-rather-long-name-" + strings.Repeat("x", 40),
			"macaddr": macOf(i), "ipaddr": "10.0." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250+1),
		})
	}
	mock.SetLeases(leases)
	ow := serving(t, sdk.HTTP, map[string]string{"gw": u})
	if _, err := ow.hosts(t.Context(), "gw"); err == nil || !strings.Contains(err.Error(), "KiB") {
		t.Errorf("hosts = %v, want the cap named", err)
	}
	res, err := ow.handle(t.Context(), sdk.Command{Name: "clients", Instance: "gw"})
	data := res.Data.(map[string]any)                                                                         //nolint:forcetypeassert // the plugin's own
	if b, _ := json.Marshal(res.Data); err != nil || len(b) > maxAnswerData || data["not_shown"].(int) == 0 { //nolint:forcetypeassert // the plugin's own
		t.Errorf("clients view of %d bytes, %v not shown: %v", len(b), data["not_shown"], err)
	}
}

func macOf(i int) string {
	const hex = "0123456789abcdef"
	b := []byte("02:00:00:00:00:00")
	for k, pos := range []int{15, 12, 9} {
		v := (i >> (8 * k)) & 0xff
		b[pos], b[pos+1] = hex[v>>4], hex[v&0xf]
	}
	return string(b)
}
