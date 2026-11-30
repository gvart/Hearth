// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/opnsense/opnsensemock"
)

func noPace() *pacer { return &pacer{} }

// via makes requests with hc, as the hub's http host function would: no
// redirect followed, at most maxAnswer read. The hub, not the plugin,
// checks the certificate; a test server's client trusts its own.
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
			return sdk.HTTPResponse{}, errors.New("http: response larger than 1048576 bytes")
		}
		return sdk.HTTPResponse{Status: resp.StatusCode, Body: body}, nil
	}
}

// mockFirewall serves a fake firewall over https.
func mockFirewall(t *testing.T) (*httptest.Server, *opnsensemock.Server) {
	t.Helper()
	mock := opnsensemock.New(opnsensemock.Key, opnsensemock.Secret)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	return srv, mock
}

func newMockClient(t *testing.T) (*client, *opnsensemock.Server) {
	t.Helper()
	srv, mock := mockFirewall(t)
	c, err := newClient(srv.URL, opnsensemock.Key, opnsensemock.Secret, via(srv.Client()), noPace())
	if err != nil {
		t.Fatal(err)
	}
	return c, mock
}

// serving is a plugin of instances, each the firewall at its URL.
func serving(t *testing.T, do doer, urls map[string]string) *opnsense {
	t.Helper()
	o := newPlugin(do)
	o.pace = noPace()
	for id, u := range urls {
		b, _ := json.Marshal(map[string]string{"url": u})
		if err := o.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: map[string]string{
			"key": opnsensemock.Key, "secret": opnsensemock.Secret,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

func TestReadsSystemLeasesARPAndTraffic(t *testing.T) {
	c, _ := newMockClient(t)
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sys := r.system
	if sys.Hostname != "edge.home.arpa" || len(sys.Versions) != 3 || sys.Versions[0] != "OPNsense 25.7.4-amd64" ||
		sys.Uptime != "12 days, 03:04:05" || sys.Load != "0.24, 0.31, 0.29" ||
		sys.MemTotal != 8448794624 || sys.MemUsed != 2147483648 {
		t.Errorf("system = %+v", sys)
	}
	if fw := r.firmware; fw.Version != "25.7.4" || fw.Latest != "25.7.5" || fw.Status != "update" || fw.Product != "OPNsense" {
		t.Errorf("firmware = %+v", fw)
	}
	var names []string
	for _, i := range r.interfaces {
		names = append(names, i.Name+"="+i.Description)
	}
	if strings.Join(names, ",") != "lan=LAN,opt1=IOT,wan=WAN" {
		t.Errorf("interfaces = %v", names)
	}
	if wan := r.interfaces[2]; wan.Device != "igb0" || wan.RxBytes != 912000000000 || wan.TxBytes != 81000000000 ||
		wan.RxPackets != 9120000 || wan.RxErrors != 2 {
		t.Errorf("wan = %+v: want the string counters read as numbers", wan)
	}
	byMAC := map[string]Client{}
	for _, cl := range r.clients {
		byMAC[cl.MAC] = cl
	}
	// 1 ISC, 1 active Kea, 3 dnsmasq leases, 1 ARP-only host.
	if len(byMAC) != 6 {
		t.Fatalf("clients = %+v", r.clients)
	}
	if _, ok := byMAC["00:0d:b9:00:00:10"]; ok {
		t.Error("the firewall's own interface is listed as a client")
	}
	if _, ok := byMAC["b8:27:eb:00:00:07"]; ok {
		t.Error("an expired Kea lease is listed")
	}
	phone := byMAC["a4:5e:60:00:00:02"]
	if !phone.Lease || phone.LeaseSource != "dnsmasq" || phone.IP != "192.168.1.23" || phone.Hostname != "pixel-8" ||
		!phone.ARP || phone.Vendor != "Google, Inc." || phone.LeaseEnds != 1990000200 || phone.Static ||
		strings.Join(phone.IPv6, ",") != "fd00::23,fe80::a65e:60ff:fe00:2" {
		t.Errorf("phone = %+v: want its lease, ARP entry and NDP addresses merged", phone)
	}
	if nas := byMAC["2c:cf:67:00:00:01"]; !nas.Static || nas.Hostname != "nas" || nas.Interface != "LAN" {
		t.Errorf("nas = %+v: want the lease's name over the ARP table's reverse lookup", nas)
	}
	if p := byMAC["00:1b:a9:00:00:03"]; p.LeaseSource != "isc" || !p.Static || p.LeaseEnds != 0 || p.IP != "192.168.1.5" {
		t.Errorf("ISC lease = %+v", p)
	}
	if pi := byMAC["b8:27:eb:00:00:06"]; pi.LeaseSource != "kea" || pi.Hostname != "pi-iot" || pi.LeaseEnds != 1990000000 ||
		pi.Interface != "IOT" {
		t.Errorf("Kea lease = %+v: want the trailing dot of its FQDN dropped", pi)
	}
	if odd := byMAC["de:ad:be:00:00:04"]; odd.Hostname != "" || odd.IP != "192.168.1.77" {
		t.Errorf("client without a name = %+v, want dnsmasq's * dropped", odd)
	}
	if s := byMAC["f0:99:b6:00:00:05"]; s.Lease || !s.ARP || s.IP != "192.168.1.200" || s.Vendor != "Apple, Inc." {
		t.Errorf("ARP-only host = %+v", s)
	}
	if r.clients[len(r.clients)-1].Hostname != "" {
		t.Errorf("clients without a name sort last: %+v", r.clients)
	}
	if len(r.missing) != 0 {
		t.Errorf("missing = %v, want none", r.missing)
	}
}

func TestBadKey(t *testing.T) {
	c, mock := newMockClient(t)
	mock.SetSecret("a-new-secret")
	_, err := c.read(t.Context())
	if !errors.Is(err, errBadLogin) {
		t.Fatalf("read = %v, want errBadLogin", err)
	}
	header := base64.StdEncoding.EncodeToString([]byte(opnsensemock.Key + ":" + opnsensemock.Secret))
	for _, s := range []string{opnsensemock.Key, opnsensemock.Secret, header} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("the error quotes a credential: %v", err)
		}
	}
	if n := len(mock.Requests()); n != 1 {
		t.Errorf("requests after a refused key = %d, want the read to stop at the first", n)
	}
}

// A key whose user lacks a privilege: that part shows as not read, the rest
// is read.
func TestDeniedEndpointIsMissing(t *testing.T) {
	c, mock := newMockClient(t)
	mock.Deny(pathARP)
	mock.Deny(pathFirmware)
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatalf("read = %v, want the ARP table and firmware missing only", err)
	}
	if len(r.missing) != 2 || !strings.HasPrefix(r.missing[0], "firmware status: ") || !strings.Contains(r.missing[0], "privileges") ||
		!strings.HasPrefix(r.missing[1], "ARP table: ") || !strings.Contains(r.missing[1], "privileges") {
		t.Errorf("missing = %v", r.missing)
	}
	if r.firmware.Version != "" || r.system.Hostname != "edge.home.arpa" || len(r.interfaces) != 3 {
		t.Errorf("read = %+v", r)
	}
	for _, cl := range r.clients {
		if cl.ARP {
			t.Errorf("client %+v from a denied ARP table", cl)
		}
	}
}

