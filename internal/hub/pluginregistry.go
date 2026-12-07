// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Hub plugins (#75, plugin-ecosystem.md §1, §2), the API's side: the
// indexes (official and community built in, custom ones the admin adds),
// the plugins they offer, the drop-ins found in plugins.d, those installed
// in the cluster, and installing, updating and removing them, from an
// index, a GitHub repo release or a drop-in, each through policy
// (plugin.registry.install and .update are dangerous and need the password
// again; .remove is safe) and audited, with the tier and the source in the
// entry. The hub installs only what it shows: the caller names the
// version, the SHA-256 and the digest it reviewed, and the hub refuses if
// the source now says otherwise.
//
// An install or update may carry settings (#420): args, and hosts added to
// or dropped from those the entry grants. The caller reviews them first
// (POST .../review) and confirms the digest it answered. Changing an
// installed plugin's settings is plugin.registry.settings, dangerous too.
//
// Adding an index is plugin.index.add, dangerous, with the password again;
// removing one is plugin.index.remove, safe.

// registryFetchTimeout bounds reading the indexes and a module for a
// request.
const registryFetchTimeout = time.Minute

// RegistryEntryJSON is a plugin as a source offers it, or as installed.
type RegistryEntryJSON struct {
	Name string `json:"name"`
	// Label is what its ui calls it, such as Pi-hole: the web UI names it
	// by Label, by Name when Label is empty.
	Label       string `json:"label,omitempty"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Author      string `json:"author,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
	License     string `json:"license,omitempty"`
	Runtime     string `json:"runtime"`
	SHA256      string `json:"sha256"`
	// Digest names the whole change: an install or update confirms it.
	Digest       string                `json:"digest"`
	Memory       int                   `json:"memory"`
	Capabilities []string              `json:"capabilities"`
	Commands     []plugins.CommandSpec `json:"commands"`
	// HTTPAllow are the hosts the plugin may reach: its only access
	// outside its sandbox.
	HTTPAllow []string `json:"http_allow"`
	// Args are what the plugin is started with.
	Args []string `json:"args"`
	// Tier is official, community or custom; Kind index, repo or dropin;
	// Index the index offering it (for kind index).
	Tier  string `json:"tier"`
	Kind  string `json:"kind"`
	Index string `json:"index,omitempty"`
	// Repo, RepoID and Tag are a GitHub release's.
	Repo   string `json:"repo,omitempty"`
	RepoID int64  `json:"repo_id,omitempty"`
	Tag    string `json:"tag,omitempty"`
	// Versions are every version the index lists of the plugin, newest
	// first: on an entry of Available only.
	Versions []string `json:"versions,omitempty"`
	// Permissions are its permission atoms (plugin-ecosystem.md §3), and
	// Risk the hub's rating of them, with its reasons.
	Permissions []string     `json:"permissions"`
	Risk        plugins.Risk `json:"risk"`
	// PermissionsAdded are the atoms an update grants that the release
	// installed does not, and NeedsPassword whether confirming it asks for
	// the password again: on an installed plugin's Update only.
	PermissionsAdded []string `json:"permissions_added,omitempty"`
	NeedsPassword    *bool    `json:"needs_password,omitempty"`
	// Kinds and Instances are manifest v2's; SettingsSchema the settings of
	// an instance, SecretFields the names of its secret fields.
	Kinds          []string                `json:"kinds"`
	Instances      string                  `json:"instances"`
	SettingsSchema *plugins.SettingsSchema `json:"settings_schema,omitempty"`
	SecretFields   []string                `json:"secret_fields"`
	// Example marks a plugin that only shows how plugins work.
	Example bool `json:"example,omitempty"`
	// Suggest are the discovered hosts the web UI offers the plugin for
	// (Network: Add to <plugin>): a hint, never a grant.
	Suggest *plugins.Suggest `json:"suggest,omitempty"`
	// Unavailable is why an official plugin of this release cannot be
	// turned on: it is in the plugins archive, which this hub does not have
	// or refused. On an entry of Available only.
	Unavailable string `json:"unavailable,omitempty"`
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
		Name: e.Name, Label: e.Label(), Version: e.Version, Description: e.Description, Author: e.Author, Homepage: e.Homepage,
		License: e.License, Runtime: e.Runtime, SHA256: e.SHA256, Digest: e.Digest(), Memory: e.MemoryMiB(),
		Capabilities: caps, Commands: commands, HTTPAllow: plugins.HTTPAllow(e.Host), Args: nonNilArgs(e.Args),
		Repo: e.Repo, RepoID: e.RepoID, Permissions: plugins.AtomTexts(e.Atoms()), Risk: e.Risk(),
		Kinds: nonNilArgs(e.Kinds), Instances: e.InstanceMode(), SettingsSchema: e.Schema,
		SecretFields: nonNilArgs(e.Schema.SecretFields()), Example: e.Example, Suggest: e.Suggest,
	}
}

