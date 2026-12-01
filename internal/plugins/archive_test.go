// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// splitBundle is a bundle of release "1.2.0" as internal/plugins/cmd/official
// writes one: core built in, and the index pinning archived too, whose
// modules are in the plugins archive (not written here).
type splitBundle struct {
	fsys     fstest.MapFS
	core     IndexEntry
	archived []IndexEntry
	modules  map[string][]byte // by file name, of archived
}

const testRelease = "1.2.0"

func newSplitBundle(t *testing.T) splitBundle {
	t.Helper()
	coreMod := []byte("\x00asm\x01\x00\x00\x00core")
	sb := splitBundle{core: fakeEntry("zz-core", coreMod), modules: map[string][]byte{}}
	sb.core.URL = "zz-core.wasm"
	idx := Index{
		Format: IndexFormat, Serial: 1, Tier: TierOfficial, Plugins: []IndexEntry{sb.core},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	for _, n := range []string{"zz-one", "zz-two"} {
		mod := []byte("\x00asm\x01\x00\x00\x00" + n)
		e := fakeEntry(n, mod)
		e.URL = n + ".wasm"
		sb.archived = append(sb.archived, e)
		sb.modules[e.URL] = mod
		idx.Plugins = append(idx.Plugins, e)
	}
	b, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sb.fsys = fstest.MapFS{
		BundleIndexFile:     {Data: b},
		BundleReleaseFile:   {Data: []byte(testRelease + "\n")},
		sb.core.URL + ".gz": {Data: gz(t, coreMod)},
	}
	return sb
}

// writeTestArchive writes the archive of sb into dir under its name.
func (sb splitBundle) writeTestArchive(t *testing.T, dir string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteArchive(&buf, testRelease, sb.modules); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, ArchiveName(testRelease))
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestArchiveName(t *testing.T) {
	for in, want := range map[string]string{"v0.1.0": "hearth-plugins_0.1.0.tar.gz", "0.1.0-rc.2": "hearth-plugins_0.1.0-rc.2.tar.gz"} {
		if got := ArchiveName(in); got != want {
			t.Errorf("ArchiveName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestWriteArchiveReproducible: the same modules give the same bytes, which
// the release workflow's sign job relies on.
func TestWriteArchiveReproducible(t *testing.T) {
	mods := map[string][]byte{"b.wasm": []byte("b"), "a.wasm": []byte("a")}
	var x, y bytes.Buffer
	if err := WriteArchive(&x, "1.0.0", mods); err != nil {
		t.Fatal(err)
	}
	if err := WriteArchive(&y, "1.0.0", mods); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(x.Bytes(), y.Bytes()) {
		t.Fatal("two archives of the same modules differ")
	}
	// No time of writing goes in, so a later build gives the same bytes.
	zr, err := gzip.NewReader(&x)
	if err != nil {
		t.Fatal(err)
	}
	if !zr.ModTime.IsZero() {
		t.Fatalf("gzip time %v", zr.ModTime)
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.ModTime.Unix() != 0 || !h.AccessTime.IsZero() || !h.ChangeTime.IsZero() {
			t.Fatalf("%s: times %v %v %v", h.Name, h.ModTime, h.AccessTime, h.ChangeTime)
		}
	}
}

// TestArchivePlugins: with the archive in its plugins dir, a hub lists,
// installs and runs every official plugin offline, the archived ones read
// from the archive and checked against the binary's pins.
func TestArchivePlugins(t *testing.T) {
	ctx := t.Context()
	sb := newSplitBundle(t)
	dir := tempDir(t)
	sb.writeTestArchive(t, dir)
	b := NewBundle(sb.fsys, filepath.Join(tempDir(t), "missing"), dir)

	if p, err := b.Archive(); err != nil || p != filepath.Join(dir, ArchiveName(testRelease)) {
		t.Fatalf("archive %q, %v", p, err)
	}
	for _, e := range append([]IndexEntry{sb.core}, sb.archived...) {
		if err := b.Available(e); err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		mod, err := b.Module(e.SHA256)
		if err != nil || sha256Hex(mod) != e.SHA256 {
			t.Fatalf("%s: module %q, %v", e.Name, mod, err)
		}
	}
	src := &Sources{Builtin: []*Registry{b.Registry()}}
	if got := len(src.Bundled()); got != 3 {
		t.Fatalf("%d plugins offered, want 3", got)
	}

	st := testStore(t)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Builtin: []*Registry{b.Registry()}, Store: st}}
	c, err := p.Index(ctx, "", "zz-two", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != BundledIndex || c.ModuleURL != "" {
		t.Fatalf("change %+v", c)
	}
	in := c.Installed("admin/test", "hub-a", time.Now())
	if err := p.Installs.Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	// A master that did not install it takes it from its own archive.
	cache := NewModuleCache(tempDir(t))
	mgr, _ := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: p.Installs, Cache: cache, DataDir: tempDir(t), Manager: mgr, Bundle: b, Self: "hub-b"}
	if err := sync.fetch(ctx, in); err != nil {
		t.Fatal(err)
	}
	if !cache.Has("zz-two", sb.archived[1].SHA256) {
		t.Fatal("the module is not taken from the archive")
	}
}

// TestArchiveMissing: without the archive the archived plugins are listed
// as not available offline, the core one still works, an install from the
// bundle is refused with that reason, and one that names no index falls
// through to the official index over the network.
func TestArchiveMissing(t *testing.T) {
	ctx := t.Context()
	sb := newSplitBundle(t)
	dir := tempDir(t)
	b := NewBundle(sb.fsys, dir)
	if err := b.Available(sb.core); err != nil {
		t.Fatalf("core: %v", err)
	}
	if _, err := b.Archive(); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("archive: %v", err)
	}
	e := sb.archived[0]
	if err := b.Available(e); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("archived plugin without the archive: %v", err)
	}
	if _, err := b.Module(e.SHA256); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("archived module without the archive: %v", err)
	}
	reg := b.Registry()
	if got := (&Sources{Builtin: []*Registry{reg}}).Bundled(); len(got) != 1 || got[0].Name != sb.core.Name {
		t.Fatalf("offered %+v, want the core plugin only", got)
	}

	st := testStore(t)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Builtin: []*Registry{reg}, Store: st}}
	if _, err := p.Index(ctx, BundledIndex, e.Name, ""); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("install from the bundle without the archive: %v", err)
	}
	if _, err := p.Index(ctx, "", e.Name, ""); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("install without the archive or an index: %v", err)
	}
	// A master with no archive and no holder to ask says why.
	mgr, _ := startManager(t, policy.Config{})
	in := Installed{Entry: e, Tier: TierOfficial, Kind: KindIndex, Source: BundledIndex}
	sync := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(tempDir(t)), DataDir: tempDir(t), Manager: mgr, Bundle: b}
	if err := sync.fetch(ctx, in); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("fetch without the archive: %v", err)
	}

	// With the official index (its key compiled in), an install that names
	// no index takes it from there.
	official := newTestSource(t, st, TierOfficial)
	official.add(e.Name, "1.0.0", sb.modules[e.URL])
	p.Sources = &Sources{Builtin: []*Registry{reg, official.reg}, Store: st}
	c, err := p.Index(ctx, "", e.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != TierOfficial || c.ModuleURL == "" {
		t.Fatalf("change %+v, want the official index's", c)
	}

	// Once the archive is put in place, the hub takes it without a restart.
	sb.writeTestArchive(t, dir)
	if err := b.Available(e); err != nil {
		t.Fatalf("archive put in place: %v", err)
	}
}

