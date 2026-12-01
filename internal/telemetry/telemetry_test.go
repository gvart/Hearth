// SPDX-License-Identifier: AGPL-3.0-only

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "hearth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// collector records what it is sent. With fail set, any request fails the test.
type collector struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies [][]byte
	status int
}

func newCollector(t *testing.T, fail bool) *collector {
	t.Helper()
	c := &collector{status: http.StatusNoContent}
	c.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			t.Errorf("collector hit: %s %s", r.Method, r.URL)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, buf.Bytes())
		status := c.status
		c.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

type leader bool

func (l leader) IsLeader() bool { return bool(l) }

type fixture struct {
	st   *store.Store
	logs *bytes.Buffer
	now  time.Time
}

func (f *fixture) sender(cfg Config) *Sender {
	cfg.Store = f.st
	cfg.Log = slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg.Now = func() time.Time { return f.now }
	if cfg.Version == "" {
		cfg.Version = "v0.1.0"
	}
	return New(cfg)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return &fixture{st: openStore(t), logs: &bytes.Buffer{}, now: time.UnixMilli(1_800_000_000_000).UTC()}
}

func (f *fixture) answer(t *testing.T, yes bool) {
	t.Helper()
	id := ""
	if yes {
		id = NewInstallID()
	}
	if err := f.st.Telemetry().Set(t.Context(), yes, id, f.now); err != nil {
		t.Fatal(err)
	}
}

// Nothing is sent unless the admin said yes, HEARTH_TELEMETRY is not off,
// there is an endpoint and this hub leads.
func TestNothingSentUnlessAllowed(t *testing.T) {
	for _, tt := range []struct {
		name     string
		answer   string // "", "yes", "no"
		off      bool
		endpoint bool
		leader   Leader
	}{
		{name: "never answered", endpoint: true},
		{name: "answered no", answer: "no", endpoint: true},
		{name: "HEARTH_TELEMETRY=off beats a stored yes", answer: "yes", off: true, endpoint: true},
		{name: "empty endpoint", answer: "yes"},
		{name: "follower", answer: "yes", endpoint: true, leader: leader(false)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			c := newCollector(t, true)
			switch tt.answer {
			case "yes":
				f.answer(t, true)
			case "no":
				f.answer(t, false)
			}
			cfg := Config{Off: tt.off, Leader: tt.leader, Client: c.srv.Client()}
			if tt.endpoint {
				cfg.Endpoint = c.srv.URL
			}
			s := f.sender(cfg)
			for range 3 {
				if s.Tick(t.Context()) {
					t.Error("Tick sent")
				}
				f.now = f.now.Add(Interval)
			}
			if c.count() != 0 {
				t.Errorf("collector got %d requests, want none", c.count())
			}
		})
	}
}

func TestEmptyEndpointLogsOnce(t *testing.T) {
	f := newFixture(t)
	f.answer(t, true)
	s := f.sender(Config{})
	s.Tick(t.Context())
	s.Tick(t.Context())
	if n := strings.Count(f.logs.String(), "no collector endpoint"); n != 1 {
		t.Errorf("logged %d times, want once:\n%s", n, f.logs)
	}
}

// The leader sends once after the opt-in, then not again for a week, also
// after a failed send; a new opt-in sends at once.
func TestLeaderSendsWeekly(t *testing.T) {
	f := newFixture(t)
	c := newCollector(t, false)
	f.answer(t, true)
	s := f.sender(Config{Endpoint: c.srv.URL, Leader: leader(true), Client: c.srv.Client()})
	steps := []struct {
		advance time.Duration
		status  int
		want    int
	}{
		{0, http.StatusNoContent, 1},
		{time.Hour, http.StatusNoContent, 1},
		{Interval - 2*time.Hour, http.StatusNoContent, 1},
		{2 * time.Hour, http.StatusInternalServerError, 2},
		// The failed send is not retried before the next week.
		{time.Hour, http.StatusNoContent, 2},
		{Interval, http.StatusNoContent, 3},
	}
	for i, st := range steps {
		f.now = f.now.Add(st.advance)
		c.mu.Lock()
		c.status = st.status
		c.mu.Unlock()
		s.Tick(t.Context())
		if got := c.count(); got != st.want {
			t.Fatalf("step %d: %d sends, want %d", i, got, st.want)
		}
	}
	if strings.Contains(f.logs.String(), "level=ERROR") || strings.Contains(f.logs.String(), "level=WARN") {
		t.Errorf("a failed send logged above debug:\n%s", f.logs)
	}
	f.answer(t, true)
	s.Tick(t.Context())
	if got := c.count(); got != 4 {
		t.Errorf("after a new opt-in: %d sends, want 4", got)
	}
}

// A hub that cannot record the attempt does not send: it would otherwise send
// at every check.
func TestNoSendWithoutRecord(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hearth.db"), store.WithApplier(func(s *store.Store) store.Applier {
		return store.ApplierFunc(func(ctx context.Context, cmd store.Command) (store.Result, error) {
			if cmd.Op() == (store.MarkTelemetrySent{}).Op() {
				return store.Result{}, errors.New("no quorum")
			}
			return s.ApplyLocal(ctx, cmd)
		})
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{st: st, logs: &bytes.Buffer{}, now: time.UnixMilli(1_800_000_000_000).UTC()}
	c := newCollector(t, true)
	f.answer(t, true)
	s := f.sender(Config{Endpoint: c.srv.URL, Client: c.srv.Client()})
	for range 3 {
		if s.Tick(ctx) {
			t.Error("Tick sent")
		}
		f.now = f.now.Add(time.Minute)
	}
}

