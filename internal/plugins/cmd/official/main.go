// SPDX-License-Identifier: AGPL-3.0-only

// Command official builds and checks the official plugins of
// plugins/ (plugin-ecosystem.md §5, docs/plugins.md "Official plugins"):
//
//	go run ./internal/plugins/cmd/official build                 # the bundle and the archive (task plugins:build)
//	go run ./internal/plugins/cmd/official build -version V -release DIR -base-url URL -serial N
//	go run ./internal/plugins/cmd/official size                  # the size gates (task plugins:size)
//	go run ./internal/plugins/cmd/official verify -key PUB DIR/official-index.json
//	go run ./internal/plugins/cmd/official check DIR             # sign with a throwaway key, then verify
//
// build compiles each plugins/<name> once (GOOS=wasip1 GOARCH=wasm, -trimpath,
// no VCS stamp: the same source and Go give the same bytes), refuses one that
// imports anything of this repo but pkg/, and writes the same modules to the
// bundle the hub embeds (internal/plugins/bundled/modules: the index of every
// official plugin, the release it is for, and the core plugins' modules,
// gzipped), to the plugins archive of the release (hearth-plugins_<version>.tar.gz,
// every other module, which the bundle's index pins) and, with -release, as
// release assets next to official-index.json, unsigned: the release workflow's
// sign job signs it (internal/plugins/cmd/signindex) with the key only its
// protected environment holds. check signs it with a throwaway key and
// verifies it, and reads the archive as a hub would, for `task
// release:snapshot`. It is not part of the hearth binary.
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gvart/hearth/internal/plugins"
)

const (
	// keyEnv holds the official index's signing key: the base64 of an
	// Ed25519 seed.
	keyEnv = "HEARTH_OFFICIAL_INDEX_SIGNING_KEY"
	// indexFile is the official index, published with each release.
	indexFile = "official-index.json"
	// module is the repo's module path.
	module = "github.com/gvart/hearth"
	// gateMB is the size gate of the modules built into the binary, which
	// every agent downloads too (owner decision 4, then the plugins
	// archive): the core plugins and room for one or two more.
	gateMB = 5
	// archiveGateMB is the size gate of the plugins archive, which only
	// hubs download.
	archiveGateMB = 60
)

// core are the official plugins built into the binary, whose modules every
// agent carries too: what a hub with no plugins archive still offers. ntfy
// alone, a notifier that works on a LAN with no internet, so automations
// can still tell someone. Every other plugin, new ones too, goes in the
// plugins archive.
var core = []string{"ntfy"}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "official:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: official build|size|verify|check ... (see the package doc)")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	src := fs.String("plugins", "plugins", "the official plugins' directory")
	bundle := fs.String("bundle", "internal/plugins/bundled/modules", "where build writes the hub's bundle")
	archive := fs.String("archive", "build/plugins-archive", "where build writes the plugins archive")
	version := fs.String("version", "dev", "build: the release the bundle and the archive are for, as the archive's name has it")
	release := fs.String("release", "", "where build writes the release assets and "+indexFile)
	baseURL := fs.String("base-url", "", "the release's download URL, which the index's module URLs start with")
	serial := fs.Int64("serial", 0, "the official index's serial, rising with every release (the commit's Unix time)")
	valid := fs.Duration("valid", 30*24*time.Hour, "how long the official index is valid")
	maxMB := fs.Int64("max-mb", gateMB, "size: the most the gzipped modules built in may hold, in MB")
	archiveMaxMB := fs.Int64("archive-max-mb", archiveGateMB, "size: the most the plugins archive may hold, in MB")
	key := fs.String("key", "", "verify: the official index's public key, base64")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "build":
		if *release != "" && (*baseURL == "" || *serial <= 0) {
			return errors.New("build -release: -base-url and a -serial above 0 are required")
		}
		if *version == "" || strings.ContainsAny(*version, "/\\ \n*") {
			return errors.New("build: -version must name a release")
		}
		return build(ctx, *src, *bundle, *archive, *version, *release, *baseURL, *serial, *valid)
	case "size":
		return size(*bundle, *archive, *maxMB, *archiveMaxMB)
	case "verify":
		if fs.NArg() != 1 || *key == "" {
			return errors.New("verify: -key and the index are required")
		}
		return verify(ctx, fs.Arg(0), *key)
	case "check":
		if fs.NArg() != 1 {
			return errors.New("check: name the release directory")
		}
		if err := checkArchive(*bundle, *archive); err != nil {
			return err
		}
		return check(ctx, filepath.Join(fs.Arg(0), indexFile))
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// built is an official plugin built: its entry and its module.
type built struct {
	entry  plugins.IndexEntry
	module []byte
}

