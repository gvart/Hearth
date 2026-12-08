// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"errors"
	"net/http"
	"path/filepath"

	"github.com/gvart/hearth/internal/store"
)

// SetupJSON is the body of GET /api/v1/setup.
type SetupJSON struct {
	// PasswordSet is whether an admin password exists. Nothing else about
	// the password is revealed.
	PasswordSet bool `json:"password_set"`
	// DataDir is the hub's data dir, for the first-run command the sign-in
	// page shows (`hearth admin set-password --data-dir ...`), as the hub's
	// log prints it. Only while no password is set: once one is, the page
	// asks for it instead, and the path is nobody's business.
	DataDir string `json:"data_dir,omitempty"`
}

// setup tells the sign-in page, before any attempt, whether an admin
// password is set, so a first-run user is told how to set one instead of
// failing a login first. It is unauthenticated, as login is, and a login
// attempt already reveals the same fact (password_not_set). It does not
// reach policy: it changes nothing and reveals nothing else.
func (a *api) setup(w http.ResponseWriter, r *http.Request) {
	_, err := a.store.Admin().PasswordHash(r.Context())
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, SetupJSON{PasswordSet: true})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusOK, SetupJSON{PasswordSet: false, DataDir: absDir(a.backupDir)})
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w)
	case r.Context().Err() != nil:
		return // the client went away
	default:
		a.log.ErrorContext(r.Context(), "setup", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot read setup state")
	}
}

// absDir is the hub's data dir (Config.BackupDir) as an absolute path, so a
// hub started with --data-dir ./data shows a command that works from any
// directory; the dir as given if it cannot be made absolute, "" for none.
func absDir(dir string) string {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}