func TestLeaseBackends(t *testing.T) {
	for name, tc := range map[string]struct {
		deny, remove []string
		leases       int
		missing      []string
	}{
		// The default of a current install: the ISC plugin is not there.
		"no ISC plugin": {remove: []string{pathISCLeases}, leases: 4},
		// A key with the privilege of the one server in use.
		"only dnsmasq allowed": {remove: []string{pathISCLeases}, deny: []string{pathKeaLeases}, leases: 3},
		"none allowed": {
			remove: []string{pathISCLeases}, deny: []string{pathKeaLeases, pathDnsmasq},
			missing: []string{"DHCP leases (kea): not allowed by the API key's privileges", "DHCP leases (dnsmasq): not allowed by the API key's privileges"},
		},
		"none there": {
			remove: []string{pathISCLeases, pathKeaLeases, pathDnsmasq}, missing: []string{"DHCP leases: not on this firewall"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, mock := newMockClient(t)
			for _, p := range tc.deny {
				mock.Deny(p)
			}
			for _, p := range tc.remove {
				mock.Remove(p)
			}
			r, err := c.read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			leases := 0
			for _, cl := range r.clients {
				if cl.Lease {
					leases++
				}
			}
			if leases != tc.leases || strings.Join(r.missing, "|") != strings.Join(tc.missing, "|") {
				t.Errorf("leases = %d, missing = %q; want %d, %q", leases, r.missing, tc.leases, tc.missing)
			}
		})
	}
}

