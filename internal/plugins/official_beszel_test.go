// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/beszel/beszelmock"
)

// memMetrics records metrics.put's samples.
type memMetrics struct {
	mu      sync.Mutex
	samples map[string]int
}

func (m *memMetrics) PutPluginSamples(_ context.Context, plugin string, _ time.Time, samples []MetricSample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.samples == nil {
		m.samples = map[string]int{}
	}
	for _, s := range samples {
		m.samples[plugin+"/"+s.Device+"/"+s.Metric]++
	}
	return nil
}

func (m *memMetrics) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.samples)
}

// startBeszel runs the official Beszel plugin, as the bundle builds it,
// with one instance reading mock: its URL granted, its password a secret.
func startBeszel(t *testing.T, mock *beszelmock.Server, o Options) (*Manager, *memAudit, *memMetrics) {
	t.Helper()
	return startBeszels(t, map[string]*beszelmock.Server{"lab": mock}, o)
}

// startBeszels runs it with one instance for each mock, by ID.
func startBeszels(t *testing.T, mocks map[string]*beszelmock.Server, o Options) (*Manager, *memAudit, *memMetrics) {
	t.Helper()
	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "beszel", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/beszel"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	for id, mock := range mocks {
		srv := httptest.NewServer(mock)
		t.Cleanup(srv.Close)
		settings, _ := json.Marshal(map[string]string{"url": srv.URL, "email": beszelmock.Email})
		addr := strings.TrimPrefix(srv.URL, "http://")
		man.Instances = append(man.Instances, RunInstance{ID: id, Settings: settings, Hosts: []string{addr}, Secrets: []string{"password"}, SecretsDigest: "1"})
	}
	audit, metrics := &memAudit{}, &memMetrics{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: o,
		Log: slog.New(slog.DiscardHandler), Host: HostDeps{Metrics: metrics},
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"password": beszelmock.Password}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() { defer close(done); _ = m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	return m, audit, metrics
}

func beszelOptions() Options {
	o := v2Options()
	// The hub's default: the devices of 256 systems are one long line.
	o.MaxLine = 1 << 20
	return o
}

// The official Beszel plugin, run as the hub runs it: its systems are
// devices linked by their address, their use goes to the metrics store,
// its status command reads, and the password never leaves the plugin.
func TestOfficialBeszelPlugin(t *testing.T) {
	mock := beszelmock.New(beszelmock.Email, beszelmock.Password)
	m, audit, metrics := startBeszel(t, mock, beszelOptions())
	waitFor(t, "the systems", func() bool { return len(status(m, "beszel").Devices) == 3 })
	s := status(m, "beszel")
	var pi Device
	for _, d := range s.Devices {
		if d.ID == "a1b2c3d4e5f6g7h" {
			pi = d
		}
	}
	if pi.Name != "pi5" || pi.Links[LinkIP] != "192.168.20.171" || pi.Instance != "lab" {
		t.Errorf("pi5 = %+v", pi)
	}
	if got := entityState(m, "beszel", "c1b2c3d4e5f6g7h", "status"); got != `"down"` {
		t.Errorf("old-laptop status = %s", got)
	}
	waitFor(t, "the samples", func() bool { return metrics.count() == 6 })
	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "beszel", CommandRequest{Command: "status", Instance: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Data), `"state":"ok"`) || res.Output != "3 systems, 2 up, 1 down" {
		t.Errorf("status = %s %s", res.Output, res.Data)
	}
	if s := status(m, "beszel"); s.Restarts != 0 {
		t.Errorf("restarts = %d", s.Restarts)
	}
	audit.mu.Lock()
	defer audit.mu.Unlock()
	for _, e := range audit.entries {
		if strings.Contains(fmt.Sprint(e), beszelmock.Password) {
			t.Errorf("audit entry holds the password: %+v", e)
		}
	}
}

