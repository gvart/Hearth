// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// emptyModule is the smallest WebAssembly module.
var emptyModule = []byte("\x00asm\x01\x00\x00\x00")

// pngBytes is the start of a PNG: enough for its type to be sniffed.
var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")

func writeFiles(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for p, b := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDocsPackRoundTrip: docs packed into a module read back as they were,
// packing again replaces them, and any change to them changes the module's
// SHA-256, which every source pins.
func TestDocsPackRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string][]byte{"README.md": []byte("# Hello\n"), "docs/arch.png": pngBytes, "main.go": []byte("package main")})
	d, err := ReadDocsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.Readme != "# Hello\n" || len(d.Images) != 1 || !bytes.Equal(d.Images["docs/arch.png"], pngBytes) {
		t.Fatalf("read %+v", d)
	}
	mod, err := PackDocs(emptyModule, d)
	if err != nil {
		t.Fatal(err)
	}
	again, err := PackDocs(emptyModule, d)
	if err != nil || !bytes.Equal(mod, again) {
		t.Fatal("the same docs packed to other bytes: an official build would not be reproducible")
	}
	got, err := ModuleDocs(mod)
	if err != nil || got.Readme != d.Readme || !bytes.Equal(got.Images["docs/arch.png"], pngBytes) {
		t.Fatalf("unpacked %+v %v", got, err)
	}
	d2 := &Docs{Readme: "# Hello!\n", Images: d.Images}
	mod2, err := PackDocs(mod, d2)
	if err != nil {
		t.Fatal(err)
	}
	if sum(mod2) == sum(mod) {
		t.Fatal("a changed README left the module's SHA-256 as it was")
	}
	if got, err := ModuleDocs(mod2); err != nil || got.Readme != "# Hello!\n" {
		t.Fatalf("repacked %+v %v", got, err)
	}
	if bare, _, err := splitDocs(mod2); err != nil || !bytes.Equal(bare, emptyModule) {
		t.Fatalf("repacking kept the old section: %x %v", bare, err)
	}
	if _, err := ModuleDocs(emptyModule); !errors.Is(err, ErrNoDocs) {
		t.Fatalf("a module without docs: %v", err)
	}
	if _, err := ReadDocsDir(t.TempDir()); !errors.Is(err, ErrNoDocs) {
		t.Fatalf("a package without a README: %v", err)
	}
}

// TestDocsRefused: docs too large, too many, of a path outside the package
// or its docs/, or not images, are refused with a clear error, whether read
// from a directory or from a module.
func TestDocsRefused(t *testing.T) {
	big := bytes.Repeat([]byte("a"), MaxReadmeSize+1)
	bigPNG := append(append([]byte(nil), pngBytes...), make([]byte, MaxDocImageSize)...)
	many := map[string][]byte{"README.md": []byte("x")}
	for i := range MaxDocFiles {
		many["docs/"+string(rune('a'+i))+".png"] = pngBytes
	}
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		want  string
	}{
		{"readme too large", map[string][]byte{"README.md": big}, "at most 256 KiB"},
		{"image too large", map[string][]byte{"README.md": []byte("x"), "docs/a.png": bigPNG}, "at most 1024 KiB"},
		{"too many files", many, "at most 16"},
		{"svg", map[string][]byte{"README.md": []byte("x"), "docs/a.svg": []byte("<svg onload=alert(1)>")}, ".png, .jpg"},
		{"html as png", map[string][]byte{"README.md": []byte("x"), "docs/a.png": []byte("<html><script>alert(1)</script>")}, "not image/png"},
		{"not utf-8", map[string][]byte{"README.md": {0xff, 0xfe}}, "not UTF-8"},
	} {
		t.Run(tc.name+"/dir", func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tc.files)
			_, err := ReadDocsDir(dir)
			if !errors.Is(err, ErrBadDocs) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
		t.Run(tc.name+"/module", func(t *testing.T) {
			_, err := ModuleDocs(rawDocsModule(t, tc.files))
			if !errors.Is(err, ErrBadDocs) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	// A path a zip may hold that a package never does.
	for _, p := range []string{"../evil.png", "docs/../../evil.png", "/etc/passwd", "docs\\a.png", "main.wasm", "hearth-plugin.yaml", "docs/./a.png", ""} {
		t.Run("path "+p, func(t *testing.T) {
			_, err := ModuleDocs(rawDocsModule(t, map[string][]byte{"README.md": []byte("x"), p: pngBytes}))
			if !errors.Is(err, ErrBadDocs) {
				t.Fatalf("path %q: %v", p, err)
			}
		})
	}
	// A symlink in docs/ points outside the package.
	t.Run("symlink", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "secret.png")
		writeFiles(t, filepath.Dir(outside), map[string][]byte{"secret.png": pngBytes})
		dir := t.TempDir()
		writeFiles(t, dir, map[string][]byte{"README.md": []byte("x")})
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "docs", "a.png")); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDocsDir(dir); !errors.Is(err, ErrBadDocs) {
			t.Fatalf("a symlink: %v", err)
		}
	})
	// A README that is a symlink.
	t.Run("readme symlink", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Symlink("/etc/hosts", filepath.Join(dir, "README.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDocsDir(dir); !errors.Is(err, ErrBadDocs) {
			t.Fatalf("a symlinked README: %v", err)
		}
	})
	t.Run("two sections", func(t *testing.T) {
		one := rawDocsModule(t, map[string][]byte{"README.md": []byte("x")})
		two := append(append([]byte(nil), one...), one[8:]...)
		if _, err := ModuleDocs(two); !errors.Is(err, ErrBadDocs) {
			t.Fatalf("two sections: %v", err)
		}
	})
	t.Run("malformed", func(t *testing.T) {
		if _, err := ModuleDocs(append(append([]byte(nil), emptyModule...), 0, 0xff, 0xff, 0xff, 0x0f)); err == nil {
			t.Fatal("a section larger than the module read")
		}
		if _, err := ModuleDocs([]byte("<html>")); err == nil {
			t.Fatal("not a module read")
		}
	})
}