// changeJSON is the entry change c installs, its digest the one that
// confirms c.
func changeJSON(c plugins.Change) RegistryEntryJSON {
	j := registryEntryJSON(c.Effective())
	j.Digest, j.Tier, j.Kind, j.Tag = c.Digest(), c.Tier, c.Kind, c.Tag
	if c.Kind == plugins.KindIndex {
		j.Index = c.Source
	}
	return j
}

func nonNilArgs(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// InstalledPluginJSON is a hub plugin installed in the cluster: its entry
// is the one it runs, its settings applied.
type InstalledPluginJSON struct {
	RegistryEntryJSON
	// Settings are the operator's; IndexHTTPAllow the hosts its entry
	// grants.
	Settings       plugins.Settings `json:"settings"`
	IndexHTTPAllow []string         `json:"index_http_allow"`
	// Source is the index's name, the repo or the drop-in's directory.
	Source      string    `json:"source"`
	InstalledAt time.Time `json:"installed_at"`
	InstalledBy string    `json:"installed_by"`
	// Revoked is why an index revoked it: it never runs again.
	Revoked string `json:"revoked,omitempty"`
	// Update is the newer version its index offers, if any; never an
	// older.
	Update *RegistryEntryJSON `json:"update,omitempty"`
	// Error is why the hub does not run it, if it does not.
	Error string `json:"error,omitempty"`
}

// PluginIndexJSON is an index the hub reads.
type PluginIndexJSON struct {
	// ID names it in DELETE .../indexes/{id}; Name is what an install
	// names (official, community, or its URL).
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	Tier string `json:"tier"`
	// Builtin is compiled in: it cannot be removed.
	Builtin bool `json:"builtin"`
	// Keys are the ids of its trusted keys.
	Keys   []string `json:"keys"`
	Serial int64    `json:"serial,omitempty"`
	// Plugins is how many plugins it lists.
	Plugins int `json:"plugins"`
	// Warning is set for an index read but expired; Error is why it could
	// not be read or trusted.
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
	// Unpublished is a built-in index its publisher has not published yet
	// (404): nothing to read, not an error.
	Unpublished bool   `json:"unpublished,omitempty"`
	AddedBy     string `json:"added_by,omitempty"`
}

// DropInJSON is a drop-in directory of plugins.d.
type DropInJSON struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	// Description is its manifest's (manifest 2), shown before it is
	// enabled.
	Description   string `json:"description,omitempty"`
	Dir           string `json:"dir"`
	Runtime       string `json:"runtime,omitempty"`
	Digest        string `json:"digest,omitempty"`
	ProgramSHA256 string `json:"program_sha256,omitempty"`
	// Enabled is installed; Changed installed and changed on disk since.
	Enabled bool `json:"enabled"`
	Changed bool `json:"changed"`
	// Error is why it cannot be enabled.
	Error string `json:"error,omitempty"`
}

