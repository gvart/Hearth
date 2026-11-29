// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/pkg/sdk"
)

// now is the fake Pi-hole's clock: 2022-10-02, as in the API docs' examples.
var now = time.Unix(1664700000, 0)

// Response bodies in the shapes of the Pi-hole v6 API reference
// (FTL src/api/docs/content/specs: auth.yaml, network.yaml, dhcp.yaml,
// stats.yaml, dns.yaml).
const (
	sid    = "vFA+EP4MQ5JJvJg+3Q2Jnw="
	authOK = `{"session":{"valid":true,"totp":false,"sid":"` + sid + `","csrf":"Ux87YTIiMOf/GKCefVIOMw=",` +
		`"validity":300,"message":"correct password"},"took":0.003}`
	authBad = `{"session":{"valid":false,"totp":false,"sid":null,"csrf":null,"validity":-1,` +
		`"message":"password incorrect"},"took":0.002}`
	devicesBody = `{"devices":[
	 {"id":1,"hwaddr":"00:11:22:33:44:55","interface":"enp2s0","firstSeen":1664623620,"lastQuery":1664688620,
	  "numQueries":585462,"macVendor":"Digital Data Communications Asia Co.,Ltd",
	  "ips":[{"ip":"fe80::211:22ff:fe33:4455","name":null,"lastSeen":1664688630,"nameUpdated":0},
	         {"ip":"192.168.1.51","name":"ubuntu-server","lastSeen":1664688620,"nameUpdated":1664688620},
	         {"ip":"192.168.1.12","name":"old-name","lastSeen":1664600000,"nameUpdated":1664600000}]},
	 {"id":2,"hwaddr":"ip-192.168.5.9","interface":"N/A","firstSeen":1664623620,"lastQuery":1664688620,
	  "numQueries":12,"macVendor":null,"ips":[{"ip":"192.168.5.9","name":null,"lastSeen":1664688620,"nameUpdated":0}]},
	 {"id":3,"hwaddr":"b8:27:eb:00:00:01","interface":"enp2s0","firstSeen":1600000000,"lastQuery":1600000000,
	  "numQueries":3,"macVendor":"Raspberry Pi Foundation",
	  "ips":[{"ip":"192.168.1.60","name":"stale-pi","lastSeen":1600000000,"nameUpdated":1600000000}]},
	 {"id":4,"hwaddr":"3c:2e:f9:00:00:03","interface":"enp2s0","firstSeen":1664623620,"lastQuery":0,
	  "numQueries":0,"macVendor":"Apple, Inc.",
	  "ips":[{"ip":"192.168.1.70","name":null,"lastSeen":1664690000,"nameUpdated":0}]}
	],"took":0.012}`
	leasesBody = `{"leases":[
	 {"expires":1664710000,"name":"raspberrypi","hwaddr":"2c:cf:67:00:00:01","ip":"192.168.2.111","clientid":"01:2c:cf:67:00:00:01"},
	 {"expires":0,"name":"*","hwaddr":"aa:bb:cc:00:00:02","ip":"192.168.2.112","clientid":"*"},
	 {"expires":1664600000,"name":"gone","hwaddr":"aa:bb:cc:00:00:03","ip":"192.168.2.113","clientid":"*"}
	],"took":0.001}`
	summaryBody = `{"queries":{"total":7497,"blocked":3465,"percent_blocked":46.2,"unique_domains":445,"forwarded":4013,` +
		`"cached":9,"frequency":1.1,"types":{"A":3643},"status":{"GRAVITY":3465},"replies":{"NODATA":36}},` +
		`"clients":{"active":10,"total":10},"gravity":{"domains_being_blocked":104135,"last_update":1725194639},"took":0.003}`
)

// fakePihole serves the v6 API with its password, counts the sessions open
// and keeps its blocking state.
type fakePihole struct {
	mu       sync.Mutex
	open     int
	logins   int
	password string
	blocking string
	timer    any
	// posted is the last body of POST /api/dns/blocking.
	posted map[string]any
	// at are the times of every request.
	at []time.Time
}