// build builds every plugin of src once and writes the bundle, the plugins
// archive of version and, if release is set, the release assets and the
// unsigned official index.
func build(ctx context.Context, src, bundle, archive, version, release, baseURL string, serial int64, valid time.Duration) error {
	dirs, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var out []built
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(src, d.Name(), plugins.RepoManifestAsset)); err != nil { //nolint:gosec // a directory of plugins/
			continue
		}
		b, err := buildOne(ctx, filepath.Join(src, d.Name()), d.Name())
		if err != nil {
			return err
		}
		out = append(out, b)
	}
	for _, c := range core {
		if !slices.ContainsFunc(out, func(b built) bool { return b.entry.Name == c }) {
			return fmt.Errorf("core plugin %s is not in %s", c, src)
		}
	}
	if err := writeBundle(bundle, version, out); err != nil {
		return err
	}
	if err := writeArchive(archive, version, out); err != nil {
		return err
	}
	if release != "" {
		if err := writeRelease(release, baseURL, serial, valid, out); err != nil {
			return err
		}
	}
	return nil
}

// buildOne builds the plugin in dir, named name.
func buildOne(ctx context.Context, dir, name string) (built, error) {
	pkg := "./" + filepath.ToSlash(dir)
	env := append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	list := exec.CommandContext(ctx, "go", "list", "-deps", "-f", "{{.ImportPath}}", pkg) //nolint:gosec // a directory of plugins/, as an argument
	list.Env = env
	deps, err := list.Output()
	if err != nil {
		return built{}, fmt.Errorf("plugin %s: go list: %w", name, err)
	}
	self := module + "/" + filepath.ToSlash(dir)
	for _, p := range strings.Fields(string(deps)) {
		if (p == module || strings.HasPrefix(p, module+"/")) && p != self && !strings.HasPrefix(p, module+"/pkg/") {
			return built{}, fmt.Errorf("plugin %s imports %s: an official plugin imports only pkg/ and the standard library", name, p)
		}
	}
	tmp, err := os.MkdirTemp("", "hearth-official-")
	if err != nil {
		return built{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	wasm := filepath.Join(tmp, name+".wasm")
	gob := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", wasm, pkg) //nolint:gosec // a fixed build of a directory of plugins/
	gob.Env = env
	if o, err := gob.CombinedOutput(); err != nil {
		return built{}, fmt.Errorf("plugin %s: go build: %w\n%s", name, err, o)
	}
	mod, err := os.ReadFile(wasm) //nolint:gosec // the module just built
	if err != nil {
		return built{}, err
	}
	man, err := os.ReadFile(filepath.Join(dir, plugins.RepoManifestAsset)) //nolint:gosec // a manifest of plugins/
	if err != nil {
		return built{}, err
	}
	e, _, err := plugins.ParseHubEntry(man)
	if err != nil {
		return built{}, fmt.Errorf("plugin %s: %w", name, err)
	}
	if e.Name != name {
		return built{}, fmt.Errorf("plugins/%s: its manifest names plugin %s", name, e.Name)
	}
	// A hub of an older release reserves only the names it has compiled
	// in: an official plugin must be among them before it ships.
	if !errors.Is(plugins.CheckName(plugins.TierCommunity, name, nil), plugins.ErrReservedName) {
		return built{}, fmt.Errorf("plugin %s: add its name to officialNames in internal/plugins/tiers.go", name)
	}
	if !bytes.HasPrefix(mod, []byte("\x00asm")) {
		return built{}, fmt.Errorf("plugin %s: the build is not a WebAssembly module", name)
	}
	// Its README and docs/ images go into the module, so its SHA-256
	// covers them (docs/plugins.md "README").
	switch docs, err := plugins.ReadDocsDir(dir); {
	case err == nil:
		if mod, err = plugins.PackDocs(mod, docs); err != nil {
			return built{}, fmt.Errorf("plugin %s: %w", name, err)
		}
	case !errors.Is(err, plugins.ErrNoDocs):
		return built{}, fmt.Errorf("plugin %s: %w", name, err)
	}
	e.Runtime, e.SHA256 = plugins.RuntimeWasm, sum(mod)
	e.Author, e.License = "Hearth", "AGPL-3.0-only"
	e.Homepage = "https://github.com/gvart/hearth/tree/main/plugins/" + name
	return built{entry: e, module: mod}, nil
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// writeBundle replaces the bundle in dir: the index of every plugin of
// list, the release they are for, and each core module gzipped as
// <name>.wasm.gz. Nothing in it depends on the time, so the same build
// writes the same bytes.
func writeBundle(dir, version string, list []built) error {
	old, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range old {
		if f.Name() != ".gitkeep" {
			if err := os.RemoveAll(filepath.Join(dir, f.Name())); err != nil { //nolint:gosec // the bundle's own files
				return err
			}
		}
	}
	idx := plugins.Index{
		Format: plugins.IndexFormat, Serial: 1, Tier: plugins.TierOfficial, Plugins: []plugins.IndexEntry{},
		// A bundle is part of its binary: it neither expires nor is replayed.
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	var total int
	for _, b := range list {
		e := b.entry
		e.URL = e.Name + ".wasm"
		idx.Plugins = append(idx.Plugins, e)
		if !slices.Contains(core, e.Name) {
			continue // in the plugins archive
		}
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return err
		}
		if _, err := zw.Write(b.module); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, e.URL+".gz"), buf.Bytes(), 0o644); err != nil { //nolint:gosec // embedded in the binary
			return err
		}
		total += buf.Len()
		fmt.Printf("bundled %s %s: %d bytes, %d gzipped, sha256 %s\n", e.Name, e.Version, len(b.module), buf.Len(), e.SHA256)
	}
	if err := writeIndex(filepath.Join(dir, plugins.BundleIndexFile), idx); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.BundleReleaseFile), []byte(version+"\n"), 0o644); err != nil { //nolint:gosec // embedded in the binary
		return err
	}
	fmt.Printf("wrote the bundle of release %s to %s: %d plugins pinned, %d built in, %d bytes gzipped\n",
		version, dir, len(list), len(core), total)
	return nil
}