// PluginRegistryJSON answers GET /api/v1/plugin-registry.
type PluginRegistryJSON struct {
	// Enabled is false without any index: installed plugins are still
	// listed, run and removable, and repos and drop-ins installed.
	Enabled bool `json:"enabled"`
	// Source and Keys are the first index's, Keys every index's key ids.
	Source  string            `json:"source,omitempty"`
	Keys    []string          `json:"keys"`
	Indexes []PluginIndexJSON `json:"indexes"`
	// Installed are every hub plugin installed in the cluster.
	Installed []InstalledPluginJSON `json:"installed"`
	// Available are the newest version of each plugin each index offers.
	Available []RegistryEntryJSON `json:"available"`
	// DropIns are the directories of plugins.d.
	DropIns []DropInJSON `json:"dropins"`
	// IndexError is why an index could not be read or trusted.
	IndexError string `json:"index_error,omitempty"`
	// Decisions are what policy decides now for this session: install,
	// update, remove, settings, index_add and index_remove.
	Decisions map[string]string `json:"decisions"`
}

// RegistryChangeRequest is the body of an install or an update: the
// plugin, where from, and the version, SHA-256 and digest the caller
// reviewed.
type RegistryChangeRequest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Digest  string `json:"digest"`
	// Index installs from that index (its name); empty, from the first
	// that lists the plugin. Repo installs a GitHub release instead
	// (github.com/owner/repo[@tag]), DropIn the drop-in of that name.
	Index  string `json:"index,omitempty"`
	Repo   string `json:"repo,omitempty"`
	DropIn bool   `json:"dropin,omitempty"`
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
	// Name is the plugin; for a repo install, the name is the release's.
	Name   string `json:"name"`
	Index  string `json:"index,omitempty"`
	Repo   string `json:"repo,omitempty"`
	DropIn bool   `json:"dropin,omitempty"`
	// Version is the version to install or update to; the newest if empty.
	// Not for settings, a repo or a drop-in.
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
	// IndexHTTPAllow are the hosts the entry grants; AddedHosts and
	// DroppedHosts the settings' change of them.
	IndexHTTPAllow []string `json:"index_http_allow"`
	AddedHosts     []string `json:"added_hosts"`
	DroppedHosts   []string `json:"dropped_hosts"`
	// Source is the index's name, the repo or the drop-in's directory.
	Source string `json:"source"`
	// PreviousVersion is the version installed, for an update or settings.
	PreviousVersion string `json:"previous_version,omitempty"`
	// Downgrade is an update to an older version.
	Downgrade bool `json:"downgrade"`
	// PermissionsAdded are the atoms the change grants that the release
	// installed does not (every atom of an install), and NeedsPassword
	// whether confirming it asks for the password again: an update of a
	// WASM plugin whose permissions did not grow does not.
	PermissionsAdded []string `json:"permissions_added"`
	NeedsPassword    bool     `json:"needs_password"`
}

// RegistrySettingsRequest changes an installed plugin's settings: the
// SHA-256 installed and the digest review answered.
type RegistrySettingsRequest struct {
	Name     string           `json:"name"`
	SHA256   string           `json:"sha256"`
	Digest   string           `json:"digest"`
	Settings plugins.Settings `json:"settings"`
}

// PluginIndexRequest adds an index: its location and its keys.
type PluginIndexRequest struct {
	URL  string   `json:"url"`
	Keys []string `json:"keys"`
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
	mux.Handle("POST /api/v1/plugin-registry/indexes", a.auth(a.addPluginIndex))
	mux.Handle("DELETE /api/v1/plugin-registry/indexes/{id}", a.auth(a.removePluginIndex))
	mux.Handle("DELETE /api/v1/plugin-registry/{name}", a.auth(a.removeRegistryPlugin))
}

// planner plans changes against the cluster's installs and the hub's
// sources.
func (a *api) planner() plugins.Planner {
	src := a.pluginSources
	if src == nil {
		src = &plugins.Sources{Store: a.store}
	}
	return plugins.Planner{
		Installs: a.registryPlugins.Installs, Sources: src, GitHub: a.pluginGitHub, DataDir: a.registryPlugins.DataDir,
	}
}