func (f *fakePihole) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at = append(f.at, time.Now())
	w.Header().Set("Content-Type", "application/json")
	authed := f.password == "" || r.Header.Get("X-FTL-SID") == sid && f.open > 0
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
		f.logins++
		var body struct{ Password string }
		b, _ := io.ReadAll(r.Body)
		if json.Unmarshal(b, &body) != nil || body.Password != f.password {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, authBad)
			return
		}
		f.open++
		_, _ = io.WriteString(w, authOK)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/auth":
		if authed && f.open > 0 {
			f.open--
		}
		w.WriteHeader(http.StatusNoContent)
	case !authed:
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"key":"unauthorized","message":"Unauthorized","hint":null},"took":0.0001}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/network/devices":
		if r.URL.Query().Get("max_devices") == "" {
			http.Error(w, "want max_devices", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, devicesBody)
	case r.Method == http.MethodGet && r.URL.Path == "/api/dhcp/leases":
		_, _ = io.WriteString(w, leasesBody)
	case r.Method == http.MethodGet && r.URL.Path == "/api/stats/summary":
		_, _ = io.WriteString(w, summaryBody)
	case r.URL.Path == "/api/dns/blocking" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			f.posted = map[string]any{}
			if json.Unmarshal(b, &f.posted) != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			f.blocking = map[bool]string{true: "enabled", false: "disabled"}[f.posted["blocking"] == true]
			f.timer = f.posted["timer"]
		}
		if f.blocking == "" {
			f.blocking = "enabled"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"blocking": f.blocking, "timer": f.timer, "took": 0.0001})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakePihole) sessions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open
}

// noPace is a pacer that does not wait, for tests that do not check it.
func noPace() *pacer { return &pacer{} }

func newTestClient(t *testing.T, f *fakePihole, path, password string) *client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL+path, password, sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return now }
	return c
}

func TestHosts(t *testing.T) {
	for _, tt := range []struct{ name, path, password, serverPassword string }{
		{"app password", "", "app-pass", "app-pass"},
		{"url with /admin/", "/admin/", "app-pass", "app-pass"},
		{"no password", "/api", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakePihole{password: tt.serverPassword}
			hosts, err := newTestClient(t, f, tt.path, tt.password).hosts(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := []host{
				{MAC: "00:11:22:33:44:55", IP: "192.168.1.51", Name: "ubuntu-server", Vendor: "Digital Data Communications Asia Co.,Ltd", Seen: 1664688620},
				{MAC: "3c:2e:f9:00:00:03", IP: "192.168.1.70", Vendor: "Apple, Inc.", Seen: 1664690000},
				// The "ip-…" pseudo-device stays: the hub's import drops what is not a MAC.
				{MAC: "ip-192.168.5.9", IP: "192.168.5.9", Seen: 1664688620},
				{MAC: "2c:cf:67:00:00:01", IP: "192.168.2.111", Name: "raspberrypi", Lease: true},
				{MAC: "aa:bb:cc:00:00:02", IP: "192.168.2.112", Name: "*", Lease: true},
			}
			byMAC := map[string]host{}
			for _, h := range hosts {
				byMAC[h.MAC] = h
			}
			if len(hosts) != len(want) {
				t.Errorf("got %d hosts, want %d: %+v", len(hosts), len(want), hosts)
			}
			for _, w := range want {
				if g := byMAC[w.MAC]; g != w {
					t.Errorf("%s = %+v, want %+v", w.MAC, g, w)
				}
			}
			if _, ok := byMAC["b8:27:eb:00:00:01"]; ok {
				t.Error("a device Pi-hole last saw two years ago was reported")
			}
			if n := f.sessions(); n != 0 {
				t.Errorf("%d sessions left open; want every login logged out", n)
			}
		})
	}
}

