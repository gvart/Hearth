// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// noNetwork is a transport that refuses every request, and counts them.
type noNetwork struct{ calls atomic.Int32 }

func (n *noNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	n.calls.Add(1)
	return nil, errors.New("no network")
}

// helloBundle builds plugins/hello and bundles it as the official plugins
// tool does: its module gzipped next to an official index.
func helloBundle(t *testing.T) (*plugins.Bundle, plugins.IndexEntry) {
	t.Helper()
	wasm := filepath.Join(t.TempDir(), "hello.wasm")
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", wasm, "../../plugins/hello")
	build.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	mod, err := os.ReadFile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	man, err := os.ReadFile(filepath.Join("..", "..", "plugins", "hello", plugins.RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := plugins.ParseHubEntry(man)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(mod)
	e.Runtime, e.SHA256, e.URL = plugins.RuntimeWasm, hex.EncodeToString(s[:]), "hello.wasm"
	idx, err := json.Marshal(plugins.Index{
		Format: plugins.IndexFormat, Serial: 1, Tier: plugins.TierOfficial, Plugins: []plugins.IndexEntry{e},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(mod); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return plugins.NewBundle(fstest.MapFS{plugins.BundleIndexFile: {Data: idx}, "hello.wasm.gz": {Data: gz.Bytes()}}), e
}

// withBundle serves the bundle b next to an official index that can only
// be read over a network that refuses every request.
func withBundle(b *plugins.Bundle, net *noNetwork, dataDir string) func(*Config) {
	return func(c *Config) {
		withPluginRegistry(nil, dataDir)(c)
		c.RegistryPlugins.Bundle = b
		official := &plugins.Registry{
			Name: plugins.TierOfficial, Tier: plugins.TierOfficial, Source: "https://plugins.invalid/official-index.json",
			Keys: []ed25519.PublicKey{make(ed25519.PublicKey, ed25519.PublicKeySize)}, Client: &http.Client{Transport: net},
		}
		c.PluginSources.Builtin = []*plugins.Registry{official, b.Registry()}
	}
}

type suggestions struct {
	Suggested []SuggestedPluginJSON `json:"suggested"`
}

// TestBundledPluginNoNetwork turns on a bundled official plugin on a fresh
// hub whose network is down: not suggested (hello is an example), listed as
// Available: Official and Example, installed through policy with the password again, audited, and run, its
// module read from the bundle.
func TestBundledPluginNoNetwork(t *testing.T) {
	b, e := helloBundle(t)
	net := &noNetwork{}
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withBundle(b, net, t.TempDir()))
	f.api.argon = testArgon
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.api.plugins.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	digest := plugins.ChangeDigest(e, plugins.TierOfficial, plugins.KindIndex, plugins.BundledIndex, "", "")
	body := fmt.Sprintf(`{"name":"hello","version":%q,"sha256":%q,"digest":%q,"index":"bundled"}`, e.Version, e.SHA256, digest)

	stale := staleSession(t, f)
	if got := decode[suggestions](t, f.do(t, http.MethodGet, "/api/v1/plugins", "", stale)); len(got.Suggested) != 0 {
		t.Fatalf("an example suggested: %+v", got.Suggested)
	}
	// Turning it on is an install: the password again first.
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("install without re-auth = %d %s", resp.StatusCode, resp.body)
	}

	cookie := registrySession(t, f)
	reg := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	var avail *RegistryEntryJSON
	for i, a := range reg.Available {
		if a.Name == "hello" {
			avail = &reg.Available[i]
		}
	}
	if avail == nil || avail.Tier != plugins.TierOfficial || avail.Index != plugins.BundledIndex || avail.Digest != digest || !avail.Example {
		t.Fatalf("available %+v", reg.Available)
	}
	if len(reg.Indexes) != 2 || reg.Indexes[0].Error == "" || reg.Indexes[1].Error != "" || !reg.Indexes[1].Builtin {
		t.Fatalf("indexes %+v: the official index is read over the network, the bundle is not", reg.Indexes)
	}

	resp = f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	in, ok, err := installsOf(f).Get(t.Context(), "hello")
	if err != nil || !ok || in.Tier != plugins.TierOfficial || in.Source != plugins.BundledIndex || in.ModuleURL != "" {
		t.Fatalf("installed %+v %v %v", in, ok, err)
	}
	a := auditOf(t, f, policy.PluginRegistryInstall)
	if len(a) != 2 || a[0].Decision != policy.Allow || !bytes.Contains(a[0].Detail, []byte(`"tier":"official"`)) {
		t.Fatalf("install audit %+v", a)
	}
	// A first start compiles the 5 MB module: slow under -race.
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(20 * time.Millisecond) {
		s := f.api.plugins.Plugins()
		if len(s) == 1 && s[0].Name == "hello" && s[0].State == plugins.StateRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("hello not running: %+v, errors %v", s, f.api.registryPlugins.Errors())
		}
	}
	if net.calls.Load() == 0 {
		t.Fatal("the official index was never tried: the test does not show the network is down")
	}
}

// A bundled plugin is installed only as policy allows.
func TestBundledPluginPolicyDenies(t *testing.T) {
	b, e := helloBundle(t)
	f := newAPIFixture(t, true, withPolicy(policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorWeb: {policy.Dangerous: policy.ModeDeny},
	}}), withBundle(b, &noNetwork{}, t.TempDir()))
	f.api.argon = testArgon
	cookie := registrySession(t, f)
	digest := plugins.ChangeDigest(e, plugins.TierOfficial, plugins.KindIndex, plugins.BundledIndex, "", "")
	body := fmt.Sprintf(`{"name":"hello","version":%q,"sha256":%q,"digest":%q,"index":"bundled"}`, e.Version, e.SHA256, digest)
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, cookie)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Fatalf("denied install = %d %s", resp.StatusCode, resp.body)
	}
	if l, _ := installsOf(f).List(t.Context()); len(l) != 0 {
		t.Fatalf("a denied install installed %+v", l)
	}
	if a := auditOf(t, f, policy.PluginRegistryInstall); len(a) != 1 || a[0].Decision != policy.Deny {
		t.Fatalf("denied install audit %+v", a)
	}
}