func (a *api) getPluginRegistry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := PluginRegistryJSON{
		Keys: []string{}, Indexes: []PluginIndexJSON{}, Installed: []InstalledPluginJSON{}, Available: []RegistryEntryJSON{},
		DropIns: []DropInJSON{}, Decisions: map[string]string{},
	}
	for k, action := range map[string]policy.Action{
		"install": policy.PluginRegistryInstall, "update": policy.PluginRegistryUpdate, "remove": policy.PluginRegistryRemove,
		"settings": policy.PluginRegistrySettings, "index_add": policy.PluginIndexAdd, "index_remove": policy.PluginIndexRemove,
	} {
		out.Decisions[k], _ = a.policy.Check(policy.Request{ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: action})
	}
	p := a.planner()
	installed, err := p.Installs.List(ctx)
	if err != nil && len(installed) == 0 {
		a.writeActionError(w, r, "list the installed plugins", err)
		return
	}
	rows := map[string]store.PluginIndex{}
	if list, err := a.store.PluginIndexes().List(ctx); err == nil {
		for _, ix := range list {
			rows[ix.URL] = ix
		}
	}
	fctx, cancel := context.WithTimeout(ctx, registryFetchTimeout)
	fetched, ferr := p.Sources.Browse(fctx)
	cancel()
	if ferr != nil {
		out.IndexError = ferr.Error()
	}
	indexes := map[string]*plugins.Index{}
	for i, f := range fetched {
		reg := f.Registry
		ij := PluginIndexJSON{
			ID: store.PluginIndexID(reg.Source), Name: reg.ID(), URL: reg.Source, Tier: reg.TierName(),
			Builtin: i < len(p.Sources.Builtin), Keys: []string{}, Warning: f.Warning,
		}
		if row, ok := rows[reg.Source]; ok {
			ij.Serial, ij.AddedBy = row.Serial, row.AddedBy
		}
		for _, k := range reg.Keys {
			ij.Keys = append(ij.Keys, plugins.KeyID(k))
			out.Keys = append(out.Keys, plugins.KeyID(k))
		}
		if out.Source == "" {
			out.Enabled, out.Source = true, reg.Source
		}
		if errors.Is(f.Err, plugins.ErrIndexNotPublished) {
			// Nothing to read yet: shown as such, not as an error.
			ij.Unpublished = true
			out.Indexes = append(out.Indexes, ij)
			continue
		}
		if f.Err != nil {
			ij.Error = f.Err.Error()
			if out.IndexError == "" {
				out.IndexError = reg.ID() + ": " + f.Err.Error()
			}
			out.Indexes = append(out.Indexes, ij)
			continue
		}
		ij.Plugins = len(f.Index.Newest())
		if f.Index.Serial > ij.Serial {
			ij.Serial = f.Index.Serial
		}
		out.Indexes = append(out.Indexes, ij)
		indexes[reg.ID()] = f.Index
		// Opening Browse reads the indexes: their revocations apply now.
		if a.pluginRefresher != nil {
			a.pluginRefresher.Apply(context.WithoutCancel(ctx), reg, f.Index, installed)
		}
		for _, e := range f.Index.Newest() {
			j := registryEntryJSON(e)
			j.Tier, j.Kind, j.Index = reg.TierName(), plugins.KindIndex, reg.ID()
			j.Digest = plugins.ChangeDigest(e, j.Tier, plugins.KindIndex, reg.ID(), "", "")
			for _, v := range f.Index.Versions(e.Name) {
				j.Versions = append(j.Versions, v.Version)
			}
			if err := reg.Unavailable(e); err != nil {
				j.Unavailable = err.Error()
			}
			out.Available = append(out.Available, j)
		}
	}
	if a.pluginRefresher != nil && len(indexes) > 0 {
		// A revocation just applied shows at once.
		if l, err := p.Installs.List(ctx); err == nil {
			installed = l
		}
	}
	errs := a.registryPlugins.Errors()
	for _, in := range installed {
		j := InstalledPluginJSON{
			RegistryEntryJSON: registryEntryJSON(in.Effective()), Settings: in.Settings,
			IndexHTTPAllow: plugins.HTTPAllow(in.Entry.Host), Source: in.Source, Revoked: in.Revoked,
			InstalledAt: in.InstalledAt, InstalledBy: in.InstalledBy, Error: errs[in.Entry.Name],
		}
		j.Tier, j.Kind, j.Repo, j.RepoID, j.Tag = in.Tier, in.Kind, in.Repo, in.RepoID, in.Tag
		if in.Kind == plugins.KindIndex {
			j.Index = in.Source
		}
		if idx := indexes[in.Source]; idx != nil && in.Kind == plugins.KindIndex {
			if e, ok := idx.Latest(in.Entry.Name); ok && plugins.CompareVersions(e.Version, in.Entry.Version) > 0 {
				u := registryEntryJSON(e)
				u.Tier, u.Kind, u.Index = in.Tier, in.Kind, in.Source
				u.Digest = plugins.ChangeDigest(in.Settings.Apply(e), in.Tier, in.Kind, in.Source, "", "")
				c := plugins.Change{
					Action: policy.PluginRegistryUpdate, Entry: e, Previous: &in, Tier: in.Tier, Kind: in.Kind,
					Settings: in.Settings,
				}
				u.PermissionsAdded = nonNilArgs(plugins.AtomTexts(c.Grown()))
				needs := c.NeedsPassword()
				u.NeedsPassword = &needs
				j.Update = &u
			}
		}
		out.Installed = append(out.Installed, j)
	}
	out.DropIns = a.dropIns(installed)
	writeJSON(w, http.StatusOK, out)
}

