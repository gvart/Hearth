// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" database/sql driver

	"github.com/gvart/hearth/internal/hlc"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store is the hub's SQLite-backed state. It is safe for concurrent use.
// Reads query the local database; writes go through the store's Applier.
type Store struct {
	db      *sql.DB
	path    string
	applier Applier
	// extra are migrations added with WithExtraMigration; maxSchema is the
	// newest schema version this store can migrate to.
	extra     []*goose.Migration
	maxSchema int64
	// droppedOpenWrt are the built-in OpenWrt routers the migration to
	// schema 49 dropped on this open (DroppedOpenWrtRouters).
	droppedOpenWrt []string
	// droppedOPNsense are the built-in OPNsense firewalls the migration to
	// schema 50 dropped (DroppedOPNsenseFirewalls).
	droppedOPNsense []string
	// droppedUniFi are the built-in UniFi controllers the migration to
	// schema 51 dropped (DroppedUniFiControllers).
	droppedUniFi []string
	// droppedESPHome are the built-in ESPHome devices the migration to
	// schema 53 dropped (DroppedESPHomeDevices).
	droppedESPHome []string
	// droppedProxmox are the built-in Proxmox VE servers the migration to
	// schema 52 dropped (DroppedProxmoxServers).
	droppedProxmox []string
	// droppedKube are the built-in Kubernetes clusters the migration to
	// schema 54 dropped (DroppedKubeClusters).
	droppedKube []string
	// clock stamps the writes this store accepts, as origin (see Stamp).
	clock  *hlc.Clock
	origin string
	// digest holds the bucket digests (WithDigest), nil without.
	digest *digest
	// shards reads the rows other members hold in a sharded cluster
	// (WithShards), nil on a hub that holds every row.
	shards Shards
	// ro is a read-only pool serving other members' reads (ReadLocal).
	ro *sql.DB
	// stmts caches the statements the writer builds (see stmtFor).
	stmts sync.Map
	// writeSchema caps the schema writes use (WithWriteSchema); nil uses
	// the database's.
	writeSchema func() int64
	// columns caches each table's columns in the local database, by table
	// name (see knownColumns).
	columns sync.Map
	// merged is told the rows each Merge took (ObserveMerges), nil when
	// no one asked.
	merged atomic.Pointer[func([]MergedRow)]
	// readHook, set by tests only, is told the table of every row a
	// command reads with the writer's get or query (see ReadsOf).
	readHook func(table string)
	// sealer seals and checks audit entries (SetAuditSealer), and chain is
	// this member's own audit chain (#387).
	sealer atomic.Pointer[sealerBox]
	chain  auditChain
}

// Open opens (creating if needed) the SQLite database at path with WAL,
// a busy timeout and foreign keys enabled, and applies all pending migrations.
// Without options, writes apply directly to the local database.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	// Pragmas go in the DSN so every pooled connection gets them.
	// _txlock=immediate takes the write lock at BEGIN, so concurrent writers
	// wait on busy_timeout instead of failing on a read-to-write lock upgrade.
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=secure_delete(1)" +
		"&_pragma=journal_size_limit(0)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	var cfg openConfig
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.clock == nil {
		cfg.clock = hlc.NewClock(nil)
	}
	if cfg.origin == "" {
		cfg.origin = randomOrigin()
	}
	s := &Store{db: db, path: path, extra: cfg.extra, maxSchema: SchemaVersion(), clock: cfg.clock, origin: cfg.origin}
	for _, m := range cfg.extra {
		s.maxSchema = max(s.maxSchema, m.Version)
	}
	if err := s.migrate(ctx, cfg.noUpgrade); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	if err := s.observeStored(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if cfg.digest || cfg.shards != nil {
		if err := s.openSharded(ctx, cfg); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("open sqlite %s: %w", path, err)
		}
	}
	s.writeSchema = cfg.writeSchema
	s.applier = ApplierFunc(s.ApplyLocal)
	if cfg.newApplier != nil {
		s.applier = cfg.newApplier(s)
	}
	return s, nil
}

// ErrSchemaMismatch means a database or snapshot is at a schema version
// newer than this binary supports.
var ErrSchemaMismatch = errors.New("schema version not supported by this binary")

