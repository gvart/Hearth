// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// pluginInstancesSchema is the schema version whose migration (00047) added
// plugin_instances and plugin_secrets (docs/design/plugin-ecosystem.md §3).
const pluginInstancesSchema = 47

// SealedPluginSecrets holds the secret fields of plugin instances, one row
// each.
const SealedPluginSecrets = "plugin_secrets"

// PluginInstanceID is the id of instance of plugin, and PluginSecretID the
// id of its secret field: the associated data its seal binds.
func PluginInstanceID(plugin, instance string) string { return plugin + "/" + instance }

// PluginSecretID is the id of the secret field of instance of plugin.
func PluginSecretID(plugin, instance, field string) string {
	return PluginInstanceID(plugin, instance) + "/" + field
}

// PluginInstance is one configured connection of a hub plugin.
type PluginInstance struct {
	Plugin, Instance string
	// Settings are its plain settings, a JSON object: never a secret.
	Settings json.RawMessage
	// Hosts are the host:port its settings grant.
	Hosts []string
	// Secrets are the names of its secret fields that are set.
	Secrets              []string
	CreatedAt, UpdatedAt time.Time
	CreatedBy, UpdatedBy string
}

// PluginSecret is one sealed secret field of an instance.
type PluginSecret struct {
	Field  string `json:"field"`
	Sealed []byte `json:"sealed"`
}

// SetPluginInstance writes an instance and its secrets, all or none. It
// fails with ErrNotFound unless Plugin is installed. With Create it fails
// with ErrExists if the instance exists, and drops any secret left of an
// earlier one; without, with ErrNotFound unless it does. Secrets are set,
// or replaced; DropSecrets are deleted.
type SetPluginInstance struct {
	Stamp
	Plugin      string         `json:"plugin"`
	Instance    string         `json:"instance"`
	Create      bool           `json:"create"`
	Settings    string         `json:"settings"`
	Hosts       string         `json:"hosts"`
	Secrets     []PluginSecret `json:"secrets,omitempty"`
	DropSecrets []string       `json:"drop_secrets,omitempty"`
	At          int64          `json:"at"`
	By          string         `json:"by"`
}

// Op implements Command.
func (SetPluginInstance) Op() string { return "set_plugin_instance" }

func (SetPluginInstance) minSchema() int64 { return pluginInstancesSchema }

func (c SetPluginInstance) apply(ctx context.Context, w *writer) (Result, error) {
	id := PluginInstanceID(c.Plugin, c.Instance)
	// An instance of a plugin not installed would be reached by no one, and
	// inherited by the next install of its name.
	if in, err := w.get(ctx, "plugin_installs", c.Plugin); err != nil {
		return Result{}, err
	} else if in == nil {
		return Result{}, fmt.Errorf("plugin %s: %w", c.Plugin, ErrNotFound)
	}
	old, err := w.get(ctx, "plugin_instances", id)
	if err != nil {
		return Result{}, err
	}
	r := row{
		"id": id, "plugin": c.Plugin, "instance": c.Instance, "settings": c.Settings, "hosts": c.Hosts,
		"created_at": c.At, "created_by": c.By, "updated_at": c.At, "updated_by": c.By,
	}
	switch {
	case c.Create && old != nil:
		return Result{}, fmt.Errorf("plugin instance %s: %w", id, ErrExists)
	case !c.Create && old == nil:
		return Result{}, fmt.Errorf("plugin instance %s: %w", id, ErrNotFound)
	case old != nil:
		r["created_at"], r["created_by"] = old["created_at"], old["created_by"]
	}
	if err := w.put(ctx, "plugin_instances", r); err != nil {
		return Result{}, err
	}
	if c.Create {
		// A new instance starts with no secret but its own.
		if err := dropPluginRows(ctx, w, SealedPluginSecrets, `plugin = ? AND instance = ?`, c.Plugin, c.Instance); err != nil {
			return Result{}, err
		}
	}
	for _, s := range c.Secrets {
		if err := w.put(ctx, SealedPluginSecrets, row{
			"id": PluginSecretID(c.Plugin, c.Instance, s.Field), "plugin": c.Plugin, "instance": c.Instance,
			"field": s.Field, "sealed": s.Sealed, "updated_at": c.At,
		}); err != nil {
			return Result{}, err
		}
	}
	for _, f := range c.DropSecrets {
		if _, err := deleteRow(ctx, w, SealedPluginSecrets, PluginSecretID(c.Plugin, c.Instance, f)); err != nil &&
			!errors.Is(err, ErrNotFound) {
			return Result{}, err
		}
	}
	return Result{Count: 1}, nil
}