// dropIns are the drop-ins found in plugins.d, against those installed.
func (a *api) dropIns(installed []plugins.Installed) []DropInJSON {
	out := []DropInJSON{}
	if a.registryPlugins.DataDir == "" {
		return out
	}
	found, _ := a.registryPlugins.ScanDropIns()
	for _, d := range found {
		j := DropInJSON{
			Name: d.Name, Version: d.Manifest.Version, Dir: d.Dir, Runtime: d.Manifest.Runtime, Digest: d.Digest,
			ProgramSHA256: d.ProgramSHA256,
		}
		if d.Err == nil {
			j.Description = d.Entry().Description
		}
		if j.Runtime == "" && d.Err == nil {
			j.Runtime = plugins.RuntimeExec
		}
		if d.Err != nil {
			j.Error = d.Err.Error()
		}
		if i := slices.IndexFunc(installed, func(in plugins.Installed) bool {
			return in.Kind == plugins.KindDropIn && in.Entry.Name == d.Name
		}); i >= 0 {
			j.Enabled, j.Changed = true, installed[i].Digest != d.Digest
		}
		out = append(out, j)
	}
	return out
}

func (a *api) installRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	a.changeRegistryPlugin(w, r, policy.PluginRegistryInstall)
}

func (a *api) updateRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	a.changeRegistryPlugin(w, r, policy.PluginRegistryUpdate)
}

// webActor makes p a request of this session. Policy asks it for the
// password again where p's action needs it.
func (a *api) webActor(r *http.Request, p policy.Request) policy.Request {
	p.ActorKind, p.ActorID = policy.ActorWeb, remoteHost(r)
	return p
}

