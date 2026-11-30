// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// The migration to schema 51 drops the built-in Proxmox VE servers: the
// open that runs it names them once (the hub logs them), the next names
// none. Nothing sealed is read.
func TestDropProxmoxServers(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hearth.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedProxmoxServers(); len(got) != 0 {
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
	}{{"p1", "rack", 0}, {"p2", "attic", 0}, {"p3", "gone", 1}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO proxmox_servers (id, name, connection, created_at, _deleted) VALUES (?, ?, x'01', 1, ?)`,
			r.id, r.name, r.deleted); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DroppedProxmoxServers(); !slices.Equal(got, []string{"attic", "rack"}) {
		t.Errorf("dropped %v, want the two servers not deleted", got)
	}
	if got := s.DroppedOPNsenseFirewalls(); len(got) != 0 {
		t.Errorf("dropped OPNsense firewalls %v, want none", got)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'proxmox_servers'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the table is still there: %d, %v", n, err)
	}
	_ = s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedProxmoxServers(); len(got) != 0 {
		t.Errorf("the next open dropped %v again", got)
	}
}

// A database from before schema 27 has servers with no tombstone column:
// every one is named, and the upgrade runs.
func TestDropProxmoxServersFromBeforeTombstones(t *testing.T) {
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
	if _, err := s.db.ExecContext(ctx, `INSERT INTO proxmox_servers (id, name, connection, created_at) VALUES ('p1', 'rack', x'01', 1)`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.DroppedProxmoxServers(); !slices.Equal(got, []string{"rack"}) {
		t.Errorf("dropped %v", got)
	}
}

// Only a table a migration drops is read: the name goes into the query.
func TestLegacyNamesOnlyOfDroppedTables(t *testing.T) {
	s := openTest(t)
	for _, table := range []string{"devices", "plugin_secrets", "x; DROP TABLE devices"} {
		if _, err := legacyNames(t.Context(), s.db, table); err == nil {
			t.Errorf("legacyNames(%q) read it", table)
		}
	}
}

// A member still on an older binary may send rows of the dropped servers
// while the cluster upgrades: they are left out, and the rest of the batch
// merges.
func TestMergeLeavesOutDroppedServers(t *testing.T) {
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
		Table: "proxmox_servers", HLC: a.clock.Now(), Origin: "a",
		Row: map[string]any{"id": "p1", "name": "rack", "connection": []byte{1}, "created_at": int64(1)},
	}
	if err := b.Merge(ctx, append([]Mutation{old}, ms...)); err != nil {
		t.Fatalf("merge with a dropped table's row: %v", err)
	}
	if _, err := b.Devices().Get(ctx, "pi"); err != nil {
		t.Fatalf("the rest of the batch: %v", err)
	}
}