// RemovePluginInstances deletes instance Instance of Plugin, or every
// instance of it when Instance is empty, with their secrets. Removing an
// instance that does not exist fails with ErrNotFound; removing every
// instance of a plugin that has none does not.
type RemovePluginInstances struct {
	Stamp
	Plugin   string `json:"plugin"`
	Instance string `json:"instance,omitempty"`
}

// Op implements Command.
func (RemovePluginInstances) Op() string { return "remove_plugin_instances" }

func (RemovePluginInstances) minSchema() int64 { return pluginInstancesSchema }

func (c RemovePluginInstances) apply(ctx context.Context, w *writer) (Result, error) {
	where, args := `plugin = ?`, []any{c.Plugin}
	if c.Instance != "" {
		where, args = `plugin = ? AND instance = ?`, []any{c.Plugin, c.Instance}
	}
	insts, err := w.query(ctx, "plugin_instances", where, "", args...)
	if err != nil {
		return Result{}, err
	}
	if c.Instance != "" && len(insts) == 0 {
		return Result{}, fmt.Errorf("plugin instance %s: %w", PluginInstanceID(c.Plugin, c.Instance), ErrNotFound)
	}
	if err := dropPluginRows(ctx, w, SealedPluginSecrets, where, args...); err != nil {
		return Result{}, err
	}
	// Its keys go with it: a new instance or install of its name starts with
	// none.
	if err := dropPluginKV(ctx, w, where, args...); err != nil {
		return Result{}, err
	}
	for _, r := range insts {
		if err := w.delete(ctx, "plugin_instances", r); err != nil {
			return Result{}, err
		}
	}
	return Result{Count: len(insts)}, nil
}

// dropPluginRows deletes the rows of table that where matches.
func dropPluginRows(ctx context.Context, w *writer, table, where string, args ...any) error {
	rows, err := w.query(ctx, table, where, "", args...)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := w.delete(ctx, table, r); err != nil {
			return err
		}
	}
	return nil
}

// dropPluginInstances deletes every instance of plugin, and its secrets:
// with its install, or before a new install of its name, which takes none
// of an earlier one's.
func dropPluginInstances(ctx context.Context, w *writer, plugin string) error {
	if w.schema < pluginInstancesSchema {
		return nil
	}
	_, err := RemovePluginInstances{Plugin: plugin}.apply(ctx, w)
	return err
}

// PluginInstances is the repository of the instances of hub plugins.
type PluginInstances struct{ s *Store }

// PluginInstances returns the plugin instances repository.
func (s *Store) PluginInstances() PluginInstances { return PluginInstances{s: s} }

func requirePluginInstances(ctx context.Context, s *Store) error {
	v, err := schemaVersion(ctx, s.db)
	if err != nil {
		return err
	}
	if v < pluginInstancesSchema {
		return fmt.Errorf("%w: it needs %d, the database is at %d; upgrade every hub of the cluster first",
			ErrSchemaTooOld, pluginInstancesSchema, v)
	}
	return nil
}

// Set writes p and its secrets, sealed already: create it, or replace an
// existing one. Secrets not named, and not dropped, stay as they are.
func (r PluginInstances) Set(ctx context.Context, p PluginInstance, create bool, secrets []PluginSecret, drop []string) error {
	if p.Plugin == "" || p.Instance == "" || !json.Valid(p.Settings) {
		return errors.New("set plugin instance: plugin, instance and JSON settings are required")
	}
	hosts, err := json.Marshal(nonNilStrings(p.Hosts))
	if err != nil {
		return err
	}
	for _, s := range secrets {
		if s.Field == "" || len(s.Sealed) == 0 {
			return errors.New("set plugin instance: a secret needs its field and its sealed value")
		}
	}
	if err := requirePluginInstances(ctx, r.s); err != nil {
		return fmt.Errorf("set plugin instance %s/%s: %w", p.Plugin, p.Instance, err)
	}
	at, by := p.UpdatedAt, p.UpdatedBy
	if _, err := r.s.apply(ctx, SetPluginInstance{
		Plugin: p.Plugin, Instance: p.Instance, Create: create, Settings: string(p.Settings), Hosts: string(hosts),
		Secrets: secrets, DropSecrets: drop, At: toMillis(at), By: by,
	}); err != nil {
		return fmt.Errorf("set plugin instance %s/%s: %w", p.Plugin, p.Instance, err)
	}
	return nil
}

