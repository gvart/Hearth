// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Change is an install, an update or a settings change of a hub plugin,
// from any source, decided by policy before anything is written: the entry
// to install, where it is from, and the release it replaces.
type Change struct {
	// Action is policy.PluginRegistryInstall, PluginRegistryUpdate or
	// PluginRegistrySettings.
	Action policy.Action
	Entry  IndexEntry
	// Previous is the release installed now, for an update.
	Previous *Installed
	// Tier is official, community or custom; Kind index, repo or dropin.
	Tier, Kind string
	// Source is the index's name, the repo, or the drop-in's directory.
	Source string
	// Tag is a repo release's tag.
	Tag string
	// FilesDigest pins a drop-in's files.
	FilesDigest string
	// ModuleURL is where every master downloads the module from.
	ModuleURL string
	// Settings are the operator's, normalized against Entry (WithSettings).
	Settings Settings

	// module is the module, for a repo release, already downloaded;
	// registry the index to download it from otherwise.
	module   []byte
	registry *Registry
}

// WithSettings is c with settings s, checked and normalized against its
// entry. A drop-in takes none: its manifest is its settings.
func (c Change) WithSettings(s Settings) (Change, error) {
	if c.Kind == KindDropIn {
		if !s.IsZero() {
			return Change{}, fmt.Errorf("plugin %s: %w: a drop-in takes its args and hosts from its manifest", c.Entry.Name, ErrSettings)
		}
		return c, nil
	}
	n, err := s.Normalize(c.Entry)
	if err != nil {
		return Change{}, fmt.Errorf("plugin %s: %w", c.Entry.Name, err)
	}
	c.Settings = n
	return c, nil
}

// Effective is the entry c installs: its entry with its settings.
func (c Change) Effective() IndexEntry { return c.Settings.Apply(c.Entry) }

// Digest names what c installs, its settings, tier and source included: a
// caller confirms it, so the hub installs only what it showed, every host
// the operator added included.
func (c Change) Digest() string {
	return ChangeDigest(c.Effective(), c.Tier, c.Kind, c.Source, c.Tag, c.FilesDigest)
}

// ChangeDigest names entry e installed as tier and kind from source, at
// tag, with a drop-in's files digest: the SHA-256 of their JSON, in hex.
func ChangeDigest(e IndexEntry, tier, kind, source, tag, files string) string {
	b, _ := json.Marshal(struct { // always marshals
		Entry                          IndexEntry
		Tier, Kind, Source, Tag, Files string
	}{e, tier, kind, source, tag, files})
	return sha256Hex(b)
}

// Grown are the permission atoms c grants that the release installed does
// not (Grown): every atom of an install.
func (c Change) Grown() []Atom {
	if c.Previous == nil {
		return c.Effective().Atoms()
	}
	return Grown(c.Previous.Effective(), c.Effective())
}

// NeedsPassword reports whether the admin must enter the password again to
// confirm c (plugin-ecosystem.md §2, Updates): always, but for an update of
// a WASM plugin from an index or a repo whose permissions did not grow and
// that keeps its settings and args. A drop-in approved again, an exec
// plugin, a downgrade and a settings change always do.
func (c Change) NeedsPassword() bool {
	if c.Action != policy.PluginRegistryUpdate || c.Previous == nil || c.Kind == KindDropIn || c.Downgrade() ||
		c.Effective().Runtime != RuntimeWasm || c.Previous.Effective().Runtime != RuntimeWasm {
		return true
	}
	if len(c.Grown()) > 0 {
		return true
	}
	// Args are no atom, but change what the plugin does (--allow-delete):
	// settings other than those installed, or args other than those it ran
	// with, ask for the password too.
	prev, err := c.Previous.Settings.Normalize(c.Entry)
	if err != nil || !prev.equal(c.Settings) {
		return true
	}
	return !slices.Equal(c.Effective().Args, c.Previous.Effective().Args)
}

// Downgrade reports whether c replaces the release installed with an older
// version.
func (c Change) Downgrade() bool {
	return c.Previous != nil && CompareVersions(c.Entry.Version, c.Previous.Entry.Version) < 0
}