// writeArchive replaces the plugins archive in dir with the one of version:
// the modules of list that are not core.
func writeArchive(dir, version string, list []built) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // a release asset
		return err
	}
	old, err := filepath.Glob(filepath.Join(dir, plugins.ArchiveName("*")))
	if err != nil {
		return err
	}
	for _, f := range old {
		if err := os.Remove(f); err != nil { //nolint:gosec // an older archive this tool wrote
			return err
		}
	}
	mods := map[string][]byte{}
	for _, b := range list {
		if !slices.Contains(core, b.entry.Name) {
			mods[b.entry.Name+".wasm"] = b.module
		}
	}
	var buf bytes.Buffer
	if err := plugins.WriteArchive(&buf, version, mods); err != nil {
		return err
	}
	p := filepath.Join(dir, plugins.ArchiveName(version))
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil { //nolint:gosec // a release asset
		return err
	}
	fmt.Printf("wrote the plugins archive %s: %d plugins, %d bytes\n", p, len(mods), buf.Len())
	return nil
}

// writeRelease writes each module as a release asset,
// hearth-plugin-<name>_<version>.wasm, and the unsigned official index that
// lists them at baseURL.
func writeRelease(dir, baseURL string, serial int64, valid time.Duration, list []built) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // release assets
		return err
	}
	issued := time.Unix(serial, 0).UTC()
	idx := plugins.Index{
		Format: plugins.IndexFormat, Serial: serial, IssuedAt: issued, Expires: issued.Add(valid), Tier: plugins.TierOfficial,
		Plugins: []plugins.IndexEntry{},
	}
	base := strings.TrimSuffix(baseURL, "/") + "/"
	for _, b := range list {
		e := b.entry
		asset := "hearth-plugin-" + e.Name + "_" + strings.TrimPrefix(e.Version, "v") + ".wasm"
		e.URL = base + asset
		if err := os.WriteFile(filepath.Join(dir, asset), b.module, 0o644); err != nil { //nolint:gosec // a release asset
			return err
		}
		idx.Plugins = append(idx.Plugins, e)
	}
	p := filepath.Join(dir, indexFile)
	if err := writeIndex(p, idx); err != nil {
		return err
	}
	fmt.Printf("wrote %s: serial %d, %d plugins, unsigned (the release workflow signs it)\n", p, serial, len(list))
	return nil
}

