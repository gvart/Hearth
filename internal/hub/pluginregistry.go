// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// The plugin registry (#75), the API's side: the plugins a signed index
// offers, those installed on this hub, and installing, updating and
// removing them, each through policy (plugin.registry.install and .update
// are dangerous and need the password again; .remove is safe) and audited.
// The hub installs only what it shows: the caller names the version and the
// SHA-256 it reviewed, and the hub refuses if the signed index now says
// otherwise.
//
// An install or update may carry settings (#420): args, and hosts added to
// or dropped from those the index grants. The caller reviews them first
// (POST .../review answers the entry the plugin would run, and its digest)
// and confirms that digest, so the hub installs only what was shown, every
// host the operator added included. Changing an installed plugin's settings
// is plugin.registry.settings, dangerous too.

// registryFetchTimeout bounds reading the index and a module for a request.
const registryFetchTimeout = time.Minute

// RegistryEntryJSON is a plugin as an index offers it, or as installed.
type RegistryEntryJSON struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Author      string `json:"author,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	License     string `json:"license,omitempty"`
	Runtime     string `json:"runtime"`
	SHA256      string `json:"sha256"`
	// Digest names the whole entry: an install or update confirms it.
	Digest       string                `json:"digest"`
	Memory       int                   `json:"memory"`
	Capabilities []string              `json:"capabilities"`
	Commands     []plugins.CommandSpec `json:"commands"`
	// HTTPAllow are the hosts the plugin may reach: its only access
	// outside its sandbox.
	HTTPAllow []string `json:"http_allow"`
	// Args are what the plugin is started with.
	Args []string `json:"args"`
	// Versions are every version the index lists of the plugin, newest
	// first: on an entry of Available only.
	Versions []string `json:"versions,omitempty"`
}

func registryEntryJSON(e plugins.IndexEntry) RegistryEntryJSON {
	commands := e.Commands
	if commands == nil {
		commands = []plugins.CommandSpec{}
	}
	caps := e.Capabilities
	if caps == nil {
		caps = []string{}
	}
	return RegistryEntryJSON{
		Name: e.Name, Version: e.Version, Description: e.Description, Author: e.Author, Homepage: e.Homepage,
		License: e.License, Runtime: e.Runtime, SHA256: e.SHA256, Digest: e.Digest(), Memory: e.MemoryMiB(),
		Capabilities: caps, Commands: commands, HTTPAllow: plugins.HTTPAllow(e.Host), Args: nonNilArgs(e.Args),
	}
}

func nonNilArgs(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// InstalledPluginJSON is a plugin installed from a registry: its entry is
// the one it runs, its settings applied.
type InstalledPluginJSON struct {
	RegistryEntryJSON
	// Settings are the operator's; IndexHTTPAllow the hosts its index entry
	// grants.
	Settings       plugins.Settings `json:"settings"`
	IndexHTTPAllow []string         `json:"index_http_allow"`
	Source         string           `json:"source"`
	InstalledAt    time.Time        `json:"installed_at"`
	InstalledBy    string           `json:"installed_by"`
	// Update is the newer version the index offers, if any; never an older.
	Update *RegistryEntryJSON `json:"update,omitempty"`
	// Error is why the hub does not run it, if it does not.
	Error string `json:"error,omitempty"`
}

// PluginRegistryJSON answers GET /api/v1/plugin-registry.
type PluginRegistryJSON struct {
	// Enabled is false without a configured index: installed plugins are
	// still listed, run and removable.
	Enabled bool   `json:"enabled"`
	Source  string `json:"source,omitempty"`
	// Keys are the ids of the trusted index keys.
	Keys      []string              `json:"keys"`
	Installed []InstalledPluginJSON `json:"installed"`
	// Available are the newest version of each plugin the index offers.
	Available []RegistryEntryJSON `json:"available"`
	// IndexError is why the index could not be read or trusted.
	IndexError string `json:"index_error,omitempty"`
	// Decisions are what policy decides now for this session: install,
	// update, remove and settings.
	Decisions map[string]string `json:"decisions"`
}

// RegistryChangeRequest is the body of an install or an update: the
// plugin, and the version, SHA-256 and entry digest the caller reviewed.
type RegistryChangeRequest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Digest  string `json:"digest"`
	// AllowDowngrade allows an update to an older version.
	AllowDowngrade bool `json:"allow_downgrade"`
	// Settings are the operator's; the digest is then the one review
	// answered for them.
	Settings plugins.Settings `json:"settings"`
}

// RegistryReviewRequest asks what an install, an update or a settings
// change would run, before the caller confirms it.
type RegistryReviewRequest struct {
	// Action is install, update or settings.
	Action string `json:"action"`
	Name   string `json:"name"`
	// Version is the version to install or update to; the newest if empty.
	// Not for settings.
	Version        string           `json:"version"`
	AllowDowngrade bool             `json:"allow_downgrade"`
	Settings       plugins.Settings `json:"settings"`
}

// RegistryReviewJSON is what a change would run: the entry, its settings
// applied, and the digest that confirms it.
type RegistryReviewJSON struct {
	Entry RegistryEntryJSON `json:"entry"`
	// Settings are the request's, normalized.
	Settings plugins.Settings `json:"settings"`
	// IndexHTTPAllow are the hosts the index entry grants; AddedHosts and
	// DroppedHosts the settings' change of them.
	IndexHTTPAllow []string `json:"index_http_allow"`
	AddedHosts     []string `json:"added_hosts"`
	DroppedHosts   []string `json:"dropped_hosts"`
	// PreviousVersion is the version installed, for an update or settings.
	PreviousVersion string `json:"previous_version,omitempty"`
	// Downgrade is an update to an older version.
	Downgrade bool `json:"downgrade"`
}

// RegistrySettingsRequest changes an installed plugin's settings: the
// SHA-256 installed and the digest review answered.
type RegistrySettingsRequest struct {
	Name     string           `json:"name"`
	SHA256   string           `json:"sha256"`
	Digest   string           `json:"digest"`
	Settings plugins.Settings `json:"settings"`
}

// registryBody bounds a change's body: 32 hosts and 32 args of 1 KiB fit.
const registryBody = 64 << 10

func (a *api) pluginRegistryRoutes(mux *http.ServeMux) {
	if a.registryPlugins == nil {
		return
	}
	mux.Handle("GET /api/v1/plugin-registry", a.auth(a.getPluginRegistry))
	mux.Handle("POST /api/v1/plugin-registry/install", a.auth(a.installRegistryPlugin))
	mux.Handle("POST /api/v1/plugin-registry/update", a.auth(a.updateRegistryPlugin))
	mux.Handle("POST /api/v1/plugin-registry/review", a.auth(a.reviewRegistryPlugin))
	mux.Handle("POST /api/v1/plugin-registry/settings", a.auth(a.setRegistryPluginSettings))
	mux.Handle("DELETE /api/v1/plugin-registry/{name}", a.auth(a.removeRegistryPlugin))
}

func (a *api) getPluginRegistry(w http.ResponseWriter, r *http.Request) {
	out := PluginRegistryJSON{Keys: []string{}, Installed: []InstalledPluginJSON{}, Available: []RegistryEntryJSON{}, Decisions: map[string]string{}}
	for k, action := range map[string]policy.Action{
		"install": policy.PluginRegistryInstall, "update": policy.PluginRegistryUpdate, "remove": policy.PluginRegistryRemove,
		"settings": policy.PluginRegistrySettings,
	} {
		out.Decisions[k], _ = a.policy.Check(policy.Request{ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: action})
	}
	installed, err := a.registryPlugins.Store.List()
	if err != nil && len(installed) == 0 {
		a.writeActionError(w, r, "list the installed plugins", err)
		return
	}
	var idx *plugins.Index
	if reg := a.pluginRegistry; reg != nil {
		out.Enabled, out.Source = true, reg.Source
		for _, k := range reg.Keys {
			out.Keys = append(out.Keys, plugins.KeyID(k))
		}
		ctx, cancel := context.WithTimeout(r.Context(), registryFetchTimeout)
		idx, err = reg.Fetch(ctx)
		cancel()
		if err != nil {
			out.IndexError = err.Error()
			idx = nil
		}
	}
	if idx != nil {
		for _, e := range idx.Newest() {
			j := registryEntryJSON(e)
			for _, v := range idx.Versions(e.Name) {
				j.Versions = append(j.Versions, v.Version)
			}
			out.Available = append(out.Available, j)
		}
	}
	errs := a.registryPlugins.Errors()
	for _, in := range installed {
		j := InstalledPluginJSON{
			RegistryEntryJSON: registryEntryJSON(in.Effective()), Settings: in.Settings,
			IndexHTTPAllow: plugins.HTTPAllow(in.Entry.Host), Source: in.Source,
			InstalledAt: in.InstalledAt, InstalledBy: in.InstalledBy, Error: errs[in.Entry.Name],
		}
		if idx != nil {
			if e, ok := idx.Latest(in.Entry.Name); ok && plugins.CompareVersions(e.Version, in.Entry.Version) > 0 {
				u := registryEntryJSON(e)
				j.Update = &u
			}
		}
		out.Installed = append(out.Installed, j)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) installRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	a.changeRegistryPlugin(w, r, policy.PluginRegistryInstall)
}

func (a *api) updateRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	a.changeRegistryPlugin(w, r, policy.PluginRegistryUpdate)
}

// changeRegistryPlugin installs or updates a plugin: refused, and audited,
// unless the session entered the password again; then the signed index is
// read again, the entry checked against what the caller reviewed, the
// module downloaded and checked against its SHA-256, and only then is the
// change decided by policy and written.
func (a *api) changeRegistryPlugin(w http.ResponseWriter, r *http.Request, action policy.Action) {
	ctx := r.Context()
	var req RegistryChangeRequest
	if !decodeJSON(w, r, registryBody, &req, `{"name": "...", "version": "...", "sha256": "...", "digest": "...", "settings": {...}}`) {
		return
	}
	actor := func(p policy.Request) policy.Request {
		p.ActorKind, p.ActorID, p.Precheck = policy.ActorWeb, remoteHost(r), a.recentAuth(r)
		return p
	}
	// Refused, and audited, before anything is fetched.
	if a.reauthUntil(r).IsZero() {
		err := a.policy.Do(ctx, actor(policy.Request{Action: action, Target: req.Name}), func(context.Context) error { return nil })
		a.writeActionError(w, r, "change the plugin", err)
		return
	}
	if req.Name == "" || !plugins.ValidVersion(req.Version) || !plugins.ValidSHA256(req.SHA256) || !plugins.ValidSHA256(req.Digest) {
		writeError(w, http.StatusBadRequest, "bad_request", "name, and the version, sha256 and digest reviewed are required")
		return
	}
	if a.pluginRegistry == nil {
		writeError(w, http.StatusConflict, "registry_off", plugins.ErrRegistryOff.Error()+": start the hub with --plugin-index and --plugin-index-key")
		return
	}
	if a.plugins != nil && a.plugins.Configured(req.Name) {
		writeError(w, http.StatusConflict, "conflict", "a plugin of that name runs from the hub's --plugin flags")
		return
	}
	fctx, cancel := context.WithTimeout(ctx, registryFetchTimeout)
	defer cancel()
	st := a.registryPlugins.Store
	c, err := a.planRegistryChange(fctx, action, req.Name, req.Version, req.AllowDowngrade, req.Settings)
	if err == nil {
		err = c.Confirmed(req.Version, req.SHA256, req.Digest)
	}
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	module, err := a.pluginRegistry.Download(fctx, c.Entry)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	by := policy.ActorWeb + "/" + remoteHost(r)
	if err := a.policy.Do(ctx, actor(c.Request()), func(context.Context) error {
		return st.Put(c.Entry, c.Settings, module, c.Source, by, a.now())
	}); err != nil {
		a.writeActionError(w, r, "install the plugin", err)
		return
	}
	a.log.InfoContext(ctx, "registry plugin installed", "plugin", c.Entry.Name, "version", c.Entry.Version, "sha256", c.Entry.SHA256)
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	status := http.StatusOK
	if action == policy.PluginRegistryInstall {
		status = http.StatusCreated
	}
	writeJSON(w, status, registryEntryJSON(c.Effective()))
}

// planRegistryChange plans an install, an update (both from the signed
// index, read again) or a settings change, with settings.
func (a *api) planRegistryChange(ctx context.Context, action policy.Action, name, version string, allowDowngrade bool,
	settings plugins.Settings,
) (plugins.Change, error) {
	st := a.registryPlugins.Store
	if action == policy.PluginRegistrySettings {
		return plugins.PlanSettings(st, name, settings)
	}
	if a.pluginRegistry == nil {
		return plugins.Change{}, plugins.ErrRegistryOff
	}
	idx, err := a.pluginRegistry.Fetch(ctx)
	if err != nil {
		return plugins.Change{}, err
	}
	var c plugins.Change
	if action == policy.PluginRegistryInstall {
		c, err = plugins.PlanInstall(idx, a.pluginRegistry.Source, st, name, version)
	} else {
		c, err = plugins.PlanUpdate(idx, a.pluginRegistry.Source, st, name, version, allowDowngrade)
	}
	if err != nil {
		return plugins.Change{}, err
	}
	return c.WithSettings(settings)
}

// reviewRegistryPlugin answers what an install, an update or a settings
// change would run, and the digest that confirms it. It changes nothing.
func (a *api) reviewRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	var req RegistryReviewRequest
	if !decodeJSON(w, r, registryBody, &req, `{"action": "install|update|settings", "name": "...", "version": "...", "settings": {...}}`) {
		return
	}
	action, ok := map[string]policy.Action{
		"install": policy.PluginRegistryInstall, "update": policy.PluginRegistryUpdate, "settings": policy.PluginRegistrySettings,
	}[req.Action]
	if !ok || req.Name == "" || (req.Version != "" && !plugins.ValidVersion(req.Version)) {
		writeError(w, http.StatusBadRequest, "bad_request", "action (install, update or settings), name and a valid version, if any, are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), registryFetchTimeout)
	defer cancel()
	c, err := a.planRegistryChange(ctx, action, req.Name, req.Version, req.AllowDowngrade, req.Settings)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	eff := c.Effective()
	out := RegistryReviewJSON{
		Entry: registryEntryJSON(eff), Settings: c.Settings, IndexHTTPAllow: plugins.HTTPAllow(c.Entry.Host),
		AddedHosts: nonNilArgs(c.Settings.AddHosts), DroppedHosts: nonNilArgs(c.Settings.DropHosts), Downgrade: c.Downgrade(),
	}
	out.Entry.Digest = c.Digest()
	if c.Previous != nil {
		out.PreviousVersion = c.Previous.Entry.Version
	}
	writeJSON(w, http.StatusOK, out)
}

// setRegistryPluginSettings changes an installed plugin's settings:
// refused, and audited, unless the session entered the password again;
// then checked against what the caller reviewed, decided by policy and
// written, and the plugin restarted with them.
func (a *api) setRegistryPluginSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req RegistrySettingsRequest
	if !decodeJSON(w, r, registryBody, &req, `{"name": "...", "sha256": "...", "digest": "...", "settings": {...}}`) {
		return
	}
	actor := func(p policy.Request) policy.Request {
		p.ActorKind, p.ActorID, p.Precheck = policy.ActorWeb, remoteHost(r), a.recentAuth(r)
		return p
	}
	if a.reauthUntil(r).IsZero() {
		err := a.policy.Do(ctx, actor(policy.Request{Action: policy.PluginRegistrySettings, Target: req.Name}), func(context.Context) error { return nil })
		a.writeActionError(w, r, "change the plugin's settings", err)
		return
	}
	if req.Name == "" || !plugins.ValidSHA256(req.SHA256) || !plugins.ValidSHA256(req.Digest) {
		writeError(w, http.StatusBadRequest, "bad_request", "name, and the sha256 and digest reviewed are required")
		return
	}
	st := a.registryPlugins.Store
	c, err := plugins.PlanSettings(st, req.Name, req.Settings)
	if err == nil {
		err = c.Confirmed("", req.SHA256, req.Digest)
	}
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	if err := a.policy.Do(ctx, actor(c.Request()), func(context.Context) error {
		return st.Reconfigure(c.Entry.Name, c.Settings)
	}); err != nil {
		a.writeActionError(w, r, "change the plugin's settings", err)
		return
	}
	a.log.InfoContext(ctx, "registry plugin settings changed", "plugin", c.Entry.Name, "added_hosts", c.Settings.AddHosts)
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	writeJSON(w, http.StatusOK, registryEntryJSON(c.Effective()))
}

func (a *api) removeRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")
	st := a.registryPlugins.Store
	in, ok, err := st.Get(name)
	if err != nil {
		a.writeActionError(w, r, "read the installed plugin", err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no plugin of that name is installed from a registry")
		return
	}
	req := plugins.RemoveRequest(in)
	req.ActorKind, req.ActorID = policy.ActorWeb, remoteHost(r)
	if err := a.policy.Do(ctx, req, func(context.Context) error { return st.Remove(name) }); err != nil {
		a.writeActionError(w, r, "remove the plugin", err)
		return
	}
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	w.WriteHeader(http.StatusNoContent)
}

// registryCodes are the registry errors the caller can act on, with their
// status and code.
var registryCodes = []struct {
	err    error
	status int
	code   string
}{
	{plugins.ErrIndexSignature, http.StatusBadGateway, "index_untrusted"},
	{plugins.ErrPinMismatch, http.StatusBadGateway, "pin_mismatch"},
	{plugins.ErrIndexChanged, http.StatusConflict, "index_changed"},
	{plugins.ErrModuleChanged, http.StatusConflict, "module_changed"},
	{plugins.ErrNotInIndex, http.StatusNotFound, "not_in_index"},
	{plugins.ErrInstalled, http.StatusConflict, "installed"},
	{plugins.ErrNotInstalled, http.StatusNotFound, "not_installed"},
	{plugins.ErrDowngrade, http.StatusConflict, "downgrade"},
	{plugins.ErrUpToDate, http.StatusConflict, "up_to_date"},
	{plugins.ErrRegistryOff, http.StatusConflict, "registry_off"},
	{plugins.ErrSettings, http.StatusBadRequest, "invalid_settings"},
	{plugins.ErrSettingsUnchanged, http.StatusConflict, "settings_unchanged"},
}

// writeRegistryError answers a registry error.
func writeRegistryError(w http.ResponseWriter, err error) {
	for _, c := range registryCodes {
		if errors.Is(err, c.err) {
			writeError(w, c.status, c.code, err.Error())
			return
		}
	}
	writeError(w, http.StatusBadGateway, "registry_unavailable", err.Error())
}
