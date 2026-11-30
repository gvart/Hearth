// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/store"
)

// fakeMetricsPlugins are running plugins whose devices link to the
// devices of a store, as ClusterPlugins links them, and that answer
// metrics.query with answer.
type fakeMetricsPlugins struct {
	running  []plugins.Manifest
	statuses []plugins.Status
	devices  store.Devices
	answer   func(name, instance string, q plugins.MetricsQuery) (string, error)

	mu    sync.Mutex
	asked []string
	lists int
}

func (f *fakeMetricsPlugins) Running() []plugins.Manifest { return f.running }

func (f *fakeMetricsPlugins) PluginsContext(ctx context.Context) []plugins.Status {
	f.mu.Lock()
	f.lists++
	f.mu.Unlock()
	devs, err := f.devices.List(ctx)
	if err != nil {
		return slices.Clone(f.statuses)
	}
	return plugins.NewLinker(devs).LinkStatuses(f.statuses)
}

func (f *fakeMetricsPlugins) QueryMetrics(_ context.Context, name, instance string, q plugins.MetricsQuery) (json.RawMessage, error) {
	f.mu.Lock()
	f.asked = append(f.asked, fmt.Sprintf("%s/%s device=%s metric=%s step=%s query=%s", name, instance, q.Device, q.Metric, q.Step, q.Query))
	f.mu.Unlock()
	s, err := f.answer(name, instance, q)
	return json.RawMessage(s), err
}

func (f *fakeMetricsPlugins) gotAsked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// promTargets are the devices the official Prometheus plugin reports for
// these node-exporter targets, with the link keys its own tests check:
// the instance host when it is an address, and the node name, else the
// instance host when it is a name.
var promTargets = []plugins.Device{
	{ID: "nas.lan-9100", Name: "nas", Instance: "lab", Links: map[string]string{"hostname": "nas"}},
	{ID: "192.168.2.131-9100", Name: "raspberrypi", Instance: "lab", Links: map[string]string{"ip": "192.168.2.131", "hostname": "raspberrypi"}},
	{ID: "10.0.0.7-9100", Name: "k8s-worker-1.cluster.local", Instance: "lab", Links: map[string]string{"ip": "10.0.0.7", "hostname": "k8s-worker-1.cluster.local"}},
	{ID: "fd00-5-9100", Name: "[fd00::5]:9100", Instance: "lab", Links: map[string]string{"ip": "fd00::5"}},
	{ID: "127.0.0.1-9100", Name: "localhost", Instance: "lab"},
}

func newFakeMetricsPlugins(t *testing.T, st *store.Store) *fakeMetricsPlugins {
	t.Helper()
	return &fakeMetricsPlugins{
		running: []plugins.Manifest{
			{Name: "prometheus", Kinds: []string{plugins.PluginKindIntegration, plugins.PluginKindMetricsSource}, Instances: []plugins.RunInstance{{ID: "lab"}}},
			// An integration whose device links to a Hearth device, as
			// Beszel's do: never asked for metrics.
			{Name: "beszel", Kinds: []string{plugins.PluginKindIntegration}, Instances: []plugins.RunInstance{{ID: "home"}}},
		},
		statuses: []plugins.Status{
			{Name: "prometheus", Devices: promTargets},
			{Name: "beszel", Devices: []plugins.Device{{ID: "toaster", Instance: "home", Links: map[string]string{"hostname": "toaster"}}}},
		},
		devices: st.Devices(),
		answer: func(_, _ string, q plugins.MetricsQuery) (string, error) {
			if q.Step == "" {
				return `{"target":"x","series":[{"metric":"cpu","name":"CPU","unit":"percent","points":[[1700000000000,93.5]]},{"metric":"memory","points":[]}]}`, nil
			}
			return `{"target":"192.168.2.131:9100","series":[
				{"metric":"cpu","name":"CPU","unit":"percent","points":[[1700000000000,10],[1700000030000,20.5]]},
				{"metric":"memory","name":"Memory","unit":"percent","points":[[1700000000000,40]]},
				{"metric":"disk","name":"Disk /","unit":"percent","points":[]}]}`, nil
		},
	}
}

func addLabDevices(t *testing.T, st *store.Store) {
	t.Helper()
	addDevice(t, st, "pi", "raspberrypi", "127.0.0.1/8", "192.168.2.200/24")
	addDevice(t, st, "byip", "pi-renamed", "192.168.2.131/24")
	addDevice(t, st, "nas", "nas.home.arpa", "192.168.2.50/24")
	addDevice(t, st, "worker", "K8S-Worker-1", "10.0.0.99/24")
	addDevice(t, st, "v6", "x", "fd00:0:0::5/64")
	addDevice(t, st, "laptop", "laptop", "127.0.0.1/8")
	addDevice(t, st, "toaster", "toaster", "192.168.2.201/24")
}

