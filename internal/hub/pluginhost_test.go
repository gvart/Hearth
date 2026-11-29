// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/store"
)

// devices.list gives a device's name, addresses and online state: never its
// labels or the rest of its facts.
func TestPluginDevicesAllowlist(t *testing.T) {
	st := newTestStore(t)
	facts := `{"interfaces":[{"mac":"BC:24:11:0A:0B:0C","ips":["10.0.0.5/24","127.0.0.1/8"]}],"kernel":"6.1","token":"tk_secret"}`
	if err := st.Devices().Upsert(t.Context(), store.Device{
		ID: "d1", Name: "pi", Hostname: "pi.lan", OS: "linux", Arch: "arm64", Status: store.StatusOnline,
		Facts: json.RawMessage(facts), Labels: map[string]string{"serial": "SN-SECRET-LABEL"},
		FirstSeen: time.Now(), LastSeen: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	devs, err := PluginDevices{Devices: st.Devices()}.HostDevices(t.Context())
	if err != nil || len(devs) != 1 {
		t.Fatalf("HostDevices = %+v, %v", devs, err)
	}
	b, _ := json.Marshal(devs[0])
	for _, leak := range []string{"SN-SECRET-LABEL", "tk_secret", "kernel", "127.0.0.1"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("devices.list gives %q: %s", leak, b)
		}
	}
	if d := devs[0]; !d.Online || d.Name != "pi" || len(d.Addresses) != 1 || d.Addresses[0] != "10.0.0.5" ||
		len(d.MACs) != 1 || d.MACs[0] != "bc:24:11:0a:0b:0c" {
		t.Errorf("device = %s", b)
	}
}

// metrics.put's samples are kept as of the plugin's device, never a Hearth
// device's.
func TestPluginMetrics(t *testing.T) {
	ms, err := metrics.Open(t.Context(), filepath.Join(t.TempDir(), "m.db"), nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	at := time.Now().Truncate(time.Second)
	if err := (PluginMetrics{Store: ms}).PutPluginSamples(t.Context(), "pve", at, []plugins.MetricSample{
		{Device: "vm1", Metric: "cpu", Value: 0.5}, {Device: "d1", Metric: "cpu", Value: 0.7},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := ms.Query(t.Context(), "plugin/pve/vm1", nil, at.Add(-time.Minute), at.Add(time.Minute), time.Minute)
	if err != nil || len(got["cpu"]) != 1 {
		t.Errorf("plugin/pve/vm1 = %v, %v", got, err)
	}
	if got, _ := ms.Query(t.Context(), "d1", nil, at.Add(-time.Minute), at.Add(time.Minute), time.Minute); len(got) != 0 {
		t.Errorf("a plugin sample written as Hearth device d1's: %v", got)
	}
}