func TestErrors(t *testing.T) {
	// A wrong password: the error says so and never holds the password.
	f := &fakePihole{password: "app-pass"}
	_, err := newTestClient(t, f, "", "wrong-secret").hosts(t.Context())
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("wrong password: err = %v; want a 401 without the password", err)
	}
	// A password-protected Pi-hole and no password.
	_, err = newTestClient(t, f, "", "").stats(t.Context())
	if err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Errorf("no password: err = %v; want unauthorized", err)
	}
	// The session ID never shows in an error either.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/auth" {
			_, _ = io.WriteString(w, authOK)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL, "app-pass", sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.stats(t.Context()); err == nil || strings.Contains(err.Error(), sid) || strings.Contains(err.Error(), "app-pass") {
		t.Errorf("err = %v; want one without the session ID or password", err)
	}
}

func TestNewClient(t *testing.T) {
	for _, u := range []string{"pi.hole", "ftp://pi.hole", "http://user:pw@pi.hole", "http://pi.hole/?sid=x", "http://", ""} {
		if _, err := newClient(u, "", sdk.HTTP, noPace()); err == nil {
			t.Errorf("newClient(%q) succeeded", u)
		}
	}
	c, err := newClient("https://pi.hole:8443/admin", "secret", sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if got := c.base.String(); got != "https://pi.hole:8443" {
		t.Errorf("base = %q", got)
	}
}

func TestRedirectRefused(t *testing.T) {
	var second atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		second.Add(1)
		_, _ = io.WriteString(w, `{"devices":[]}`)
	}))
	t.Cleanup(target.Close)
	targetURL := target.URL + "/api/network/devices"
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetURL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(first.Close)
	c, err := newClient(first.URL, "", sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.hosts(t.Context()); err == nil || !strings.Contains(err.Error(), "307") {
		t.Errorf("hosts = %v; want a 307 error", err)
	}
	if n := second.Load(); n != 0 {
		t.Errorf("the redirect target got %d requests; want none", n)
	}
}

func TestErrorMessageClipped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		// Multi-byte, so the cut lands inside a character; under the 1 MiB an http call takes.
		_, _ = io.WriteString(w, `{"error":{"key":"bad","message":"`+strings.Repeat("é", 1<<18)+`"}}`)
	}))
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL, "", sdk.HTTP, noPace())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.hosts(t.Context())
	if err == nil || len(err.Error()) > 1024 || !utf8.ValidString(err.Error()) || !strings.Contains(err.Error(), "500: bad") {
		t.Errorf("err = %.80v; want a short valid UTF-8 one naming the status and key", err)
	}
}

func TestStatsAndBlocking(t *testing.T) {
	f := &fakePihole{password: "app-pass"}
	c := newTestClient(t, f, "", "app-pass")
	s, err := c.stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := stats{Blocking: "on", Queries: 7497, Blocked: 3465, PercentBlocked: 46.2, Clients: 10, Domains: 104135}
	if s != want {
		t.Errorf("stats = %+v, want %+v", s, want)
	}
	word, err := c.setBlocking(t.Context(), false, 300)
	if err != nil || word != "off" {
		t.Fatalf("setBlocking off = %q, %v", word, err)
	}
	if f.posted["blocking"] != false || f.posted["timer"] != float64(300) {
		t.Errorf("posted %v; want blocking false for 300 s", f.posted)
	}
	if s, _ := c.stats(t.Context()); s.Blocking != "off" || s.Timer != 300 {
		t.Errorf("stats after = %+v; want off with its timer", s)
	}
	if word, err := c.setBlocking(t.Context(), true, 0); err != nil || word != "on" || f.posted["timer"] != nil {
		t.Errorf("setBlocking on = %q, %v, posted %v; want on, no timer", word, err, f.posted)
	}
	if n := f.sessions(); n != 0 {
		t.Errorf("%d sessions left open", n)
	}
}

// The boolean some of Pi-hole's docs show, and states it does not name.
func TestBlockingWord(t *testing.T) {
	for v, want := range map[any]string{"enabled": "on", "disabled": "off", "failed": "failed", "unknown": "unknown", true: "on", false: "off", 3.0: "unknown"} {
		if got := (blockingResponse{Blocking: v}).word(); got != want {
			t.Errorf("word(%v) = %q, want %q", v, got, want)
		}
	}
}

