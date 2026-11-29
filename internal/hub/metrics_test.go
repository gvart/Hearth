// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/store"
)

func addDevice(t *testing.T, st *store.Store, id, hostname string, ips ...string) {
	t.Helper()
	facts, err := json.Marshal(Facts{Hostname: hostname, Interfaces: []Interface{{Name: "eth0", IPs: ips}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.Devices().Upsert(t.Context(), store.Device{
		ID: id, Hostname: hostname, Facts: facts, FirstSeen: now, LastSeen: now, Status: store.StatusOnline,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMetricsStep(t *testing.T) {
	for window, want := range map[time.Duration]time.Duration{
		5 * time.Minute:     15 * time.Second,
		time.Hour:           30 * time.Second,
		24 * time.Hour:      12 * time.Minute,
		7 * 24 * time.Hour:  84 * time.Minute,
		100 * time.Minute:   50 * time.Second,
		61 * time.Minute:    30 * time.Second,
		2*time.Hour + 1e9:   time.Minute,
		15*time.Minute + 15: 15 * time.Second,
	} {
		if got := metricsStep(window); got != want {
			t.Errorf("metricsStep(%v) = %v, want %v", window, got, want)
		}
	}
}
