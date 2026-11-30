// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// gz is b gzipped.
func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// bundleFS is a bundle of entry e with module mod, as
// internal/plugins/cmd/official writes one, its index of tier tier.
func bundleFS(t *testing.T, e IndexEntry, mod []byte, tier string) fstest.MapFS {
	t.Helper()
	e.URL = e.Name + ".wasm"
	idx := Index{
		Format: IndexFormat, Serial: 1, Tier: tier, Plugins: []IndexEntry{e},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	b, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{BundleIndexFile: {Data: b}, e.URL + ".gz": {Data: gz(t, mod)}}
}

// helloBundle is a bundle of the official hello plugin (plugins/hello),
// built here.
func helloBundle(t *testing.T) (*Bundle, IndexEntry) {
	t.Helper()
	mod, err := os.ReadFile(buildWasm(t, "../../plugins/hello"))
	if err != nil {
		t.Fatal(err)
	}
	man, err := os.ReadFile(filepath.Join("..", "..", "plugins", "hello", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := ParseHubEntry(man)
	if err != nil {
		t.Fatal(err)
	}
	e.Runtime, e.SHA256, e.License = RuntimeWasm, sha256Hex(mod), "AGPL-3.0-only"
	return NewBundle(bundleFS(t, e, mod, TierOfficial)), e
}

// fakeEntry is an entry of plugin name whose module is mod.
func fakeEntry(name string, mod []byte) IndexEntry {
	return IndexEntry{
		Name: name, Version: "1.0.0", Runtime: RuntimeWasm, SHA256: sha256Hex(mod), Capabilities: []string{CapDiscover},
	}
}

func TestBundle(t *testing.T) {
	ctx := t.Context()
	mod := []byte("\x00asm\x01\x00\x00\x00official")
	e := fakeEntry("zz-official", mod)
	b := NewBundle(bundleFS(t, e, mod, TierOfficial))
	r := b.Registry()
	if r == nil || !r.Bundled() || r.ID() != BundledIndex || r.TierName() != TierOfficial {
		t.Fatalf("registry %+v", r)
	}
	idx, err := r.Fetch(ctx)
	if err != nil || len(idx.Plugins) != 1 || idx.Plugins[0].Name != e.Name {
		t.Fatalf("index %+v, %v", idx, err)
	}
	got, err := r.Download(ctx, idx.Plugins[0])
	if err != nil || !bytes.Equal(got, mod) {
		t.Fatalf("module %q, %v", got, err)
	}
	if _, err := b.Module(sha256Hex([]byte("other"))); !errors.Is(err, ErrNotBundled) {
		t.Fatalf("a module not bundled: %v", err)
	}

	// The bundle's names are reserved, as the official index's: a custom
	// or community plugin cannot take one.
	src := &Sources{Builtin: []*Registry{r}}
	for _, tier := range []string{TierCustom, TierCommunity} {
		if err := src.CheckName(ctx, tier, "ZZ-Official"); !errors.Is(err, ErrReservedName) {
			t.Fatalf("a %s plugin of a bundled name: %v", tier, err)
		}
	}
	if err := src.CheckName(ctx, TierOfficial, e.Name); err != nil {
		t.Fatal(err)
	}
	if len(src.Bundled()) != 1 {
		t.Fatalf("bundled %+v", src.Bundled())
	}
	// "hello" is reserved even where no bundle holds it.
	if err := CheckName(TierCommunity, "hello", nil); !errors.Is(err, ErrReservedName) {
		t.Fatalf("community hello: %v", err)
	}
}

func TestBundleRefuses(t *testing.T) {
	mod := []byte("\x00asm\x01\x00\x00\x00official")
	e := fakeEntry("zz-official", mod)

	empty := NewBundle(fstest.MapFS{".gitkeep": {}})
	if empty.Registry() != nil || empty.Entries() != nil {
		t.Fatal("an empty bundle is an index")
	}
	if _, err := empty.Module(e.SHA256); !errors.Is(err, ErrNotBundled) {
		t.Fatalf("module of an empty bundle: %v", err)
	}
	if (&Sources{}).Bundled() != nil {
		t.Fatal("bundled plugins without a bundle")
	}

	// A bundle claims tier official, or it is none.
	custom := NewBundle(bundleFS(t, e, mod, TierCustom))
	if _, err := custom.Index(); err == nil || custom.Registry() != nil {
		t.Fatalf("a custom bundle: %v", err)
	}

	// A module that is not the one its index pins is refused.
	fsys := bundleFS(t, e, mod, TierOfficial)
	fsys[e.Name+".wasm.gz"] = &fstest.MapFile{Data: gz(t, []byte("\x00asm\x01\x00\x00\x00tampered"))}
	if _, err := NewBundle(fsys).Module(e.SHA256); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("a tampered module: %v", err)
	}
	// So is one that is not gzipped.
	fsys[e.Name+".wasm.gz"] = &fstest.MapFile{Data: mod}
	if _, err := NewBundle(fsys).Module(e.SHA256); err == nil {
		t.Fatal("a module not gzipped was read")
	}
}

// TestBundledPluginOffline turns on the bundled hello plugin with no
// network: the install reads the module from the bundle, and a master that
// did not install it, with no fetcher and no module URL, takes it from its
// own bundle and runs it. A revoked module is refused.
func TestBundledPluginOffline(t *testing.T) {
	ctx := t.Context()
	b, e := helloBundle(t)
	st := testStore(t)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Builtin: []*Registry{b.Registry()}, Store: st}}

	c, err := p.Index(ctx, "", "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Tier != TierOfficial || c.Kind != KindIndex || c.Source != BundledIndex || c.ModuleURL != "" || c.Entry.SHA256 != e.SHA256 ||
		!c.Entry.Example {
		t.Fatalf("change %+v", c)
	}
	if d := c.Request().Detail; d["tier"] != TierOfficial || d["source"] != BundledIndex || d["needs_password"] != true {
		t.Fatalf("detail %v", d)
	}
	in := c.Installed("admin/test", "hub-a", time.Now())
	if err := p.Installs.Put(ctx, in); err != nil {
		t.Fatal(err)
	}

	mgr, _ := startManager(t, policy.Config{})
	cache := NewModuleCache(tempDir(t))
	sync := &RegistrySync{Installs: p.Installs, Cache: cache, DataDir: tempDir(t), Manager: mgr, Bundle: b, Self: "hub-b"}
	sync.Sync(ctx)
	if !cache.Has("hello", e.SHA256) {
		t.Fatalf("the module is not taken from the bundle: %v", sync.Errors())
	}
	waitFor(t, "hello running", func() bool { return status(mgr, "hello").State == StateRunning })
	res, err := mgr.Command(ctx, policy.ActorWeb, "x", "hello", CommandRequest{Command: "greet"})
	if err != nil || res.Output != "Hello, world!" {
		t.Fatalf("greet = %+v, %v", res, err)
	}

	// Without the bundle, and with nothing else to fetch from, it is not
	// run on a master that lacks it.
	bare := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(tempDir(t)), DataDir: tempDir(t), Manager: mgr, Self: "hub-c"}
	if err := bare.fetch(ctx, in); err == nil {
		t.Fatal("a module fetched from nowhere")
	}

	if err := p.Installs.Revoke(ctx, "hello", e.SHA256, "a test"); err != nil {
		t.Fatal(err)
	}
	if err := p.Installs.Remove(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Index(ctx, BundledIndex, "hello", ""); !errors.Is(err, ErrRevoked) {
		t.Fatalf("install of a revoked bundled module: %v", err)
	}
}

// TestEmbeddedBundle checks the bundle built into this binary, if `task
// plugins:build` made one: an official index whose every module is built
// in, or in the plugins archive the same build wrote, and matches its
// SHA-256.
func TestEmbeddedBundle(t *testing.T) {
	b := HubBundle(filepath.Join("..", "..", "build", "plugins-archive"), "")
	idx, err := b.Index()
	if err != nil {
		t.Fatal(err)
	}
	if idx == nil {
		t.Skip("no bundle built in: run task plugins:build")
	}
	if b.Registry() == nil {
		t.Fatal("the bundle is no index")
	}
	if !b.embedded(IndexEntry{URL: "ntfy.wasm"}) {
		t.Error("the core plugin ntfy is not built in")
	}
	for _, e := range idx.Plugins {
		// Available checks every archived module against its pin, the
		// archive read once; Module reads it again per module, so only the
		// built-in ones are read here.
		if err := b.Available(e); err != nil {
			t.Errorf("%s %s: %v", e.Name, e.Version, err)
		}
		if b.embedded(e) {
			if _, err := b.Module(e.SHA256); err != nil {
				t.Errorf("%s %s: %v", e.Name, e.Version, err)
			}
		}
		if e.License != "AGPL-3.0-only" {
			t.Errorf("%s: license %q, official plugins are AGPL-3.0-only", e.Name, e.License)
		}
	}
}

// fakeFetcher serves modules as the master holding them would.
type fakeFetcher map[string][]byte

func (f fakeFetcher) FetchModule(_ context.Context, sum, _ string) ([]byte, error) {
	if b, ok := f[sum]; ok {
		return b, nil
	}
	return nil, errors.New("not held")
}

// A hub release that bundles a newer version offers it as an update from
// the bundle, and a master of another release, whose bundle lacks the
// installed module, takes it from the master holding it.
func TestBundledUpdateAndOtherRelease(t *testing.T) {
	ctx := t.Context()
	v1mod, v2mod := []byte("\x00asm\x01\x00\x00\x00v1"), []byte("\x00asm\x01\x00\x00\x00v2")
	v1, v2 := fakeEntry("zz-official", v1mod), fakeEntry("zz-official", v2mod)
	v2.Version = "1.1.0"
	old, next := NewBundle(bundleFS(t, v1, v1mod, TierOfficial)), NewBundle(bundleFS(t, v2, v2mod, TierOfficial))
	st := testStore(t)
	ins := Installs{Store: st}

	c, err := Planner{Installs: ins, Sources: &Sources{Builtin: []*Registry{old.Registry()}, Store: st}}.Index(ctx, BundledIndex, v1.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := ins.Put(ctx, c.Installed("admin/test", "hub-a", time.Now())); err != nil {
		t.Fatal(err)
	}

	up, err := Planner{Installs: ins, Sources: &Sources{Builtin: []*Registry{next.Registry()}, Store: st}}.Update(ctx, v1.Name, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if up.Action != policy.PluginRegistryUpdate || up.Entry.Version != "1.1.0" || up.Source != BundledIndex || up.Previous == nil {
		t.Fatalf("update %+v", up)
	}
	if mod, err := up.Module(ctx); err != nil || !bytes.Equal(mod, v2mod) {
		t.Fatalf("update's module %q, %v", mod, err)
	}

	in, _, err := ins.Get(ctx, v1.Name)
	if err != nil {
		t.Fatal(err)
	}
	cache := NewModuleCache(tempDir(t))
	r := &RegistrySync{Installs: ins, Cache: cache, Bundle: next, Fetcher: fakeFetcher{v1.SHA256: v1mod}}
	if err := r.fetch(ctx, in); err != nil || !cache.Has(v1.Name, v1.SHA256) {
		t.Fatalf("a module of another release not taken from its holder: %v", err)
	}
}

// Every official plugin's name is reserved in code (officialNames), so a
// hub of a release that does not bundle it still keeps others off it.
func TestOfficialPluginNamesReserved(t *testing.T) {
	dirs, err := os.ReadDir(filepath.Join("..", "..", "plugins"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if err := CheckName(TierCommunity, d.Name(), nil); !errors.Is(err, ErrReservedName) {
			t.Errorf("plugins/%s is not in officialNames: %v", d.Name(), err)
		}
	}
}