// The payload holds exactly the documented keys, and nothing else: no
// hostnames, cluster names or URLs.
func TestPayloadKeys(t *testing.T) {
	f := newFixture(t)
	c := newCollector(t, false)
	ctx := t.Context()
	if err := f.st.Devices().Upsert(ctx, store.Device{ID: "d1", Name: "secret-host", Hostname: "secret-host.lan"}); err != nil {
		t.Fatal(err)
	}
	// An instance of the official Kubernetes plugin: a cluster, never its name.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "kubernetes", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "ef",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "kubernetes", Instance: "secret-cluster", Settings: []byte(`{}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// An instance of the official Beszel plugin: named, never its name.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "beszel", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "ab",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "beszel", Instance: "secret-beszel", Settings: []byte(`{"url":"http://secret.lan:8090"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// And of the official OpenWrt plugin.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "openwrt", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "cd",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "openwrt", Instance: "secret-router", Settings: []byte(`{"url":"https://secret.lan"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// And of the official OPNsense plugin.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "opnsense", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "de",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "opnsense", Instance: "secret-firewall", Settings: []byte(`{"url":"https://secret.lan:8443"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// And of the official UniFi plugin.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "unifi", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "df",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "unifi", Instance: "secret-console", Settings: []byte(`{"url":"https://secret-console.lan"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// And of the official ESPHome plugin.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "esphome", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "de",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "esphome", Instance: "secret-kitchen", Settings: []byte(`{"address":"192.0.2.7:6053"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	// And of the official Talos plugin.
	if err := f.st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "talos", Tier: "official", Kind: "index", Source: "bundled", Version: "0.1.0", SHA256: "dg",
		Entry: []byte(`{}`), InstalledAt: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "talos", Instance: "secret-cluster", Settings: []byte(`{"endpoint":"secret-cp.lan:50000"}`),
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.answer(t, true)
	s := f.sender(Config{
		Endpoint: c.srv.URL, Client: c.srv.Client(),
		Integrations: []string{Prometheus, "http://secret.lan:9090", PiHole, Prometheus},
	})
	if !s.Tick(ctx) || c.count() != 1 {
		t.Fatalf("sent %d, want 1", c.count())
	}
	body := c.bodies[0]
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(got))
	if want := []string{"arch", "devices", "install_id", "integrations", "os", "version"}; !slices.Equal(keys, want) {
		t.Errorf("payload keys = %v, want %v", keys, want)
	}
	// The struct itself, marshalled empty, has the same keys.
	b, _ := json.Marshal(Payload{})
	var empty map[string]any
	_ = json.Unmarshal(b, &empty)
	if k := slices.Sorted(maps.Keys(empty)); !slices.Equal(k, keys) {
		t.Errorf("Payload keys = %v, want %v", k, keys)
	}
	set, _ := f.st.Telemetry().Get(ctx)
	want := Payload{
		InstallID: set.InstallID, Version: "v0.1.0", OS: runtime.GOOS, Arch: runtime.GOARCH,
		Devices: "1-5", Integrations: []string{Beszel, ESPHome, Kubernetes, OpenWrt, OPNsense, PiHole, Prometheus, Talos, UniFi},
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if !equalPayload(p, want) {
		t.Errorf("payload = %+v, want %+v", p, want)
	}
	for _, secret := range []string{"secret", ".lan", "http"} {
		if bytes.Contains(body, []byte(secret)) {
			t.Errorf("payload %s holds %q", body, secret)
		}
	}
}

func equalPayload(a, b Payload) bool {
	return a.InstallID == b.InstallID && a.Version == b.Version && a.OS == b.OS && a.Arch == b.Arch &&
		a.Devices == b.Devices && slices.Equal(a.Integrations, b.Integrations)
}

func TestBucket(t *testing.T) {
	for _, tt := range []struct {
		n    int
		want string
	}{
		{0, "0"},
		{1, "1-5"},
		{5, "1-5"},
		{6, "6-20"},
		{20, "6-20"},
		{21, "21-50"},
		{50, "21-50"},
		{51, "51+"},
		{10_000, "51+"},
	} {
		if got := Bucket(tt.n); got != tt.want {
			t.Errorf("Bucket(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestNewInstallIDIsRandom(t *testing.T) {
	a, b := NewInstallID(), NewInstallID()
	if a == b || len(a) < 16 {
		t.Errorf("NewInstallID() = %q, %q; want two different random IDs", a, b)
	}
}

func TestParseMode(t *testing.T) {
	for _, tt := range []struct {
		in      string
		off, ok bool
	}{
		{"", false, true},
		{"off", true, true},
		{"on", false, false},
		{"false", false, false},
	} {
		off, err := ParseMode(tt.in)
		if off != tt.off || (err == nil) != tt.ok {
			t.Errorf("ParseMode(%q) = %v, %v", tt.in, off, err)
		}
	}
}

func TestCheckEndpoint(t *testing.T) {
	for _, tt := range []struct {
		in string
		ok bool
	}{
		{"", true},
		{"https://telemetry.example.com/v1", true},
		{"http://telemetry.example.com/v1", false},
		{"telemetry.example.com", false},
	} {
		if err := CheckEndpoint(tt.in); (err == nil) != tt.ok {
			t.Errorf("CheckEndpoint(%q) = %v", tt.in, err)
		}
	}
}