func TestRequiredReadDenied(t *testing.T) {
	c, mock := newMockClient(t)
	mock.Deny(pathSystemInfo)
	if _, err := c.read(t.Context()); !errors.Is(err, errDenied) {
		t.Errorf("read = %v, want a denial of the system information", err)
	}
}

// What a server that is not a firewall, or not well, answers fails the read
// with a reason, never a panic or a wrong reading.
func TestMalformedAnswers(t *testing.T) {
	for _, c := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"no API", "", http.StatusNotFound, "not on this firewall"},
		{"server error", "", http.StatusInternalServerError, "answered 500"},
		{"not JSON", "<html>OPNsense</html>", 200, "unexpected form"},
		{"wrong form", `["a","b"]`, 200, "unexpected form"},
		{"redirect", "", http.StatusFound, "redirect"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			t.Cleanup(srv.Close)
			cl, err := newClient(srv.URL, "k", "s", via(srv.Client()), noPace())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("read = %v, want %q", err, c.want)
			}
		})
	}
	// An optional part of the wrong form fails the read: the firewall is
	// not what it should be.
	mock := opnsensemock.New(opnsensemock.Key, opnsensemock.Secret)
	odd := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pathARP {
			_, _ = w.Write([]byte(`{"not":"a list"}`))
			return
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(odd.Close)
	cl, _ := newClient(odd.URL, opnsensemock.Key, opnsensemock.Secret, via(odd.Client()), noPace())
	if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), "get_arp: the firewall's answer has an unexpected form") {
		t.Errorf("read = %v, want the ARP table's form refused", err)
	}
}

// Odd values in a well formed answer are dropped or kept in range: a
// multicast MAC, an IPv6 address in the ARP table, a name of 300
// characters, a counter that is no number.
func TestOddFieldsDropped(t *testing.T) {
	c, mock := newMockClient(t)
	mock.SetARP([]map[string]any{
		{"mac": "2c:cf:67:00:00:01", "ip": "192.168.1.10", "hostname": strings.Repeat("é", 300), "manufacturer": "x"},
		{"mac": "01:00:5e:00:00:01", "ip": "192.168.1.11"},
		{"mac": "2c:cf:67:00:00:02", "ip": "fd00::1"},
		{"mac": "2c:cf:67:00:00:03", "ip": "300.1.1.1"},
		{"mac": "2c:cf:67:00:00:04", "ip": "192.168.1.14", "expired": "yes", "permanent": 1},
	})
	r, err := c.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	arp := map[string]Client{}
	for _, cl := range r.clients {
		if cl.ARP {
			arp[cl.MAC] = cl
		}
		if len(cl.Hostname) > maxFieldLength {
			t.Errorf("client %+v not kept in range", cl)
		}
	}
	if len(arp) != 2 || arp["2c:cf:67:00:00:04"].IP != "192.168.1.14" {
		t.Errorf("ARP clients = %+v, want the two good ones (flags that are not booleans read false)", arp)
	}
}

// An answer over the hub's 1 MiB names the cap; a firewall that does not
// answer says so; neither quotes the key.
func TestOversizeAndTimeout(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"oversize", errors.New("http: response larger than 1048576 bytes"), "larger than the 1 MiB"},
		{"timeout", errors.New("http GET 10.0.0.1:443: no answer within 10s"), "cannot reach"},
	} {
		do := func(context.Context, sdk.HTTPRequest) (sdk.HTTPResponse, error) { return sdk.HTTPResponse{}, c.err }
		cl, _ := newClient("https://10.0.0.1", "key-1", "s3cret-pass", do, noPace())
		_, err := cl.read(t.Context())
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret-pass") {
			t.Errorf("%s: read = %v, want %q", c.name, err, c.want)
		}
	}
	// A real answer over the cap, from the server.
	big := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), maxAnswer+10))
	}))
	t.Cleanup(big.Close)
	cl, _ := newClient(big.URL, "k", "s", via(big.Client()), noPace())
	if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Errorf("read = %v, want the cap named", err)
	}
}

