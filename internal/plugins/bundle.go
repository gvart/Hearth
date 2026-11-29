// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"

	"github.com/gvart/hearth/internal/plugins/bundled"
)

// Bundled official plugins (plugin-ecosystem.md §5): the official plugins
// of plugins/ built into the hub binary, each module gzipped, with an index
// of their entries (BundleIndexFile). They are trusted as part of the
// release binary: no signature, no network. On a hub they are one more
// built-in index, named BundledIndex, of tier official: Browse lists them,
// and turning one on is an install from it (plugin.registry.install,
// dangerous, the password again, audited), read from the binary. Each master
// takes a module from its own binary first, by SHA-256, then from the
// master that installed it, so a master of another release still gets it.
// The agent never reads the bundle.

const (
	// BundledIndex names the bundle as an index, and is its source.
	BundledIndex = "bundled"
	// BundleIndexFile is the bundle's index, at the bundle's root; each
	// entry's url names its module, stored gzipped at url + ".gz".
	BundleIndexFile = "index.json"
)

// ErrNotBundled is a module the bundle does not hold.
var ErrNotBundled = errors.New("the hub has no such bundled module")

// Bundle is a bundle of official plugins: an index.json and its gzipped
// modules, read only when asked for.
type Bundle struct {
	fsys fs.FS
	once sync.Once
	idx  *Index
	err  error
}

// NewBundle is the bundle in fsys; one without index.json is empty.
func NewBundle(fsys fs.FS) *Bundle { return &Bundle{fsys: fsys} }

// DefaultBundle is the bundle built into this binary.
var DefaultBundle = sync.OnceValue(func() *Bundle { return NewBundle(bundled.FS()) })

// Index is the bundle's index: nil, without an error, for an empty bundle.
// It must be of tier official.
func (b *Bundle) Index() (*Index, error) {
	if b == nil {
		return nil, nil
	}
	b.once.Do(func() {
		raw, err := fs.ReadFile(b.fsys, BundleIndexFile)
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			b.err = fmt.Errorf("bundled plugins: %w", err)
			return
		}
		idx, err := ParseIndex(raw)
		if err != nil {
			b.err = fmt.Errorf("bundled plugins: %w", err)
			return
		}
		if idx.Tier != TierOfficial {
			b.err = fmt.Errorf("bundled plugins: the index claims tier %s, a bundle is official", idx.Tier)
			return
		}
		b.idx = idx
	})
	return b.idx, b.err
}

// Entries are the newest entry of every bundled plugin; none for an empty
// or unreadable bundle.
func (b *Bundle) Entries() []IndexEntry {
	idx, err := b.Index()
	if err != nil || idx == nil {
		return nil
	}
	return idx.Newest()
}

// Module is the bundled module of SHA-256 sum, checked against it.
func (b *Bundle) Module(sum string) ([]byte, error) {
	idx, err := b.Index()
	if err != nil {
		return nil, err
	}
	if idx == nil {
		return nil, ErrNotBundled
	}
	for _, e := range idx.Plugins {
		if e.SHA256 != sum {
			continue
		}
		mod, err := b.read(e.URL + ".gz")
		if err != nil {
			return nil, fmt.Errorf("bundled plugin %s %s: %w", e.Name, e.Version, err)
		}
		if got := sha256Hex(mod); got != sum {
			return nil, fmt.Errorf("bundled plugin %s %s: the module's SHA-256 is %s, its index pins %s: %w", e.Name, e.Version, got, sum, ErrPinMismatch)
		}
		return mod, nil
	}
	return nil, ErrNotBundled
}

// read gunzips the file name of the bundle, at most MaxProgramSize bytes.
func (b *Bundle) read(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, fmt.Errorf("module %q: not a path in the bundle", name)
	}
	f, err := b.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, io.LimitReader(zr, MaxProgramSize+1)); err != nil {
		return nil, err
	}
	if buf.Len() > MaxProgramSize {
		return nil, fmt.Errorf("module %s: larger than %d bytes", name, MaxProgramSize)
	}
	return buf.Bytes(), nil
}

// Registry is b as an index: nil for an empty or unreadable bundle.
func (b *Bundle) Registry() *Registry {
	if idx, err := b.Index(); err != nil || idx == nil {
		return nil
	}
	return &Registry{Name: BundledIndex, Tier: TierOfficial, Source: BundledIndex, bundle: b}
}

// Bundled reports whether r is a bundle rather than an index read from
// somewhere.
func (r *Registry) Bundled() bool { return r != nil && r.bundle != nil }

// Bundled are the newest entries of the plugins bundled into the hub, of
// every built-in bundle.
func (s *Sources) Bundled() []IndexEntry {
	var out []IndexEntry
	for _, r := range s.Builtin {
		if r.Bundled() {
			out = append(out, r.bundle.Entries()...)
		}
	}
	return out
}
