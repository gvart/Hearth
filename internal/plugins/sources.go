// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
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
// empty key leaves that index off, and no hub reads it.
const (
	// OfficialIndexURL is published with every release.
	OfficialIndexURL = "https://github.com/gvart/hearth/releases/latest/download/official-index.json"
	// CommunityIndexURL is published by the plugins-index workflow.
	CommunityIndexURL = "https://github.com/gvart/hearth/releases/download/plugins-index/index.json"
)

// BuiltinRegistries are the built-in indexes whose keys are compiled in.
func BuiltinRegistries() []*Registry {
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

	mu sync.Mutex
	// official are the names the official index listed when last read.
	official []string
}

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
		return nil, "", err
	}
	if s.Store != nil {
		held, ok, err := s.Store.PluginIndexes().Get(ctx, r.Source)
		if err != nil {
			return nil, "", fmt.Errorf("plugin index %s: read its serial: %w", r.ID(), err)
		}
		if ok && idx.Serial < held.Serial {
			return nil, "", fmt.Errorf("plugin index %s: serial %d, the hub has read %d: %w", r.ID(), idx.Serial, held.Serial, ErrIndexReplay)
		}
		if !ok || idx.Serial > held.Serial {
			// A lost write is retried at the next read; the serial still
			// only rises (plugin_indexes keeps the highest).
			_ = s.Store.PluginIndexes().RaiseSerial(ctx, r.Source, r.TierName(), idx.Serial)
		}
	}
	if r.TierName() == TierOfficial {
		names := make([]string, 0, len(idx.Plugins))
		for _, e := range idx.Plugins {
			names = append(names, e.Name)
		}
		s.mu.Lock()
		s.official = names
		s.mu.Unlock()
	}
	warning := ""
	if s.now().After(idx.Expires) {
		warning = fmt.Sprintf("the index expired on %s: it may miss revocations", idx.Expires.UTC().Format(time.DateOnly))
	}
	return idx, warning, nil
}

// FetchAll reads every index.
func (s *Sources) FetchAll(ctx context.Context) ([]Fetched, error) {
	list, err := s.Registries(ctx)
	out := make([]Fetched, 0, len(list))
	for _, r := range list {
		idx, warn, ferr := s.Fetch(ctx, r)
		out = append(out, Fetched{Registry: r, Index: idx, Warning: warn, Err: ferr})
	}
	return out, err
}

// OfficialNames are the names the official index listed when last read.
func (s *Sources) OfficialNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.official)
}

// CheckName refuses name for a plugin of tier if an official plugin has it.
func (s *Sources) CheckName(tier, name string) error {
	return CheckName(tier, name, s.OfficialNames())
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