// A metrics-source plugin claims a Hearth device its device links to by
// its link keys (the old Prometheus matching: address, node name, either
// case, short or full name); an integration that declares no
// metrics-source never does, whatever its devices link to.
func TestPluginMetricsClaims(t *testing.T) {
	st := newTestStore(t)
	addLabDevices(t, st)
	src := PluginMetricsSources{Plugins: newFakeMetricsPlugins(t, st)}
	for device, want := range map[string]string{
		"byip":    "192.168.2.131-9100", // by address: the IP links before the name
		"nas":     "nas.lan-9100",       // node name nas, device nas.home.arpa
		"worker":  "10.0.0.7-9100",      // node name k8s-worker-1.cluster.local
		"v6":      "fd00-5-9100",        // an IPv6 address, however written
		"pi":      "",                   // its name is taken by byip's address
		"laptop":  "",                   // loopback never links
		"toaster": "",                   // only Beszel's device links to it
	} {
		c, ok := src.claim(t.Context(), device)
		if c.device != want || ok != (want != "") {
			t.Errorf("claim(%s) = %+v, %v; want %q", device, c, ok, want)
		}
		if ok && (c.plugin != "prometheus" || c.instance != "lab") {
			t.Errorf("claim(%s) = %+v; want prometheus/lab", device, c)
		}
	}
	if _, ok := (PluginMetricsSources{}).claim(t.Context(), "byip"); ok {
		t.Error("the zero value claimed a device")
	}
}

// pi's own name links once no other device has its target's address.
func TestPluginMetricsClaimByName(t *testing.T) {
	st := newTestStore(t)
	addDevice(t, st, "pi", "raspberrypi", "127.0.0.1/8", "192.168.2.200/24")
	c, ok := PluginMetricsSources{Plugins: newFakeMetricsPlugins(t, st)}.claim(t.Context(), "pi")
	if !ok || c.device != "192.168.2.131-9100" {
		t.Errorf("claim(pi) = %+v, %v; want its node name's target", c, ok)
	}
}

// The listing claims come from is kept for a few seconds, and one read
// under a request that went away still links.
func TestPluginMetricsClaimsCache(t *testing.T) {
	st := newTestStore(t)
	addLabDevices(t, st)
	f := newFakeMetricsPlugins(t, st)
	src := PluginMetricsSources{Plugins: f, Claims: &PluginStatesCache{}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := src.claim(ctx, "byip"); !ok {
		t.Error("a claim read under a cancelled request linked nothing")
	}
	for range 5 {
		if _, ok := src.claim(t.Context(), "nas"); !ok {
			t.Error("nas unclaimed")
		}
	}
	if f.lists != 1 {
		t.Errorf("listed %d times; want once", f.lists)
	}
}

func TestDeviceMetricsFromPlugin(t *testing.T) {
	tests := []struct {
		name       string
		device     string
		path       string
		fail       bool
		wantSource string
		wantStatus string
		wantCharts []string
	}{
		{"plugin first", "byip", "", false, sourcePlugin, metricsOK, []string{"cpu", "memory", "disk"}},
		{"plugin names", "byip", "?names=memory,temperature", false, sourcePlugin, metricsOK, []string{"memory"}},
		{"builtin on request", "byip", "?source=builtin", false, sourceBuiltin, metricsOK, []string{"cpu", "memory"}},
		{"unclaimed falls back", "toaster", "", false, sourceBuiltin, metricsOK, []string{"cpu", "memory"}},
		{"plugin on request, unclaimed", "toaster", "?source=plugin", false, sourcePlugin, metricsNotConfigured, nil},
		{"plugin unreachable", "byip", "?range=6h", true, sourcePlugin, metricsUnreachable, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := newMetricsStore(t)
			var fake *fakeMetricsPlugins
			f := newAPIFixture(t, true, func(c *Config) {
				c.Metrics = ms
				fake = newFakeMetricsPlugins(t, c.Store)
				if tt.fail {
					fake.answer = func(string, string, plugins.MetricsQuery) (string, error) {
						return "", errors.New("cannot reach prometheus.lan:9090: connection refused")
					}
				}
				c.MetricsSources = PluginMetricsSources{Plugins: fake}
			})
			addLabDevices(t, f.st)
			for _, d := range []string{"byip", "toaster"} {
				if err := ms.Write(t.Context(), d, time.Now(), []metrics.Sample{{Name: "cpu", Value: 10}, {Name: "memory", Value: 40}}); err != nil {
					t.Fatal(err)
				}
			}
			cookie := sessionCookie(t, f.login(t, testPassword))
			resp := f.do(t, http.MethodGet, "/api/v1/devices/"+tt.device+"/metrics"+tt.path, "", cookie)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("HTTP status = %d: %s", resp.StatusCode, resp.body)
			}
			m := decode[MetricsJSON](t, resp)
			var keys []string
			for _, c := range m.Charts {
				keys = append(keys, c.Key)
			}
			if m.Source != tt.wantSource || m.Status != tt.wantStatus || !slices.Equal(keys, tt.wantCharts) {
				t.Fatalf("metrics = %+v; want source %s status %s charts %v", m, tt.wantSource, tt.wantStatus, tt.wantCharts)
			}
			if m.Status != metricsOK && m.Message == "" {
				t.Errorf("status %s has no message", m.Status)
			}
			if tt.fail && !strings.Contains(m.Message, "prometheus plugin: cannot reach") {
				t.Errorf("message %q", m.Message)
			}
			if m.Source == sourcePlugin && m.Status == metricsOK {
				if m.Plugin != "prometheus" || m.PluginInstance != "lab" || m.PluginDevice != "192.168.2.131-9100" || m.Target != "192.168.2.131:9100" {
					t.Errorf("source = %+v", m)
				}
				if m.End-m.Start != time.Hour.Milliseconds() {
					t.Errorf("start, end = %d, %d", m.Start, m.End)
				}
				if c := m.Charts[0]; tt.path == "" && (c.Name != "CPU" || len(c.Points) != 2 || c.Points[1] != [2]float64{1_700_000_030_000, 20.5}) {
					t.Errorf("cpu = %+v", c)
				}
				// One request for every chart, every 30 s over the hour.
				if got := fake.gotAsked(); len(got) != 1 || got[0] != "prometheus/lab device=192.168.2.131-9100 metric= step=30s query=" {
					t.Errorf("asked %q", got)
				}
			}
			if m.Charts == nil || !strings.Contains(string(resp.body), `"charts":[`) {
				t.Errorf("charts must be a JSON array: %s", resp.body)
			}
		})
	}
}