// changeRegistryPlugin installs or updates a plugin: refused, and audited,
// unless the session entered the password again; then the source is read
// again, the change checked against what the caller reviewed, the module
// downloaded and checked against its SHA-256, and only then is the change
// decided by policy and written, its module kept for the other masters.
func (a *api) changeRegistryPlugin(w http.ResponseWriter, r *http.Request, action policy.Action) {
	ctx := r.Context()
	var req RegistryChangeRequest
	if !decodeJSON(w, r, registryBody, &req, `{"name": "...", "version": "...", "sha256": "...", "digest": "...", "index|repo|dropin": ..., "settings": {...}}`) {
		return
	}
	reauthed := !a.reauthUntil(r).IsZero()
	// Called only for a change that needs the password again.
	refuse := func() {
		err := a.policy.Do(ctx, a.webActor(r, policy.Request{Action: action, Target: req.Name, Sensitive: true}), func(context.Context) error { return nil })
		a.writeActionError(w, r, "change the plugin", err)
	}
	// An install is refused, and audited, before anything is fetched; an
	// update once the hub knows whether its permissions grew.
	if !reauthed && action == policy.PluginRegistryInstall {
		refuse()
		return
	}
	if req.Name == "" || !plugins.ValidVersion(req.Version) || !plugins.ValidSHA256(req.SHA256) || !plugins.ValidSHA256(req.Digest) {
		writeError(w, http.StatusBadRequest, "bad_request", "name, and the version, sha256 and digest reviewed are required")
		return
	}
	if a.plugins != nil && a.plugins.Configured(req.Name) {
		writeError(w, http.StatusConflict, "conflict", "a plugin of that name is configured on the hub")
		return
	}
	fctx, cancel := context.WithTimeout(ctx, registryFetchTimeout)
	defer cancel()
	c, err := a.planRegistryChange(fctx, action, RegistryReviewRequest{
		Name: req.Name, Version: req.Version, Index: req.Index, Repo: req.Repo, DropIn: req.DropIn,
		AllowDowngrade: req.AllowDowngrade, Settings: req.Settings,
	})
	if err == nil && c.Entry.Name != req.Name {
		err = plugins.ErrIndexChanged
	}
	if err == nil {
		err = c.Confirmed(req.Version, req.SHA256, req.Digest)
	}
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	// Decided on the change the hub planned, never on what the caller says:
	// an update that grants nothing new needs no password again.
	if !reauthed && c.NeedsPassword() {
		refuse()
		return
	}
	module, err := c.Module(fctx)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	holder := ""
	if a.masters != nil {
		holder = a.masters.Self()
	}
	in := c.Installed(policy.ActorWeb+"/"+remoteHost(r), holder, a.now())
	preq := a.webActor(r, c.Request())
	preq.Sensitive = c.NeedsPassword()
	if err := a.policy.Do(ctx, preq, func(ctx context.Context) error {
		return a.putInstall(ctx, in, module)
	}); err != nil {
		a.writeActionError(w, r, "install the plugin", err)
		return
	}
	a.log.InfoContext(ctx, "hub plugin installed", "plugin", c.Entry.Name, "version", c.Entry.Version, "tier", c.Tier,
		"kind", c.Kind, "sha256", c.Entry.SHA256)
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	status := http.StatusOK
	if action == policy.PluginRegistryInstall {
		status = http.StatusCreated
	}
	writeJSON(w, status, changeJSON(c))
}

// putInstall keeps module, if any, where the other masters fetch it, and
// writes in.
func (a *api) putInstall(ctx context.Context, in plugins.Installed, module []byte) error {
	if module != nil && a.pluginBlobs != nil {
		if err := a.pluginBlobs.Put(module, in.Entry.SHA256); err != nil {
			return err
		}
	}
	return a.registryPlugins.Installs.Put(ctx, in)
}

// planRegistryChange plans an install (from an index, a repo or a
// drop-in), an update or a settings change, with settings.
func (a *api) planRegistryChange(ctx context.Context, action policy.Action, req RegistryReviewRequest) (plugins.Change, error) {
	p := a.planner()
	var (
		c   plugins.Change
		err error
	)
	switch {
	case action == policy.PluginRegistrySettings:
		return p.Settings(ctx, req.Name, req.Settings)
	case action == policy.PluginRegistryUpdate:
		c, err = p.Update(ctx, req.Name, req.Version, req.AllowDowngrade)
	case req.Repo != "":
		ref, perr := plugins.ParseRepoRef(req.Repo)
		if perr != nil {
			return plugins.Change{}, errors.Join(errBadRepo, perr)
		}
		c, err = p.Repo(ctx, ref)
	case req.DropIn:
		c, err = p.DropIn(ctx, req.Name)
	default:
		c, err = p.Index(ctx, req.Index, req.Name, req.Version)
	}
	if err != nil {
		return plugins.Change{}, err
	}
	return c.WithSettings(req.Settings)
}

