// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/gvart/hearth/internal/metrics"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// maxProtocolCommandBody bounds POST /devices/{id}/commands: a command name
// and its params.
const maxProtocolCommandBody = 8 << 10

// deviceProtocolRoutes registers the Device Protocol's endpoints, behind the
// admin session. The history is read from this hub's metrics database, so
// any hub answers it; without a handler there are no commands or removal.
func (a *api) deviceProtocolRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/devices/{id}/history", a.auth(a.deviceProtocolHistory))
	if a.protocol == nil {
		return
	}
	mux.Handle("POST /api/v1/devices/{id}/commands", a.auth(a.deviceProtocolCommand))
	mux.Handle("DELETE /api/v1/devices/{id}", a.auth(a.deviceProtocolRemove))
}

// deviceProtocolRemove removes a Device Protocol device and its MQTT user on
// this hub. It is the policy action device.remove, dangerous: the session
// must have entered the admin password again within ReauthTTL. An enrolled
// device is not one: it is revoked (POST /api/v1/devices/{id}/revoke).
func (a *api) deviceProtocolRemove(w http.ResponseWriter, r *http.Request) {
	res, err := a.protocol.Remove(r.Context(), policy.ActorWeb, remoteHost(r), r.PathValue("id"), a.recentAuth(r))
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case errors.Is(err, ErrProtocolDeviceNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such device protocol device")
	case errors.Is(err, errReauthRequired):
		writeError(w, http.StatusForbidden, "reauth_required", "enter the admin password again to do this")
	case errors.Is(err, policy.ErrDenied):
		writeError(w, http.StatusForbidden, "forbidden", "denied by policy")
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w)
	case errors.Is(err, ErrProtocolUserNotRemoved):
		// Such as a clients file the hub cannot write. Nothing was removed.
		a.log.ErrorContext(r.Context(), "remove device protocol device", "err", err)
		writeError(w, http.StatusInternalServerError, "internal",
			"cannot remove the device's MQTT user from the clients file: see the hub's log; nothing was removed")
	default:
		a.log.ErrorContext(r.Context(), "remove device protocol device", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot remove the device")
	}
}

// failedCommandJSON answers a command the device said failed: its result,
// and the error the API's clients show.
type failedCommandJSON struct {
	CommandResult
	Error string `json:"error"`
	Code  string `json:"code"`
}

// deviceProtocolCommand sends a Device Protocol device a command it
// announced and answers its result: {"command": "relay.set", "params": {...}}.
// It is the policy action device.command, dangerous: the session must have
// entered the admin password again within ReauthTTL.
func (a *api) deviceProtocolCommand(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "content type must be application/json")
		return
	}
	var req CommandRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxProtocolCommandBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `body must be a command: {"command": "relay.set", "params": {"on": true}}`)
		return
	}
	res, err := a.protocol.Command(r.Context(), policy.ActorWeb, remoteHost(r), r.PathValue("id"), req, a.recentAuth(r))
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case errors.Is(err, ErrProtocolDeviceNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such device protocol device")
	case errors.Is(err, ErrProtocolUnknownCommand), errors.Is(err, ErrProtocolBadCommand):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	// errReauthRequired wraps policy.ErrDenied: it goes first, so the web UI
	// asks for the password.
	case errors.Is(err, errReauthRequired):
		writeError(w, http.StatusForbidden, "reauth_required", "enter the admin password again to do this")
	case errors.Is(err, policy.ErrDenied):
		writeError(w, http.StatusForbidden, "forbidden", "denied by policy")
	case errors.Is(err, ErrProtocolUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", err.Error())
	case errors.Is(err, ErrProtocolTimeout):
		writeError(w, http.StatusGatewayTimeout, "timeout", err.Error())
	case errors.Is(err, ErrProtocolFailed):
		msg := "the device answered that the command failed"
		if res.Message != "" {
			msg += ": " + res.Message
		}
		writeJSON(w, http.StatusBadGateway, failedCommandJSON{CommandResult: res, Error: msg, Code: "command_failed"})
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w)
	default:
		a.log.ErrorContext(r.Context(), "device protocol command", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot send the command")
	}
}

// ProtocolHistoryJSON is the body of GET /devices/{id}/history.
type ProtocolHistoryJSON struct {
	Series []ProtocolSeriesJSON `json:"series"`
	// Retention and MaxPoints are how much of each series a hub keeps: the
	// newest MaxPoints points, none older than Retention (seconds).
	Retention int64 `json:"retention"`
	MaxPoints int   `json:"max_points"`
}

// ProtocolSeriesJSON is the history of an entity's state (kind state) or of
// a telemetry key; each point is [unix milliseconds, value], the value as
// the device sent it.
type ProtocolSeriesJSON struct {
	Kind   string   `json:"kind"`
	Key    string   `json:"key"`
	Points [][2]any `json:"points"`
}

// deviceProtocolHistory serves a Device Protocol device's recent values, as
// this hub's broker recorded them: ?entity= keeps one entity or telemetry
// key, ?limit= (1 to metrics.MaxProtocolPoints) the newest points of each.
func (a *api) deviceProtocolHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	limit := metrics.MaxProtocolPoints
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > metrics.MaxProtocolPoints {
			writeError(w, http.StatusBadRequest, "bad_request", "limit must be from 1 to "+strconv.Itoa(metrics.MaxProtocolPoints))
			return
		}
		limit = n
	}
	d, err := a.store.Devices().Get(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && d.Labels[store.LabelSource] != store.SourceDeviceProtocol) {
		writeError(w, http.StatusNotFound, "not_found", "no such device protocol device")
		return
	}
	if err != nil {
		a.log.ErrorContext(ctx, "get device", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "cannot get device")
		return
	}
	out := ProtocolHistoryJSON{
		Series:    []ProtocolSeriesJSON{},
		Retention: int64(metrics.ProtocolRetention / time.Second), MaxPoints: metrics.MaxProtocolPoints,
	}
	if a.metrics != nil {
		series, err := a.metrics.ProtocolHistory(ctx, d.ID, r.URL.Query().Get("entity"), limit)
		if err != nil {
			a.log.ErrorContext(ctx, "read device protocol history", "device_id", d.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "cannot read the history")
			return
		}
		for _, s := range series {
			pts := make([][2]any, 0, len(s.Points))
			for _, p := range s.Points {
				pts = append(pts, [2]any{p.T.UnixMilli(), p.V})
			}
			out.Series = append(out.Series, ProtocolSeriesJSON{Kind: s.Kind, Key: s.Key, Points: pts})
		}
	}
	writeJSON(w, http.StatusOK, out)
}