// The plugin's http calls stay under the hub's 10 host calls a second,
// across instances, or the hub would stop it.
func TestPacedUnderHostCallBudget(t *testing.T) {
	f := &fakePihole{password: "app-pass"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ph := newPlugin(sdk.HTTP)
	for _, id := range []string{"a", "b"} {
		if err := ph.configure(t.Context(), sdk.Instance{
			ID: id, Settings: json.RawMessage(`{"url":"` + srv.URL + `"}`),
			Secrets: map[string]string{"password": "app-pass"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { _, _ = ph.discover(t.Context()) })
	}
	wg.Go(func() { _, _ = ph.hosts(t.Context(), "a") })
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.at) < 16 {
		t.Fatalf("%d requests; want every call made", len(f.at))
	}
	for i := range f.at {
		n := 0
		for _, at := range f.at[i:] {
			if at.Sub(f.at[i]) < time.Second {
				n++
			}
		}
		if n > 9 {
			t.Fatalf("%d calls within a second from call %d; want at most 9", n, i)
		}
	}
}

func newTestPlugin(t *testing.T, instances map[string]string) *pihole {
	t.Helper()
	ph := newPlugin(sdk.HTTP)
	ph.pace = noPace()
	for id, u := range instances {
		err := ph.configure(t.Context(), sdk.Instance{
			ID: id, Settings: json.RawMessage(`{"url":"` + u + `"}`),
			Secrets: map[string]string{"password": "app-pass"},
		})
		if err != nil && u != "bad" {
			t.Fatal(err)
		}
	}
	return ph
}

func entities(d sdk.Device) map[string]any {
	out := map[string]any{}
	for _, e := range d.Entities {
		out[e.ID] = e.State
	}
	return out
}

func TestPlugin(t *testing.T) {
	f := &fakePihole{password: "app-pass"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close() // nothing listens there
	ph := newTestPlugin(t, map[string]string{"lan": srv.URL, "standby": down.URL, "broken": "bad"})

	devs, err := ph.discover(t.Context())
	if err != nil || len(devs) != 3 {
		t.Fatalf("discover = %+v, %v; want a device per Pi-hole, never an error", devs, err)
	}
	byID := map[string]sdk.Device{}
	for _, d := range devs {
		byID[d.ID] = d
	}
	lan := byID["lan"]
	if e := entities(lan); lan.Instance != "lan" || e["status"] != "online" || e["blocking"] != "on" ||
		e["queries"] != 7497.0 || e["percent_blocked"] != 46.2 || e["error"] != nil {
		t.Errorf("lan = %+v; want it online with its stats", lan)
	}
	if lan.Links["ip"] != "127.0.0.1" {
		t.Errorf("lan links = %v; want its URL's address", lan.Links)
	}
	for _, id := range []string{"standby", "broken"} {
		if e := entities(byID[id]); e["status"] != "offline" || e["blocking"] != nil || e["error"] == nil {
			t.Errorf("%s = %v; want it offline with why", id, e)
		}
	}

	// Commands: on the instance named, or the one whose device is named.
	r, err := ph.handle(t.Context(), sdk.Command{Name: "status", Instance: "lan"})
	if err != nil || !strings.Contains(r.Output, "Blocking is on") {
		t.Fatalf("status = %+v, %v", r, err)
	}
	if data := r.Data.(map[string]any); data["blocking"] != "on" || len(data["stats"].([]map[string]any)) != 6 {
		t.Errorf("status data = %v", data)
	}
	r, err = ph.handle(t.Context(), sdk.Command{Name: "disable_blocking", Device: "lan", Args: json.RawMessage(`{"minutes":5}`)})
	if err != nil || r.Output != "Blocking is off for 5 min" || f.posted["timer"] != 300.0 {
		t.Fatalf("disable_blocking = %+v, %v, posted %v", r, err, f.posted)
	}
	if e := entities(ph.devices()[1]); e["blocking"] != "off" {
		t.Errorf("after disable: %v; want the device off", e)
	}
	if r, err = ph.handle(t.Context(), sdk.Command{Name: "enable_blocking", Instance: "lan"}); err != nil || r.Output != "Blocking is on" {
		t.Errorf("enable_blocking = %+v, %v", r, err)
	}
	for _, bad := range []string{`{"minutes":-1}`, `{"minutes":2000}`, `{"minutes":1.5}`, `{"minutes":"x"}`} {
		if _, err := ph.handle(t.Context(), sdk.Command{Name: "disable_blocking", Instance: "lan", Args: json.RawMessage(bad)}); err == nil {
			t.Errorf("disable_blocking %s succeeded", bad)
		}
	}
	// A Pi-hole that does not answer: whether it acted is not known.
	if r, err := ph.handle(t.Context(), sdk.Command{Name: "enable_blocking", Instance: "standby"}); err == nil || r.Outcome != sdk.OutcomeUnknown {
		t.Errorf("enable on a down Pi-hole = %+v, %v; want an unknown outcome", r, err)
	}
	if _, err := ph.handle(t.Context(), sdk.Command{Name: "status"}); err == nil {
		t.Error("a command naming no Pi-hole of several ran")
	}
	if _, err := ph.handle(t.Context(), sdk.Command{Name: "status", Instance: "nope"}); err == nil {
		t.Error("a command for no such Pi-hole ran")
	}
	if _, err := ph.handle(t.Context(), sdk.Command{Name: "reboot", Instance: "lan"}); err == nil {
		t.Error("an unknown command ran")
	}

	// The hub's network import asks one instance.
	ph.instances["lan"].c.now = func() time.Time { return now }
	hosts, err := ph.hosts(t.Context(), "lan")
	if err != nil || len(hosts) != 5 {
		t.Errorf("hosts = %d, %v; want the network table's and the leases'", len(hosts), err)
	}
	if _, err := ph.hosts(t.Context(), "broken"); err == nil {
		t.Error("hosts of an instance with a bad URL succeeded")
	}
	if n := f.sessions(); n != 0 {
		t.Errorf("%d sessions left open", n)
	}
}

// One instance: commands need not name it.
func TestPluginOneInstance(t *testing.T) {
	srv := httptest.NewServer(&fakePihole{password: "app-pass"})
	t.Cleanup(srv.Close)
	ph := newTestPlugin(t, map[string]string{"default": srv.URL})
	if r, err := ph.handle(t.Context(), sdk.Command{Name: "status"}); err != nil || r.Data == nil {
		t.Errorf("status = %+v, %v", r, err)
	}
	if hosts, err := ph.hosts(t.Context(), ""); err != nil || len(hosts) == 0 {
		t.Errorf("hosts = %v, %v", hosts, err)
	}
}

func TestPacerHonorsContext(t *testing.T) {
	p := &pacer{gap: time.Hour, last: time.Now()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("wait = %v; want canceled", err)
	}
}

// TestRealPihole reads a real Pi-hole v6, e.g. the pihole/pihole container.
// It only reads:
//
//	HEARTH_PIHOLE_TEST_URL=http://localhost:8080 HEARTH_PIHOLE_TEST_PASSWORD=... go test ./plugins/pihole -run Real -v
func TestRealPihole(t *testing.T) {
	u := os.Getenv("HEARTH_PIHOLE_TEST_URL")
	if u == "" {
		t.Skip("HEARTH_PIHOLE_TEST_URL is not set")
	}
	c, err := newClient(u, os.Getenv("HEARTH_PIHOLE_TEST_PASSWORD"), sdk.HTTP, &pacer{gap: callGap})
	if err != nil {
		t.Fatal(err)
	}
	// Twice: a session must be freed each time, or the API seats run out.
	for range 2 {
		hosts, err := c.hosts(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hosts {
			if h.IP == "" || h.MAC == "" {
				t.Errorf("host without MAC or IP: %+v", h)
			}
		}
		s, err := c.stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d hosts, %+v", len(hosts), s)
	}
}
