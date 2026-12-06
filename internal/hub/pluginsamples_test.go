// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// A plugin device's samples are charted from the hub's metrics store: the
// names Hearth knows with their units, any other as the plugin named it;
// another device's, or a Hearth device's of the same id, never.
func TestPluginDeviceMetrics(t *testing.T) {
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	e.Permissions.Metrics = "write"
	reg.publish(e)
	ms := newMetricsStore(t)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()), func(c *Config) { c.Metrics = ms })
	f.api.argon = testArgon
	c := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), c); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	now := time.Now()
	sink := PluginMetrics{Store: ms}
	for i := range 3 {
		if err := sink.PutPluginSamples(t.Context(), "lamp", now.Add(-time.Duration(i)*time.Minute), []plugins.MetricSample{
			{Device: "vm1", Metric: "cpu", Value: 10},
			{Device: "vm1", Metric: "watts", Value: 4.5},
			{Device: "vm2", Metric: "cpu", Value: 90},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A Hearth device called vm1: not the plugin's.
	if err := ms.Write(t.Context(), "vm1", now, []metrics.Sample{{Name: "memory", Value: 1}}); err != nil {
		t.Fatal(err)
	}

	got := decode[MetricsJSON](t, f.do(t, http.MethodGet, "/api/v1/plugins/lamp/devices/vm1/metrics?range=1h", "", c))
	keys := make([]string, 0, len(got.Charts))
	for _, ch := range got.Charts {
		keys = append(keys, ch.Key)
	}
	if got.Status != metricsOK || got.Source != sourcePlugin || got.Plugin != "lamp" || got.PluginDevice != "vm1" ||
		!slices.Equal(keys, []string{"cpu", "watts"}) || got.Start == 0 {
		t.Fatalf("metrics = %+v", got)
	}
	if got.Charts[0].Name != "CPU" || got.Charts[0].Unit != "percent" || got.Charts[1].Name != "watts" || got.Charts[1].Unit != "" {
		t.Fatalf("charts = %+v", got.Charts)
	}
	for _, p := range got.Charts[0].Points {
		if p[1] != 10 {
			t.Fatalf("vm1 cpu point %v: another device's sample", p)
		}
	}

	for _, tt := range []struct {
		name, path string
		code       int
		status     string
	}{
		{"no samples", "/api/v1/plugins/lamp/devices/vm9/metrics", http.StatusOK, metricsNoData},
		{"not installed", "/api/v1/plugins/nope/devices/vm1/metrics", http.StatusNotFound, ""},
		{"bad device id", "/api/v1/plugins/lamp/devices/..%2Fx/metrics", http.StatusBadRequest, ""},
		{"bad range", "/api/v1/plugins/lamp/devices/vm1/metrics?range=1s", http.StatusBadRequest, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := f.do(t, http.MethodGet, tt.path, "", c)
			if resp.StatusCode != tt.code {
				t.Fatalf("%s = %d %s", tt.path, resp.StatusCode, resp.body)
			}
			if tt.status != "" {
				if m := decode[MetricsJSON](t, resp); m.Status != tt.status || len(m.Charts) != 0 {
					t.Fatalf("metrics = %+v", m)
				}
			}
		})
	}
}

// A hub that keeps no metrics says so, rather than failing.
func TestPluginDeviceMetricsNotConfigured(t *testing.T) {
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	reg.publish(e)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	c := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), c); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	if m := decode[MetricsJSON](t, f.do(t, http.MethodGet, "/api/v1/plugins/lamp/devices/vm1/metrics", "", c)); m.Status != metricsNotConfigured {
		t.Fatalf("metrics = %+v", m)
	}
}
