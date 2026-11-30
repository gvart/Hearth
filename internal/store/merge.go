// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/hlc"
)

// Merge merges mutations made on another member (see ApplyLocalMutations),
// in one transaction, last-writer-wins: a row takes a mutation only if its
// version is newer than the stored one, set-once columns keep their earliest
// value whatever the order, a tombstone is kept against older writes, and an
// audit entry is appended once, never changed. Merging the same mutations in
// any order, any number of times, leaves the same rows.
//
// Every version is first checked against this member's clock: a mutation
// stamped more than hlc.MaxSkew ahead of it refuses the whole batch with an
// error matching hlc.ErrSkew, before anything is written. Below
// VersionedSchema Merge fails with ErrSchemaTooOld.
func (s *Store) Merge(ctx context.Context, muts []Mutation) (err error) {
	muts = slices.DeleteFunc(slices.Clone(muts), func(m Mutation) bool {
		_, dropped := droppedTables[m.Table]
		return dropped
	})
	for _, m := range muts {
		if err := checkMutation(m); err != nil {
			return fmt.Errorf("merge: %w", err)
		}
	}
	for _, m := range muts {
		if _, err := s.clock.Update(m.HLC); err != nil {
			return fmt.Errorf("merge %s: %w", m.Table, err)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("merge: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if ok, err := isVersioned(ctx, tx); err != nil {
		return fmt.Errorf("merge: %w", err)
	} else if !ok {
		return fmt.Errorf("merge: %w: it needs %d", ErrSchemaTooOld, VersionedSchema)
	}
	dt := s.newDigestTx()
	var took []MergedRow
	// The caller may send muts to other members too: filter a copy.
	muts = slices.Clone(muts)
	for i := range muts {
		if muts[i].Row, err = s.knownColumns(ctx, tx, muts[i].Table, muts[i].Row); err != nil {
			return fmt.Errorf("merge %s: %w", muts[i].Table, err)
		}
	}
	for _, m := range muts {
		if m.Table == "sessions" {
			if m, err = s.finalSessionDelete(ctx, tx, m); err != nil {
				return fmt.Errorf("merge sessions: %w", err)
			}
		}
		err = dt.merge(ctx, tx, m, func() error {
			if m.Table == auditTable {
				return mergeAudit(ctx, tx, m)
			}
			ok, err := mergeRow(ctx, s, tx, m, true)
			if ok {
				took = append(took, MergedRow{Table: m.Table, Key: pkOf(tables[m.Table], m.Row), Deleted: m.Deleted})
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("merge %s: %w", m.Table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("merge: %w", err)
	}
	dt.commit()
	if fn := s.merged.Load(); fn != nil && len(took) > 0 {
		(*fn)(took)
	}
	return nil
}

// finalSessionDelete makes a session's deletion final (#384): a tombstone
// wins over a version of the session created no later than it (its
// created_at: the session's own, or, for one the deleting master did not
// hold, the time of the sign-out), whatever their HLCs. m is the version
// merged: turned into the tombstone, stamped past both versions so
// anti-entropy carries it, when it would revive a deleted session or when
// it is a tombstone older than the live session it ends.
func (s *Store) finalSessionDelete(ctx context.Context, tx *sql.Tx, m Mutation) (Mutation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT * FROM sessions WHERE hash = ?`, m.Row["hash"])
	if err != nil {
		return m, err
	}
	stored, err := scanRows(rows)
	if err != nil || len(stored) == 0 {
		return m, err
	}
	old := stored[0]
	oldHLC, _ := old.version()
	created := func(r map[string]any) int64 { c, _ := r["created_at"].(int64); return c }
	past := func() hlc.Timestamp { return max(s.clock.Now(), m.HLC+1, oldHLC+1) }
	switch {
	case old.deleted() && !m.Deleted && created(m.Row) <= created(old):
		// A deleted session's row, late: the tombstone stays, and wins.
		return Mutation{Table: "sessions", Row: old.data(), Deleted: true, HLC: past(), Origin: s.origin}, nil
	case !old.deleted() && m.Deleted && !m.newerThan(oldHLC, old) && created(old) <= created(m.Row):
		// A tombstone older than the session it ends: it ends it all the
		// same.
		return Mutation{Table: "sessions", Row: m.Row, Deleted: true, HLC: past(), Origin: s.origin}, nil
	}
	return m, nil
}

// newerThan reports whether m's version is newer than the stored row's,
// of HLC oldHLC.
func (m Mutation) newerThan(oldHLC hlc.Timestamp, old row) bool {
	_, origin := old.version()
	return m.HLC > oldHLC || (m.HLC == oldHLC && m.Origin > origin)
}

// MergedRow is a row a Merge took from another member: its table, primary
// key values in the table's key order, and whether it is a tombstone.
type MergedRow struct {
	Table   string
	Key     []any
	Deleted bool
}

// ObserveMerges has fn told, after each Merge commits, the rows it took:
// those newer than this member's own, so a row that comes back unchanged
// tells nothing. fn runs on the merging goroutine and must not block; nil
// stops it. Audit entries are not told.
func (s *Store) ObserveMerges(fn func([]MergedRow)) {
	if fn == nil {
		s.merged.Store(nil)
		return
	}
	s.merged.Store(&fn)
}

// knownColumns returns row without the columns table lacks in this
// member's database: a newer member's row carries the columns its newer
// schema added, at their defaults until every live member supports that
// schema (WithWriteSchema), and an older member leaves them out. The
// columns of each table are read once and cached; a migration clears the
// cache.
func (s *Store) knownColumns(ctx context.Context, tx *sql.Tx, table string, row map[string]any) (map[string]any, error) {
	cols, ok := s.columns.Load(table)
	if !ok {
		// table is a name of the store's own tables (checkMutation).
		rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return nil, err
		}
		known := map[string]bool{}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				return nil, err
			}
			known[name] = true
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		cols, _ = s.columns.LoadOrStore(table, known)
	}
	known := cols.(map[string]bool) //nolint:forcetypeassert // only maps are stored
	var out map[string]any
	for c := range row {
		if known[c] {
			continue
		}
		if out == nil {
			out = maps.Clone(row)
		}
		delete(out, c)
	}
	if out == nil {
		return row, nil
	}
	return out, nil
}

// checkMutation refuses a mutation no member makes.
func checkMutation(m Mutation) error {
	if m.Table == auditTable {
		if m.Deleted {
			return fmt.Errorf("%s: %w", auditTable, errAppendOnly)
		}
		return nil
	}
	spec, ok := tables[m.Table]
	if !ok {
		return fmt.Errorf("unknown table %q", m.Table)
	}
	if m.Deleted && !spec.deletable {
		return fmt.Errorf("%s: the table has no tombstones", m.Table)
	}
	for c := range m.Row {
		if c == colHLC || c == colOrigin || c == colDeleted || c == colSeq {
			return fmt.Errorf("%s: version column %s in the row", m.Table, c)
		}
	}
	return nil
}

// GCTombstones drops the tombstones older than TombstoneTTL at now, and
// returns how many. It writes the local database only: a tombstone is a
// member's own memory of a delete, and no read sees it. The hub calls it
// periodically.
func (s *Store) GCTombstones(ctx context.Context, now time.Time) (int, error) {
	v, err := schemaVersion(ctx, s.db)
	if err != nil || v < VersionedSchema {
		return 0, err
	}
	cutoff := int64(hlc.New(now.Add(-TombstoneTTL))) //nolint:gosec // an HLC fits in 63 bits
	if s.digest != nil {
		return s.gcTombstonesDigested(ctx, cutoff)
	}
	n := 0
	for _, table := range slices.Sorted(maps.Keys(tables)) {
		if !tables[table].deletable || !tables[table].existsAt(v) {
			continue
		}
		// table is a key of the tables spec.
		res, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE _deleted = 1 AND _hlc < ?`, cutoff) //nolint:gosec // see above
		if err != nil {
			return n, fmt.Errorf("gc tombstones of %s: %w", table, err)
		}
		k, err := res.RowsAffected()
		if err != nil {
			return n, fmt.Errorf("gc tombstones of %s: %w", table, err)
		}
		n += int(k)
	}
	return n, nil
}

// observeStored moves the clock past every version stored, so a hub whose
// wall clock went back (a Pi without an RTC) still stamps writes that
// supersede its own earlier ones.
func (s *Store) observeStored(ctx context.Context) error {
	v, err := schemaVersion(ctx, s.db)
	if err != nil || v < VersionedSchema {
		return err
	}
	for _, table := range append(slices.Sorted(maps.Keys(tables)), auditTable) {
		if spec, ok := tables[table]; ok && !spec.existsAt(v) {
			continue
		}
		var h int64
		// table is a key of the tables spec.
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(_hlc), 0) FROM `+table).Scan(&h); err != nil {
			return fmt.Errorf("read versions of %s: %w", table, err)
		}
		s.clock.Observe(hlc.Timestamp(h)) //nolint:gosec // _hlc is never negative
	}
	return nil
}

// randomOrigin is the member id of a store opened without WithOrigin.
func randomOrigin() string { return rand.Text()[:16] }
