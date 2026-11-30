// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// The migration to schema 51 drops the built-in UniFi controllers: the
// open that runs it names them once (the hub logs them), the next names
// none. Nothing sealed is read.
func TestDropUniFiControllers(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hearth.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedUniFiControllers(); len(got) != 0 {
		t.Errorf("a new database dropped %v", got)
	}
	p, err := s.newMigrator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 50); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, name string
		deleted  int
	}{{"f1", "edge", 0}, {"f2", "branch", 0}, {"f3", "gone", 1}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO unifi_controllers (id, name, connection, created_at, _deleted) VALUES (?, ?, x'01', 1, ?)`,
			r.id, r.name, r.deleted); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedUniFiControllers(); !slices.Equal(got, []string{"branch", "edge"}) {
		t.Errorf("dropped %v, want the two controllers not deleted", got)
	}
	if got := s.DroppedOpenWrtRouters(); len(got) != 0 {
		t.Errorf("dropped OpenWrt routers %v, want none", got)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'unifi_controllers'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the table is still there: %d, %v", n, err)
	}
	_ = s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedUniFiControllers(); len(got) != 0 {
		t.Errorf("the next open dropped %v again", got)
	}
}

// A member still on an older binary may send rows of the dropped controllers
// while the cluster upgrades: they are left out, and the rest of the batch
// merges.
func TestMergeLeavesOutDroppedControllers(t *testing.T) {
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
		Table: "unifi_controllers", HLC: a.clock.Now(), Origin: "a",
		Row: map[string]any{"id": "f1", "name": "edge", "connection": []byte{1}, "created_at": int64(1)},
	}
	if err := b.Merge(ctx, append([]Mutation{old}, ms...)); err != nil {
		t.Fatalf("merge with a dropped table's row: %v", err)
	}
	if _, err := b.Devices().Get(ctx, "pi"); err != nil {
		t.Fatalf("the rest of the batch: %v", err)
	}
}

// legacyNames reads only a table droppedTables lists: no other name ever
// reaches its query.
func TestLegacyNamesOnlyDroppedTables(t *testing.T) {
	s := openTestWith(t)
	for _, table := range []string{"devices", "plugin_secrets", `unifi_controllers"; DROP TABLE devices; --`, ""} {
		if _, err := legacyNames(t.Context(), s.db, table); err == nil {
			t.Errorf("legacyNames(%q) read it", table)
		}
	}
	if got, err := legacyNames(t.Context(), s.db, "unifi_controllers"); err != nil || len(got) != 0 {
		t.Errorf("legacyNames of a dropped table = %v, %v; want none, gone", got, err)
	}
}

// A database from before migration 00027 has no _deleted column: Open
// migrates it all the way, and a dropped table without the column (as one
// from before 00027 would be) has every row read, none refused.
func TestLegacyNamesBeforeVersionedRows(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hearth.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.newMigrator()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 26); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE unifi_controllers (id TEXT PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO unifi_controllers (id, name) VALUES ('f1', 'edge'), ('f2', 'branch')`); err != nil {
		t.Fatal(err)
	}
	if got, err := legacyNames(ctx, s.db, "unifi_controllers"); err != nil || !slices.Equal(got, []string{"branch", "edge"}) {
		t.Errorf("legacyNames before 00027 = %v, %v; want both names", got, err)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TABLE unifi_controllers`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("open a database at schema 26: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedUniFiControllers(); len(got) != 0 {
		t.Errorf("dropped %v, want none", got)
	}
}
