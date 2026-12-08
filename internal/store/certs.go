// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrCertRevoked is returned by Certs.Check for a revoked certificate.
var ErrCertRevoked = errors.New("certificate revoked")

// Certs is the repository for client certificates issued to devices.
type Certs struct{ s *Store }

// Certs returns the certificate repository.
func (s *Store) Certs() Certs { return Certs{s: s} }

// Create records a certificate issued to deviceID. The device must already exist.
func (r Certs) Create(ctx context.Context, serial, deviceID string) error {
	if serial == "" || deviceID == "" {
		return errors.New("create cert: serial and device ID are required")
	}
	if _, err := r.s.apply(ctx, CreateCert{Serial: serial, DeviceID: deviceID}); err != nil {
		return fmt.Errorf("create cert %s for %s: %w", serial, deviceID, err)
	}
	return nil
}

// RevokeDevice revokes every not-yet-revoked certificate of deviceID at now and
// returns how many were revoked. It returns ErrNotFound if the device has no
// certificates at all; revoking an already revoked device is a no-op.
func (r Certs) RevokeDevice(ctx context.Context, deviceID string, now time.Time) (int, error) {
	res, err := r.s.apply(ctx, RevokeDevice{DeviceID: deviceID, Now: toMillis(now)})
	if err != nil {
		return 0, fmt.Errorf("revoke device %s: %w", deviceID, err)
	}
	return res.Count, nil
}

// Check reports whether the certificate with serial may be used by deviceID.
// It returns ErrNotFound if the hub never issued it to that device and
// ErrCertRevoked if it was revoked.
//
// In a sharded cluster every live replica of the row is asked, and a
// revocation any one of them holds wins (#387): a storage-only member can
// rewrite its copy of the row, or answer as it likes, so neither its "not
// revoked" nor its "no such row" may override a revocation another replica
// holds. Such a member can still answer "revoked" for a certificate that is
// not: a device refused, never one let in. A replica that holds the serial
// under another device refuses it too: a certificate never moves to another
// device, so that is a copy rewritten to hide it from this check. With no
// replica reachable the check fails, with neither ErrNotFound nor
// ErrCertRevoked.
func (r Certs) Check(ctx context.Context, serial, deviceID string) error {
	rows, err := r.s.queryEachReplica(ctx, deviceID,
		`SELECT revoked_at, device_id FROM certs WHERE serial = ?`, serial)
	if err != nil {
		return fmt.Errorf("check cert %s: %w", serial, err)
	}
	found, moved := false, false
	for _, row := range rows {
		if len(row) < 2 {
			continue // a malformed answer says nothing
		}
		if !sameText(row[1], deviceID) {
			moved = true
			continue
		}
		if row[0] != nil {
			return fmt.Errorf("check cert %s: %w", serial, ErrCertRevoked)
		}
		found = true
	}
	if found && moved {
		return fmt.Errorf("check cert %s: its replicas name different devices: %w", serial, ErrCertRevoked)
	}
	if !found {
		return fmt.Errorf("check cert %s: %w", serial, ErrNotFound)
	}
	return nil
}

// Revoked reports whether every certificate of deviceID is revoked: it has
// at least one, and none is live. A device the hub never issued one to (a
// Device Protocol device) is not revoked. It is what the web UI shows;
// whether a certificate may connect is Check's answer, never this one.
func (r Certs) Revoked(ctx context.Context, deviceID string) (bool, error) {
	revoked, err := r.revokedWhere(ctx, deviceID, ` FROM certs WHERE device_id = ?`, deviceID)
	if err != nil {
		return false, fmt.Errorf("read certs of device %s: %w", deviceID, err)
	}
	return revoked[deviceID], nil
}

// RevokedDevices returns the IDs of the devices every certificate of which
// is revoked, as Revoked tells for one.
func (r Certs) RevokedDevices(ctx context.Context) (map[string]bool, error) {
	revoked, err := r.revokedWhere(ctx, "", ` FROM certs`)
	if err != nil {
		return nil, fmt.Errorf("read certs: %w", err)
	}
	return revoked, nil
}

// revokedWhere reads the certificates rest selects (of the shard of key, or
// of every one when key is empty) and returns the devices all of whose
// certificates are revoked.
func (r Certs) revokedWhere(ctx context.Context, key, rest string, args ...any) (map[string]bool, error) {
	rows, err := r.s.list(ctx, key, gather{table: "certs"}, `SELECT device_id, revoked_at`, rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revoked := map[string]bool{}
	for rows.Next() {
		var (
			id string
			at sql.NullInt64
		)
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		if was, seen := revoked[id]; !seen || was {
			revoked[id] = at.Valid
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, off := range revoked {
		if !off {
			delete(revoked, id)
		}
	}
	return revoked, nil
}
