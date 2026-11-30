// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"
)

// ModuleFetcher gets a module by its SHA-256 from holder, the master that
// installed it, over the masters' link. The caller checks the bytes.
type ModuleFetcher interface {
	FetchModule(ctx context.Context, sum, holder string) ([]byte, error)
}

// fetchRetry is how long a master waits before it tries again to fetch a
// module it could not.
const fetchRetry = 30 * time.Second

// RevokedSet holds the modules an index revoked, by SHA-256, as this hub
// learned them: a sync stops them even before, or without, the store's row
// saying so. A revocation fails closed.
type RevokedSet struct {
	mu sync.Mutex
	m  map[string]string
}

// Add records that sum is revoked, for reason.
func (s *RevokedSet) Add(sum, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]string{}
	}
	s.m[sum] = reason
}

// Reason is why sum is revoked, if it is.
func (s *RevokedSet) Reason(sum string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[sum]
	return r, ok
}

// RegistrySync keeps a Manager running the plugins installed in the
// cluster: on a master, it starts the ones installed, restarts the ones
// updated or reconfigured, and stops the ones removed, revoked, or, for a
// drop-in, changed on disk, whichever hub or `hearth plugin` changed them.
// It fetches each module as soon as its row arrives, not at its first
// start, so a master holds it before the one that installed it goes. On a
// member that is not a master it runs none.
type RegistrySync struct {
	Installs Installs
	Cache    ModuleCache
	// DataDir holds the drop-ins (plugins.d).
	DataDir string
	Manager *Manager
	// Fetcher gets a module from the master holding it; nil downloads it
	// from its source only.
	Fetcher ModuleFetcher
	// Bundle holds the official plugins built into this binary: a module
	// it holds is taken from it first, with no network (bundle.go).
	Bundle *Bundle
	// Master reports whether this hub runs hub plugins now; nil: always.
	Master func() bool
	// Self is this hub's node id: a drop-in runs only on the hub whose
	// plugins.d holds it (its row's Holder). Empty runs every drop-in.
	Self string
	// Revoked are the modules this hub learned are revoked.
	Revoked *RevokedSet
	// MastersChanged, if set, is signalled when the live masters change: a
	// sync then moves the instances placed on the masters (Placement) at
	// once, not at the next interval.
	MastersChanged <-chan struct{}
	Log            *slog.Logger
	// Now is the clock; default time.Now.
	Now func() time.Time

	// syncing serializes Sync: one that read the store before a change
	// never applies after one that read it since.
	syncing sync.Mutex
	hashes  FileHashes
	// docs are the docs read of the modules installed (docs.go).
	docs docsCache
	mu   sync.Mutex
	errs map[string]string
	// retry is when a module that could not be fetched is tried again.
	retry map[string]time.Time
}

