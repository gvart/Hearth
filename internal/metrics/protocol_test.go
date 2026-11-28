// SPDX-License-Identifier: AGPL-3.0-only

package metrics

import (
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func writeProtocol(t *testing.T, s *Store, device string, at time.Time, vals ...ProtocolValue) {
	t.Helper()
	if err := s.WriteProtocol(t.Context(), device, at, vals); err != nil {
		t.Fatal(err)
	}
}

func history(t *testing.T, s *Store, device, key string, limit int) []ProtocolSeries {
	t.Helper()
	h, err := s.ProtocolHistory(t.Context(), device, key, limit)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestProtocolHistory(t *testing.T) {
	clock := &fakeClock{t0}
	s := openTest(t, clock)
	for i, v := range []any{true, false, true} {
		at := t0.Add(time.Duration(i) * time.Minute)
		writeProtocol(t, s, "dev", at,
			ProtocolValue{ProtocolState, "relay", v},
			ProtocolValue{ProtocolTelemetry, "rssi", float64(-60 - i)})
	}
	writeProtocol(t, s, "dev", t0, ProtocolValue{ProtocolState, "mode", "eco"}, ProtocolValue{ProtocolState, "temp", nil})
	writeProtocol(t, s, "other", t0, ProtocolValue{ProtocolState, "relay", true})
	// The same millisecond again replaces the value.
	writeProtocol(t, s, "dev", t0.Add(2*time.Minute), ProtocolValue{ProtocolState, "relay", false})

	h := history(t, s, "dev", "", 10)
	got := fmt.Sprint(len(h))
	for _, se := range h {
		got += " " + se.Kind + "/" + se.Key + ":"
		for _, p := range se.Points {
			got += fmt.Sprintf(" %d=%s", p.T.Sub(t0)/time.Minute, p.V)
		}
	}
	want := "4 state/mode: 0=\"eco\" state/relay: 0=true 1=false 2=false state/temp: 0=null telemetry/rssi: 0=-60 1=-61 2=-62"
	if got != want {
		t.Errorf("history\n got %s\nwant %s", got, want)
	}

	// A key and a limit: the newest points, oldest first.
	h = history(t, s, "dev", "rssi", 2)
	if len(h) != 1 || len(h[0].Points) != 2 || string(h[0].Points[0].V) != "-61" || string(h[0].Points[1].V) != "-62" {
		t.Errorf("rssi, limit 2: %+v", h)
	}
	if h := history(t, s, "none", "", 10); h == nil || len(h) != 0 {
		t.Errorf("unknown device: %#v, want empty", h)
	}

	if err := s.DeleteProtocol(t.Context(), "dev"); err != nil {
		t.Fatal(err)
	}
	if h := history(t, s, "dev", "", 10); len(h) != 0 {
		t.Errorf("after delete: %+v", h)
	}
	if h := history(t, s, "other", "", 10); len(h) != 1 {
		t.Errorf("other device after delete: %+v", h)
	}
}

func TestProtocolHistoryBounds(t *testing.T) {
	clock := &fakeClock{t0}
	s := openTest(t, clock)

	// A device sending fast keeps its newest MaxProtocolPoints.
	for i := range MaxProtocolPoints + 20 {
		writeProtocol(t, s, "fast", t0.Add(time.Duration(i)*time.Second), ProtocolValue{ProtocolTelemetry, "v", float64(i)})
	}
	h := history(t, s, "fast", "", MaxProtocolPoints*2)
	if n := len(h[0].Points); n != MaxProtocolPoints {
		t.Fatalf("points kept: %d, want %d", n, MaxProtocolPoints)
	}
	if first := string(h[0].Points[0].V); first != "20" {
		t.Errorf("oldest kept: %s, want 20", first)
	}

	// A device inventing keys gets MaxProtocolSeries series; known ones
	// still record.
	for i := range MaxProtocolSeries + 10 {
		writeProtocol(t, s, "many", t0, ProtocolValue{ProtocolTelemetry, fmt.Sprintf("k%03d", i), 1.0})
	}
	writeProtocol(t, s, "many", t0.Add(time.Second), ProtocolValue{ProtocolTelemetry, "k000", 2.0})
	h = history(t, s, "many", "", 10)
	if len(h) != MaxProtocolSeries {
		t.Errorf("series kept: %d, want %d", len(h), MaxProtocolSeries)
	}
	if len(h[0].Points) != 2 {
		t.Errorf("known series after the cap: %d points, want 2", len(h[0].Points))
	}

	// Pruning drops what is older than ProtocolRetention.
	writeProtocol(t, s, "slow", t0, ProtocolValue{ProtocolState, "a", 1.0})
	writeProtocol(t, s, "slow", t0.Add(ProtocolRetention), ProtocolValue{ProtocolState, "a", 2.0})
	clock.t = t0.Add(ProtocolRetention + time.Second)
	if err := s.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	h = history(t, s, "slow", "", 10)
	if len(h) != 1 || len(h[0].Points) != 1 || string(h[0].Points[0].V) != "2" {
		t.Errorf("after prune: %+v", h)
	}
}

// A metrics database of schema 1, from an older hub, opens and gains the
// history table, keeping its samples and its user_version
// (TestSchemaVersionUnchanged).
func TestOpenSchemaOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schema, `PRAGMA user_version = 1`,
		`INSERT INTO samples (device_id, name, ts, value) VALUES ('pi', 'cpu', 1, 5)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	s, err := Open(t.Context(), path, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if n := count(t, s, "samples"); n != 1 {
		t.Errorf("samples: %d, want 1", n)
	}
	writeProtocol(t, s, "dev", t0, ProtocolValue{ProtocolState, "relay", true})
	if n := count(t, s, "protocol_history"); n != 1 {
		t.Errorf("protocol history rows: %d, want 1", n)
	}
}