// Module is the module c installs, checked against its SHA-256; nil for a
// drop-in or a settings change, which install none.
func (c Change) Module(ctx context.Context) ([]byte, error) {
	switch {
	case c.Kind == KindDropIn || c.Action == policy.PluginRegistrySettings:
		return nil, nil
	case c.module != nil:
		return c.module, nil
	case c.registry != nil:
		return c.registry.Download(ctx, c.Entry)
	}
	return DownloadModule(ctx, c.ModuleURL, c.Entry.SHA256)
}

// Installed is what c writes: its row, installed by by at now, the module
// held by holder.
func (c Change) Installed(by, holder string, now time.Time) Installed {
	in := Installed{
		Entry: c.Entry, Tier: c.Tier, Kind: c.Kind, Source: c.Source, Repo: c.Entry.Repo, RepoID: c.Entry.RepoID,
		Tag: c.Tag, Digest: c.FilesDigest, ModuleURL: c.ModuleURL, Holder: holder,
		InstalledAt: now.UTC(), InstalledBy: by, Settings: c.Settings,
	}
	if c.Action == policy.PluginRegistrySettings && c.Previous != nil {
		// The same release: when, by whom and who holds it stay.
		in.Holder, in.InstalledAt, in.InstalledBy = c.Previous.Holder, c.Previous.InstalledAt, c.Previous.InstalledBy
	}
	return in
}

// Planner plans changes against what is installed and the sources.
type Planner struct {
	Installs Installs
	Sources  *Sources
	// GitHub reads repo releases; nil reads api.github.com.
	GitHub *GitHub
	// DataDir holds the drop-ins.
	DataDir string
}

// installed is plugin name's install, refusing none.
func (p Planner) installed(ctx context.Context, name string) (Installed, error) {
	in, ok, err := p.Installs.Get(ctx, name)
	if err != nil {
		return Installed{}, err
	}
	if !ok {
		return Installed{}, fmt.Errorf("plugin %s: %w", name, ErrNotInstalled)
	}
	return in, nil
}

// notInstalled refuses a plugin installed already.
func (p Planner) notInstalled(ctx context.Context, name string) error {
	if _, ok, err := p.Installs.Get(ctx, name); err != nil || ok {
		if err == nil {
			err = fmt.Errorf("plugin %s: %w: update it instead", name, ErrInstalled)
		}
		return err
	}
	return nil
}

// Index plans the install of version of plugin name (the newest if empty)
// from the index named index, or from the first index that lists it if
// empty.
func (p Planner) Index(ctx context.Context, index, name, version string) (Change, error) {
	if err := p.notInstalled(ctx, name); err != nil {
		return Change{}, err
	}
	reg, idx, err := p.findIndex(ctx, index, name)
	if err != nil {
		return Change{}, err
	}
	e, err := idx.Entry(name, version)
	if err != nil {
		return Change{}, err
	}
	return p.fromIndex(ctx, policy.PluginRegistryInstall, reg, idx, e, nil)
}

// notRevoked refuses the module of SHA-256 sum (plugin name's) if an index
// revoked it: the cluster's record of it is for good.
func (p Planner) notRevoked(ctx context.Context, name, sum string) error {
	reason, ok, err := p.Installs.Revocation(ctx, sum)
	if err != nil {
		return err
	}
	if ok {
		return fmt.Errorf("plugin %s: %w: %s", name, ErrRevoked, reason)
	}
	return nil
}

// fresh refuses reg's index idx once it has expired: nothing new installs
// from it.
func (p Planner) fresh(reg *Registry, idx *Index) error {
	if p.Sources.Expired(idx) {
		return fmt.Errorf("plugin index %s: %w", reg.ID(), ErrIndexExpired)
	}
	return nil
}