// A part that does not answer fails the whole read: it is no refusal, and
// a firewall that stalls is not online with gaps.
func TestStalledPartFailsTheRead(t *testing.T) {
	srv, _ := mockFirewall(t)
	inner := via(srv.Client())
	do := func(ctx context.Context, r sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.HasSuffix(r.URL, pathTraffic) {
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, r)
	}
	cl, _ := newClient(srv.URL, opnsensemock.Key, opnsensemock.Secret, do, noPace())
	if _, err := cl.read(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Errorf("read = %v, want the stall to fail it", err)
	}
}

func TestSettings(t *testing.T) {
	for _, tc := range []struct {
		url, key, secret, want string
	}{
		{"https://192.168.1.1", "k", "s", "https://192.168.1.1:443"},
		{"https://opnsense.lan:8443/ui/", "k", "s", "https://opnsense.lan:8443"},
		{"https://192.168.1.1/api", "k", "s", "https://192.168.1.1:443"},
		{"https://[fd00::1]", "k", "s", "https://[fd00::1]:443"},
		{"http://192.168.1.1", "k", "s", ""},
		{"ftp://192.168.1.1", "k", "s", ""},
		{"https://k:s@192.168.1.1", "k", "s", ""},
		{"https://192.168.1.1/admin", "k", "s", ""},
		{"https://192.168.1.1?x=1", "k", "s", ""},
		{"https://192.168.1.1", "a:b", "s", ""},
		{"https://192.168.1.1", "k", "a b", ""},
		{"https://192.168.1.1", "", "s", ""},
		{"https://192.168.1.1", "k", "", ""},
		{"https://192.168.1.1", strings.Repeat("k", 256), "s", ""},
	} {
		c, err := newClient(tc.url, tc.key, tc.secret, sdk.HTTP, noPace())
		if (err != nil) != (tc.want == "") || (err == nil && c.base != tc.want) {
			t.Errorf("newClient(%q, %q, %q) = %+v, %v", tc.url, tc.key, tc.secret, c, err)
		}
		if err != nil && strings.Contains(err.Error(), "a b") {
			t.Errorf("the error quotes the secret: %v", err)
		}
	}
	if _, err := newClient("http://192.168.1.1", "k", "s", sdk.HTTP, noPace()); err == nil || !strings.Contains(err.Error(), "in the clear") {
		t.Errorf("plain http = %v, want it refused for the key's sake", err)
	}
}

