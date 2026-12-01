// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// telemetrySchema is the schema version whose migration (00021) added the
// telemetry table. Before it the admin has not answered, and cannot until
// every hub of the cluster is upgraded.
const telemetrySchema = 21

// TelemetrySetting is the admin's answer to the telemetry prompt.
type TelemetrySetting struct {
	// Answered is false until the admin answers; Enabled is then false.
	Answered bool
	Enabled  bool
	// InstallID is random, made on opt-in; empty while telemetry is off.
	InstallID string
	// LastSent is the last attempt to send; zero for never.
	LastSent time.Time
}

// SetTelemetry stores the admin's answer. It resets the last send, so a new
// opt-in sends shortly after.
type SetTelemetry struct {
	Stamp
	Enabled   bool   `json:"enabled"`
	InstallID string `json:"install_id"`
	At        int64  `json:"at"`
}

// Op implements Command.
func (SetTelemetry) Op() string { return "set_telemetry" }

func (SetTelemetry) minSchema() int64 { return telemetrySchema }

func (c SetTelemetry) apply(ctx context.Context, w *writer) (Result, error) {
	enabled := int64(0)
	if c.Enabled {
		enabled = 1
	}
	return Result{}, w.put(ctx, "telemetry", row{
		"id": int64(1), "enabled": enabled, "install_id": c.InstallID, "answered_at": c.At, "last_sent_at": int64(0),
	})
}

// MarkTelemetrySent records an attempt to send for InstallID. It fails with
// ErrNotFound if telemetry was turned off, or on again with a new ID, since.
type MarkTelemetrySent struct {
	Stamp
	InstallID string `json:"install_id"`
	At        int64  `json:"at"`
}

// Op implements Command.
func (MarkTelemetrySent) Op() string { return "mark_telemetry_sent" }

func (MarkTelemetrySent) minSchema() int64 { return telemetrySchema }

func (c MarkTelemetrySent) apply(ctx context.Context, w *writer) (Result, error) {
	r, err := w.get(ctx, "telemetry", int64(1))
	if err != nil {
		return Result{}, err
	}
	if r == nil || r.int("enabled") != 1 || r.str("install_id") != c.InstallID {
		return Result{}, ErrNotFound
	}
	r["last_sent_at"] = c.At
	return Result{Count: 1}, w.put(ctx, "telemetry", r)
}

// Telemetry is the repository for the telemetry setting.
type Telemetry struct{ s *Store }

// Telemetry returns the telemetry repository.
func (s *Store) Telemetry() Telemetry { return Telemetry{s: s} }

// requireSchema refuses a write before the schema that added the table. It
// runs before the proposal: a hub still on an older binary halts on a command
// it cannot decode.
func (r Telemetry) requireSchema(ctx context.Context) error {
	v, err := schemaVersion(ctx, r.s.db)
	if err != nil {
		return err
	}
	if v < telemetrySchema {
		return fmt.Errorf("%w: it needs %d, the database is at %d; upgrade every hub of the cluster first",
			ErrSchemaTooOld, telemetrySchema, v)
	}
	return nil
}

// Get returns the setting. Before schema 21 the admin has not answered.
func (r Telemetry) Get(ctx context.Context) (TelemetrySetting, error) {
	v, err := schemaVersion(ctx, r.s.db)
	if err != nil {
		return TelemetrySetting{}, fmt.Errorf("get telemetry: %w", err)
	}
	if v < telemetrySchema {
		return TelemetrySetting{}, nil
	}
	var (
		out      TelemetrySetting
		lastSent int64
	)
	err = r.s.db.QueryRowContext(ctx,
		`SELECT enabled, install_id, last_sent_at FROM telemetry WHERE id = 1`).Scan(&out.Enabled, &out.InstallID, &lastSent)
	if errors.Is(err, sql.ErrNoRows) {
		return TelemetrySetting{}, nil
	}
	if err != nil {
		return TelemetrySetting{}, fmt.Errorf("get telemetry: %w", err)
	}
	out.Answered = true
	if lastSent > 0 {
		out.LastSent = fromMillis(lastSent)
	}
	return out, nil
}