// findIndex is the index named index, or the first that lists name.
func (p Planner) findIndex(ctx context.Context, index, name string) (*Registry, *Index, error) {
	if index != "" {
		reg, err := p.Sources.Registry(ctx, index)
		if err != nil {
			return nil, nil, err
		}
		idx, _, err := p.Sources.Fetch(ctx, reg)
		if err == nil {
			err = p.fresh(reg, idx)
		}
		return reg, idx, err
	}
	list, err := p.Sources.Registries(ctx)
	if len(list) == 0 {
		if err == nil {
			err = ErrRegistryOff
		}
		return nil, nil, err
	}
	var errs []error
	for _, reg := range list {
		idx, _, err := p.Sources.Fetch(ctx, reg)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", reg.ID(), err))
			continue
		}
		if len(idx.Versions(name)) > 0 {
			if e, ok := idx.Latest(name); ok {
				// A bundled plugin in no archive this hub has: the next
				// index that lists it, over the network.
				if err := reg.Unavailable(e); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", reg.ID(), err))
					continue
				}
			}
			if err := p.fresh(reg, idx); err != nil {
				errs = append(errs, err)
				continue
			}
			return reg, idx, nil
		}
	}
	errs = append(errs, fmt.Errorf("plugin %s: %w", name, ErrNotInIndex))
	return nil, nil, errors.Join(errs...)
}

// fromIndex is the change to entry e of reg's index idx, refused if its
// name is an official one's and the index is not, or if an index revoked
// it.
func (p Planner) fromIndex(ctx context.Context, action policy.Action, reg *Registry, idx *Index, e IndexEntry, prev *Installed) (Change, error) {
	tier := reg.TierName()
	if err := p.Sources.CheckName(ctx, tier, e.Name); err != nil {
		return Change{}, err
	}
	if r, ok := idx.revokes(e.Name, e.Version, e.SHA256, true); ok {
		return Change{}, fmt.Errorf("plugin %s %s: %w: %s", e.Name, e.Version, ErrRevoked, r)
	}
	if err := p.notRevoked(ctx, e.Name, e.SHA256); err != nil {
		return Change{}, err
	}
	if reg.Bundled() {
		if err := reg.Unavailable(e); err != nil {
			return Change{}, err
		}
		// Every master reads it from its own bundle, or from this hub.
		return Change{
			Action: action, Entry: e, Previous: prev, Tier: tier, Kind: KindIndex, Source: reg.ID(), registry: reg,
		}, nil
	}
	loc, err := reg.ModuleLocation(e)
	if err != nil {
		return Change{}, err
	}
	if !isURL(loc) {
		if loc, err = filepath.Abs(loc); err != nil {
			return Change{}, err
		}
	}
	return Change{
		Action: action, Entry: e, Previous: prev, Tier: tier, Kind: KindIndex, Source: reg.ID(), ModuleURL: loc,
		registry: reg,
	}, nil
}