// rawDocsModule is a module whose docs section is a zip of files exactly as
// given, unchecked, as a hostile author could write one.
func rawDocsModule(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for p, b := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: p, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var sec []byte
	sec = appendULEB(sec, len(DocsSection))
	sec = append(sec, DocsSection...)
	sec = append(sec, buf.Bytes()...)
	out := append([]byte(nil), emptyModule...)
	out = append(out, 0)
	out = appendULEB(out, len(sec))
	return append(out, sec...)
}

// TestDropInDocs: a drop-in's README is read from its directory while its
// files are those enabled; once its README changes on disk it is refused,
// as the plugin is.
func TestDropInDocs(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	data := tempDir(t)
	// Its module carries docs of its own: the runtime ignores the section.
	packed, err := PackDocs(guestModule(t), &Docs{Readme: "# Packed\n", Images: map[string][]byte{}})
	if err != nil {
		t.Fatal(err)
	}
	precompileModule(t, packed)
	dir := writeDropIn(t, data, "guest", packed)
	writeFiles(t, dir, map[string][]byte{"README.md": []byte("# Guest\n"), "docs/a.png": pngBytes})
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}
	mgr, _ := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(data), DataDir: data, Manager: mgr}
	if _, _, err := sync.Docs(ctx, "guest"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("docs of a drop-in not enabled: %v", err)
	}
	c, err := p.DropIn(ctx, "guest")
	if err != nil {
		t.Fatal(err)
	}
	putChange(t, p.Installs, c)
	sync.Sync(ctx)
	d, digest, err := sync.Docs(ctx, "guest")
	if err != nil || d.Readme != "# Guest\n" || digest == "" || len(d.Images) != 1 {
		t.Fatalf("docs %+v %q %v", d, digest, err)
	}
	writeFiles(t, dir, map[string][]byte{"README.md": []byte("# Changed\n")})
	// This hub keeps what the enabled digest pinned, and reads no file again.
	if d, _, err := sync.Docs(ctx, "guest"); err != nil || d.Readme != "# Guest\n" {
		t.Fatalf("docs kept by digest: %+v %v", d, err)
	}
	// A hub reading it now finds it changed since it was enabled.
	fresh := &RegistrySync{Installs: p.Installs, DataDir: data}
	if _, _, err := fresh.Docs(ctx, "guest"); !errors.Is(err, ErrChangedOnDisk) {
		t.Fatalf("a README changed on disk: %v", err)
	}
	// Compiling a module is slow under -race: give it time.
	waitWithin(t, 90*time.Second, "a module with docs running", func() bool { return status(mgr, "guest").State == StateRunning })
	other := &RegistrySync{Installs: p.Installs, DataDir: data, Self: "hub-b"}
	in, _, _ := p.Installs.Get(ctx, "guest")
	in.Holder = "hub-a"
	if err := p.Installs.Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.Docs(ctx, "guest"); !errors.Is(err, ErrDocsElsewhere) {
		t.Fatalf("a drop-in of another hub: %v", err)
	}
}

// TestModuleDocsFromCache: an installed module's docs come from this
// master's copy, checked against its SHA-256; a hub without one says so.
func TestModuleDocsFromCache(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	data := tempDir(t)
	mod, err := PackDocs(emptyModule, &Docs{Readme: "# Lamp\n", Images: map[string][]byte{}})
	if err != nil {
		t.Fatal(err)
	}
	ins := Installs{Store: st}
	in := Installed{Entry: IndexEntry{Name: "lamp", Version: "1.0.0", Runtime: RuntimeWasm, URL: "https://example.com/lamp.wasm", SHA256: sum(mod), Capabilities: []string{}}, Tier: TierCustom, Kind: KindRepo, Source: "github.com/o/lamp"}
	if err := ins.Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	cache := NewModuleCache(data)
	sync := &RegistrySync{Installs: ins, Cache: cache, DataDir: data}
	if _, _, err := sync.Docs(ctx, "lamp"); !errors.Is(err, ErrModuleNotHere) {
		t.Fatalf("no copy: %v", err)
	}
	if err := cache.Put("lamp", sum(mod), mod); err != nil {
		t.Fatal(err)
	}
	d, digest, err := sync.Docs(ctx, "lamp")
	if err != nil || d.Readme != "# Lamp\n" || digest != sum(mod) {
		t.Fatalf("docs %+v %q %v", d, digest, err)
	}
	// A copy tampered with on disk is refused, not read.
	fresh := &RegistrySync{Installs: ins, Cache: cache, DataDir: data}
	if err := os.WriteFile(filepath.Join(cache.releaseDir("lamp", sum(mod)), moduleFile), emptyModule, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.Docs(ctx, "lamp"); !errors.Is(err, ErrModuleNotHere) {
		t.Fatalf("a tampered copy: %v", err)
	}
}