// tarEntry is a file of a hand-made archive.
type tarEntry struct {
	hdr  tar.Header
	data string
}

func reg(name, data string) tarEntry {
	return tarEntry{hdr: tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(data))}, data: data}
}

func tarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := e.hdr
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestArchiveRefused: an archive that is not exactly the modules the binary
// pins, of its release, as plain files, is refused whole: no archived
// plugin is offered, and the core one still is.
func TestArchiveRefused(t *testing.T) {
	sb := newSplitBundle(t)
	one, two := string(sb.modules["zz-one.wasm"]), string(sb.modules["zz-two.wasm"])
	good := []tarEntry{reg("release", testRelease+"\n"), reg("zz-one.wasm", one), reg("zz-two.wasm", two)}
	with := func(extra ...tarEntry) []tarEntry { return append(append([]tarEntry{}, good...), extra...) }
	link := func(typ byte, name, target string) tarEntry {
		return tarEntry{hdr: tar.Header{Typeflag: typ, Name: name, Linkname: target, Mode: 0o777}}
	}
	for _, tc := range []struct {
		name    string
		archive []byte
		want    string
	}{
		{"tampered module", tarGz(t, []tarEntry{reg("release", testRelease), reg("zz-one.wasm", one+"x"), reg("zz-two.wasm", two)}), "SHA-256"},
		{"extra unpinned module", tarGz(t, with(reg("evil.wasm", "\x00asm evil"))), "not a module this hub's binary pins"},
		{"a core module in the archive", tarGz(t, with(reg("zz-core.wasm", "\x00asm core"))), "not a module this hub's binary pins"},
		{"wrong release", tarGz(t, []tarEntry{reg("release", "1.1.0"), reg("zz-one.wasm", one)}), "of release 1.1.0"},
		{"no release file", tarGz(t, []tarEntry{reg("zz-one.wasm", one), reg("zz-two.wasm", two)}), "no release file"},
		{"path traversal", tarGz(t, with(reg("../zz-one.wasm", one))), "not a plain file name"},
		{"absolute path", tarGz(t, with(reg("/etc/zz-one.wasm", one))), "not a plain file name"},
		{"subdirectory", tarGz(t, with(reg("sub/zz-one.wasm", one))), "not a plain file name"},
		{"symlink", tarGz(t, with(link(tar.TypeSymlink, "zz-one.wasm", "/etc/shadow"))), "not a regular file"},
		{"symlink only", tarGz(t, []tarEntry{reg("release", testRelease), link(tar.TypeSymlink, "zz-one.wasm", "zz-two.wasm")}), "not a regular file"},
		{"hard link", tarGz(t, with(link(tar.TypeLink, "zz-x.wasm", "zz-one.wasm"))), "not a regular file"},
		{"directory", tarGz(t, with(tarEntry{hdr: tar.Header{Typeflag: tar.TypeDir, Name: "zz-dir", Mode: 0o755}})), "not a regular file"},
		{"duplicate", tarGz(t, with(reg("zz-one.wasm", one))), "twice"},
		{"two release files", tarGz(t, with(reg("release", testRelease))), "twice"},
		{"long release file", tarGz(t, []tarEntry{reg("release", strings.Repeat("1", 200))}), "too long"},
		{"not gzip", []byte("not an archive"), "not a gzip file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir(t), ArchiveName(testRelease))
			if err := os.WriteFile(p, tc.archive, 0o600); err != nil {
				t.Fatal(err)
			}
			b := NewBundle(sb.fsys, p)
			for _, e := range sb.archived {
				err := b.Available(e)
				if !errors.Is(err, ErrArchiveRefused) || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("%s: %v, want refused: %s", e.Name, err, tc.want)
				}
				if _, err := b.Module(e.SHA256); !errors.Is(err, ErrArchiveRefused) {
					t.Fatalf("%s module: %v", e.Name, err)
				}
			}
			if err := b.Available(sb.core); err != nil {
				t.Fatalf("core: %v", err)
			}
		})
	}

	// The same files as WriteArchive writes them are accepted.
	p := filepath.Join(tempDir(t), ArchiveName(testRelease))
	if err := os.WriteFile(p, tarGz(t, good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewBundle(sb.fsys, p).Available(sb.archived[0]); err != nil {
		t.Fatalf("a good archive: %v", err)
	}
}

// TestArchiveOfAnotherRelease: a plugins dir holding another release's
// archive has none for this hub; and a binary with no release file pins no
// archive at all.
func TestArchiveOfAnotherRelease(t *testing.T) {
	sb := newSplitBundle(t)
	dir := tempDir(t)
	var buf bytes.Buffer
	if err := WriteArchive(&buf, "1.1.0", sb.modules); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ArchiveName("1.1.0")), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	b := NewBundle(sb.fsys, dir)
	if err := b.Available(sb.archived[0]); !errors.Is(err, ErrNotAvailableOffline) || !strings.Contains(err.Error(), ArchiveName(testRelease)) {
		t.Fatalf("another release's archive: %v", err)
	}
	// Named as this release's, it is refused for what it holds.
	if err := os.Rename(filepath.Join(dir, ArchiveName("1.1.0")), filepath.Join(dir, ArchiveName(testRelease))); err != nil {
		t.Fatal(err)
	}
	if err := b.Available(sb.archived[0]); !errors.Is(err, ErrArchiveRefused) || !strings.Contains(err.Error(), "of release 1.1.0") {
		t.Fatalf("another release's archive, renamed: %v", err)
	}

	noRelease := fstest.MapFS{}
	for k, v := range sb.fsys {
		if k != BundleReleaseFile {
			noRelease[k] = v
		}
	}
	sb.writeTestArchive(t, dir)
	if err := NewBundle(noRelease, dir).Available(sb.archived[0]); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("a binary of no release: %v", err)
	}
}