// writeIndex writes idx to p, once it parses as a hub would read it.
func writeIndex(p string, idx plugins.Index) error {
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := plugins.ParseIndex(b); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644) //nolint:gosec // published
}

// size checks the gzipped modules built into the bundle in dir against
// their gate (they are what the hearth binary, and so every agent's
// download, grows by), and the plugins archive in archive against its own.
func size(dir, archive string, maxMB, archiveMaxMB int64) error {
	n, total, err := sizeOf(filepath.Join(dir, "*.gz"))
	if err != nil {
		return err
	}
	fmt.Printf("official plugins built in: %d modules, %d bytes gzipped (%.1f MB of the %d MB gate)\n",
		n, total, float64(total)/1e6, maxMB)
	if total > maxMB*1000*1000 {
		return fmt.Errorf("the modules built in are over the %d MB gate: move a plugin out of core in internal/plugins/cmd/official, into the plugins archive (plugin-ecosystem.md §5)", maxMB)
	}
	n, total, err = sizeOf(filepath.Join(archive, plugins.ArchiveName("*")))
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%s holds %d plugins archives, not one: run build", archive, n)
	}
	fmt.Printf("plugins archive: %d bytes (%.1f MB of the %d MB gate)\n", total, float64(total)/1e6, archiveMaxMB)
	if total > archiveMaxMB*1000*1000 {
		return fmt.Errorf("the plugins archive is over the %d MB gate", archiveMaxMB)
	}
	return nil
}

// sizeOf is how many files match pattern, and their bytes.
func sizeOf(pattern string) (int, int64, error) {
	files, err := filepath.Glob(pattern)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	for _, f := range files {
		fi, err := os.Stat(f) //nolint:gosec // a file the build wrote
		if err != nil {
			return 0, 0, err
		}
		total += fi.Size()
	}
	return len(files), total, nil
}

// checkArchive reads the plugins archive in archive as a hub with the
// bundle in dir would: every plugin the bundle pins must be available, from
// the binary or the archive, and match its pin.
func checkArchive(dir, archive string) error {
	b := plugins.NewBundle(os.DirFS(dir), archive)
	idx, err := b.Index()
	if err != nil {
		return err
	}
	if idx == nil {
		return fmt.Errorf("%s holds no bundle: run build", dir)
	}
	for _, e := range idx.Plugins {
		if err := b.Available(e); err != nil {
			return err
		}
		if _, err := b.Module(e.SHA256); err != nil {
			return err
		}
	}
	p, err := b.Archive()
	if err != nil {
		return err
	}
	fmt.Printf("%s holds every module the bundle pins and nothing else: %d plugins\n", p, len(idx.Plugins))
	return nil
}

