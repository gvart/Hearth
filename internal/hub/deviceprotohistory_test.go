// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/deviceproto"
	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// TestDeviceProtocolHistoryAPI: the values a device sends are recorded at
// each flush, served by GET /devices/{id}/history, and go with the device.
func TestDeviceProtocolHistoryAPI(t *testing.T) {
	ctx := t.Context()
	st := newTestStore(t)
	log := slog.New(slog.DiscardHandler)
	ms, err := metrics.Open(ctx, filepath.Join(t.TempDir(), "metrics.db"), nil, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	reg := NewRegistry(RegistryConfig{Store: st, Log: log})
	pol := policy.NewWithConfig(st.Audit(), st.Approvals(), policy.Config{})
	clock := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	// No Run: the test writes what p queued, with applyOps and flushValues.
	p := NewDeviceProtocol(DeviceProtocolConfig{
		Store: st, Registry: reg, Policy: pol, Log: log, History: ms,
		Now: func() time.Time { return clock },
	})
	bus := &fakeBus{p: p, up: true, ok: true, users: map[string]bool{"kitchen": true}}
	p.SetBus(bus)
	m, err := deviceproto.Parse("kitchen", deviceproto.KindAnnounce,
		[]byte(`{"v":1,"entities":[{"id":"t","kind":"sensor"},{"id":"relay","kind":"switch"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p.DeviceMessage(m)
	p.applyOps(ctx)
	id := store.ProtocolDeviceID("kitchen")
	for i, relay := range []bool{true, false} {
		clock = clock.Add(time.Duration(i) * time.Minute)
		p.DeviceMessage(deviceproto.Message{
			Device: "kitchen", Kind: deviceproto.KindState,
			Values: map[string]any{"t": 21.5 + float64(i), "relay": relay, "unannounced": 1.0},
		})
		p.DeviceMessage(deviceproto.Message{Device: "kitchen", Kind: deviceproto.KindTelemetry, Values: map[string]any{"rssi": -60.0}})
		p.flushValues(ctx)
	}
	now := time.Now()
	if err := st.Devices().Upsert(ctx, store.Device{ID: "agentdevice0000000000", Name: "pi", FirstSeen: now, LastSeen: now, Status: store.StatusOnline}); err != nil {
		t.Fatal(err)
	}

	a := newAPI(Config{Store: st, Policy: pol, Log: log, Registry: reg, DeviceProtocol: p, Metrics: ms})
	srv := httptest.NewServer(a.routes())
	t.Cleanup(srv.Close)
	if err := st.Admin().CreateSession(ctx, "h-session", time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f := &apiFixture{srv: srv, st: st}
	cookie := testCookie("h-session")
	path := "/api/v1/devices/" + id + "/history"
	get := func(q string) ProtocolHistoryJSON {
		t.Helper()
		r := f.do(t, http.MethodGet, path+q, "", cookie)
		var out ProtocolHistoryJSON
		if err := json.Unmarshal(r.body, &out); err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", q, r.StatusCode, r.body)
		}
		return out
	}

	if r := f.do(t, http.MethodGet, path, "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", r.StatusCode)
	}
	for _, tt := range []struct{ name, path string }{
		{"unknown device", "/api/v1/devices/0000000000000000/history"},
		{"enrolled device", "/api/v1/devices/agentdevice0000000000/history"},
	} {
		if r := f.do(t, http.MethodGet, tt.path, "", cookie); r.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d %s", tt.name, r.StatusCode, r.body)
		}
	}
	for _, q := range []string{"?limit=0", "?limit=501", "?limit=x"} {
		if r := f.do(t, http.MethodGet, path+q, "", cookie); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, r.StatusCode, r.body)
		}
	}

	h := get("")
	if h.MaxPoints != metrics.MaxProtocolPoints || h.Retention != int64(metrics.ProtocolRetention/time.Second) {
		t.Errorf("bounds: %d points, %d s", h.MaxPoints, h.Retention)
	}
	got, _ := json.Marshal(h.Series)
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC).UnixMilli()
	t1 := t0 + time.Minute.Milliseconds()
	want, _ := json.Marshal([]ProtocolSeriesJSON{
		{Kind: "state", Key: "relay", Points: [][2]any{{t0, true}, {t1, false}}},
		{Kind: "state", Key: "t", Points: [][2]any{{t0, 21.5}, {t1, 22.5}}},
		{Kind: "telemetry", Key: "rssi", Points: [][2]any{{t0, -60}, {t1, -60}}},
	})
	if string(got) != string(want) {
		t.Errorf("history\n got %s\nwant %s", got, want)
	}
	if h := get("?entity=t&limit=1"); len(h.Series) != 1 || h.Series[0].Key != "t" || len(h.Series[0].Points) != 1 {
		t.Errorf("entity t, limit 1: %+v", h.Series)
	}

	// Removed, the device's history goes: announced again, it starts anew.
	a.reauths.mark("h-session", a.now())
	if r := f.do(t, http.MethodDelete, "/api/v1/devices/"+id, "", cookie); r.StatusCode != http.StatusOK {
		t.Fatalf("remove: %d %s", r.StatusCode, r.body)
	}
	if h, err := ms.ProtocolHistory(ctx, id, "", 10); err != nil || len(h) != 0 {
		t.Errorf("history after removal: %+v, %v", h, err)
	}
}