// TestArchiveSwappedAfterCheck: a module read after the whole archive was
// checked is checked against its pin again, so an archive rewritten in place
// with its size and time kept is still refused.
func TestArchiveSwappedAfterCheck(t *testing.T) {
	sb := newSplitBundle(t)
	dir := tempDir(t)
	p := sb.writeTestArchive(t, dir)
	b := NewBundle(sb.fsys, dir)
	e := sb.archived[0]
	if _, err := b.Module(e.SHA256); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// The same bytes with one byte of a module changed: tar keeps the size,
	// and the gzip is given the length of the original.
	tampered := map[string][]byte{}
	for k, v := range sb.modules {
		tampered[k] = bytes.Clone(v)
	}
	tampered[e.URL][len(tampered[e.URL])-1] ^= 1
	var buf bytes.Buffer
	if err := WriteArchive(&buf, testRelease, tampered); err != nil {
		t.Fatal(err)
	}
	if int64(buf.Len()) > fi.Size() {
		t.Skipf("tampered archive is %d bytes, the original %d", buf.Len(), fi.Size())
	}
	raw := append(buf.Bytes(), make([]byte, int(fi.Size())-buf.Len())...) // gzip ignores trailing zeros
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Module(e.SHA256); !errors.Is(err, ErrArchiveRefused) || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("module of an archive swapped after its check: %v", err)
	}
}