func TestAutomationMetricsFromPlugin(t *testing.T) {
	st := newTestStore(t)
	addLabDevices(t, st)
	ms := newMetricsStore(t)
	if err := ms.Write(t.Context(), "toaster", time.Now(), []metrics.Sample{{Name: "cpu", Value: 3}}); err != nil {
		t.Fatal(err)
	}
	fake := newFakeMetricsPlugins(t, st)
	fake.answer = func(_, _ string, q plugins.MetricsQuery) (string, error) {
		if q.Query != "" {
			return `{"series":[{"labels":{"instance":"a"},"points":[[1700000000000,1]]},{"labels":{"instance":"b"},"points":[[1700000000000,0]]}]}`, nil
		}
		return `{"target":"x","series":[{"metric":"cpu","points":[[1700000000000,93.5]]},{"metric":"memory","points":[]}]}`, nil
	}
	m := AutomationMetrics(st, PluginMetricsSources{Plugins: fake}, ms, nil)
	for _, ref := range []string{"byip", "pi-renamed", "PI-RENAMED"} {
		if v, err := m.DeviceMetric(t.Context(), ref, "cpu"); err != nil || v != 93.5 {
			t.Errorf("DeviceMetric(%s, cpu) = %v, %v; want 93.5 from the plugin", ref, v, err)
		}
	}
	if got := fake.gotAsked(); got[0] != "prometheus/lab device=192.168.2.131-9100 metric=cpu step= query=" {
		t.Errorf("asked %q; want the value now, of cpu alone", got[0])
	}
	if _, err := m.DeviceMetric(t.Context(), "byip", "memory"); !errors.Is(err, errNoValue) {
		t.Errorf("no memory value: err = %v, want errNoValue", err)
	}
	if v, err := m.DeviceMetric(t.Context(), "toaster", "cpu"); err != nil || v != 3 {
		t.Errorf("DeviceMetric(toaster) = %v, %v; want the built-in 3", v, err)
	}
	if _, err := m.DeviceMetric(t.Context(), "ghost", "cpu"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown device: err = %v, want ErrNotFound", err)
	}
	vs, err := m.Query(t.Context(), `up{job="pihole"}`)
	if err != nil || !slices.Equal(vs, []float64{1, 0}) {
		t.Errorf("Query = %v, %v; want [1 0]", vs, err)
	}
	if got := fake.gotAsked(); !strings.HasSuffix(got[len(got)-1], `query=up{job="pihole"}`) {
		t.Errorf("asked %q", got[len(got)-1])
	}

	// A query needs exactly one metrics-source instance.
	fake.running[0].Instances = append(fake.running[0].Instances, plugins.RunInstance{ID: "dc"})
	if _, err := m.Query(t.Context(), "up"); err == nil || !strings.Contains(err.Error(), "prometheus/dc, prometheus/lab") {
		t.Errorf("Query with two instances = %v", err)
	}
	none := AutomationMetrics(st, PluginMetricsSources{}, nil, nil)
	if _, err := none.Query(t.Context(), "up"); !errors.Is(err, errNoQuerySource) {
		t.Errorf("Query without a plugin = %v", err)
	}
	if _, err := none.DeviceMetric(t.Context(), "toaster", "cpu"); !errors.Is(err, errNoMetrics) {
		t.Errorf("DeviceMetric without metrics = %v", err)
	}
}
