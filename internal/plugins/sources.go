// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/gvart/hearth/internal/store"
)

// Sources are the indexes a hub installs plugins from (plugin-ecosystem.md
// §2): the official and the community index, compiled in, each on only once
// its key is, and the indexes the admin added, stored in plugin_indexes and
// replicated. Every fetch is checked: the signature, the tier the key stands
// for, and the serial, which never falls below the highest the cluster has
// read of that index.

// The built-in indexes. Their public keys are compiled in (keys.go); an
// empty key leaves that index off, and no hub reads it. One not published
// yet (404) is ErrIndexNotPublished: shown as such, not as an error.
const (
	// OfficialIndexURL is published with every release.
	OfficialIndexURL = "https://github.com/gvart/hearth/releases/latest/download/official-index.json"
	// CommunityIndexURL is published by the plugins-index workflow.
	CommunityIndexURL = "https://github.com/gvart/hearth/releases/download/plugins-index/index.json"
)

// BuiltinRegistries are the official plugins of bundle, the hub's
// (HubBundle), if any (bundle.go), then the built-in indexes whose keys are
// compiled in. The bundle comes first: an install that names no index takes
// a bundled plugin from the binary or the plugins archive, with no network,
// before any index is read.
func BuiltinRegistries(bundle *Bundle) []*Registry {
	var out []*Registry
	if b := bundle.Registry(); b != nil {
		out = append(out, b)
	}
	return append(out, builtinIndexes()...)
}

// BuiltinIndexesEnv set to off makes a hub, and the hearth plugin
// commands, read no built-in index (an offline hub); bundled plugins and the
// admin's indexes still work. Tests set it: they never reach the network.
const BuiltinIndexesEnv = "HEARTH_BUILTIN_PLUGIN_INDEXES"

// builtinIndexes are the built-in indexes whose keys are compiled in.
func builtinIndexes() []*Registry {
	if os.Getenv(BuiltinIndexesEnv) == "off" {
		return nil
	}
	var out []*Registry
	for _, b := range []struct{ name, url, key string }{
		{TierOfficial, OfficialIndexURL, officialIndexKey},
		{TierCommunity, CommunityIndexURL, communityIndexKey},
	} {
		if b.key == "" {
			continue
		}
		k, err := ParseIndexKey(b.key)
		if err != nil {
			continue // a build with a bad key reads no such index
		}
		out = append(out, &Registry{Name: b.name, Tier: b.name, Source: b.url, Keys: []ed25519.PublicKey{k}})
	}
	return out
}

// Sources reads the indexes.
type Sources struct {
	// Builtin are the built-in indexes (BuiltinRegistries).
	Builtin []*Registry
	// Store holds the indexes the admin added and every index's serial;
	// nil holds none.
	Store *store.Store
	// Now is the clock; default time.Now.
	Now func() time.Time
	// BrowseCache is how long Browse (FetchAllCached) reuses an index it
	// read; 0 reads every time.
	BrowseCache time.Duration

	mu sync.Mutex
	// official are the names the official index listed when last read.
	official []string
	// fetched caches the last read of each index, by source, for Browse.
	fetched map[string]cachedFetch
}

type cachedFetch struct {
	f  Fetched
	at time.Time
}

// BrowseCacheFor is how long a hub's Browse reuses an index it read:
// opening Settings → Plugins again within it reads no index.
const BrowseCacheFor = 30 * time.Second

// ErrIndexExpired is an index past its expiry date: its plugins keep
// running and its revocations still apply, but nothing new is installed or
// updated from it.
var ErrIndexExpired = errors.New("the plugin index has expired: it may miss revocations; nothing is installed from it until its publisher signs it again")

// Fetched is an index as Sources read it.
type Fetched struct {
	Registry *Registry
	Index    *Index
	// Warning is set for an index read but expired.
	Warning string
	// Err is why it could not be read or trusted.
	Err error
}

