// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// pluginSourcesSchema is the schema version whose migration (00046) added
// plugin_installs and plugin_indexes (docs/design/plugin-ecosystem.md, P1).
const pluginSourcesSchema = 46

// PluginInstall is a hub plugin installed in the cluster: every master runs
// it.
type PluginInstall struct {
	Name string
	// Tier is official, community or custom: from the source, never from
	// the plugin.
	Tier string
	// Kind is index, repo or dropin; Source the index, the repo or the
	// drop-in directory it came from.
	Kind, Source string
	// Repo and RepoID pin a GitHub repo, Tag its release.
	Repo    string
	RepoID  int64
	Tag     string
	Version string
	// SHA256 pins the module or program; Digest a drop-in's manifest and
	// code files.
	SHA256, Digest string
	// Entry is JSON of what the plugin runs with (never an env), Settings
	// JSON of the operator's settings.
	Entry, Settings json.RawMessage
	// ModuleURL is where the module is downloaded from; Holder the hub
	// whose data dir holds it.
	ModuleURL, Holder string
	// Revoked is why an index revoked the module SHA256 pins (from
	// plugin_revocations, never from the row); empty if none did.
	Revoked     string
	InstalledAt time.Time
	InstalledBy string
}

// SetPluginInstall adds a plugin install, or replaces it.
type SetPluginInstall struct {
	Stamp
	Name        string `json:"name"`
	Tier        string `json:"tier"`
	Kind        string `json:"kind"`
	Source      string `json:"source"`
	Repo        string `json:"repo"`
	RepoID      int64  `json:"repo_id"`
	Tag         string `json:"tag"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	Digest      string `json:"digest"`
	Entry       string `json:"entry"`
	Settings    string `json:"settings"`
	ModuleURL   string `json:"module_url"`
	Holder      string `json:"holder"`
	InstalledAt int64  `json:"installed_at"`
	InstalledBy string `json:"installed_by"`
}

// Op implements Command.
func (SetPluginInstall) Op() string { return "set_plugin_install" }

func (SetPluginInstall) minSchema() int64 { return pluginSourcesSchema }

func (c SetPluginInstall) apply(ctx context.Context, w *writer) (Result, error) {
	old, err := w.get(ctx, "plugin_installs", c.Name)
	if err != nil {
		return Result{}, err
	}
	if old == nil {
		// A new install: an instance left of an earlier plugin of the
		// name is not its own.
		if err := dropPluginInstances(ctx, w, c.Name); err != nil {
			return Result{}, err
		}
	}
	return Result{}, w.put(ctx, "plugin_installs", row{
		"name": c.Name, "tier": c.Tier, "kind": c.Kind, "source": c.Source, "repo": c.Repo, "repo_id": c.RepoID,
		"tag": c.Tag, "version": c.Version, "sha256": c.SHA256, "digest": c.Digest, "entry": c.Entry,
		"settings": c.Settings, "module_url": c.ModuleURL, "holder": c.Holder,
		"installed_at": c.InstalledAt, "installed_by": c.InstalledBy,
	})
}

// RevokePluginInstall records that the module of SHA-256 SHA256 (plugin
// Name's) is revoked, for Reason, at At. The row is never deleted and its
// revocation never undone: every install pinning that module, now or
// later, is revoked, whatever write of the install comes after.
type RevokePluginInstall struct {
	Stamp
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Reason string `json:"reason"`
	At     int64  `json:"at"`
}

// Op implements Command.
func (RevokePluginInstall) Op() string { return "revoke_plugin_install" }

func (RevokePluginInstall) minSchema() int64 { return pluginSourcesSchema }

func (c RevokePluginInstall) apply(ctx context.Context, w *writer) (Result, error) {
	r, err := w.get(ctx, "plugin_revocations", c.SHA256)
	if err != nil || r != nil {
		return Result{}, err // revoked already
	}
	return Result{Count: 1}, w.put(ctx, "plugin_revocations", row{
		"sha256": c.SHA256, "name": c.Name, "reason": c.Reason, "revoked_at": c.At,
	})
}

// RemovePluginInstall deletes the install of a plugin, with its instances
// and their secrets. It fails with ErrNotFound if there is none.
type RemovePluginInstall struct {
	Stamp
	Name string `json:"name"`
}

// Op implements Command.
func (RemovePluginInstall) Op() string { return "remove_plugin_install" }

func (RemovePluginInstall) minSchema() int64 { return pluginSourcesSchema }

func (c RemovePluginInstall) apply(ctx context.Context, w *writer) (Result, error) {
	res, err := deleteRow(ctx, w, "plugin_installs", c.Name)
	if err != nil {
		return res, err
	}
	return res, dropPluginInstances(ctx, w, c.Name)
}

// PluginInstalls is the repository of the hub plugins installed.
type PluginInstalls struct{ s *Store }

// PluginInstalls returns the plugin installs repository.
func (s *Store) PluginInstalls() PluginInstalls { return PluginInstalls{s: s} }

func requirePluginSources(ctx context.Context, s *Store) error {
	v, err := schemaVersion(ctx, s.db)
	if err != nil {
		return err
	}
	if v < pluginSourcesSchema {
		return fmt.Errorf("%w: it needs %d, the database is at %d; upgrade every hub of the cluster first",
			ErrSchemaTooOld, pluginSourcesSchema, v)
	}
	return nil
}

// Set stores p, replacing the install of its name.
func (r PluginInstalls) Set(ctx context.Context, p PluginInstall) error {
	if p.Name == "" || p.Tier == "" || p.Kind == "" || p.Version == "" || p.SHA256 == "" || !json.Valid(p.Entry) {
		return errors.New("set plugin install: name, tier, kind, version, SHA-256 and a JSON entry are required")
	}
	settings := string(p.Settings)
	if settings == "" {
		settings = "{}"
	}
	if !json.Valid([]byte(settings)) {
		return errors.New("set plugin install: settings are not JSON")
	}
	if err := requirePluginSources(ctx, r.s); err != nil {
		return fmt.Errorf("set plugin install %s: %w", p.Name, err)
	}
	if _, err := r.s.apply(ctx, SetPluginInstall{
		Name: p.Name, Tier: p.Tier, Kind: p.Kind, Source: p.Source, Repo: p.Repo, RepoID: p.RepoID, Tag: p.Tag,
		Version: p.Version, SHA256: p.SHA256, Digest: p.Digest, Entry: string(p.Entry), Settings: settings,
		ModuleURL: p.ModuleURL, Holder: p.Holder,
		InstalledAt: toMillis(p.InstalledAt), InstalledBy: p.InstalledBy,
	}); err != nil {
		return fmt.Errorf("set plugin install %s: %w", p.Name, err)
	}
	return nil
}

// Revoke records that the module of SHA-256 sha256, plugin name's, is
// revoked for reason: for good.
func (r PluginInstalls) Revoke(ctx context.Context, name, sha256, reason string) error {
	if sha256 == "" {
		return errors.New("revoke plugin: a SHA-256 is required")
	}
	if err := requirePluginSources(ctx, r.s); err != nil {
		return fmt.Errorf("revoke plugin %s: %w", name, err)
	}
	if _, err := r.s.apply(ctx, RevokePluginInstall{Name: name, SHA256: sha256, Reason: reason, At: toMillis(time.Now())}); err != nil {
		return fmt.Errorf("revoke plugin %s: %w", name, err)
	}
	return nil
}

// Revocation is why the module of SHA-256 sha256 was revoked, if it was.
func (r PluginInstalls) Revocation(ctx context.Context, sha256 string) (string, bool, error) {
	ok, err := atSchema(ctx, r.s.db, pluginSourcesSchema)
	if err != nil || !ok {
		return "", false, err
	}
	var reason string
	err = r.s.db.QueryRowContext(ctx, `SELECT reason FROM plugin_revocations WHERE sha256 = ? AND _deleted = 0`, sha256).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read the revocation of %s: %w", sha256, err)
	}
	if reason == "" {
		reason = "revoked"
	}
	return reason, true, nil
}

// Remove deletes the install of plugin name, or fails with ErrNotFound.
func (r PluginInstalls) Remove(ctx context.Context, name string) error {
	if err := requirePluginSources(ctx, r.s); err != nil {
		return fmt.Errorf("remove plugin %s: %w", name, err)
	}
	if _, err := r.s.apply(ctx, RemovePluginInstall{Name: name}); err != nil {
		return fmt.Errorf("remove plugin %s: %w", name, err)
	}
	return nil
}

// Get returns the install of plugin name.
func (r PluginInstalls) Get(ctx context.Context, name string) (PluginInstall, bool, error) {
	list, err := r.list(ctx, "AND i.name = ?", name)
	if err != nil || len(list) == 0 {
		return PluginInstall{}, false, err
	}
	return list[0], true, nil
}

// List returns every install, by name. Before the schema that added them
// there are none.
func (r PluginInstalls) List(ctx context.Context) ([]PluginInstall, error) {
	return r.list(ctx, "")
}

func (r PluginInstalls) list(ctx context.Context, where string, args ...any) ([]PluginInstall, error) {
	ok, err := atSchema(ctx, r.s.db, pluginSourcesSchema)
	if err != nil {
		return nil, fmt.Errorf("list plugin installs: %w", err)
	}
	if !ok {
		return nil, nil
	}
	const cols = `SELECT i.name, i.tier, i.kind, i.source, i.repo, i.repo_id, i.tag, i.version, i.sha256, i.digest,
		i.entry, i.settings, i.module_url, i.holder,
		CASE WHEN r.sha256 IS NULL THEN '' WHEN r.reason = '' THEN 'revoked' ELSE r.reason END,
		i.installed_at, i.installed_by
		FROM plugin_installs i LEFT JOIN plugin_revocations r ON r.sha256 = i.sha256 AND r._deleted = 0
		WHERE i._deleted = 0 `
	rows, err := r.s.db.QueryContext(ctx, cols+where+` ORDER BY i.name`, args...)
	if err != nil {
		return nil, fmt.Errorf("list plugin installs: %w", err)
	}
	defer rows.Close()
	var out []PluginInstall
	for rows.Next() {
		var (
			p               PluginInstall
			entry, settings string
			ms              int64
		)
		if err := rows.Scan(&p.Name, &p.Tier, &p.Kind, &p.Source, &p.Repo, &p.RepoID, &p.Tag, &p.Version, &p.SHA256,
			&p.Digest, &entry, &settings, &p.ModuleURL, &p.Holder, &p.Revoked, &ms, &p.InstalledBy); err != nil {
			return nil, fmt.Errorf("list plugin installs: %w", err)
		}
		p.Entry, p.Settings, p.InstalledAt = json.RawMessage(entry), json.RawMessage(settings), fromMillis(ms)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list plugin installs: %w", err)
	}
	return out, nil
}

// PluginIndex is a plugin index the hub reads: one the admin added (Tier
// custom, with its Keys), or a built-in one, whose row only keeps the
// highest serial seen.
type PluginIndex struct {
	ID, URL, Tier string
	// Keys are the base64 Ed25519 public keys it must be signed with.
	Keys []string
	// Serial is the highest serial the hub accepted from it.
	Serial  int64
	AddedAt time.Time
	AddedBy string
	// Names are the plugins the index listed at Serial: kept for the
	// official index, whose names no other tier may take.
	Names []string
}

// PluginIndexID is the id of the index at url.
func PluginIndexID(url string) string { return naturalID("plugin_indexes", []byte(url)) }

// SetPluginIndex adds an index, or replaces it.
type SetPluginIndex struct {
	Stamp
	ID      string `json:"id"`
	URL     string `json:"url"`
	Tier    string `json:"tier"`
	Keys    string `json:"keys"`
	Serial  int64  `json:"serial"`
	AddedAt int64  `json:"added_at"`
	AddedBy string `json:"added_by"`
	Names   string `json:"names"`
}

// Op implements Command.
func (SetPluginIndex) Op() string { return "set_plugin_index" }

func (SetPluginIndex) minSchema() int64 { return pluginSourcesSchema }

func (c SetPluginIndex) apply(ctx context.Context, w *writer) (Result, error) {
	// A removed index's tombstone keeps its serial: added again, it
	// accepts no older copy than the cluster read before.
	old, err := w.getAny(ctx, "plugin_indexes", c.ID)
	if err != nil {
		return Result{}, err
	}
	serial := c.Serial
	if old != nil {
		if s, ok := old["serial"].(int64); ok && s > serial {
			serial = s
		}
	}
	names := c.Names
	if names == "" {
		names = "[]"
	}
	return Result{}, w.put(ctx, "plugin_indexes", row{
		"id": c.ID, "url": c.URL, "tier": c.Tier, "keys": c.Keys, "serial": serial,
		"added_at": c.AddedAt, "added_by": c.AddedBy, "names": names,
	})
}

// RemovePluginIndex deletes an index. It fails with ErrNotFound if there is
// none with ID.
type RemovePluginIndex struct {
	Stamp
	ID string `json:"id"`
}

// Op implements Command.
func (RemovePluginIndex) Op() string { return "remove_plugin_index" }

func (RemovePluginIndex) minSchema() int64 { return pluginSourcesSchema }

func (c RemovePluginIndex) apply(ctx context.Context, w *writer) (Result, error) {
	return deleteRow(ctx, w, "plugin_indexes", c.ID)
}

// PluginIndexes is the repository of the plugin indexes.
type PluginIndexes struct{ s *Store }

// PluginIndexes returns the plugin indexes repository.
func (s *Store) PluginIndexes() PluginIndexes { return PluginIndexes{s: s} }

// Set stores ix, its ID from its URL. Its serial never falls: a lower one
// than the row holds keeps the row's.
func (r PluginIndexes) Set(ctx context.Context, ix PluginIndex) error {
	if ix.URL == "" || ix.Tier == "" {
		return errors.New("set plugin index: url and tier are required")
	}
	keys, names := ix.Keys, ix.Names
	if keys == nil {
		keys = []string{}
	}
	if names == nil {
		names = []string{}
	}
	kb, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	nb, err := json.Marshal(names)
	if err != nil {
		return err
	}
	if err := requirePluginSources(ctx, r.s); err != nil {
		return fmt.Errorf("set plugin index: %w", err)
	}
	if _, err := r.s.apply(ctx, SetPluginIndex{
		ID: PluginIndexID(ix.URL), URL: ix.URL, Tier: ix.Tier, Keys: string(kb), Serial: ix.Serial,
		AddedAt: toMillis(ix.AddedAt), AddedBy: ix.AddedBy, Names: string(nb),
	}); err != nil {
		return fmt.Errorf("set plugin index: %w", err)
	}
	return nil
}

// RaiseSerial records serial as the highest seen of the index at url, of
// tier, with the names it lists, if it is higher than the one held. An
// index with no row yet gets one (a built-in index's).
func (r PluginIndexes) RaiseSerial(ctx context.Context, url, tier string, serial int64, names []string) error {
	ix, ok, err := r.Get(ctx, url)
	if err != nil {
		return err
	}
	held, err := r.HighestSerial(ctx, url)
	if err != nil {
		return err
	}
	if held >= serial {
		return nil
	}
	if !ok {
		ix = PluginIndex{URL: url, Tier: tier}
	}
	ix.Serial, ix.Names = serial, names
	return r.Set(ctx, ix)
}

// HighestSerial is the highest serial the cluster read of the index at url,
// removed or not; 0 if none.
func (r PluginIndexes) HighestSerial(ctx context.Context, url string) (int64, error) {
	ok, err := atSchema(ctx, r.s.db, pluginSourcesSchema)
	if err != nil || !ok {
		return 0, err
	}
	var serial int64
	err = r.s.db.QueryRowContext(ctx, `SELECT serial FROM plugin_indexes WHERE id = ?`, PluginIndexID(url)).Scan(&serial)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the serial of plugin index %s: %w", url, err)
	}
	return serial, nil
}

// Remove deletes the index at url, or fails with ErrNotFound.
func (r PluginIndexes) Remove(ctx context.Context, url string) error {
	if err := requirePluginSources(ctx, r.s); err != nil {
		return fmt.Errorf("remove plugin index: %w", err)
	}
	if _, err := r.s.apply(ctx, RemovePluginIndex{ID: PluginIndexID(url)}); err != nil {
		return fmt.Errorf("remove plugin index: %w", err)
	}
	return nil
}

// Get returns the index at url.
func (r PluginIndexes) Get(ctx context.Context, url string) (PluginIndex, bool, error) {
	list, err := r.list(ctx, "AND id = ?", PluginIndexID(url))
	if err != nil || len(list) == 0 {
		return PluginIndex{}, false, err
	}
	return list[0], true, nil
}

// List returns every index, by URL.
func (r PluginIndexes) List(ctx context.Context) ([]PluginIndex, error) { return r.list(ctx, "") }

func (r PluginIndexes) list(ctx context.Context, where string, args ...any) ([]PluginIndex, error) {
	ok, err := atSchema(ctx, r.s.db, pluginSourcesSchema)
	if err != nil {
		return nil, fmt.Errorf("list plugin indexes: %w", err)
	}
	if !ok {
		return nil, nil
	}
	const cols = `SELECT id, url, tier, keys, serial, added_at, added_by, names FROM plugin_indexes WHERE _deleted = 0 `
	rows, err := r.s.db.QueryContext(ctx, cols+where+` ORDER BY url`, args...)
	if err != nil {
		return nil, fmt.Errorf("list plugin indexes: %w", err)
	}
	defer rows.Close()
	var out []PluginIndex
	for rows.Next() {
		var (
			ix          PluginIndex
			keys, names string
			ms          int64
		)
		if err := rows.Scan(&ix.ID, &ix.URL, &ix.Tier, &keys, &ix.Serial, &ms, &ix.AddedBy, &names); err != nil {
			return nil, fmt.Errorf("list plugin indexes: %w", err)
		}
		if err := json.Unmarshal([]byte(keys), &ix.Keys); err != nil {
			return nil, fmt.Errorf("list plugin indexes: keys of %s: %w", ix.URL, err)
		}
		if err := json.Unmarshal([]byte(names), &ix.Names); err != nil {
			return nil, fmt.Errorf("list plugin indexes: names of %s: %w", ix.URL, err)
		}
		ix.AddedAt = fromMillis(ms)
		out = append(out, ix)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list plugin indexes: %w", err)
	}
	return out, nil
}