// Suggested are the bundled plugins that are not examples and not
// installed.
func TestSuggestedPlugins(t *testing.T) {
	entry := func(name string, example bool) plugins.IndexEntry {
		return plugins.IndexEntry{
			Name: name, Version: "1.0.0", Runtime: plugins.RuntimeWasm, URL: name + ".wasm", Example: example,
			SHA256: hex.EncodeToString(make([]byte, sha256.Size)), Capabilities: []string{plugins.CapDiscover},
		}
	}
	plain, example := entry("zz-plain", false), entry("zz-example", true)
	plain.UI = json.RawMessage(`{"nav":{"label":"ZZ Plain"}}`)
	idx, err := json.Marshal(plugins.Index{
		Format: plugins.IndexFormat, Serial: 1, Tier: plugins.TierOfficial, Plugins: []plugins.IndexEntry{plain, example},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Both built in (the modules' bytes are never read here).
	b := plugins.NewBundle(fstest.MapFS{
		plugins.BundleIndexFile: {Data: idx}, plain.URL + ".gz": {Data: []byte{}}, example.URL + ".gz": {Data: []byte{}},
	})
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withBundle(b, &noNetwork{}, t.TempDir()))
	cookie := registrySession(t, f)
	got := decode[suggestions](t, f.do(t, http.MethodGet, "/api/v1/plugins", "", cookie))
	if len(got.Suggested) != 1 || got.Suggested[0].Name != plain.Name || got.Suggested[0].Label != "ZZ Plain" || got.Suggested[0].Tier != plugins.TierOfficial ||
		got.Suggested[0].Index != plugins.BundledIndex {
		t.Fatalf("suggested %+v", got.Suggested)
	}
	in := plugins.Installed{Entry: plain, Tier: plugins.TierOfficial, Kind: plugins.KindIndex, Source: plugins.BundledIndex}
	if err := installsOf(f).Put(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if got := decode[suggestions](t, f.do(t, http.MethodGet, "/api/v1/plugins", "", cookie)); len(got.Suggested) != 0 {
		t.Fatalf("an installed plugin suggested: %+v", got.Suggested)
	}
}

// An official plugin of the release's plugins archive, on a hub without
// the archive: listed as not available offline, not suggested, and its
// install refused with the reason; once the archive is in the hub's
// plugins dir, available and suggested, with no restart.
func TestArchivedPluginUnavailable(t *testing.T) {
	mod := []byte("\x00asm\x01\x00\x00\x00archived")
	s := sha256.Sum256(mod)
	e := plugins.IndexEntry{
		Name: "zz-archived", Version: "1.0.0", Runtime: plugins.RuntimeWasm, URL: "zz-archived.wasm",
		SHA256: hex.EncodeToString(s[:]), Capabilities: []string{plugins.CapDiscover},
	}
	idx, err := json.Marshal(plugins.Index{
		Format: plugins.IndexFormat, Serial: 1, Tier: plugins.TierOfficial, Plugins: []plugins.IndexEntry{e},
		IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b := plugins.NewBundle(fstest.MapFS{plugins.BundleIndexFile: {Data: idx}, plugins.BundleReleaseFile: {Data: []byte("1.0.0\n")}}, dir)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withBundle(b, &noNetwork{}, t.TempDir()))
	f.api.argon = testArgon
	cookie := registrySession(t, f)

	available := func() RegistryEntryJSON {
		t.Helper()
		reg := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
		for _, a := range reg.Available {
			if a.Name == e.Name {
				return a
			}
		}
		t.Fatalf("%s not listed: %+v", e.Name, reg.Available)
		return RegistryEntryJSON{}
	}
	if a := available(); !strings.Contains(a.Unavailable, "not available offline") || !strings.Contains(a.Unavailable, plugins.ArchiveName("1.0.0")) {
		t.Fatalf("unavailable = %q", a.Unavailable)
	}
	if got := decode[suggestions](t, f.do(t, http.MethodGet, "/api/v1/plugins", "", cookie)); len(got.Suggested) != 0 {
		t.Fatalf("a plugin not available suggested: %+v", got.Suggested)
	}
	digest := plugins.ChangeDigest(e, plugins.TierOfficial, plugins.KindIndex, plugins.BundledIndex, "", "")
	body := fmt.Sprintf(`{"name":%q,"version":%q,"sha256":%q,"digest":%q,"index":"bundled"}`, e.Name, e.Version, e.SHA256, digest)
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, cookie)
	if resp.StatusCode == http.StatusCreated || !bytes.Contains(resp.body, []byte("not available offline")) {
		t.Fatalf("install without the archive = %d %s", resp.StatusCode, resp.body)
	}

	var archive bytes.Buffer
	if err := plugins.WriteArchive(&archive, "1.0.0", map[string][]byte{e.URL: mod}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.ArchiveName("1.0.0")), archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if a := available(); a.Unavailable != "" {
		t.Fatalf("with the archive, unavailable = %q", a.Unavailable)
	}
	if got := decode[suggestions](t, f.do(t, http.MethodGet, "/api/v1/plugins", "", cookie)); len(got.Suggested) != 1 {
		t.Fatalf("with the archive, suggested %+v", got.Suggested)
	}
}