// The plugin reads each firewall as a device, answers the import with its
// clients, and its views from the last read.
func TestPluginDevicesHostsAndViews(t *testing.T) {
	srv, mock := mockFirewall(t)
	o := serving(t, via(srv.Client()), map[string]string{"edge": srv.URL})
	devs, err := o.discover(t.Context())
	if err != nil || len(devs) != 1 {
		t.Fatalf("discover = %+v, %v", devs, err)
	}
	d := devs[0]
	states := map[string]any{}
	for _, e := range d.Entities {
		states[e.ID] = e.State
	}
	if d.ID != "edge" || d.Instance != "edge" || d.Name != "edge.home.arpa" || d.Kind != "firewall" || d.Links["ip"] != "127.0.0.1" ||
		states["status"] != "online" || states["clients"] != 6 || states["version"] != "OPNsense 25.7.4-amd64" ||
		states["firmware"] != "OPNsense 25.7.4 · 25.7.5 available" || states["load"] != 0.24 || states["memory"] != 25.4 ||
		states["uptime"] != "12 days, 03:04:05" || states["error"] != nil {
		t.Errorf("device = %+v, states %v", d, states)
	}
	hosts, err := o.hosts(t.Context(), "edge")
	if err != nil || len(hosts) != 6 {
		t.Fatalf("hosts = %+v, %v; want the six clients with an IPv4 address", hosts, err)
	}
	for _, h := range hosts {
		switch h.MAC {
		case "a4:5e:60:00:00:02":
			if !h.Lease || h.Name != "pixel-8" || h.Vendor != "Google, Inc." || h.Seen == 0 || time.Since(time.Unix(h.Seen, 0)) > time.Minute {
				t.Errorf("phone host = %+v: want its lease, vendor and seen at the read", h)
			}
		case "f0:99:b6:00:00:05":
			if h.Lease || h.Seen == 0 || h.Vendor != "Apple, Inc." {
				t.Errorf("ARP-only host = %+v", h)
			}
		case "b8:27:eb:00:00:06":
			if !h.Lease || h.Seen != 0 {
				t.Errorf("Kea lease not in the ARP table = %+v: want no seen", h)
			}
		}
	}
	calls := len(mock.Requests())
	_, _ = o.hosts(t.Context(), "edge")
	if len(mock.Requests()) != calls {
		t.Errorf("hosts read the firewall again within %v", hostsFresh)
	}
	rowsOf := func(r sdk.Result) []map[string]any { return r.Data.(map[string]any)["rows"].([]map[string]any) } //nolint:forcetypeassert // the plugin's own
	res, err := o.handle(t.Context(), sdk.Command{Name: "clients", Instance: "edge"})
	if err != nil || len(rowsOf(res)) != 6 {
		t.Fatalf("clients = %+v, %v", res, err)
	}
	for _, r := range rowsOf(res) {
		if r["mac"] == "a4:5e:60:00:00:02" && (r["via"] != "Dnsmasq lease · ARP · NDP" || r["ipv6"] != "fd00::23, fe80::a65e:60ff:fe00:2") {
			t.Errorf("phone row = %v", r)
		}
		if r["mac"] == "2c:cf:67:00:00:01" && r["lease"] != "Static" {
			t.Errorf("nas row = %v", r)
		}
	}
	res, err = o.handle(t.Context(), sdk.Command{Name: "interfaces", Instance: "edge"})
	if err != nil || len(rowsOf(res)) != 3 || rowsOf(res)[2]["rx_bytes"] != int64(912000000000) || rowsOf(res)[2]["name"] != "WAN" {
		t.Errorf("interfaces = %+v, %v", res, err)
	}
	res, err = o.handle(t.Context(), sdk.Command{Name: "firewall", Device: "edge"})
	if err != nil || !strings.Contains(res.Output, "edge.home.arpa is connected") {
		t.Errorf("firewall = %+v, %v", res, err)
	}
	res, err = o.handle(t.Context(), sdk.Command{Name: "status"})
	if err != nil || res.Data.(map[string]any)["state"] != stateConnected || !strings.Contains(res.Output, "6 clients") { //nolint:forcetypeassert // the plugin's own
		t.Errorf("status = %+v, %v", res, err)
	}
	if _, err := o.handle(t.Context(), sdk.Command{Name: "reboot"}); err == nil {
		t.Error("an undeclared command ran")
	}
	if _, err := o.hosts(t.Context(), "nope"); err == nil {
		t.Error("hosts of an unknown instance answered")
	}
}

func TestLeaseLeftAndFirmware(t *testing.T) {
	const now = 1_795_000_000
	for _, tc := range []struct {
		c    Client
		want string
	}{
		{Client{Lease: true, Static: true}, "Static"},
		{Client{Lease: true}, "Active"},
		{Client{Lease: true, LeaseEnds: now + 30}, "1 min"},
		{Client{Lease: true, LeaseEnds: now + 1800}, "30 min"},
		{Client{Lease: true, LeaseEnds: now + 43000}, "12 h"},
		{Client{Lease: true, LeaseEnds: now + 7*86400}, "7 d"},
		{Client{Lease: true, LeaseEnds: now - 5}, "Ended"},
		{Client{}, ""},
	} {
		if got := leaseLeft(tc.c, now); got != tc.want {
			t.Errorf("leaseLeft(%+v) = %q, want %q", tc.c, got, tc.want)
		}
	}
	f := Firmware{Product: "OPNsense", Version: "25.7.4", Latest: "25.7.5", Status: "update"}
	for _, tc := range []struct {
		f    Firmware
		want string
	}{
		{f, "OPNsense 25.7.4 · 25.7.5 available"},
		{Firmware{Product: "OPNsense", Version: "25.7.4", Latest: "25.7.4", Status: "none"}, "OPNsense 25.7.4"},
		{Firmware{Product: "OPNsense", Version: "25.7.4", Status: "error"}, "OPNsense 25.7.4 · update check failed"},
		{Firmware{}, ""},
	} {
		if got := firmwareLine(tc.f); got != tc.want {
			t.Errorf("firmwareLine(%+v) = %q, want %q", tc.f, got, tc.want)
		}
	}
	if clientVia(Client{Lease: true, LeaseSource: "isc"}) != "ISC DHCP lease" || clientVia(Client{ARP: true}) != "ARP" {
		t.Error("clientVia")
	}
	for _, tc := range []struct {
		f    Firmware
		want string
	}{
		{f, "25.7.5"},
		{Firmware{Version: "25.7.4", Status: "upgrade"}, "available"},
		{Firmware{Version: "25.7.4", Status: "error"}, "check failed"},
		{Firmware{Version: "25.7.4", Latest: "25.7.4", Status: "none"}, ""},
	} {
		if got := updateValue(tc.f); got != tc.want {
			t.Errorf("updateValue(%+v) = %q, want %q", tc.f, got, tc.want)
		}
	}
}