// Registries are every index: the built-in ones first, then the admin's.
func (s *Sources) Registries(ctx context.Context) ([]*Registry, error) {
	out := slices.Clone(s.Builtin)
	if s.Store == nil {
		return out, nil
	}
	list, err := s.Store.PluginIndexes().List(ctx)
	if err != nil {
		return out, err
	}
	for _, ix := range list {
		if ix.Tier != TierCustom {
			continue // a built-in index's serial
		}
		r, err := NewRegistry(ix.URL, ix.Keys)
		if err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// Registry is the index named name.
func (s *Sources) Registry(ctx context.Context, name string) (*Registry, error) {
	list, err := s.Registries(ctx)
	for _, r := range list {
		if r.ID() == name {
			return r, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("plugin index %q: %w", name, ErrRegistryOff)
}

func (s *Sources) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Fetch reads r's index and checks its serial against the highest the
// cluster read of it: a lower one is refused (ErrIndexReplay), a higher one
// recorded. An expired index is read, with a warning.
func (s *Sources) Fetch(ctx context.Context, r *Registry) (*Index, string, error) {
	idx, err := r.Fetch(ctx)
	if err != nil {
		if errors.As(err, new(indexNotFound)) && r.TierName() != TierCustom && !r.Bundled() && !s.read(ctx, r) {
			return nil, "", fmt.Errorf("%w: %w", ErrIndexNotPublished, err)
		}
		return nil, "", err
	}
	if r.Bundled() {
		// Part of the binary: no serial to hold it to, no expiry, and its
		// names are reserved by OfficialNames.
		return idx, "", nil
	}
	var names []string
	if r.TierName() == TierOfficial {
		names = make([]string, 0, len(idx.Plugins))
		for _, e := range idx.Plugins {
			names = append(names, e.Name)
		}
		s.mu.Lock()
		s.official = names
		s.mu.Unlock()
	}
	if s.Store != nil {
		// A removed index's tombstone keeps its serial too.
		held, err := s.Store.PluginIndexes().HighestSerial(ctx, r.Source)
		if err != nil {
			return nil, "", fmt.Errorf("plugin index %s: read its serial: %w", r.ID(), err)
		}
		if idx.Serial < held {
			return nil, "", fmt.Errorf("plugin index %s: serial %d, the hub has read %d: %w", r.ID(), idx.Serial, held, ErrIndexReplay)
		}
		if idx.Serial > held {
			// A lost write is retried at the next read; the serial still
			// only rises (plugin_indexes keeps the highest).
			_ = s.Store.PluginIndexes().RaiseSerial(ctx, r.Source, r.TierName(), idx.Serial, names)
		}
	}
	warning := ""
	if s.Expired(idx) {
		warning = fmt.Sprintf("the index expired on %s: it may miss revocations, and nothing new installs from it", idx.Expires.UTC().Format(time.DateOnly))
	}
	s.mu.Lock()
	if s.fetched == nil {
		s.fetched = map[string]cachedFetch{}
	}
	s.fetched[r.Source] = cachedFetch{f: Fetched{Registry: r, Index: idx, Warning: warning}, at: s.now()}
	s.mu.Unlock()
	return idx, warning, nil
}

// read reports whether the cluster has read r's index before: one gone
// since is an error, not an index not published yet.
func (s *Sources) read(ctx context.Context, r *Registry) bool {
	if s.Store == nil {
		return false
	}
	held, err := s.Store.PluginIndexes().HighestSerial(ctx, r.Source)
	return err != nil || held > 0
}

// Expired reports whether idx is past its expiry date.
func (s *Sources) Expired(idx *Index) bool { return s.now().After(idx.Expires) }

// FetchAll reads every index.
func (s *Sources) FetchAll(ctx context.Context) ([]Fetched, error) {
	return s.fetchAll(ctx, 0)
}

// Browse reads every index for Browse, reusing a read of one younger than
// BrowseCache, with its warning, or of one not published yet; an index that
// could not be read is read again.
func (s *Sources) Browse(ctx context.Context) ([]Fetched, error) {
	return s.fetchAll(ctx, s.BrowseCache)
}

func (s *Sources) fetchAll(ctx context.Context, maxAge time.Duration) ([]Fetched, error) {
	list, err := s.Registries(ctx)
	out := make([]Fetched, 0, len(list))
	for _, r := range list {
		s.mu.Lock()
		c, ok := s.fetched[r.Source]
		s.mu.Unlock()
		if ok && maxAge > 0 && s.now().Sub(c.at) < maxAge {
			c.f.Registry = r
			out = append(out, c.f)
			continue
		}
		idx, warn, ferr := s.Fetch(ctx, r)
		f := Fetched{Registry: r, Index: idx, Warning: warn, Err: ferr}
		if errors.Is(ferr, ErrIndexNotPublished) {
			// Not there yet: Browse asks again only after BrowseCache.
			s.mu.Lock()
			if s.fetched == nil {
				s.fetched = map[string]cachedFetch{}
			}
			s.fetched[r.Source] = cachedFetch{f: f, at: s.now()}
			s.mu.Unlock()
		}
		out = append(out, f)
	}
	return out, err
}

// OfficialNames are the names the official index listed: when this hub
// last read it, and as the cluster recorded them at its highest serial.
func (s *Sources) OfficialNames(ctx context.Context) ([]string, error) {
	s.mu.Lock()
	names := slices.Clone(s.official)
	s.mu.Unlock()
	for _, r := range s.Builtin {
		if r.Bundled() {
			for _, e := range r.bundle.Entries() {
				names = append(names, e.Name)
			}
		}
	}
	if s.Store == nil {
		return names, nil
	}
	list, err := s.Store.PluginIndexes().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the official plugin names: %w", err)
	}
	for _, ix := range list {
		if ix.Tier == TierOfficial {
			names = append(names, ix.Names...)
		}
	}
	return names, nil
}

// CheckName refuses name for a plugin of tier if an official plugin has it;
// so does a store that cannot be read.
func (s *Sources) CheckName(ctx context.Context, tier, name string) error {
	names, err := s.OfficialNames(ctx)
	if err != nil {
		return err
	}
	return CheckName(tier, name, names)
}

// ErrIndexExists is an index the admin adds twice, or a built-in one.
var ErrIndexExists = errors.New("the plugin index is added already")

// ErrIndexInUse is an index a plugin installed from it still needs: its
// updates and revocations come from it.
var ErrIndexInUse = errors.New("a plugin installed from the plugin index needs it: remove the plugin first")

// CanAdd refuses an index at source that is built in or added already.
func (s *Sources) CanAdd(ctx context.Context, source string) error {
	list, err := s.Registries(ctx)
	if err != nil {
		return err
	}
	for _, r := range list {
		if r.Source == source {
			return fmt.Errorf("plugin index %s: %w", source, ErrIndexExists)
		}
	}
	return nil
}

// IndexInUse refuses to drop the index named name while a plugin installed
// from it is.
func IndexInUse(ctx context.Context, ins Installs, name string) error {
	list, err := ins.List(ctx)
	if err != nil {
		return err
	}
	for _, in := range list {
		if in.Kind == KindIndex && in.Source == name {
			return fmt.Errorf("plugin %s: %w", in.Entry.Name, ErrIndexInUse)
		}
	}
	return nil
}
