// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// The migration to schema 53 drops the built-in ESPHome devices: the
// open that runs it names them once (the hub logs them), the next names
// none. Nothing sealed is read.
func TestDropESPHomeDevices(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hearth.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedESPHomeDevices(); len(got) != 0 {
		t.Errorf("a new database dropped %v", got)
	}
	p, err := s.newMigrator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 52); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, name string
		deleted  int
	}{{"f1", "kitchen", 0}, {"f2", "porch", 0}, {"f3", "gone", 1}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO esphome_devices (id, name, connection, created_at, _deleted) VALUES (?, ?, x'01', 1, ?)`,
			r.id, r.name, r.deleted); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedESPHomeDevices(); !slices.Equal(got, []string{"kitchen", "porch"}) {
		t.Errorf("dropped %v, want the two devices not deleted", got)
	}
	if got := s.DroppedOpenWrtRouters(); len(got) != 0 {
		t.Errorf("dropped OpenWrt routers %v, want none", got)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'esphome_devices'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the table is still there: %d, %v", n, err)
	}
	_ = s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedESPHomeDevices(); len(got) != 0 {
		t.Errorf("the next open dropped %v again", got)
	}
}
