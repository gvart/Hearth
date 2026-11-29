// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// pluginKVSchema is the schema version whose migration (00048) added
// plugin_kv.
const pluginKVSchema = 48

// ErrKVQuota is a put that would take an instance's key/value store past
// its quota.
var ErrKVQuota = errors.New("over the key/value quota")

// PluginKVID is the id of key of instance of plugin.
func PluginKVID(plugin, instance, key string) string {
	return PluginInstanceID(plugin, instance) + "/" + key
}

// SetPluginKV puts Value at Key of Instance of Plugin, or deletes it with
// Delete. A put fails with ErrNotFound unless Plugin is installed, and with
// ErrKVQuota if the instance's keys and values would then take more than
// Quota bytes. Deleting a key that is not there does nothing.
type SetPluginKV struct {
	Stamp
	Plugin   string `json:"plugin"`
	Instance string `json:"instance"`
	Key      string `json:"key"`
	Value    []byte `json:"value,omitempty"`
	Delete   bool   `json:"delete,omitempty"`
	Quota    int64  `json:"quota"`
	At       int64  `json:"at"`
}

// Op implements Command.
func (SetPluginKV) Op() string { return "set_plugin_kv" }

func (SetPluginKV) minSchema() int64 { return pluginKVSchema }

func (c SetPluginKV) apply(ctx context.Context, w *writer) (Result, error) {
	id := PluginKVID(c.Plugin, c.Instance, c.Key)
	if c.Delete {
		if _, err := deleteRow(ctx, w, "plugin_kv", id); err != nil && !errors.Is(err, ErrNotFound) {
			return Result{}, err
		}
		return Result{Count: 1}, nil
	}
	// A key of a plugin not installed would be inherited by the next install
	// of its name.
	if in, err := w.get(ctx, "plugin_installs", c.Plugin); err != nil {
		return Result{}, err
	} else if in == nil {
		return Result{}, fmt.Errorf("plugin %s: %w", c.Plugin, ErrNotFound)
	}
	others, err := kvUsed(ctx, w, c.Plugin, c.Instance, id)
	if err != nil {
		return Result{}, err
	}
	used := others + int64(len(c.Key)+len(c.Value))
	if used > c.Quota {
		return Result{}, fmt.Errorf("plugin %s instance %s: %d bytes, quota %d: %w", c.Plugin, c.Instance, used, c.Quota, ErrKVQuota)
	}
	if err := w.put(ctx, "plugin_kv", row{
		"id": id, "plugin": c.Plugin, "instance": c.Instance, "key": c.Key, "value": nonNilBytes(c.Value), "updated_at": c.At,
	}); err != nil {
		return Result{}, err
	}
	return Result{Count: 1}, nil
}

// kvUsed is the bytes the keys and values of an instance take, but key id's:
// summed by SQLite, never read row by row.
func kvUsed(ctx context.Context, w *writer, plugin, instance, id string) (int64, error) {
	if w.s.readHook != nil {
		w.s.readHook("plugin_kv")
	}
	q := `SELECT COALESCE(SUM(length(CAST(key AS BLOB)) + length(value)), 0) FROM plugin_kv WHERE plugin = ? AND instance = ? AND id != ?`
	if w.versioned {
		q += ` AND _deleted = 0`
	}
	var used int64
	if err := w.tx.QueryRowContext(ctx, q, plugin, instance, id).Scan(&used); err != nil {
		return 0, fmt.Errorf("kv used: %w", err)
	}
	return used, nil
}

func nonNilBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// dropPluginKV deletes the keys of the instances of plugin where matches.
func dropPluginKV(ctx context.Context, w *writer, where string, args ...any) error {
	if w.schema < pluginKVSchema {
		return nil
	}
	return dropPluginRows(ctx, w, "plugin_kv", where, args...)
}

// PluginKV is the repository of the key/value stores of hub plugin
// instances.
type PluginKV struct{ s *Store }

// PluginKV returns the plugin key/value repository.
func (s *Store) PluginKV() PluginKV { return PluginKV{s: s} }

// Put sets key of instance of plugin to value, within quota bytes for all
// the instance's keys and values.
func (r PluginKV) Put(ctx context.Context, plugin, instance, key string, value []byte, quota int64) error {
	if err := r.require(ctx); err != nil {
		return err
	}
	if _, err := r.s.apply(ctx, SetPluginKV{Plugin: plugin, Instance: instance, Key: key, Value: value, Quota: quota, At: toMillis(time.Now())}); err != nil {
		return fmt.Errorf("put key of plugin %s instance %s: %w", plugin, instance, err)
	}
	return nil
}

// Delete deletes key of instance of plugin, if it is there.
func (r PluginKV) Delete(ctx context.Context, plugin, instance, key string) error {
	if err := r.require(ctx); err != nil {
		return err
	}
	if _, err := r.s.apply(ctx, SetPluginKV{Plugin: plugin, Instance: instance, Key: key, Delete: true, At: toMillis(time.Now())}); err != nil {
		return fmt.Errorf("delete key of plugin %s instance %s: %w", plugin, instance, err)
	}
	return nil
}

// Get returns the value of key of instance of plugin, and whether it is
// set.
func (r PluginKV) Get(ctx context.Context, plugin, instance, key string) ([]byte, bool, error) {
	if ok, err := atSchema(ctx, r.s.db, pluginKVSchema); err != nil || !ok {
		return nil, false, err
	}
	var v []byte
	err := r.s.db.QueryRowContext(ctx, `SELECT value FROM plugin_kv WHERE _deleted = 0 AND id = ?`,
		PluginKVID(plugin, instance, key)).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("get key of plugin %s instance %s: %w", plugin, instance, err)
	}
	return v, true, nil
}

// List returns the keys of instance of plugin that start with prefix,
// sorted.
func (r PluginKV) List(ctx context.Context, plugin, instance, prefix string) ([]string, error) {
	if ok, err := atSchema(ctx, r.s.db, pluginKVSchema); err != nil || !ok {
		return []string{}, err
	}
	rows, err := r.s.db.QueryContext(ctx, `SELECT key FROM plugin_kv
		WHERE _deleted = 0 AND plugin = ? AND instance = ? ORDER BY key`, plugin, instance)
	if err != nil {
		return nil, fmt.Errorf("list keys of plugin %s instance %s: %w", plugin, instance, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, rows.Err()
}

func (r PluginKV) require(ctx context.Context) error {
	v, err := schemaVersion(ctx, r.s.db)
	if err != nil {
		return err
	}
	if v < pluginKVSchema {
		return fmt.Errorf("%w: it needs %d, the database is at %d; upgrade every hub of the cluster first",
			ErrSchemaTooOld, pluginKVSchema, v)
	}
	return nil
}
