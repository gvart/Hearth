// SPDX-License-Identifier: AGPL-3.0-only

package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// The history of Device Protocol devices' state and telemetry (#415), in the
// same hub-local database as the agents' metrics, and for the same reason:
// a device can send a value a second, too many writes to replicate. The hub
// whose broker a device connects to records it. Values are kept as JSON,
// since a state value is a boolean, number, string or null.

const (
	// ProtocolRetention is how long a protocol value is kept.
	ProtocolRetention = 24 * time.Hour
	// MaxProtocolPoints bounds the points kept of one series, whatever the
	// rate the device sends at.
	MaxProtocolPoints = 500
	// MaxProtocolSeries bounds the series of one device: its entities and
	// telemetry keys (64 each in a message, docs/spec/device-protocol-v1.md).
	// Values of a series beyond it are not recorded.
	MaxProtocolSeries = 128
)

// Kinds of protocol series.
const (
	ProtocolState     = "state"
	ProtocolTelemetry = "telemetry"
)

const protocolSchema = `
CREATE TABLE IF NOT EXISTS protocol_history (
	device_id TEXT NOT NULL,
	kind      TEXT NOT NULL, -- state or telemetry
	key       TEXT NOT NULL, -- the entity id or telemetry key
	ts        INTEGER NOT NULL, -- unix milliseconds
	value     TEXT NOT NULL, -- JSON
	PRIMARY KEY (device_id, kind, key, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS protocol_history_ts ON protocol_history (ts);
`

// ProtocolValue is one value a device sent.
type ProtocolValue struct {
	Kind  string // ProtocolState or ProtocolTelemetry
	Key   string
	Value any
}

// ProtocolPoint is a value at a time.
type ProtocolPoint struct {
	T time.Time
	V json.RawMessage
}

// ProtocolSeries is the history of one entity or telemetry key.
type ProtocolSeries struct {
	Kind   string
	Key    string
	Points []ProtocolPoint // oldest first
}

// WriteProtocol records the values device deviceID sent, at at. A series
// keeps its newest MaxProtocolPoints points, and a device at most
// MaxProtocolSeries series. A second value of a series at the same
// millisecond replaces the first.
func (s *Store) WriteProtocol(ctx context.Context, deviceID string, at time.Time, values []ProtocolValue) error {
	if len(values) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("write history of %s: %w", deviceID, err)
	}
	defer func() { _ = tx.Rollback() }()
	series := -1 // counted when a new series comes
	for _, v := range values {
		raw, err := json.Marshal(v.Value)
		if err != nil {
			return fmt.Errorf("write history of %s: %s: %w", deviceID, v.Key, err)
		}
		var known bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM protocol_history WHERE device_id = ? AND kind = ? AND key = ?)`,
			deviceID, v.Kind, v.Key).Scan(&known); err != nil {
			return fmt.Errorf("write history of %s: %w", deviceID, err)
		}
		if !known {
			if series < 0 {
				if err := tx.QueryRowContext(ctx,
					`SELECT COUNT(*) FROM (SELECT DISTINCT kind, key FROM protocol_history WHERE device_id = ?)`,
					deviceID).Scan(&series); err != nil {
					return fmt.Errorf("write history of %s: %w", deviceID, err)
				}
			}
			if series >= MaxProtocolSeries {
				continue
			}
			series++
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO protocol_history (device_id, kind, key, ts, value) VALUES (?, ?, ?, ?, ?)`,
			deviceID, v.Kind, v.Key, at.UnixMilli(), string(raw)); err != nil {
			return fmt.Errorf("write history of %s: %w", deviceID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM protocol_history WHERE device_id = ?1 AND kind = ?2 AND key = ?3 AND ts <= (
				SELECT ts FROM protocol_history WHERE device_id = ?1 AND kind = ?2 AND key = ?3
				ORDER BY ts DESC LIMIT 1 OFFSET ?4)`,
			deviceID, v.Kind, v.Key, MaxProtocolPoints); err != nil {
			return fmt.Errorf("write history of %s: %w", deviceID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("write history of %s: %w", deviceID, err)
	}
	return nil
}

// ProtocolHistory returns the newest limit points of each series of device
// deviceID, by kind then key; key, if not empty, keeps the series of that
// entity or telemetry key only.
func (s *Store) ProtocolHistory(ctx context.Context, deviceID, key string, limit int) ([]ProtocolSeries, error) {
	q := `SELECT kind, key, ts, value FROM (
		SELECT kind, key, ts, value, ROW_NUMBER() OVER (PARTITION BY kind, key ORDER BY ts DESC) AS n
		FROM protocol_history WHERE device_id = ?1 AND (?2 = '' OR key = ?2))
		WHERE n <= ?3 ORDER BY kind, key, ts`
	rows, err := s.db.QueryContext(ctx, q, deviceID, key, limit)
	if err != nil {
		return nil, fmt.Errorf("history of %s: %w", deviceID, err)
	}
	defer func() { _ = rows.Close() }()
	out := []ProtocolSeries{}
	for rows.Next() {
		var (
			kind, k, v string
			ts         int64
		)
		if err := rows.Scan(&kind, &k, &ts, &v); err != nil {
			return nil, fmt.Errorf("history of %s: %w", deviceID, err)
		}
		if n := len(out); n == 0 || out[n-1].Kind != kind || out[n-1].Key != k {
			out = append(out, ProtocolSeries{Kind: kind, Key: k})
		}
		last := &out[len(out)-1]
		last.Points = append(last.Points, ProtocolPoint{T: time.UnixMilli(ts).UTC(), V: json.RawMessage(v)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history of %s: %w", deviceID, err)
	}
	return out, nil
}

// DeleteProtocol deletes the history of device deviceID: a device removed
// and announced again under its name starts anew.
func (s *Store) DeleteProtocol(ctx context.Context, deviceID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM protocol_history WHERE device_id = ?`, deviceID); err != nil {
		return fmt.Errorf("delete history of %s: %w", deviceID, err)
	}
	return nil
}