// More systems than the hub takes from a plugin, over pages: the first 256
// are reported, within the hub's host call budget, and the plugin keeps
// running.
func TestOfficialBeszelPluginManySystems(t *testing.T) {
	mock := beszelmock.New(beszelmock.Email, beszelmock.Password)
	var many []map[string]any
	for i := range 300 {
		s := beszelmock.Systems()[0]
		s["id"], s["name"] = fmt.Sprintf("id%013d", i), fmt.Sprintf("host-%03d-%s", i, strings.Repeat("x", 100))
		many = append(many, s)
	}
	mock.SetSystems(many)
	mock.SetMaxPerPage(100)
	m, _, _ := startBeszel(t, mock, beszelOptions())
	waitFor(t, "the systems", func() bool { return len(status(m, "beszel").Devices) == 256 })
	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "beszel", CommandRequest{Command: "status", Instance: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Data), `"total":300`) || !strings.Contains(string(res.Data), `"Not shown"`) {
		t.Errorf("status = %s", res.Data)
	}
	if s := status(m, "beszel"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("state %s, restarts %d, error %q", s.State, s.Restarts, s.Error)
	}
}

// Several Beszel hubs, one instance each, read together at start and each
// minute: each one's systems are devices of its instance, a command goes to
// the instance it names, and the plugin stays within the hub's host call
// rate, so it is never restarted.
func TestOfficialBeszelPluginInstances(t *testing.T) {
	mocks := map[string]*beszelmock.Server{}
	for i := range 6 {
		mock := beszelmock.New(beszelmock.Email, beszelmock.Password)
		var systems []map[string]any
		for _, s := range beszelmock.Systems() {
			s["id"] = fmt.Sprintf("i%d%s", i, s["id"])
			systems = append(systems, s)
		}
		mock.SetSystems(systems)
		mocks[fmt.Sprintf("hub%d", i)] = mock
	}
	m, _, _ := startBeszels(t, mocks, beszelOptions())
	waitFor(t, "the systems", func() bool { return len(status(m, "beszel").Devices) == 18 })
	for _, d := range status(m, "beszel").Devices {
		if want := "hub" + d.ID[1:2]; d.Instance != want {
			t.Errorf("device %s of instance %q, want %q", d.ID, d.Instance, want)
		}
	}
	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "beszel", CommandRequest{Command: "systems", Instance: "hub3"})
	if err != nil || !strings.Contains(string(res.Data), `"i3a1b2c3d4e5f6g7h"`) || strings.Contains(string(res.Data), `"i2a1b2c3d4e5f6g7h"`) {
		t.Errorf("systems of hub3 = %s, %v", res.Data, err)
	}
	if s := status(m, "beszel"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("state %s, restarts %d, error %q", s.State, s.Restarts, s.Error)
	}
}

// A Beszel that never answers holds the module for the http call's
// timeout at most: the read fails, says so, and the plugin is not
// restarted as hung.
func TestOfficialBeszelPluginHangs(t *testing.T) {
	// Mostly waits on timeouts: it waits alongside the others.
	t.Parallel()
	if testing.Short() {
		t.Skip("waits for the http host function's timeout")
	}
	mock := beszelmock.New(beszelmock.Email, beszelmock.Password)
	release := make(chan struct{})
	mock.Hang(release)
	o := beszelOptions()
	// The hub's own: a pong may wait while an http call runs, up to its 10 s.
	o.PingEvery, o.ReplyTimeout = 200*time.Millisecond, 12*time.Second
	o.CommandTimeout = 15 * time.Second
	m, _, _ := startBeszel(t, mock, o)
	// Before the server's Close, which waits for the hanging requests.
	t.Cleanup(func() { close(release) })
	deadline := time.Now().Add(30 * time.Second)
	for {
		res, err := m.Command(t.Context(), policy.ActorWeb, "x", "beszel", CommandRequest{Command: "status", Instance: "lab"})
		if err == nil && strings.Contains(string(res.Data), `"state":"unavailable"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no failed read: %+v %v", res, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if s := status(m, "beszel"); s.Restarts != 0 {
		t.Errorf("restarts = %d, error %q", s.Restarts, s.Error)
	}
}