func (r *RegistrySync) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Sync applies what is installed now.
func (r *RegistrySync) Sync(ctx context.Context) {
	r.syncing.Lock()
	defer r.syncing.Unlock()
	errs := map[string]error{}
	var manifests []Manifest
	reconcile := true
	if r.Master != nil && !r.Master() {
		// It runs none, but its classes follow the store all the same: a
		// plugin removed or revoked is undeclared here too.
		_ = r.Declare(ctx)
	} else {
		list, err := r.Installs.List(ctx)
		if err != nil {
			errs[""] = err
			// The store cannot be read now: what runs keeps running.
			reconcile = len(list) > 0
		}
		if err == nil || len(list) > 0 {
			r.declare(list)
		}
		keep := map[string]string{}
		running := r.Manager.Running()
		for _, in := range list {
			if in.Kind != KindDropIn {
				keep[in.Entry.Name] = in.Entry.SHA256
			} else if in.Holder != "" && r.Self != "" && in.Holder != r.Self {
				continue // another hub's drop-in
			}
			m, err := r.prepare(ctx, in)
			if errors.Is(err, errInstancesUnread) {
				// The store cannot be read now: the plugin keeps running
				// as it is, if it runs.
				errs[in.Entry.Name] = err
				if i := slices.IndexFunc(running, func(m Manifest) bool { return m.Name == in.Entry.Name }); i >= 0 {
					manifests = append(manifests, running[i])
				}
				continue
			}
			if err != nil {
				errs[in.Entry.Name] = err
				continue
			}
			manifests = append(manifests, m)
		}
		if err == nil {
			r.Cache.Prune(keep)
		}
	}
	if !reconcile {
		// The installs cannot be read: what runs keeps running, but a
		// module this hub learned is revoked, or the cluster's revocations
		// name, stops all the same (fail closed).
		manifests = manifests[:0]
		for _, m := range r.Manager.Running() {
			reason, ok := r.Revoked.Reason(m.SHA256)
			if !ok && m.SHA256 != "" {
				reason, ok, _ = r.Installs.Revocation(ctx, m.SHA256)
			}
			if ok {

				errs[m.Name] = fmt.Errorf("plugin %s: %w: %s", m.Name, ErrRevoked, reason)
				continue
			}
			manifests = append(manifests, m)
		}
	}
	for name, err := range r.Manager.Reconcile(manifests) {
		errs[name] = err
	}

	out := make(map[string]string, len(errs))
	for name, err := range errs {
		out[name] = err.Error()
	}
	r.mu.Lock()
	changed := !maps.Equal(out, r.errs)
	r.errs = out
	r.mu.Unlock()
	if changed && r.Log != nil {
		for name, e := range out {
			r.Log.WarnContext(ctx, "installed plugin not run", "plugin", name, "err", e)
		}
	}
}

// Declare tells the Manager the commands of the plugins installed, as the
// store has them, without starting any: call it at the hub's start, before
// the automations load, so that a command keeps the class its installed
// manifest declares while the plugins start. Sync does it again each time.
// A plugin whose row cannot be read stays undeclared: dangerous, denied.
func (r *RegistrySync) Declare(ctx context.Context) error {
	list, err := r.Installs.List(ctx)
	if err == nil || len(list) > 0 {
		r.declare(list)
	}
	return err
}

// declare gives the Manager the commands of the plugins of list that are not
// revoked.
func (r *RegistrySync) declare(list []Installed) {
	commands := make(map[string][]CommandSpec, len(list))
	for _, in := range list {
		if in.Revoked != "" {
			continue
		}
		if _, revoked := r.Revoked.Reason(in.Entry.SHA256); revoked {
			continue
		}
		commands[in.Entry.Name] = in.Effective().Commands
	}
	r.Manager.SetInstalled(commands)
}

// prepare is the manifest installed plugin in runs with on this master:
// its module fetched if this master lacks it, or its drop-in checked.
func (r *RegistrySync) prepare(ctx context.Context, in Installed) (Manifest, error) {
	name, sum := in.Entry.Name, in.Entry.SHA256
	if in.Revoked != "" {
		return Manifest{}, fmt.Errorf("plugin %s: %w: %s", name, ErrRevoked, in.Revoked)
	}
	if reason, ok := r.Revoked.Reason(sum); ok {
		return Manifest{}, fmt.Errorf("plugin %s: %w: %s", name, ErrRevoked, reason)
	}
	var m Manifest
	if in.Kind == KindDropIn {
		d := loadDropIn(r.DataDir, name, &r.hashes)
		switch {
		case d.Err != nil:
			return Manifest{}, d.Err
		case d.Digest != in.Digest:
			return Manifest{}, fmt.Errorf("drop-in %s: %w", name, ErrChangedOnDisk)
		}
		m = d.Manifest
		if d.ProgramSHA256 != "" {
			// Every start checks the program against it.
			m.SHA256 = d.ProgramSHA256
		}
	} else {
		if !r.Cache.Has(name, sum) {
			if err := r.fetch(ctx, in); err != nil {
				return Manifest{}, err
			}
		}
		var err error
		if m, err = r.Cache.Manifest(in.Effective()); err != nil {
			return Manifest{}, err
		}
	}
	m.Tier, m.Source, m.RepoID = in.Tier, in.Source, in.RepoID
	if m.Protocol >= 2 {
		insts, err := r.instances(ctx, name)
		if err != nil {
			return Manifest{}, fmt.Errorf("%w: %w", errInstancesUnread, err)
		}
		m.Instances = insts
	}
	return m, nil
}