// migrate brings the database to the newest schema. With noUpgrade, only a
// new database (schema version 0) is migrated; any other is left at its
// version, which must be one this binary supports (at most MaxSchemaVersion).
func (s *Store) migrate(ctx context.Context, noUpgrade bool) error {
	p, err := s.newMigrator()
	if err != nil {
		return err
	}
	if noUpgrade {
		v, err := p.GetDBVersion(ctx)
		if err != nil {
			return err
		}
		if v > s.maxSchema {
			return fmt.Errorf("%w: the database is at schema %d, this binary supports up to %d",
				ErrSchemaMismatch, v, s.maxSchema)
		}
		if v != 0 {
			return nil
		}
	}
	if s.droppedOpenWrt, err = legacyNames(ctx, s.db, "openwrt_routers"); err != nil {
		return err
	}
	if s.droppedOPNsense, err = legacyNames(ctx, s.db, "opnsense_firewalls"); err != nil {
		return err
	}
	if s.droppedUniFi, err = legacyNames(ctx, s.db, "unifi_controllers"); err != nil {
		return err
	}
	if s.droppedProxmox, err = legacyNames(ctx, s.db, "proxmox_servers"); err != nil {
		return err
	}
	if s.droppedESPHome, err = legacyNames(ctx, s.db, "esphome_devices"); err != nil {
		return err
	}
	if s.droppedKube, err = legacyNames(ctx, s.db, "kube_clusters"); err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// legacyNames are the names in the table of a built-in integration a
// migration drops (openwrt_routers, 00049; opnsense_firewalls, 00050;
// unifi_controllers, 00051; proxmox_servers, 00052; esphome_devices,
// 00053; kube_clusters, 00054): none once it ran.
// table must be one of droppedTables, whose fixed query reads them; no
// other name is read.
func legacyNames(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	query, ok := droppedTables[table]
	if !ok {
		return nil, fmt.Errorf("read the names of %q: not a dropped table", table)
	}
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n == 0 {
		return nil, err
	}
	// A table from before migration 00027 has no _deleted column (none of
	// its rows is a tombstone): read every row.
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = '_deleted'`, table).Scan(&n); err != nil {
		return nil, fmt.Errorf("read the %s to drop: %w", table, err)
	}
	if n == 0 {
		query = strings.Replace(query, " WHERE _deleted = 0", "", 1)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("read the %s to drop: %w", table, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("read the %s to drop: %w", table, err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// DroppedOpenWrtRouters are the names of the built-in OpenWrt routers this
// open dropped (migration 00049), for the hub to say once that they are to
// be added again as instances of the OpenWrt plugin.
func (s *Store) DroppedOpenWrtRouters() []string { return slices.Clone(s.droppedOpenWrt) }

// DroppedOPNsenseFirewalls are the names of the built-in OPNsense firewalls
// this open dropped (migration 00050), for the hub to say once that they
// are to be added again as instances of the OPNsense plugin.
func (s *Store) DroppedOPNsenseFirewalls() []string { return slices.Clone(s.droppedOPNsense) }

// DroppedUniFiControllers are the names of the built-in UniFi controllers
// this open dropped (migration 00051), for the hub to say once that they
// are to be added again as instances of the UniFi plugin.
func (s *Store) DroppedUniFiControllers() []string { return slices.Clone(s.droppedUniFi) }

// DroppedESPHomeDevices are the names of the built-in ESPHome devices this
// open dropped (migration 00053), for the hub to say once that they are to
// be added again as instances of the ESPHome plugin.
func (s *Store) DroppedESPHomeDevices() []string { return slices.Clone(s.droppedESPHome) }

// DroppedProxmoxServers are the names of the built-in Proxmox VE servers
// this open dropped (migration 00052), for the hub to say once that they
// are to be added again as instances of the Proxmox plugin.
func (s *Store) DroppedProxmoxServers() []string { return slices.Clone(s.droppedProxmox) }

// DroppedKubeClusters are the names of the built-in Kubernetes clusters
// this open dropped (migration 00054), for the hub to say once that they
// are to be added again as instances of the Kubernetes plugin.
func (s *Store) DroppedKubeClusters() []string { return slices.Clone(s.droppedKube) }

// SchemaVersion is the newest schema version of this binary: its newest
// embedded migration.
func SchemaVersion() int64 {
	names, _ := fs.Glob(migrations, "migrations/*.sql") // the pattern is valid
	var latest int64
	for _, n := range names {
		v, err := goose.NumericComponent(strings.TrimPrefix(n, "migrations/"))
		if err == nil && v > latest {
			latest = v
		}
	}
	return latest
}

// MaxSchemaVersion is the newest schema version this store can migrate to:
// SchemaVersion, or a newer migration added with WithExtraMigration.
func (s *Store) MaxSchemaVersion() int64 { return s.maxSchema }

// SchemaVersion returns the database's current schema (goose) version.
func (s *Store) SchemaVersion(ctx context.Context) (int64, error) {
	p, err := s.newMigrator()
	if err != nil {
		return 0, err
	}
	v, err := p.GetDBVersion(ctx)
	if err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	return v, nil
}

// apply routes a write through the store's Applier. From VersionedSchema it
// first stamps the command with this hub's clock, unless it carries a stamp
// already; below it, the command goes as it is, so a member whose binary
// predates stamps can still decode it.
func (s *Store) apply(ctx context.Context, cmd Command) (Result, error) {
	if stampOf(cmd) == (Stamp{}) {
		versioned, err := isVersioned(ctx, s.db)
		if err != nil {
			return Result{}, fmt.Errorf("apply %s: %w", cmd.Op(), err)
		}
		if versioned {
			cmd = withStamp(cmd, Stamp{HLC: s.clock.Now(), Origin: s.origin})
		}
	}
	res, err := s.applier.Apply(ctx, cmd)
	if err == nil {
		noteReach(ctx, res)
	}
	return res, err
}

// Close closes the database.
func (s *Store) Close() error {
	s.stmts.Range(func(_, st any) bool {
		_ = st.(*sql.Stmt).Close() //nolint:forcetypeassert // the cache holds statements only
		return true
	})
	if s.ro != nil {
		_ = s.ro.Close()
	}
	return s.db.Close()
}

func (s *Store) newMigrator() (*goose.Provider, error) {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, fmt.Errorf("migrations fs: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, s.db, sub,
		goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(s.extra...))
	if err != nil {
		return nil, fmt.Errorf("migrations provider: %w", err)
	}
	return p, nil
}

func toMillis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