// TestArchiveNotARegularFile: the archive path itself may not be anything but
// a regular file.
func TestArchiveNotARegularFile(t *testing.T) {
	sb := newSplitBundle(t)
	dir := tempDir(t)
	if err := os.Mkdir(filepath.Join(dir, ArchiveName(testRelease)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := NewBundle(sb.fsys, dir).Available(sb.archived[0]); !errors.Is(err, ErrArchiveRefused) {
		t.Fatalf("a directory named as the archive: %v", err)
	}
}

// TestArchiveKeepsDocs: a module whose README is packed into it (its
// hearth.docs section) goes through the archive byte for byte, so its pin
// covers the README, and an installed plugin's README is served from the
// archive on a master that has no copy of the module yet.
func TestArchiveKeepsDocs(t *testing.T) {
	ctx := t.Context()
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, ReadmeFile), []byte("# Archived\n\nRead me from the archive.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	docs, err := ReadDocsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := PackDocs([]byte("\x00asm\x01\x00\x00\x00"), docs)
	if err != nil {
		t.Fatal(err)
	}
	e := fakeEntry("zz-docs", mod)
	e.URL = "zz-docs.wasm"
	idx, err := json.Marshal(Index{
		Format: IndexFormat, Serial: 1, Tier: TierOfficial, Plugins: []IndexEntry{e},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	adir := tempDir(t)
	var buf bytes.Buffer
	if err := WriteArchive(&buf, testRelease, map[string][]byte{e.URL: mod}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adir, ArchiveName(testRelease)), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	b := NewBundle(fstest.MapFS{BundleIndexFile: {Data: idx}, BundleReleaseFile: {Data: []byte(testRelease)}}, adir)
	got, err := b.Module(e.SHA256)
	if err != nil || !bytes.Equal(got, mod) {
		t.Fatalf("module out of the archive differs: %v", err)
	}

	st := testStore(t)
	in := Installed{Entry: e, Tier: TierOfficial, Kind: KindIndex, Source: BundledIndex}
	if err := (Installs{Store: st}).Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	mgr, _ := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: Installs{Store: st}, Cache: NewModuleCache(tempDir(t)), DataDir: tempDir(t), Manager: mgr, Bundle: b}
	d, digest, err := sync.Docs(ctx, e.Name)
	if err != nil || digest != e.SHA256 || !strings.Contains(d.Readme, "Read me from the archive.") {
		t.Fatalf("docs %+v %q %v", d, digest, err)
	}
}

// TestCheckArchive: the check an upgrading agent asks of the new binary
// takes exactly the archive the binary pins, every module of it, and
// refuses anything else, a partial archive too.
func TestCheckArchive(t *testing.T) {
	sb := newSplitBundle(t)
	one, two := string(sb.modules["zz-one.wasm"]), string(sb.modules["zz-two.wasm"])
	for _, tc := range []struct {
		name    string
		archive []byte
		want    string // "" for accepted
	}{
		{"every pinned module", tarGz(t, []tarEntry{reg("release", testRelease+"\n"), reg("zz-one.wasm", one), reg("zz-two.wasm", two)}), ""},
		{"a pinned module missing", tarGz(t, []tarEntry{reg("release", testRelease), reg("zz-one.wasm", one)}), "holds no zz-two.wasm"},
		{"tampered module", tarGz(t, []tarEntry{reg("release", testRelease), reg("zz-one.wasm", one+"x"), reg("zz-two.wasm", two)}), "SHA-256"},
		{"another release", tarGz(t, []tarEntry{reg("release", "1.1.0"), reg("zz-one.wasm", one), reg("zz-two.wasm", two)}), "of release 1.1.0"},
		{"not gzip", []byte("not an archive"), "not a gzip file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir(t), "download.tmp")
			if err := os.WriteFile(p, tc.archive, 0o600); err != nil {
				t.Fatal(err)
			}
			release, n, err := NewBundle(sb.fsys).CheckArchive(p)
			if tc.want == "" {
				if err != nil || release != testRelease || n != 2 {
					t.Fatalf("CheckArchive = %q, %d, %v; want %s, 2", release, n, err, testRelease)
				}
				return
			}
			if !errors.Is(err, ErrArchiveRefused) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("CheckArchive: %v, want refused: %s", err, tc.want)
			}
		})
	}
	// A binary that pins no archive takes none.
	noRelease := fstest.MapFS{BundleIndexFile: sb.fsys[BundleIndexFile]}
	p := sb.writeTestArchive(t, tempDir(t))
	if _, _, err := NewBundle(noRelease).CheckArchive(p); !errors.Is(err, ErrNotAvailableOffline) {
		t.Fatalf("a binary pinning no archive: %v", err)
	}
}

// TestMarkRunning: a hub's marker names the release it runs, one at a time;
// a plugins dir that does not exist gets none.
func TestMarkRunning(t *testing.T) {
	dir := tempDir(t)
	for _, tc := range []struct {
		release string
		want    []string
	}{
		{"v1.0.0", []string{ArchiveName("1.0.0")}},
		{"v1.1.0", []string{ArchiveName("1.1.0")}}, // replaces the earlier marker
		{"", []string{ArchiveName("1.1.0")}},       // no version: nothing changes
	} {
		if err := MarkRunning(dir, tc.release); err != nil {
			t.Fatalf("%q: %v", tc.release, err)
		}
		if got := RunningArchives(dir); !slices.Equal(got, tc.want) {
			t.Fatalf("%q: running %v, want %v", tc.release, got, tc.want)
		}
	}
	if err := MarkRunning(dir, "v1/../../x"); err == nil {
		t.Fatal("a path for a release is accepted")
	}
	missing := filepath.Join(tempDir(t), "none")
	if err := MarkRunning(missing, "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the plugins dir was created: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("plugins dir holds %v (%v), want only the marker", entries, err)
	}
}
