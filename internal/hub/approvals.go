// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// approvalsListed is how many approvals GET /api/v1/approvals returns.
const approvalsListed = 100

// ApprovalJSON is an action held for approval, as the API serves it.
type ApprovalJSON struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	ActorKind string    `json:"actor_kind"`
	ActorID   string    `json:"actor_id"`
	Action    string    `json:"action"`
	Class     string    `json:"class"`
	Target    string    `json:"target"`
	// TargetName is the name of the device or panel Target names by id,
	// for a signed-in approver only: they can open that device or panel
	// anyway. An approval link's view never carries it.
	TargetName string          `json:"target_name,omitempty"`
	Detail     json.RawMessage `json:"detail"`
	Status     string          `json:"status"`
	DecidedBy  string          `json:"decided_by,omitempty"`
	DecidedAt  *time.Time      `json:"decided_at,omitempty"`
}

// listApprovals serves the newest approvals: the pending ones, or all of
// them with ?status=all.
func (a *api) listApprovals(w http.ResponseWriter, r *http.Request) {
	status := store.ApprovalPending
	switch q := r.URL.Query().Get("status"); q {
	case "", store.ApprovalPending:
	case "all":
		status = ""
	case store.ApprovalApproved, store.ApprovalDenied, store.ApprovalExpired, store.ApprovalWithdrawn:
		status = q
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "status must be pending, approved, denied, expired, withdrawn or all")
		return
	}
	aps, err := a.store.Approvals().List(r.Context(), status, approvalsListed)
	if err != nil {
		a.log.ErrorContext(r.Context(), "list approvals", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot list approvals")
		return
	}
	names := a.targetNames(r.Context(), aps)
	out := make([]ApprovalJSON, 0, len(aps))
	for _, ap := range aps {
		j := approvalJSON(ap)
		j.TargetName = names[targetKey(ap)]
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// targetKey is how targetNames keys an approval's target: a panel action
// names a panel by id, any other action may name a device by id.
func targetKey(ap store.Approval) string {
	if strings.HasPrefix(ap.Action, "panel.") {
		return "panel/" + ap.Target
	}
	return "device/" + ap.Target
}

// targetNames returns the names of the devices and panels aps target by id,
// by targetKey. A list that cannot be read names nothing: the approvals still
// show their targets' ids.
func (a *api) targetNames(ctx context.Context, aps []store.Approval) map[string]string {
	names := map[string]string{}
	var devices, panels bool
	for _, ap := range aps {
		if ap.Target == "" {
			continue
		}
		if strings.HasPrefix(targetKey(ap), "panel/") {
			panels = true
		} else {
			devices = true
		}
	}
	if devices {
		ds, err := a.store.Devices().List(ctx)
		if err != nil {
			a.log.WarnContext(ctx, "name approval targets: list devices", "err", err)
		}
		for _, d := range ds {
			if n := cmp.Or(d.Name, d.Hostname); n != "" && n != d.ID {
				names["device/"+d.ID] = n
			}
		}
	}
	if panels {
		ps, err := a.store.Panels().List(ctx)
		if err != nil {
			a.log.WarnContext(ctx, "name approval targets: list panels", "err", err)
		}
		for _, p := range ps {
			if p.Name != "" {
				names["panel/"+p.ID] = p.Name
			}
		}
	}
	return names
}

// errNoPassword is the re-authentication error of an approve request that
// carries no password.
var errNoPassword = errors.New("no password given")

// approvePassword reads the approver's password from an approve request's
// {"password": "..."} body. A request without one, or without a JSON body,
// gets "": refused and audited like a wrong password.
func approvePassword(w http.ResponseWriter, r *http.Request) (string, bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return "", true
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "body must be {\"password\": \"...\"}")
		return "", false
	}
	return body.Password, true
}

// decideApproval approves or denies a held action, as the web session.
// Approving re-authenticates the approver: the request carries the admin
// password, checked as login checks it and under login's rate limit, so a
// session alone, such as a stolen cookie, cannot approve. Denying needs no
// password.
func (a *api) decideApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var reauth func(context.Context) error
		if approve {
			password, ok := approvePassword(w, r)
			if !ok {
				return
			}
			// Only a request with a password costs an argon2 verification and
			// takes a token, which a password that is not wrong gives back:
			// wrong passwords are limited as logins are, approvals are not.
			if password != "" {
				if ok, wait := a.logins.allow(remoteHost(r)); !ok {
					writeRetry(w, http.StatusTooManyRequests, wait, "rate_limited", "too many password attempts; try again later")
					return
				}
				wrong := false
				defer func() {
					if !wrong {
						a.logins.refund(remoteHost(r))
					}
				}()
				reauth = func(ctx context.Context) error {
					err := a.checkAdminPassword(ctx, password)
					wrong = errors.Is(err, errWrongPassword)
					return err
				}
			} else {
				reauth = func(context.Context) error { return errNoPassword }
			}
		}
		id := r.PathValue("id")
		err := a.policy.Decide(ctx, policy.ActorWeb, remoteHost(r), id, approve, reauth)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "no such approval")
		case errors.Is(err, store.ErrApprovalClosed):
			writeError(w, http.StatusConflict, "closed", "the approval is no longer pending")
		case errors.Is(err, store.ErrNotOwner):
			a.writeNotOwner(ctx, w, err)
		case errors.Is(err, errWrongPassword), errors.Is(err, errNoPassword):
			a.log.WarnContext(ctx, "approval refused: wrong or missing password", "approval", id, "remote", remoteHost(r))
			writeError(w, http.StatusForbidden, "reauth_failed", "approving needs your password, and it was missing or wrong")
		case errors.Is(err, errVerifyBusy):
			writeRetry(w, http.StatusServiceUnavailable, a.verifyWait, "busy", "the hub is busy checking other passwords; try again shortly")
		case errors.Is(err, store.ErrUnavailable):
			writeUnavailable(w)
		case ctx.Err() != nil:
			return // the client went away
		case errors.Is(err, policy.ErrReauth):
			a.log.ErrorContext(ctx, "approval refused: cannot check the password", "approval", id, "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "cannot check the password")
		case errors.Is(err, policy.ErrDenied):
			writeDenied(w, err, "denied by policy")
		default:
			a.log.ErrorContext(ctx, "decide approval", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "cannot decide the approval")
		}
	}
}