// errBadRepo is a repo that is not github.com/owner/repo[@tag].
var errBadRepo = errors.New("bad repo")

// reviewRegistryPlugin answers what an install, an update or a settings
// change would run, and the digest that confirms it. It changes nothing.
func (a *api) reviewRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	var req RegistryReviewRequest
	if !decodeJSON(w, r, registryBody, &req, `{"action": "install|update|settings", "name": "...", "version": "...", "index|repo|dropin": ..., "settings": {...}}`) {
		return
	}
	action, ok := map[string]policy.Action{
		"install": policy.PluginRegistryInstall, "update": policy.PluginRegistryUpdate, "settings": policy.PluginRegistrySettings,
	}[req.Action]
	if !ok || (req.Name == "" && req.Repo == "") || (req.Version != "" && !plugins.ValidVersion(req.Version)) {
		writeError(w, http.StatusBadRequest, "bad_request", "action (install, update or settings), name (or repo) and a valid version, if any, are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), registryFetchTimeout)
	defer cancel()
	c, err := a.planRegistryChange(ctx, action, req)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	out := RegistryReviewJSON{
		Entry: changeJSON(c), Settings: c.Settings, IndexHTTPAllow: plugins.HTTPAllow(c.Entry.Host),
		AddedHosts: nonNilArgs(c.Settings.AddHosts), DroppedHosts: nonNilArgs(c.Settings.DropHosts), Source: c.Source,
		Downgrade: c.Downgrade(), PermissionsAdded: nonNilArgs(plugins.AtomTexts(c.Grown())), NeedsPassword: c.NeedsPassword(),
	}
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
	if a.reauthUntil(r).IsZero() {
		err := a.policy.Do(ctx, a.webActor(r, policy.Request{Action: policy.PluginRegistrySettings, Target: req.Name}), func(context.Context) error { return nil })
		a.writeActionError(w, r, "change the plugin's settings", err)
		return
	}
	if req.Name == "" || !plugins.ValidSHA256(req.SHA256) || !plugins.ValidSHA256(req.Digest) {
		writeError(w, http.StatusBadRequest, "bad_request", "name, and the sha256 and digest reviewed are required")
		return
	}
	p := a.planner()
	c, err := p.Settings(ctx, req.Name, req.Settings)
	if err == nil {
		err = c.Confirmed("", req.SHA256, req.Digest)
	}
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	if err := a.policy.Do(ctx, a.webActor(r, c.Request()), func(ctx context.Context) error {
		return p.Installs.Reconfigure(ctx, c.Entry.Name, c.Settings)
	}); err != nil {
		a.writeActionError(w, r, "change the plugin's settings", err)
		return
	}
	a.log.InfoContext(ctx, "hub plugin settings changed", "plugin", c.Entry.Name, "added_hosts", c.Settings.AddHosts)
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	writeJSON(w, http.StatusOK, changeJSON(c))
}

func (a *api) removeRegistryPlugin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")
	ins := a.registryPlugins.Installs
	in, ok, err := ins.Get(ctx, name)
	if err != nil {
		a.writeActionError(w, r, "read the installed plugin", err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no hub plugin of that name is installed")
		return
	}
	req := plugins.RemoveRequest(in)
	req.ActorKind, req.ActorID = policy.ActorWeb, remoteHost(r)
	if err := a.policy.Do(ctx, req, func(ctx context.Context) error { return ins.Remove(ctx, name) }); err != nil {
		a.writeActionError(w, r, "remove the plugin", err)
		return
	}
	if a.pluginBlobs != nil {
		_ = RemovePluginBlob(context.WithoutCancel(ctx), a.store, a.pluginBlobs, in.Entry.SHA256)
	}
	a.registryPlugins.Sync(context.WithoutCancel(ctx))
	w.WriteHeader(http.StatusNoContent)
}

// addPluginIndex adds a custom index: refused, and audited, unless the
// session entered the password again; then read and checked with its keys,
// decided by policy and written.
func (a *api) addPluginIndex(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req PluginIndexRequest
	if !decodeJSON(w, r, registryBody, &req, `{"url": "https://.../index.json", "keys": ["base64 Ed25519 key"]}`) {
		return
	}
	if a.reauthUntil(r).IsZero() {
		err := a.policy.Do(ctx, a.webActor(r, policy.Request{Action: policy.PluginIndexAdd, Target: req.URL}), func(context.Context) error { return nil })
		a.writeActionError(w, r, "add the plugin index", err)
		return
	}
	reg, err := plugins.NewRegistry(req.URL, req.Keys)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := a.planner().Sources.CanAdd(ctx, reg.Source); err != nil {
		writeRegistryError(w, err)
		return
	}
	fctx, cancel := context.WithTimeout(ctx, registryFetchTimeout)
	idx, err := reg.Fetch(fctx)
	cancel()
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	keys := make([]string, 0, len(reg.Keys))
	for _, k := range reg.Keys {
		keys = append(keys, plugins.KeyID(k))
	}
	preq := a.webActor(r, policy.Request{
		Action: policy.PluginIndexAdd, Target: reg.Source,
		Detail: map[string]any{"url": reg.Source, "keys": keys, "serial": idx.Serial, "plugins": len(idx.Newest())},
	})
	if err := a.policy.Do(ctx, preq, func(ctx context.Context) error {
		return a.store.PluginIndexes().Set(ctx, store.PluginIndex{
			URL: reg.Source, Tier: plugins.TierCustom, Keys: req.Keys, Serial: idx.Serial, AddedAt: a.now(),
			AddedBy: policy.ActorWeb + "/" + remoteHost(r),
		})
	}); err != nil {
		a.writeActionError(w, r, "add the plugin index", err)
		return
	}
	writeJSON(w, http.StatusCreated, PluginIndexJSON{
		ID: store.PluginIndexID(reg.Source), Name: reg.ID(), URL: reg.Source, Tier: plugins.TierCustom, Keys: keys,
		Serial: idx.Serial, Plugins: len(idx.Newest()),
	})
}

// removePluginIndex removes a custom index no installed plugin needs.
func (a *api) removePluginIndex(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	list, err := a.store.PluginIndexes().List(ctx)
	if err != nil {
		a.writeActionError(w, r, "list the plugin indexes", err)
		return
	}
	i := slices.IndexFunc(list, func(ix store.PluginIndex) bool { return ix.ID == id && ix.Tier == plugins.TierCustom })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", "no plugin index the admin added has that id")
		return
	}
	ix := list[i]
	err = plugins.IndexInUse(ctx, a.registryPlugins.Installs, ix.URL)
	if err != nil {
		writeRegistryError(w, err)
		return
	}
	req := a.webActor(r, policy.Request{Action: policy.PluginIndexRemove, Target: ix.URL, Detail: map[string]any{"url": ix.URL}})
	if err := a.policy.Do(ctx, req, func(ctx context.Context) error { return a.store.PluginIndexes().Remove(ctx, ix.URL) }); err != nil {
		a.writeActionError(w, r, "remove the plugin index", err)
		return
	}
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
	{plugins.ErrIndexReplay, http.StatusBadGateway, "index_replay"},
	{plugins.ErrIndexExpired, http.StatusConflict, "index_expired"},
	{plugins.ErrPinMismatch, http.StatusBadGateway, "pin_mismatch"},
	{plugins.ErrRevoked, http.StatusConflict, "revoked"},
	{plugins.ErrReservedName, http.StatusConflict, "reserved_name"},
	{plugins.ErrRepoChanged, http.StatusConflict, "repo_changed"},
	{plugins.ErrNotPlugin, http.StatusUnprocessableEntity, "not_plugin"},
	{plugins.ErrChangedOnDisk, http.StatusConflict, "changed_on_disk"},
	{plugins.ErrIndexExists, http.StatusConflict, "index_exists"},
	{plugins.ErrIndexInUse, http.StatusConflict, "index_in_use"},
	{errBadRepo, http.StatusBadRequest, "bad_request"},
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