// The firewall's uptime text is read as seconds, for a short tile; any
// other form is left as text.
func TestUptimeSeconds(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		ok   bool
	}{
		{"12 days, 03:04:05", 12*86400 + 3*3600 + 4*60 + 5, true},
		{"1 day, 00:10:00", 86400 + 600, true},
		{"03:04:05", 3*3600 + 4*60 + 5, true},
		{" 2 days,  23:59:59 ", 2*86400 + 86399, true},
		{"", 0, false},
		{"12 weeks, 03:04:05", 0, false},
		{"-1 days, 03:04:05", 0, false},
		{"03:04", 0, false},
		{"03:61:00", 0, false},
		{"x days, 03:04:05", 0, false},
	} {
		got, ok := uptimeSeconds(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("uptimeSeconds(%q) = %d, %v, want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// restart_unbound restarts it once; on a firewall that is unavailable it is
// refused; a key without the privilege is refused by the firewall; when the
// firewall does not answer, whether it acted is unknown.
func TestRestartUnbound(t *testing.T) {
	srv, mock := mockFirewall(t)
	o := serving(t, via(srv.Client()), map[string]string{"edge": srv.URL})
	if _, err := o.handle(t.Context(), sdk.Command{Name: "restart_unbound", Device: "edge"}); err == nil {
		t.Fatal("restarted on a firewall never read")
	}
	if _, err := o.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	res, err := o.handle(t.Context(), sdk.Command{Name: "restart_unbound", Device: "edge"})
	if err != nil || mock.Restarts() != 1 || res.Output != "Unbound restarted on edge.home.arpa" {
		t.Fatalf("restart = %+v, %v; %d restarts", res, err, mock.Restarts())
	}
	var posted bool
	for _, r := range mock.Requests() {
		posted = posted || (r.Path == pathRestartDNS && r.Method == "POST")
	}
	if !posted {
		t.Error("the restart was not a POST")
	}
	mock.Deny(pathRestartDNS)
	res, err = o.handle(t.Context(), sdk.Command{Name: "restart_unbound", Device: "edge"})
	if err == nil || !errors.Is(err, errDenied) || res.Outcome == sdk.OutcomeUnknown || mock.Restarts() != 1 {
		t.Errorf("denied restart = %+v, %v", res, err)
	}

	// A firewall that answers but does not confirm.
	noOK := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pathRestartDNS {
			_, _ = w.Write([]byte(`{"response":"failed"}`))
			return
		}
		opnsensemock.New(opnsensemock.Key, opnsensemock.Secret).ServeHTTP(w, r)
	}))
	t.Cleanup(noOK.Close)
	o2 := serving(t, via(noOK.Client()), map[string]string{"edge": noOK.URL})
	_, _ = o2.discover(t.Context())
	if res, err := o2.handle(t.Context(), sdk.Command{Name: "restart_unbound"}); err == nil || !strings.Contains(err.Error(), "did not confirm") || res.Outcome == sdk.OutcomeUnknown {
		t.Errorf("unconfirmed restart = %+v, %v", res, err)
	}

	// The firewall stops answering after a read.
	srv3, _ := mockFirewall(t)
	inner := via(srv3.Client())
	var down atomic.Bool
	flaky := func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if down.Load() {
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, req)
	}
	o3 := serving(t, flaky, map[string]string{"edge": srv3.URL})
	if _, err := o3.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	res, err = o3.handle(t.Context(), sdk.Command{Name: "restart_unbound", Device: "edge"})
	if err == nil || res.Outcome != sdk.OutcomeUnknown {
		t.Errorf("restart without an answer = %+v, %v; want outcome unknown", res, err)
	}
}

