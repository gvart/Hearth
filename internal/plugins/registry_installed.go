// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/store"
)

// The hub plugins installed in a cluster are rows of plugin_installs,
// replicated to every member (plugin-ecosystem.md §2, Cluster). Every
// master runs every row; a storage-only member holds them and runs none.
// A row pins the release: its tier and source, version, SHA-256, the GitHub
// repo id if any, and the entry it runs with. The module is not in the
// store: each master keeps its own copy in its data dir, under RegistryDir,
// fetched from the master that installed it (Holder) or from ModuleURL, and
// checked against the SHA-256 every time:
//
//	<name>/<sha256>/plugin.wasm the module
//	<name>/<sha256>/plugin.yaml the manifest the row's entry and settings make
//
// A drop-in runs from its own directory of <data-dir>/plugins.d, on the
// masters whose copy has the digest its row pins (dropins.go).

// RegistryDir is the directory of a hub's data dir that holds its copies of
// the modules of the plugins installed.
const RegistryDir = "registry-plugins"

// Installed is a hub plugin installed in the cluster.
type Installed struct {
	// Entry is what it runs with, before its settings: the index entry, or
	// what a repo release or a drop-in's manifest says (never an env).
	Entry IndexEntry `json:"entry"`
	// Tier is official, community or custom; Kind index, repo or dropin.
	Tier string `json:"tier"`
	Kind string `json:"kind"`
	// Source is the index's name (official, community or its URL), the
	// repo (github.com/owner/name) or the drop-in's directory.
	Source string `json:"source"`
	// Repo, RepoID and Tag pin a GitHub release.
	Repo   string `json:"repo,omitempty"`
	RepoID int64  `json:"repo_id,omitempty"`
	Tag    string `json:"tag,omitempty"`
	// Digest pins a drop-in's manifest and files.
	Digest string `json:"digest,omitempty"`
	// ModuleURL is where the module is downloaded from; Holder the master
	// that installed it, which serves it to the others; for a drop-in, the
	// hub whose plugins.d holds it, the only one that runs it.
	ModuleURL string `json:"module_url,omitempty"`
	Holder    string `json:"holder,omitempty"`
	// Revoked is why an index revoked it: it never runs again.
	Revoked     string    `json:"revoked,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
	InstalledBy string    `json:"installed_by"`
	// Settings are the operator's (#420): the plugin runs Effective.
	Settings Settings `json:"settings"`
}

// Effective is the entry in runs: its entry with its settings.
func (in Installed) Effective() IndexEntry { return in.Settings.Apply(in.Entry) }

// Installs are the plugins installed in the cluster: rows of the store.
type Installs struct {
	Store *store.Store
}

func installedOf(p store.PluginInstall) (Installed, error) {
	in := Installed{
		Tier: p.Tier, Kind: p.Kind, Source: p.Source, Repo: p.Repo, RepoID: p.RepoID, Tag: p.Tag, Digest: p.Digest,
		ModuleURL: p.ModuleURL, Holder: p.Holder, Revoked: p.Revoked, InstalledAt: p.InstalledAt, InstalledBy: p.InstalledBy,
	}
	if err := json.Unmarshal(p.Entry, &in.Entry); err != nil {
		return Installed{}, fmt.Errorf("installed plugin %s: its entry: %w", p.Name, err)
	}
	if len(p.Settings) > 0 {
		if err := json.Unmarshal(p.Settings, &in.Settings); err != nil {
			return Installed{}, fmt.Errorf("installed plugin %s: its settings: %w", p.Name, err)
		}
	}
	if in.Entry.Name != p.Name || in.Entry.SHA256 != p.SHA256 {
		return Installed{}, fmt.Errorf("installed plugin %s: its entry names another release", p.Name)
	}
	return in, nil
}

func (in Installed) row() (store.PluginInstall, error) {
	entry, err := json.Marshal(in.Entry)
	if err != nil {
		return store.PluginInstall{}, err
	}
	set, err := json.Marshal(in.Settings)
	if err != nil {
		return store.PluginInstall{}, err
	}
	return store.PluginInstall{
		Name: in.Entry.Name, Tier: in.Tier, Kind: in.Kind, Source: in.Source, Repo: in.Repo, RepoID: in.RepoID,
		Tag: in.Tag, Version: in.Entry.Version, SHA256: in.Entry.SHA256, Digest: in.Digest, Entry: entry, Settings: set,
		ModuleURL: in.ModuleURL, Holder: in.Holder, Revoked: in.Revoked, InstalledAt: in.InstalledAt.UTC(),
		InstalledBy: in.InstalledBy,
	}, nil
}

// List returns every installed plugin, by name. One whose row cannot be
// read is left out, and its error returned with the others'.
func (s Installs) List(ctx context.Context) ([]Installed, error) {
	rows, err := s.Store.PluginInstalls().List(ctx)
	if err != nil {
		return nil, err
	}
	var (
		out  []Installed
		errs []error
	)
	for _, r := range rows {
		in, err := installedOf(r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, in)
	}
	return out, errors.Join(errs...)
}

// Get returns the installed plugin name.
func (s Installs) Get(ctx context.Context, name string) (Installed, bool, error) {
	r, ok, err := s.Store.PluginInstalls().Get(ctx, name)
	if err != nil || !ok {
		return Installed{}, false, err
	}
	in, err := installedOf(r)
	return in, err == nil, err
}

// Put installs in, replacing the release installed before, if any. Its
// settings must be normalized against its entry.
func (s Installs) Put(ctx context.Context, in Installed) error {
	if in.Kind != KindDropIn {
		if err := in.Entry.Validate(); err != nil {
			return err
		}
		if err := in.Effective().Validate(); err != nil {
			return err
		}
	}
	if !ValidTier(in.Tier) {
		return fmt.Errorf("install plugin %s: tier %q", in.Entry.Name, in.Tier)
	}
	r, err := in.row()
	if err != nil {
		return err
	}
	return s.Store.PluginInstalls().Set(ctx, r)
}

// Reconfigure runs installed plugin name's release with settings set,
// normalized against its entry. When and by whom it was installed stay.
func (s Installs) Reconfigure(ctx context.Context, name string, set Settings) error {
	in, ok, err := s.Get(ctx, name)
	if err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("plugin %s: %w", name, ErrNotInstalled)
		}
		return err
	}
	in.Settings = set
	return s.Put(ctx, in)
}

// Remove uninstalls plugin name.
func (s Installs) Remove(ctx context.Context, name string) error {
	err := s.Store.PluginInstalls().Remove(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("plugin %s: %w", name, ErrNotInstalled)
	}
	return err
}

// Revoke records that the module of SHA-256 sum, plugin name's, is revoked
// for reason: for good, every install pinning it, whatever is written of
// the install after.
func (s Installs) Revoke(ctx context.Context, name, sum, reason string) error {
	return s.Store.PluginInstalls().Revoke(ctx, name, sum, reason)
}

// Revocation is why the module of SHA-256 sum was revoked, if it was.
func (s Installs) Revocation(ctx context.Context, sum string) (string, bool, error) {
	return s.Store.PluginInstalls().Revocation(ctx, sum)
}

// moduleFile and manifestFile are a cached release's files.
const (
	moduleFile   = "plugin.wasm"
	manifestFile = "plugin.yaml"
)

// Manifest is the manifest e runs with once its module is in dir.
func (e IndexEntry) Manifest(dir string) Manifest {
	return Manifest{
		Protocol: e.protocol(), Name: e.Name, Version: e.Version, Runtime: RuntimeWasm,
		Command: "./" + moduleFile, SHA256: e.SHA256, Memory: e.Memory, Args: e.Args,
		Capabilities: e.Capabilities, Commands: e.Commands, Host: e.Host, Permissions: e.Permissions, Kinds: e.Kinds, Dir: dir,
	}
}

// ModuleCache is a master's copies of the modules of the plugins installed.
// The files are the hub user's, 0600 in 0700 directories, so the trust
// checks of LoadManifest and of every start hold.
type ModuleCache struct {
	Dir string
}

// NewModuleCache returns the copies kept in dataDir.
func NewModuleCache(dataDir string) ModuleCache {
	return ModuleCache{Dir: filepath.Join(dataDir, RegistryDir)}
}

func (c ModuleCache) releaseDir(name, sum string) string { return filepath.Join(c.Dir, name, sum) }

// Has reports whether the module of plugin name, of SHA-256 sum, is here.
// Every start checks it against sum again.
func (c ModuleCache) Has(name, sum string) bool {
	fi, err := os.Stat(filepath.Join(c.releaseDir(name, sum), moduleFile))
	return err == nil && fi.Mode().IsRegular()
}

// Module is the module of plugin name, of SHA-256 sum, checked against it.
func (c ModuleCache) Module(name, sum string) ([]byte, error) {
	if !idRE().MatchString(name) || !ValidSHA256(sum) {
		return nil, fmt.Errorf("plugin %s: bad name or SHA-256", name)
	}
	b, err := os.ReadFile(filepath.Join(c.releaseDir(name, sum), moduleFile))
	if err != nil {
		return nil, err
	}
	if s := sha256.Sum256(b); hex.EncodeToString(s[:]) != sum {
		return nil, fmt.Errorf("plugin %s: its copy is not %s: %w", name, sum, ErrPinMismatch)
	}
	return b, nil
}

// Put keeps module as plugin name's release of SHA-256 sum, which it must
// be.
func (c ModuleCache) Put(name, sum string, module []byte) error {
	if !idRE().MatchString(name) || !ValidSHA256(sum) {
		return fmt.Errorf("cache plugin %s: bad name or SHA-256", name)
	}
	if s := sha256.Sum256(module); hex.EncodeToString(s[:]) != sum {
		return fmt.Errorf("cache plugin %s: the module is not %s: %w", name, sum, ErrPinMismatch)
	}
	dir := filepath.Join(c.Dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	// Tighten what MkdirAll made under a wider umask, or found.
	for _, d := range []string{c.Dir, dir} {
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // a directory
			return fmt.Errorf("cache plugin %s: %w", name, err)
		}
	}
	tmp, err := os.MkdirTemp(dir, ".install-*")
	if err != nil {
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := os.WriteFile(filepath.Join(tmp, moduleFile), module, 0o600); err != nil {
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	if err := os.Chmod(tmp, 0o700); err != nil { //nolint:gosec // a directory
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	rel := c.releaseDir(name, sum)
	if err := os.RemoveAll(rel); err != nil {
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	if err := os.Rename(tmp, rel); err != nil {
		return fmt.Errorf("cache plugin %s: %w", name, err)
	}
	return nil
}

// Manifest writes the manifest eff runs with next to its cached module, if
// it changed, and loads it with the trust checks of LoadManifest.
func (c ModuleCache) Manifest(eff IndexEntry) (Manifest, error) {
	rel := c.releaseDir(eff.Name, eff.SHA256)
	man, err := yaml.Marshal(eff.Manifest(""))
	if err != nil {
		return Manifest{}, fmt.Errorf("plugin %s: %w", eff.Name, err)
	}
	path := filepath.Join(rel, manifestFile)
	if old, err := os.ReadFile(path); err != nil || !bytes.Equal(old, man) {
		// Replaced in place, never removed: a start never finds it missing.
		if err := writeFileAtomic(path, man); err != nil {
			return Manifest{}, fmt.Errorf("plugin %s: %w", eff.Name, err)
		}
	}
	m, err := LoadManifest(path)
	if err == nil && (m.Version != eff.Version || m.SHA256 != eff.SHA256 || !m.IsWasm()) {
		err = fmt.Errorf("plugin %s: its manifest is not the release installed", eff.Name)
	}
	return m, err
}

// Prune removes every copy but those of keep, release SHA-256 by name.
func (c ModuleCache) Prune(keep map[string]string) {
	ents, err := os.ReadDir(c.Dir)
	if err != nil {
		return
	}
	for _, d := range ents {
		if !d.IsDir() {
			continue
		}
		sum, ok := keep[d.Name()]
		if !ok {
			_ = os.RemoveAll(filepath.Join(c.Dir, d.Name()))
			continue
		}
		rels, err := os.ReadDir(filepath.Join(c.Dir, d.Name()))
		if err != nil {
			continue
		}
		for _, r := range rels {
			if r.Name() != sum && !strings.HasPrefix(r.Name(), ".install-") {
				_ = os.RemoveAll(filepath.Join(c.Dir, d.Name(), r.Name()))
			}
		}
	}
}

// writeFileAtomic writes b to path, 0600, through a file renamed in place.
func writeFileAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// errNotExist reports a missing file.
func errNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