// Repo plans the install of the release ref names (the latest if it names
// no tag) of a GitHub repo: tier custom.
func (p Planner) Repo(ctx context.Context, ref RepoRef) (Change, error) {
	rel, err := p.GitHub.Resolve(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	if err := p.notInstalled(ctx, rel.Entry.Name); err != nil {
		return Change{}, err
	}
	return p.fromRepo(ctx, policy.PluginRegistryInstall, rel, nil)
}

func (p Planner) fromRepo(ctx context.Context, action policy.Action, rel RepoRelease, prev *Installed) (Change, error) {
	if err := p.Sources.CheckName(ctx, TierCustom, rel.Entry.Name); err != nil {
		return Change{}, err
	}
	if err := p.notRevoked(ctx, rel.Entry.Name, rel.Entry.SHA256); err != nil {
		return Change{}, err
	}
	return Change{
		Action: action, Entry: rel.Entry, Previous: prev, Tier: TierCustom, Kind: KindRepo, Source: rel.Repo,
		Tag: rel.Tag, ModuleURL: rel.Entry.URL, module: rel.Module,
	}, nil
}

// DropIn plans enabling drop-in name: its install, or, once enabled, its
// approval again after its files changed. Tier custom.
func (p Planner) DropIn(ctx context.Context, name string) (Change, error) {
	d := LoadDropIn(p.DataDir, name)
	if d.Err != nil {
		return Change{}, d.Err
	}
	if err := p.Sources.CheckName(ctx, TierCustom, name); err != nil {
		return Change{}, err
	}
	if err := p.notRevoked(ctx, name, d.Entry().SHA256); err != nil {
		return Change{}, err
	}
	in, ok, err := p.Installs.Get(ctx, name)
	if err != nil {
		return Change{}, err
	}
	c := Change{
		Action: policy.PluginRegistryInstall, Entry: d.Entry(), Tier: TierCustom, Kind: KindDropIn, Source: d.Dir,
		FilesDigest: d.Digest,
	}
	if ok {
		if in.Kind != KindDropIn {
			return Change{}, fmt.Errorf("plugin %s: %w from %s: remove it first", name, ErrInstalled, in.Source)
		}
		if in.Digest == d.Digest {
			return Change{}, fmt.Errorf("drop-in %s: %w", name, ErrUpToDate)
		}
		c.Action, c.Previous = policy.PluginRegistryUpdate, &in
	}
	return c, nil
}

// Update plans the update of installed plugin name to version (the newest
// if empty) from where it came from. An older version than the one
// installed is refused unless allowDowngrade; so is the version installed,
// and the same version with another module. A repo is looked up by the id
// it was installed with: renamed or transferred, it is refused. A drop-in
// is approved again (DropIn).
func (p Planner) Update(ctx context.Context, name, version string, allowDowngrade bool) (Change, error) {
	in, err := p.installed(ctx, name)
	if err != nil {
		return Change{}, err
	}
	var c Change
	switch in.Kind {
	case KindDropIn:
		return p.DropIn(ctx, name)
	case KindRepo:
		repo, err := p.GitHub.RepoByID(ctx, in.RepoID)
		if err != nil {
			return Change{}, err
		}
		if repo != in.Repo {
			return Change{}, fmt.Errorf("plugin %s: repo %d is now %s, installed from %s: %w; install it again to trust it",
				name, in.RepoID, repo, in.Repo, ErrRepoChanged)
		}
		ref, err := ParseRepoRef(in.Repo)
		if err != nil {
			return Change{}, err
		}
		if version != "" {
			ref.Tag = version
		}
		rel, err := p.GitHub.Resolve(ctx, ref)
		if err != nil {
			return Change{}, err
		}
		if rel.RepoID != in.RepoID || rel.Entry.Name != name {
			return Change{}, fmt.Errorf("plugin %s: %s answers as repo %d plugin %s: %w", name, in.Repo, rel.RepoID, rel.Entry.Name, ErrRepoChanged)
		}
		if c, err = p.fromRepo(ctx, policy.PluginRegistryUpdate, rel, &in); err != nil {
			return Change{}, err
		}
	default:
		reg, err := p.Sources.Registry(ctx, in.Source)
		if err != nil {
			return Change{}, err
		}
		idx, _, err := p.Sources.Fetch(ctx, reg)
		if err != nil {
			return Change{}, err
		}
		if err := p.fresh(reg, idx); err != nil {
			return Change{}, err
		}
		e, err := idx.Entry(name, version)
		if err != nil {
			return Change{}, err
		}
		if c, err = p.fromIndex(ctx, policy.PluginRegistryUpdate, reg, idx, e, &in); err != nil {
			return Change{}, err
		}
	}
	switch v := CompareVersions(c.Entry.Version, in.Entry.Version); {
	case v == 0 && c.Entry.SHA256 == in.Entry.SHA256:
		return Change{}, fmt.Errorf("plugin %s %s: %w", name, c.Entry.Version, ErrUpToDate)
	case v == 0:
		return Change{}, fmt.Errorf("plugin %s %s: %w; refused", name, c.Entry.Version, ErrModuleChanged)
	case v < 0 && !allowDowngrade:
		return Change{}, fmt.Errorf("plugin %s: %s is older than %s, installed: %w (ask for the downgrade explicitly)",
			name, c.Entry.Version, in.Entry.Version, ErrDowngrade)
	}
	return c, nil
}

// Settings plans the change of installed plugin name's settings to s: the
// same release, with other args or hosts. Settings that change nothing are
// refused.
func (p Planner) Settings(ctx context.Context, name string, s Settings) (Change, error) {
	in, err := p.installed(ctx, name)
	if err != nil {
		return Change{}, err
	}
	c, err := Change{
		Action: policy.PluginRegistrySettings, Entry: in.Entry, Previous: &in, Tier: in.Tier, Kind: in.Kind,
		Source: in.Source, Tag: in.Tag, FilesDigest: in.Digest, ModuleURL: in.ModuleURL,
	}.WithSettings(s)
	if err != nil {
		return Change{}, err
	}
	if prev, err := in.Settings.Normalize(in.Entry); err == nil && prev.equal(c.Settings) {
		return Change{}, fmt.Errorf("plugin %s: %w", name, ErrSettingsUnchanged)
	}
	return c, nil
}

// Confirmed checks that c installs what the caller reviewed: version,
// sha256 and digest, each if given, the digest c's own (Digest). Otherwise
// the source changed meanwhile (a moved tag, a re-signed index, a drop-in
// edited), or the caller was not shown the settings it sent.
func (c Change) Confirmed(version, sha256, digest string) error {
	if (version != "" && CompareVersions(version, c.Entry.Version) != 0) || (sha256 != "" && sha256 != c.Entry.SHA256) ||
		(digest != "" && digest != c.Digest()) {
		return fmt.Errorf("plugin %s: %w", c.Entry.Name, ErrIndexChanged)
	}
	return nil
}

// Request is c as a policy request: its detail says what would run, with
// what host access, from where and of which tier.
func (c Change) Request() policy.Request {
	e := c.Effective()
	d := map[string]any{
		"plugin": e.Name, "version": e.Version, "sha256": e.SHA256, "digest": c.Digest(), "source": c.Source,
		"tier": c.Tier, "kind": c.Kind, "runtime": e.Runtime, "memory": e.MemoryMiB(),
		"capabilities": nonNilStrings(e.Capabilities), "commands": CommandList(e.Commands),
		"http_allow": HTTPAllow(e.Host), "permissions": AtomTexts(e.Atoms()), "risk": e.Risk().Level,
		"needs_password": c.NeedsPassword(),
	}
	if len(e.Kinds) > 0 {
		d["kinds"] = e.Kinds
	}
	if s := e.Schema.SecretFields(); len(s) > 0 {
		d["secret_fields"] = s // names only, never a value
	}
	if e.Repo != "" {
		d["repo"], d["repo_id"], d["tag"] = e.Repo, e.RepoID, c.Tag
	}
	if c.Kind == KindDropIn {
		d["files_digest"] = c.FilesDigest
	}
	if !c.Settings.IsZero() {
		d["index_digest"] = c.Entry.Digest()
		d["index_http_allow"] = HTTPAllow(c.Entry.Host)
		d["settings"] = c.Settings.Detail()
	}
	if c.Previous != nil {
		d["previous_version"] = c.Previous.Entry.Version
		d["previous_sha256"] = c.Previous.Entry.SHA256
		d["previous_http_allow"] = HTTPAllow(c.Previous.Effective().Host)
		d["permissions_added"] = AtomTexts(c.Grown())
		if c.Previous.Digest != "" {
			d["previous_files_digest"] = c.Previous.Digest
		}
	}
	if c.Downgrade() {
		d["downgrade"] = true
	}
	return policy.Request{Action: c.Action, Target: c.Entry.Name, Detail: d}
}

// RemoveRequest is the removal of installed plugin in as a policy request.
func RemoveRequest(in Installed) policy.Request {
	return policy.Request{
		Action: policy.PluginRegistryRemove, Target: in.Entry.Name,
		Detail: map[string]any{
			"plugin": in.Entry.Name, "version": in.Entry.Version, "sha256": in.Entry.SHA256,
			"tier": in.Tier, "source": in.Source,
		},
	}
}

// HTTPAllow are the hosts g lets a plugin reach over HTTP; none if empty.
func HTTPAllow(g HostGrants) []string {
	if g.HTTP == nil {
		return []string{}
	}
	return slices.Clone(g.HTTP.Allow)
}

// CommandList is commands as name:class.
func CommandList(commands []CommandSpec) []string {
	out := make([]string, 0, len(commands))
	for _, c := range commands {
		out = append(out, c.Name+":"+string(c.Class))
	}
	return out
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Update is a newer version of an installed plugin that its index offers.
type Update struct {
	Name, Installed, Available string
}

// Updates are the installed plugins from index source that idx offers a
// newer version of. An older version is never one: a downgrade is only
// ever asked for.
func Updates(idx *Index, source string, installed []Installed) []Update {
	var out []Update
	for _, in := range installed {
		if in.Kind != KindIndex || in.Source != source {
			continue
		}
		if e, ok := idx.Latest(in.Entry.Name); ok && CompareVersions(e.Version, in.Entry.Version) > 0 {
			out = append(out, Update{Name: in.Entry.Name, Installed: in.Entry.Version, Available: e.Version})
		}
	}
	return out
}