// Set stores the admin's answer: enabled with installID, or off with none.
// Before schema 21 it fails with ErrSchemaTooOld.
func (r Telemetry) Set(ctx context.Context, enabled bool, installID string, at time.Time) error {
	if enabled != (installID != "") {
		return errors.New("set telemetry: an install ID is required when on, and none when off")
	}
	if err := r.requireSchema(ctx); err != nil {
		return fmt.Errorf("set telemetry: %w", err)
	}
	if _, err := r.s.apply(ctx, SetTelemetry{Enabled: enabled, InstallID: installID, At: toMillis(at)}); err != nil {
		return fmt.Errorf("set telemetry: %w", err)
	}
	return nil
}

// MarkSent records an attempt to send for installID at at. It fails with
// ErrNotFound if the setting changed since, and before schema 21 with
// ErrSchemaTooOld.
func (r Telemetry) MarkSent(ctx context.Context, installID string, at time.Time) error {
	if err := r.requireSchema(ctx); err != nil {
		return fmt.Errorf("mark telemetry sent: %w", err)
	}
	if _, err := r.s.apply(ctx, MarkTelemetrySent{InstallID: installID, At: toMillis(at)}); err != nil {
		return fmt.Errorf("mark telemetry sent: %w", err)
	}
	return nil
}

// TelemetryCounts are the only counts telemetry reads: no names, no addresses.
type TelemetryCounts struct {
	Devices int
	// PiholeInstances, NetAlertXInstances and BeszelInstances are the
	// instances of the official Pi-hole, NetAlertX and Beszel plugins.
	PiholeInstances    int
	NetAlertXInstances int
	BeszelInstances    int
	// PrometheusInstances are the instances of the official Prometheus
	// plugin.
	PrometheusInstances int
	// OpenWrtInstances, OPNsenseInstances and UniFiInstances are the
	// instances of the official OpenWrt, OPNsense and UniFi plugins.
	OpenWrtInstances  int
	OPNsenseInstances int
	UniFiInstances    int
	// ProxmoxInstances are the instances of the official Proxmox plugin.
	ProxmoxInstances int
	// ESPHomeInstances are the instances of the official ESPHome plugin: a
	// device each.
	ESPHomeInstances int
	// TalosInstances are the instances of the official Talos plugin.
	TalosInstances int
	// KubernetesInstances are the instances of the official Kubernetes
	// plugin: a cluster each.
	KubernetesInstances int
}

// Counts counts devices and the instances of the Pi-hole, NetAlertX,
// Beszel, Prometheus, OpenWrt, OPNsense, UniFi, Proxmox, ESPHome, Talos and
// Kubernetes plugins.
// It needs schema 47, which an enabled setting implies on a hub of this
// version.
func (r Telemetry) Counts(ctx context.Context) (TelemetryCounts, error) {
	var c TelemetryCounts
	if err := r.s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM devices),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'pihole'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'netalertx'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'beszel'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'prometheus'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'openwrt'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'opnsense'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'unifi'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'proxmox'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'esphome'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'talos'),
		(SELECT COUNT(*) FROM plugin_instances WHERE plugin = 'kubernetes')`).Scan(&c.Devices,
		&c.PiholeInstances, &c.NetAlertXInstances, &c.BeszelInstances, &c.PrometheusInstances, &c.OpenWrtInstances,
		&c.OPNsenseInstances, &c.UniFiInstances, &c.ProxmoxInstances, &c.ESPHomeInstances, &c.TalosInstances, &c.KubernetesInstances); err != nil {
		return TelemetryCounts{}, fmt.Errorf("count for telemetry: %w", err)
	}
	return c, nil
}