// errInstancesUnread is a plugin whose instances cannot be read now.
var errInstancesUnread = errors.New("its instances cannot be read now")

// instances are the instances plugin name runs with: their settings, the
// hosts those grant, and which secrets are set, never their values. A
// changed secret changes the digest, which restarts the plugin.
func (r *RegistrySync) instances(ctx context.Context, name string) ([]RunInstance, error) {
	list, err := r.Installs.Store.PluginInstances().List(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("plugin %s: read its instances: %w", name, err)
	}
	out := make([]RunInstance, 0, len(list))
	for _, in := range list {
		ri := RunInstance{ID: in.Instance, Settings: in.Settings, Hosts: in.Hosts, Secrets: in.Secrets}
		if len(in.Secrets) > 0 {
			sealed, err := r.Installs.Store.PluginInstances().Secrets(ctx, name, in.Instance)
			if err != nil {
				return nil, fmt.Errorf("plugin %s: read the secrets of %s: %w", name, in.Instance, err)
			}
			h := sha256.New()
			for _, s := range sealed {
				_, _ = fmt.Fprintf(h, "%s\n%x\n", s.Field, s.Sealed)
			}
			ri.SecretsDigest = hex.EncodeToString(h.Sum(nil))
		}
		out = append(out, ri)
	}
	return out, nil
}

// fetch copies in's module to this master's cache: from the master that
// installed it, or from its source, checked against its SHA-256 either way.
func (r *RegistrySync) fetch(ctx context.Context, in Installed) error {
	name, sum := in.Entry.Name, in.Entry.SHA256
	r.mu.Lock()
	next := r.retry[sum]
	r.mu.Unlock()
	if r.now().Before(next) {
		return fmt.Errorf("plugin %s: its module is not on this hub yet; trying again at %s", name, next.Format(time.TimeOnly))
	}
	var errs []error
	if b, err := r.Bundle.Module(sum); err == nil {
		if err = r.Cache.Put(name, sum, b); err == nil {
			return nil
		}
		errs = append(errs, err)
	} else if !errors.Is(err, ErrNotBundled) {
		// Pinned, but in no plugins archive this hub has.
		errs = append(errs, err)
	}
	if r.Fetcher != nil && in.Holder != "" {
		b, err := r.Fetcher.FetchModule(ctx, sum, in.Holder)
		if err == nil {
			err = r.Cache.Put(name, sum, b)
		}
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	if in.ModuleURL != "" {
		b, err := DownloadModule(ctx, in.ModuleURL, sum)
		if err == nil {
			err = r.Cache.Put(name, sum, b)
		}
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	r.mu.Lock()
	if r.retry == nil {
		r.retry = map[string]time.Time{}
	}
	r.retry[sum] = r.now().Add(fetchRetry)
	r.mu.Unlock()
	if len(errs) == 0 {
		errs = append(errs, errors.New("no hub holds it and it has no source"))
	}
	return fmt.Errorf("plugin %s: fetch its module: %w", name, errors.Join(errs...))
}

// Errors are why installed plugins do not run, by name ("" for the store
// itself).
func (r *RegistrySync) Errors() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.errs)
}

// Run syncs every interval until ctx is done.
func (r *RegistrySync) Run(ctx context.Context, every time.Duration) error {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		r.Sync(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-r.MastersChanged:
		}
	}
}

// DownloadModule reads the module at loc, an http(s) URL or a file, and
// checks it against sum.
func DownloadModule(ctx context.Context, loc, sum string) ([]byte, error) {
	r := &Registry{}
	return r.download(ctx, loc, sum)
}
