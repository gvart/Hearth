// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/gvart/hearth/internal/plugins/bundled"
)

// Bundled official plugins (plugin-ecosystem.md §5): the official plugins
// of plugins/ shipped with a release, with an index of their entries
// (BundleIndexFile) built into the hub binary. A few core modules are built
// in too, gzipped; the rest are in the release's plugins archive
// (archive.go), which the index pins by SHA-256. They are trusted as part of
// the release binary: no signature, no network. On a hub they are one more
// built-in index, named BundledIndex, of tier official: Browse lists them
// (those in no archive the hub has as not available offline), and turning
// one on is an install from it (plugin.registry.install, dangerous, the
// password again, audited), read from the binary or the archive. Each master
// takes a module from its own bundle first, by SHA-256, then from the master
// that installed it, so a master of another release, or without the
// archive, still gets it. The agent never reads the bundle.

const (
	// BundledIndex names the bundle as an index, and is its source.
	BundledIndex = "bundled"
	// BundleIndexFile is the bundle's index, at the bundle's root; each
	// entry's url names its module: built in gzipped at url + ".gz", or in
	// the plugins archive at url.
	BundleIndexFile = "index.json"
)

// ErrNotBundled is a module the bundle does not hold.
var ErrNotBundled = errors.New("the hub has no such bundled module")

// Bundle is a bundle of official plugins: an index.json, the gzipped
// modules built in, and the plugins archive holding the others, read only
// when asked for.
type Bundle struct {
	fsys fs.FS
	// archives are where the plugins archive may be: files, or
	// directories holding ArchiveName; the first found is read.
	archives []string
	once     sync.Once
	idx      *Index
	err      error

	amu    sync.Mutex
	astate *archiveState
}

// NewBundle is the bundle in fsys, its archive at the first of archives
// that exists; one without index.json is empty.
func NewBundle(fsys fs.FS, archives ...string) *Bundle {
	return &Bundle{fsys: fsys, archives: archives}
}

// DefaultBundle is the bundle built into this binary, with no archive.
var DefaultBundle = sync.OnceValue(func() *Bundle { return NewBundle(bundled.FS()) })

// HubBundle is the bundle built into this binary, with the plugins archive
// at archive (a file or a directory, --plugins-bundle), or if empty in
// <dataDir>/plugins-bundle or the directory of the hearth executable.
func HubBundle(archive, dataDir string) *Bundle {
	if archive != "" {
		return NewBundle(bundled.FS(), archive)
	}
	var list []string
	if dataDir != "" {
		list = append(list, filepath.Join(dataDir, ArchiveDirName))
	}
	if exe, err := os.Executable(); err == nil {
		list = append(list, filepath.Dir(exe))
	}
	return NewBundle(bundled.FS(), list...)
}

// Archive is where the bundle's plugins archive is, without reading it, or
// why there is none.
func (b *Bundle) Archive() (string, error) {
	release, _, err := b.archivePins()
	if err != nil {
		return "", err
	}
	p, _, err := b.archivePath(release)
	return p, err
}

// Available is nil if e's module can be had from the bundle: built in, or in
// a plugins archive the hub accepted. Otherwise it wraps
// ErrNotAvailableOffline, or ErrArchiveRefused with the reason.
func (b *Bundle) Available(e IndexEntry) error {
	if b.embedded(e) {
		return nil
	}
	found, err := b.archive()
	if err != nil {
		return fmt.Errorf("official plugin %s %s: %w", e.Name, e.Version, err)
	}
	if found[e.URL] != e.SHA256 {
		return fmt.Errorf("official plugin %s %s: %w: the archive does not hold it", e.Name, e.Version, ErrNotAvailableOffline)
	}
	return nil
}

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
		var mod []byte
		var err error
		if b.embedded(e) {
			mod, err = b.read(e.URL + ".gz")
		} else {
			mod, err = b.archiveModule(e.URL)
		}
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

// Unavailable is nil for an entry of an index, or of a bundle that can give
// its module now; for a bundled plugin in no archive the hub has, why not.
func (r *Registry) Unavailable(e IndexEntry) error {
	if !r.Bundled() {
		return nil
	}
	return r.bundle.Available(e)
}

// Bundled are the newest entries of the plugins bundled into the hub, of
// every built-in bundle, that it can turn on now: built in, or in its
// plugins archive.
func (s *Sources) Bundled() []IndexEntry {
	var out []IndexEntry
	for _, r := range s.Builtin {
		if r.Bundled() {
			for _, e := range r.bundle.Entries() {
				if r.bundle.Available(e) == nil {
					out = append(out, e)
				}
			}
		}
	}
	return out
}