// Remove deletes instance of plugin, or, instance empty, every instance of
// it, with their secrets.
func (r PluginInstances) Remove(ctx context.Context, plugin, instance string) error {
	ok, err := atSchema(ctx, r.s.db, pluginInstancesSchema)
	if err != nil {
		return err
	}
	if !ok {
		if instance == "" {
			return nil // none before the schema that added them
		}
		return fmt.Errorf("remove plugin instance %s/%s: %w", plugin, instance, ErrNotFound)
	}
	if _, err := r.s.apply(ctx, RemovePluginInstances{Plugin: plugin, Instance: instance}); err != nil {
		return fmt.Errorf("remove plugin instances of %s: %w", plugin, err)
	}
	return nil
}

// List returns the instances of plugin, every plugin's if it is empty, by
// id.
func (r PluginInstances) List(ctx context.Context, plugin string) ([]PluginInstance, error) {
	ok, err := atSchema(ctx, r.s.db, pluginInstancesSchema)
	if err != nil || !ok {
		return nil, err
	}
	q := `SELECT plugin, instance, settings, hosts, created_at, created_by, updated_at, updated_by
		FROM plugin_instances WHERE _deleted = 0`
	var args []any
	if plugin != "" {
		q += ` AND plugin = ?`
		args = append(args, plugin)
	}
	rows, err := r.s.db.QueryContext(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list plugin instances: %w", err)
	}
	defer rows.Close()
	var out []PluginInstance
	for rows.Next() {
		var (
			p                 PluginInstance
			settings, hosts   string
			created, modified int64
		)
		if err := rows.Scan(&p.Plugin, &p.Instance, &settings, &hosts, &created, &p.CreatedBy, &modified, &p.UpdatedBy); err != nil {
			return nil, fmt.Errorf("list plugin instances: %w", err)
		}
		p.Settings, p.CreatedAt, p.UpdatedAt = json.RawMessage(settings), fromMillis(created), fromMillis(modified)
		if err := json.Unmarshal([]byte(hosts), &p.Hosts); err != nil {
			return nil, fmt.Errorf("plugin instance %s/%s: hosts: %w", p.Plugin, p.Instance, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list plugin instances: %w", err)
	}
	for i := range out {
		secrets, err := r.secretFields(ctx, out[i].Plugin, out[i].Instance)
		if err != nil {
			return nil, err
		}
		out[i].Secrets = secrets
	}
	return out, nil
}

// Get returns instance of plugin.
func (r PluginInstances) Get(ctx context.Context, plugin, instance string) (PluginInstance, bool, error) {
	list, err := r.List(ctx, plugin)
	if err != nil {
		return PluginInstance{}, false, err
	}
	for _, p := range list {
		if p.Instance == instance {
			return p, true, nil
		}
	}
	return PluginInstance{}, false, nil
}

func (r PluginInstances) secretFields(ctx context.Context, plugin, instance string) ([]string, error) {
	rows, err := r.s.db.QueryContext(ctx, `SELECT field FROM plugin_secrets
		WHERE _deleted = 0 AND plugin = ? AND instance = ? ORDER BY field`, plugin, instance)
	if err != nil {
		return nil, fmt.Errorf("list the secrets of %s/%s: %w", plugin, instance, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Secrets returns the sealed secrets of instance of plugin, by field. Only
// a hub that runs the instance opens them.
func (r PluginInstances) Secrets(ctx context.Context, plugin, instance string) ([]PluginSecret, error) {
	ok, err := atSchema(ctx, r.s.db, pluginInstancesSchema)
	if err != nil || !ok {
		return nil, err
	}
	rows, err := r.s.db.QueryContext(ctx, `SELECT field, sealed FROM plugin_secrets
		WHERE _deleted = 0 AND plugin = ? AND instance = ? ORDER BY field`, plugin, instance)
	if err != nil {
		return nil, fmt.Errorf("read the secrets of %s/%s: %w", plugin, instance, err)
	}
	defer rows.Close()
	var out []PluginSecret
	for rows.Next() {
		var s PluginSecret
		if err := rows.Scan(&s.Field, &s.Sealed); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