// sign signs the index at p with seed, and returns its public key.
func sign(p, seed string) (ed25519.PublicKey, error) {
	if strings.TrimSpace(seed) == "" {
		return nil, errors.New(keyEnv + " is empty: the official index cannot be signed")
	}
	key, err := plugins.ParseIndexSeed(seed)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", keyEnv, err)
	}
	pub, _ := key.Public().(ed25519.PublicKey)
	b, err := os.ReadFile(p) //nolint:gosec // the index to sign
	if err != nil {
		return nil, err
	}
	idx, err := plugins.ParseIndex(b)
	if err != nil {
		return nil, err
	}
	if idx.Tier != plugins.TierOfficial {
		return nil, fmt.Errorf("%s claims tier %s, not official", p, idx.Tier)
	}
	sig := plugins.SignIndex(key, b)
	if _, err := plugins.VerifyIndex([]ed25519.PublicKey{pub}, b, sig); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p+plugins.IndexSigSuffix, sig, 0o644); err != nil { //nolint:gosec // a published signature
		return nil, err
	}
	fmt.Printf("signed %s (serial %d, %d plugins) with key %s\n", p, idx.Serial, len(idx.Plugins), plugins.KeyID(pub))
	return pub, nil
}

// verify checks the index at p as a hub of the official key would read it,
// and every module it lists against the asset of the same name next to it.
func verify(ctx context.Context, p, key string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	k, err := plugins.ParseIndexKey(key)
	if err != nil {
		return err
	}
	r := &plugins.Registry{Name: plugins.TierOfficial, Tier: plugins.TierOfficial, Source: abs, Keys: []ed25519.PublicKey{k}}
	idx, err := r.Fetch(ctx)
	if err != nil {
		return err
	}
	for _, e := range idx.Plugins {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(abs), path.Base(e.URL))) //nolint:gosec // an asset the index names
		if err != nil {
			return fmt.Errorf("plugin %s %s: %w", e.Name, e.Version, err)
		}
		if got := sum(b); got != e.SHA256 {
			return fmt.Errorf("plugin %s %s: %s has SHA-256 %s, the index pins %s", e.Name, e.Version, path.Base(e.URL), got, e.SHA256)
		}
	}
	names := make([]string, 0, len(idx.Plugins))
	for _, e := range idx.Plugins {
		names = append(names, e.Name+" "+e.Version)
	}
	slices.Sort(names)
	fmt.Printf("%s verifies with key %s: tier official, serial %d, expires %s, modules match: %s\n",
		p, plugins.KeyID(k), idx.Serial, idx.Expires.Format(time.DateOnly), strings.Join(names, ", "))
	return nil
}

// check signs the index at p and verifies it: with the official key if
// HEARTH_OFFICIAL_INDEX_SIGNING_KEY holds it, else with a throwaway key that
// lives in memory only, whose signature is removed after (no hub trusts it).
func check(ctx context.Context, p string) error {
	seed := os.Getenv(keyEnv)
	throwaway := strings.TrimSpace(seed) == ""
	if throwaway {
		fmt.Println(keyEnv + " is not set: checking with a throwaway key, held in memory only; the release workflow signs with the official key")
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		seed = base64.StdEncoding.EncodeToString(priv.Seed())
	}
	pub, err := sign(p, seed)
	if err != nil {
		return err
	}
	if err := verify(ctx, p, base64.StdEncoding.EncodeToString(pub)); err != nil {
		return err
	}
	if throwaway {
		return os.Remove(p + plugins.IndexSigSuffix) //nolint:gosec // the throwaway signature just written
	}
	return nil
}
