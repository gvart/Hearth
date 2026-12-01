// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Plugin instances (plugin-ecosystem.md §3), the API's side: each
// configured connection of an installed hub plugin, with its settings,
// its secrets and the hosts its settings grant. Creating or updating one is
// plugin.instance.create or .update, dangerous, with the password again: it
// stores credentials and grants hosts. Removing one is plugin.instance.remove,
// safe. A secret is never answered, logged or audited: the API says which
// secret fields are set, and a secret is replaced by sending a new value.
//
//	GET    /api/v1/plugins/{name}/instances
//	POST   /api/v1/plugins/{name}/instances          {"instance", "settings"}
//	POST   /api/v1/plugins/{name}/instances/review   the same, or {"instance", "settings", "clear_secrets"}: what it would grant
//	PUT    /api/v1/plugins/{name}/instances/{id}     {"settings", "clear_secrets"}
//	DELETE /api/v1/plugins/{name}/instances/{id}

// PluginInstanceJSON is an instance as the API shows it: never a secret's
// value.
type PluginInstanceJSON struct {
	Plugin   string         `json:"plugin"`
	Instance string         `json:"instance"`
	Settings map[string]any `json:"settings"`
	// Secrets are the plugin's secret fields, each "set" or "unset".
	Secrets map[string]string `json:"secrets"`
	// Hosts are the host:port its settings grant: it will reach them.
	Hosts     []string  `json:"hosts"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// PluginInstancesJSON answers GET .../instances.
type PluginInstancesJSON struct {
	Plugin string `json:"plugin"`
	// Instances is one or many.
	Instances string                  `json:"instances"`
	Schema    *plugins.SettingsSchema `json:"settings_schema,omitempty"`
	List      []PluginInstanceJSON    `json:"list"`
	// Decisions are what policy decides now for this session: create,
	// update and remove.
	Decisions map[string]string `json:"decisions"`
}

// PluginInstanceRequest creates, updates or reviews an instance.
type PluginInstanceRequest struct {
	Instance     string                     `json:"instance"`
	Settings     map[string]json.RawMessage `json:"settings"`
	ClearSecrets []string                   `json:"clear_secrets,omitempty"`
}

// PluginInstanceReviewJSON is what a create or an update would store and
// grant.
type PluginInstanceReviewJSON struct {
	Action string `json:"action"`
	// Settings are the plain settings it stores, defaults filled in.
	Settings map[string]any `json:"settings"`
	// Hosts are every host:port it will reach; HostsAdded those it did not
	// before: each is a new grant.
	Hosts      []string `json:"hosts"`
	HostsAdded []string `json:"hosts_added"`
	// SecretsSet and SecretsCleared are the secret fields it sets and
	// clears: names only.
	SecretsSet     []string `json:"secrets_set"`
	SecretsCleared []string `json:"secrets_cleared"`
	// HostsChanged is an update that reaches other hosts: the secrets not
	// given again are among SecretsCleared, so none goes where it was not
	// typed for.
	HostsChanged bool `json:"hosts_changed"`
	// Pins are the certificate pins it sets, host:port to the fingerprint
	// (AA:BB:…); PinsChanged the hosts whose pin an update sets, changes
	// or removes: their secrets not given again are among SecretsCleared.
	Pins        map[string]string `json:"pins"`
	PinsChanged []string          `json:"pins_changed"`
	// TrustChanged are the trust fields (a CA, a TLS server name) an update
	// changes: their secrets not given again are among SecretsCleared.
	TrustChanged []string `json:"trust_changed"`
}

func (a *api) pluginInstanceRoutes(mux *http.ServeMux) {
	if a.registryPlugins == nil {
		return
	}
	mux.Handle("GET /api/v1/plugins/{name}/instances", a.auth(a.listPluginInstances))
	mux.Handle("POST /api/v1/plugins/{name}/instances", a.auth(a.createPluginInstance))
	mux.Handle("POST /api/v1/plugins/{name}/instances/review", a.auth(a.reviewPluginInstance))
	mux.Handle("PUT /api/v1/plugins/{name}/instances/{id}", a.auth(a.updatePluginInstance))
	mux.Handle("DELETE /api/v1/plugins/{name}/instances/{id}", a.auth(a.removePluginInstance))
}

// installedPlugin is the installed plugin the request names, answered 404
// if there is none.
func (a *api) installedPlugin(w http.ResponseWriter, r *http.Request) (plugins.Installed, bool) {
	in, ok, err := a.registryPlugins.Installs.Get(r.Context(), r.PathValue("name"))
	if err != nil {
		a.writeActionError(w, r, "read the installed plugin", err)
		return plugins.Installed{}, false
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no hub plugin of that name is installed")
		return plugins.Installed{}, false
	}
	return in, true
}

func instanceJSON(e plugins.IndexEntry, p store.PluginInstance) PluginInstanceJSON {
	j := PluginInstanceJSON{
		Plugin: p.Plugin, Instance: p.Instance, Settings: map[string]any{}, Secrets: map[string]string{},
		Hosts: nonNilArgs(p.Hosts), CreatedAt: p.CreatedAt, CreatedBy: p.CreatedBy, UpdatedAt: p.UpdatedAt,
		UpdatedBy: p.UpdatedBy,
	}
	_ = json.Unmarshal(p.Settings, &j.Settings) // the hub wrote it
	for _, f := range e.Schema.SecretFields() {
		j.Secrets[f] = "unset"
	}
	for _, f := range p.Secrets {
		j.Secrets[f] = "set"
	}
	return j
}

func (a *api) listPluginInstances(w http.ResponseWriter, r *http.Request) {
	in, ok := a.installedPlugin(w, r)
	if !ok {
		return
	}
	e := in.Effective()
	list, err := a.store.PluginInstances().List(r.Context(), e.Name)
	if err != nil {
		a.writeActionError(w, r, "list the plugin's instances", err)
		return
	}
	out := PluginInstancesJSON{
		Plugin: e.Name, Instances: e.InstanceMode(), Schema: e.Schema, List: []PluginInstanceJSON{},
		Decisions: map[string]string{},
	}
	for k, action := range map[string]policy.Action{
		"create": policy.PluginInstanceCreate, "update": policy.PluginInstanceUpdate, "remove": policy.PluginInstanceRemove,
	} {
		out.Decisions[k], _ = a.policy.Check(policy.Request{ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: action})
	}
	for _, p := range list {
		out.List = append(out.List, instanceJSON(e, p))
	}
	writeJSON(w, http.StatusOK, out)
}

// planInstance plans the create (id from the body) or the update (id from
// the path) of an instance of the plugin the request names; a review plans
// either, by whether the instance exists.
func (a *api) planInstance(w http.ResponseWriter, r *http.Request, update, review bool) (plugins.InstanceChange, bool) {
	ctx := r.Context()
	var req PluginInstanceRequest
	if !decodeJSON(w, r, registryBody, &req, `{"instance": "...", "settings": {...}, "clear_secrets": [...]}`) {
		return plugins.InstanceChange{}, false
	}
	in, ok := a.installedPlugin(w, r)
	if !ok {
		return plugins.InstanceChange{}, false
	}
	id := req.Instance
	if update {
		id = r.PathValue("id")
	}
	if id == "" && in.Effective().InstanceMode() == plugins.InstancesOne {
		id = plugins.DefaultInstance
	}
	list, err := a.store.PluginInstances().List(ctx, in.Entry.Name)
	if err != nil {
		a.writeActionError(w, r, "list the plugin's instances", err)
		return plugins.InstanceChange{}, false
	}
	var prev *store.PluginInstance
	for i := range list {
		if list[i].Instance == id {
			prev = &list[i]
		}
	}
	switch {
	case update && prev == nil:
		writeError(w, http.StatusNotFound, "not_found", "the plugin has no instance of that id")
		return plugins.InstanceChange{}, false
	case !update && prev != nil && !review:
		writeError(w, http.StatusConflict, "instance_exists", "the plugin has an instance of that id: update it instead")
		return plugins.InstanceChange{}, false
	}
	c, err := plugins.PlanInstance(in.Effective(), id, plugins.InstanceInput{Settings: req.Settings, ClearSecrets: req.ClearSecrets},
		prev, len(list))
	if err != nil {
		writeInstanceError(w, err)
		return plugins.InstanceChange{}, false
	}
	return c, true
}

func (a *api) reviewPluginInstance(w http.ResponseWriter, r *http.Request) {
	c, ok := a.planInstance(w, r, false, true)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, PluginInstanceReviewJSON{
		Action: string(c.Action), Settings: c.Settings, Hosts: c.Hosts, HostsAdded: c.Added, SecretsSet: c.SetSecrets,
		SecretsCleared: c.Cleared, HostsChanged: c.HostsChanged, Pins: c.Pins, PinsChanged: c.PinsChanged,
		TrustChanged: c.TrustChanged,
	})
}

func (a *api) createPluginInstance(w http.ResponseWriter, r *http.Request) {
	a.writePluginInstance(w, r, false)
}

func (a *api) updatePluginInstance(w http.ResponseWriter, r *http.Request) {
	a.writePluginInstance(w, r, true)
}

// writePluginInstance creates or updates an instance: refused, and
// audited, unless the session entered the password again; then checked
// against the plugin's settings, decided by policy, its secrets sealed and
// written, and the plugin's instances synced.
func (a *api) writePluginInstance(w http.ResponseWriter, r *http.Request, update bool) {
	ctx := r.Context()
	action := policy.PluginInstanceCreate
	if update {
		action = policy.PluginInstanceUpdate
	}
	if a.reauthUntil(r).IsZero() {
		err := a.policy.Do(ctx, a.webActor(r, policy.Request{Action: action, Target: r.PathValue("name")}),
			func(context.Context) error { return nil })
		a.writeActionError(w, r, "configure the plugin instance", err)
		return
	}
	c, ok := a.planInstance(w, r, update, false)
	if !ok {
		return
	}
	if len(c.SetSecrets) > 0 && a.pluginSecrets == nil {
		writeError(w, http.StatusConflict, "no_sealer", "this hub holds no CA key: configure the instance on a master")
		return
	}
	by := policy.ActorWeb + "/" + remoteHost(r)
	if err := a.policy.Do(ctx, a.webActor(r, c.Request()), func(ctx context.Context) error {
		return c.Write(ctx, a.store, a.pluginSecrets, by, a.now())
	}); err != nil {
		if errors.Is(err, plugins.ErrInstanceExists) || errors.Is(err, plugins.ErrNoInstance) {
			writeInstanceError(w, err)
			return
		}
		a.writeActionError(w, r, "configure the plugin instance", err)
		return
	}
	a.log.InfoContext(ctx, "plugin instance configured", "plugin", c.Plugin, "instance", c.Instance,
		"hosts", c.Hosts, "secrets_set", c.SetSecrets)
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	p, _, err := a.store.PluginInstances().Get(ctx, c.Plugin, c.Instance)
	if err != nil {
		a.writeActionError(w, r, "read the plugin instance", err)
		return
	}
	in, _, _ := a.registryPlugins.Installs.Get(ctx, c.Plugin)
	status := http.StatusOK
	if !update {
		status = http.StatusCreated
	}
	writeJSON(w, status, instanceJSON(in.Effective(), p))
}

func (a *api) removePluginInstance(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	in, ok := a.installedPlugin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, ok, err := a.store.PluginInstances().Get(ctx, in.Entry.Name, id); err != nil || !ok {
		if err != nil {
			a.writeActionError(w, r, "read the plugin instance", err)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "the plugin has no instance of that id")
		return
	}
	req := a.webActor(r, policy.Request{
		Action: policy.PluginInstanceRemove, Target: in.Entry.Name + "/" + id,
		Detail: map[string]any{"plugin": in.Entry.Name, "instance": id},
	})
	req.Precheck = nil
	if err := a.policy.Do(ctx, req, func(ctx context.Context) error {
		return a.store.PluginInstances().Remove(ctx, in.Entry.Name, id)
	}); err != nil {
		a.writeActionError(w, r, "remove the plugin instance", err)
		return
	}
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	w.WriteHeader(http.StatusNoContent)
}

// writeInstanceError answers an instance the hub refuses.
func writeInstanceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugins.ErrInstanceExists):
		writeError(w, http.StatusConflict, "instance_exists", err.Error())
	case errors.Is(err, plugins.ErrNoInstance):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "invalid_instance", err.Error())
	}
}