// A firewall that cannot be read is an offline device with the reason, its
// clients gone, and the others carry on.
func TestUnavailableFirewall(t *testing.T) {
	srv, mock := mockFirewall(t)
	o := serving(t, via(srv.Client()), map[string]string{"edge": srv.URL, "lab": "https://127.0.0.1:1"})
	devs, _ := o.discover(t.Context())
	if len(devs) != 2 {
		t.Fatalf("devices = %+v", devs)
	}
	for _, d := range devs {
		status := d.Entities[0].State
		if (d.ID == "edge") != (status == "online") {
			t.Errorf("%s: status %v", d.ID, status)
		}
	}
	if _, err := o.hosts(t.Context(), "lab"); err == nil {
		t.Error("an unreachable firewall answered hosts")
	}
	mock.SetSecret("changed")
	devs, _ = o.discover(t.Context())
	for _, d := range devs {
		if d.ID == "edge" && (d.Entities[0].State != "offline" || !strings.Contains(d.Entities[len(d.Entities)-1].State.(string), "refused")) { //nolint:forcetypeassert // the plugin's own
			t.Errorf("bad key = %+v", d.Entities)
		}
	}
	if res, _ := o.handle(t.Context(), sdk.Command{Name: "clients", Instance: "edge"}); len(res.Data.(map[string]any)["rows"].([]map[string]any)) != 0 { //nolint:forcetypeassert // the plugin's own
		t.Error("an unavailable firewall still lists the clients of an earlier read")
	}
	// Settings that are wrong are an instance that says why, and makes no
	// request with the key.
	for _, u := range []string{"http://192.0.2.1", "ftp://x"} {
		b, _ := json.Marshal(map[string]string{"url": u})
		if err := o.configure(t.Context(), sdk.Instance{ID: "bad", Settings: b, Secrets: map[string]string{"key": "k", "secret": "s"}}); err == nil {
			t.Errorf("%s configured", u)
		}
		if _, err := o.handle(t.Context(), sdk.Command{Name: "status", Instance: "bad"}); err == nil {
			t.Error("status of a bad instance answered")
		}
	}
	if err := o.configure(t.Context(), sdk.Instance{ID: "nokey", Settings: []byte(`{"url":"https://192.0.2.1"}`)}); err == nil {
		t.Error("an instance without its key configured")
	}
}

// Firewalls that never answer cannot make a discover outlast its budget:
// reads start only in its first startBy, and those that failed go last.
func TestDiscoverBudget(t *testing.T) {
	const stallFor = 300 * time.Millisecond
	srv, _ := mockFirewall(t)
	inner := via(srv.Client())
	var stalled atomic.Int32
	o := serving(t, func(ctx context.Context, req sdk.HTTPRequest) (sdk.HTTPResponse, error) {
		if strings.Contains(req.URL, "stalled") {
			stalled.Add(1)
			time.Sleep(stallFor) // the hub's http timeout, shortened
			return sdk.HTTPResponse{}, errors.New("no answer within 10s")
		}
		return inner(ctx, req)
	}, map[string]string{"a1": "https://stalled-1", "a2": "https://stalled-2", "a3": "https://stalled-3", "lab": srv.URL})
	o.startBy = 100 * time.Millisecond
	for i := 1; i <= 5; i++ {
		start := time.Now()
		devs, err := o.discover(t.Context())
		if took := time.Since(start); err != nil || took > o.startBy+stallFor+300*time.Millisecond {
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
// cap, never a cut list; a view is cut and says how many it left out.
func TestHostsAnswerCap(t *testing.T) {
	srv, mock := mockFirewall(t)
	arp := make([]map[string]any, 0, 4000)
	for i := range 4000 {
		arp = append(arp, map[string]any{
			"mac": macOf(i), "ip": "10.0." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250+1),
			"hostname": "host-with-a-rather-long-name-" + strings.Repeat("x", 40), "manufacturer": "Some Vendor, Inc.",
		})
	}
	mock.SetARP(arp)
	o := serving(t, via(srv.Client()), map[string]string{"edge": srv.URL})
	if _, err := o.hosts(t.Context(), "edge"); err == nil || !strings.Contains(err.Error(), "KiB") {
		t.Errorf("hosts = %v, want the cap named", err)
	}
	res, err := o.handle(t.Context(), sdk.Command{Name: "clients", Instance: "edge"})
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
