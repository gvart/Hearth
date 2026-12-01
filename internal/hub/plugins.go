// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// maxPluginCommandBody bounds POST /plugins/{name}/commands: the args are at
// most 16 KiB.
const maxPluginCommandBody = 32 << 10

// pluginRoutes registers the exec plugins API, behind the admin session.
// Without plugins the list answers none and there is no command route.
func (a *api) pluginRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/plugins", a.auth(a.listPlugins))
	if a.plugins == nil {
		return
	}
	mux.Handle("POST /api/v1/plugins/{name}/commands", a.auth(a.pluginCommand))
}

// pluginCommandActions are the policy actions of plugin commands, by the
// class a manifest declares.
var pluginCommandActions = map[policy.Class]policy.Action{
	policy.Read: policy.PluginCommandRead, policy.Safe: policy.PluginCommandSafe, policy.Dangerous: policy.PluginCommandDangerous,
}

// listPlugins answers every plugin's status and, by command class, what
// policy decides now for the caller's commands (allow, confirm or deny), so
// that the UI can say before a run that one would be held or refused. Each
// command is decided again when it runs.
func (a *api) listPlugins(w http.ResponseWriter, r *http.Request) {
	decisions := make(map[policy.Class]string, len(pluginCommandActions))
	for class, action := range pluginCommandActions {
		decisions[class], _ = a.policy.Check(policy.Request{ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: action})
	}
	list := []plugins.Status{}
	if a.plugins != nil {
		// A plugin placed on several masters shows what each reports.
		list = ClusterPlugins{Manager: a.plugins, Forwarder: PluginForwarder{Masters: a.masters}, Devices: a.store.Devices()}.PluginsContext(r.Context())
	}
	writeJSON(w, http.StatusOK, struct {
		Plugins   []plugins.Status        `json:"plugins"`
		Decisions map[policy.Class]string `json:"decisions"`
		// Suggested are the bundled official plugins not turned on yet.
		Suggested []SuggestedPluginJSON `json:"suggested"`
	}{Plugins: list, Decisions: decisions, Suggested: a.suggestedPlugins(r.Context())})
}

// pluginCommand runs a command of a plugin, through policy. One policy holds
// for approval answers once it is decided. A dangerous one needs the session
// to have entered the admin password again within ReauthTTL.
func (a *api) pluginCommand(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad_request", "content type must be application/json")
		return
	}
	var req plugins.CommandRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPluginCommandBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `body must be a command: {"command": "turn_on", "device": "lamp", "args": {}}`)
		return
	}
	res, err := a.plugins.CommandReauth(r.Context(), policy.ActorWeb, remoteHost(r), r.PathValue("name"), req, a.recentAuth(r))
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case errors.Is(err, plugins.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such plugin")
	case errors.Is(err, plugins.ErrBadRequest):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	// errReauthRequired wraps policy.ErrDenied: it goes first, so the web UI
	// asks for the password.
	case errors.Is(err, errReauthRequired):
		writeError(w, http.StatusForbidden, "reauth_required", "enter the admin password again to do this")
	case errors.Is(err, policy.ErrDenied):
		writeError(w, http.StatusForbidden, "forbidden", "denied by policy")
	case errors.Is(err, automation.ErrOutcomeUnknown):
		writeError(w, http.StatusBadGateway, "outcome_unknown", err.Error())
	case errors.Is(err, plugins.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the plugin is not running")
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w)
	default:
		writeError(w, http.StatusBadGateway, "plugin_error", err.Error())
	}
}
