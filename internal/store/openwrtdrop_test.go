// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// The migration to schema 49 drops the built-in OpenWrt routers: the open
// that runs it names them once (the hub logs them), the next names none.
func TestDropOpenWrtRouters(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hearth.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedOpenWrtRouters(); len(got) != 0 {
		t.Errorf("a new database dropped %v", got)
	}
	p, err := s.newMigrator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 48); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, name string
		deleted  int
	}{{"o1", "gateway", 0}, {"o2", "attic", 0}, {"o3", "gone", 1}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO openwrt_routers (id, name, connection, created_at, _deleted) VALUES (?, ?, x'01', 1, ?)`,
			r.id, r.name, r.deleted); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedOpenWrtRouters(); !slices.Equal(got, []string{"attic", "gateway"}) {
		t.Errorf("dropped %v, want the two routers not deleted", got)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'openwrt_routers'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the table is still there: %d, %v", n, err)
	}
	_ = s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedOpenWrtRouters(); len(got) != 0 {
		t.Errorf("the next open dropped %v again", got)
	}
}

// A member still on an older binary may send rows of the dropped table
// while the cluster upgrades: they are left out, and the rest of the batch
// merges.
func TestMergeLeavesOutDroppedTables(t *testing.T) {
	ctx := t.Context()
	a := openTestWith(t, WithDigest(), WithOrigin("a"))
	b := openTestWith(t, WithDigest(), WithOrigin("b"))
	_, ms, err := a.ApplyLocalMutations(ctx, withStamp(UpsertDevice{
		ID: "pi", Name: "pi", Facts: `{}`, Labels: `{}`, FirstSeen: 1, LastSeen: 1, Status: StatusOnline,
	}, Stamp{HLC: a.clock.Now(), Origin: "a"}))
	if err != nil {
		t.Fatal(err)
	}
	old := Mutation{
		Table: "openwrt_routers", HLC: a.clock.Now(), Origin: "a",
		Row: map[string]any{"id": "o1", "name": "gateway", "connection": []byte{1}, "created_at": int64(1)},
	}
	if err := b.Merge(ctx, append([]Mutation{old}, ms...)); err != nil {
		t.Fatalf("merge with a dropped table's row: %v", err)
	}
	if _, err := b.Devices().Get(ctx, "pi"); err != nil {
		t.Fatalf("the rest of the batch: %v", err)
	}
}
