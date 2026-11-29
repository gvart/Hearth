// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

func newIndexKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// testEntry is an entry of the test guest module, as file.
func testEntry(name, version, file string, module []byte) IndexEntry {
	return IndexEntry{
		Name: name, Version: version, Description: "A test plugin", Author: "Tests", License: "Apache-2.0",
		Runtime: RuntimeWasm, URL: file, SHA256: sum(module), Memory: 32,
		Capabilities: []string{CapDiscover, CapState, CapCommand},
		Commands:     []CommandSpec{{Name: "echo", Class: policy.Read}, {Name: "http", Class: policy.Safe}},
		Host:         HostGrants{HTTP: &HTTPGrant{Allow: []string{"192.0.2.1:80"}}},
	}
}

// testIssued is when the test indexes are issued.
var testIssued = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// v2 fills in what format 2 requires of idx, if unset: format, serial 1,
// issued now-ish and expiring in 30 days, tier custom.
func v2(idx Index) Index {
	if idx.Format == 0 {
		idx.Format = IndexFormat
	}
	if idx.Serial == 0 {
		idx.Serial = 1
	}
	if idx.IssuedAt.IsZero() {
		idx.IssuedAt = time.Now().UTC().Truncate(time.Second)
	}
	if idx.Expires.IsZero() {
		idx.Expires = idx.IssuedAt.Add(30 * 24 * time.Hour)
	}
	if idx.Tier == "" {
		idx.Tier = TierCustom
	}
	return idx
}

// writeIndex writes idx, made format 2 (v2) and signed with key (unless
// nil), into dir and returns its path.
func writeIndex(t *testing.T, dir string, key ed25519.PrivateKey, idx Index) string {
	t.Helper()
	b, err := json.Marshal(v2(idx))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "index.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if key != nil {
		if err := os.WriteFile(p+IndexSigSuffix, SignIndex(key, b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// testStore is a hub store of its own.
func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(tempDir(t), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// guestModule is the test guest module's bytes.
func guestModule(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(buildWasm(t, "./testdata/wasmguest"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// testSource is a signed index of tier in a directory of its own, with the
// modules it lists, and a Planner and Sources reading it.
type testSource struct {
	t    *testing.T
	dir  string
	key  ed25519.PrivateKey
	reg  *Registry
	src  *Sources
	plan Planner
	idx  Index
}

func newTestSource(t *testing.T, st *store.Store, tier string) *testSource {
	t.Helper()
	pub, priv := newIndexKey(t)
	dir := tempDir(t)
	name := tier
	if tier == TierCustom {
		name = filepath.Join(dir, "index.json")
	}
	reg := &Registry{Name: name, Tier: tier, Source: filepath.Join(dir, "index.json"), Keys: []ed25519.PublicKey{pub}}
	src := &Sources{Builtin: []*Registry{reg}, Store: st}
	s := &testSource{t: t, dir: dir, key: priv, reg: reg, src: src, idx: Index{Tier: tier}}
	s.plan = Planner{Installs: Installs{Store: st}, Sources: src, DataDir: tempDir(t)}
	return s
}

// add lists module as version of plugin name, and publishes the index.
func (s *testSource) add(name, version string, module []byte) IndexEntry {
	s.t.Helper()
	file := name + "-" + version + ".wasm"
	if err := os.WriteFile(filepath.Join(s.dir, file), module, 0o600); err != nil { //nolint:gosec // a test names its own files
		s.t.Fatal(err)
	}
	e := testEntry(name, version, file, module)
	s.idx.Plugins = append(s.idx.Plugins, e)
	s.publish()
	return e
}

// publish writes the index again, its serial one higher.
func (s *testSource) publish() {
	s.t.Helper()
	s.idx.Serial++
	writeIndex(s.t, s.dir, s.key, s.idx)
}

// install installs version of plugin name from s, as policy allows.
func (s *testSource) install(ctx context.Context, name, version string) Installed {
	s.t.Helper()
	c, err := s.plan.Index(ctx, s.reg.ID(), name, version)
	if err != nil {
		s.t.Fatal(err)
	}
	return putChange(s.t, s.plan.Installs, c)
}

// putChange downloads c's module and writes c, as the hub does once policy
// allowed it.
func putChange(t *testing.T, ins Installs, c Change) Installed {
	t.Helper()
	if _, err := c.Module(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := c.Installed("admin/test", "", time.Now())
	if err := ins.Put(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestVerifyIndex(t *testing.T) {
	pub, priv := newIndexKey(t)
	other, otherPriv := newIndexKey(t)
	index := []byte(`{"format":2,"plugins":[]}`)
	good := SignIndex(priv, index)
	tests := []struct {
		name  string
		keys  []ed25519.PublicKey
		index []byte
		sig   []byte
		ok    bool
	}{
		{name: "good", keys: []ed25519.PublicKey{pub}, index: index, sig: good, ok: true},
		{name: "second key", keys: []ed25519.PublicKey{other, pub}, index: index, sig: good, ok: true},
		{name: "tampered index", keys: []ed25519.PublicKey{pub}, index: []byte(`{"format":2,"plugins":[ ]}`), sig: good},
		{name: "missing signature", keys: []ed25519.PublicKey{pub}, index: index, sig: nil},
		{name: "malformed signature", keys: []ed25519.PublicKey{pub}, index: index, sig: []byte("not base64!")},
		{name: "short signature", keys: []ed25519.PublicKey{pub}, index: index, sig: []byte(base64.StdEncoding.EncodeToString([]byte("short")))},
		{name: "key not trusted", keys: []ed25519.PublicKey{other}, index: index, sig: good},
		{name: "signed by another key", keys: []ed25519.PublicKey{pub}, index: index, sig: SignIndex(otherPriv, index)},
		{name: "no key", keys: nil, index: index, sig: good},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := VerifyIndex(tt.keys, tt.index, tt.sig)
			if tt.ok != (err == nil) {
				t.Fatalf("err %v, want ok %v", err, tt.ok)
			}
			if err != nil && !errors.Is(err, ErrIndexSignature) {
				t.Fatalf("err %v, want ErrIndexSignature", err)
			}
		})
	}
}

func TestFetchVerifiesBeforeParsing(t *testing.T) {
	pub, priv := newIndexKey(t)
	other, _ := newIndexKey(t)
	dir := tempDir(t)
	src := writeIndex(t, dir, priv, Index{Plugins: []IndexEntry{testEntry("p", "1.0.0", "p.wasm", []byte("m"))}})
	if idx, err := (&Registry{Source: src, Keys: []ed25519.PublicKey{pub}}).Fetch(t.Context()); err != nil || len(idx.Plugins) != 1 {
		t.Fatalf("Fetch: %v, %v", idx, err)
	}
	if _, err := (&Registry{Source: src, Keys: []ed25519.PublicKey{other}}).Fetch(t.Context()); !errors.Is(err, ErrIndexSignature) {
		t.Fatalf("untrusted key: %v", err)
	}
	// Garbage signed is refused as garbage; garbage unsigned for its signature.
	if err := os.WriteFile(src, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Registry{Source: src, Keys: []ed25519.PublicKey{pub}}).Fetch(t.Context()); !errors.Is(err, ErrIndexSignature) {
		t.Fatalf("tampered: %v", err)
	}
	if err := os.Remove(src + IndexSigSuffix); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Registry{Source: src, Keys: []ed25519.PublicKey{pub}}).Fetch(t.Context()); !errors.Is(err, ErrIndexSignature) {
		t.Fatalf("no signature: %v", err)
	}
	if _, err := (*Registry)(nil).Fetch(t.Context()); !errors.Is(err, ErrRegistryOff) {
		t.Fatalf("no registry: %v", err)
	}
}

// TestIndexTierMustMatchItsKey: a key stands for one tier. An index the
// community key signs that claims to be official, or one an admin's key
// signs that claims community, is refused.
func TestIndexTierMustMatchItsKey(t *testing.T) {
	pub, priv := newIndexKey(t)
	for _, tt := range []struct{ key, claim string }{
		{TierCommunity, TierOfficial},
		{TierCustom, TierCommunity},
		{TierCustom, TierOfficial},
		{TierOfficial, TierCommunity},
	} {
		src := writeIndex(t, tempDir(t), priv, Index{Tier: tt.claim})
		r := &Registry{Name: tt.key, Tier: tt.key, Source: src, Keys: []ed25519.PublicKey{pub}}
		if _, err := r.Fetch(t.Context()); !errors.Is(err, ErrIndexSignature) || !strings.Contains(err.Error(), "claims tier") {
			t.Errorf("%s key, index claims %s: %v", tt.key, tt.claim, err)
		}
	}
	src := writeIndex(t, tempDir(t), priv, Index{Tier: TierCommunity})
	if _, err := (&Registry{Tier: TierCommunity, Source: src, Keys: []ed25519.PublicKey{pub}}).Fetch(t.Context()); err != nil {
		t.Fatalf("matching tier: %v", err)
	}
}

func TestParseIndex(t *testing.T) {
	ok := testEntry("p", "1.0.0", "p.wasm", []byte("m"))
	with := func(f func(*IndexEntry)) IndexEntry {
		e := ok
		e.Host = HostGrants{HTTP: &HTTPGrant{Allow: slices.Clone(ok.Host.HTTP.Allow)}}
		f(&e)
		return e
	}
	marshal := func(v any) []byte { b, _ := json.Marshal(v); return b }
	idx := func(f func(*Index), entries ...IndexEntry) []byte {
		i := v2(Index{Plugins: entries})
		if f != nil {
			f(&i)
		}
		return marshal(i)
	}
	tests := []struct {
		name  string
		index []byte
		want  string
	}{
		{name: "ok", index: idx(nil, ok, with(func(e *IndexEntry) { e.Version = "1.1.0" }))},
		{name: "revocations", index: idx(func(i *Index) {
			i.Revoked = []Revocation{{SHA256: ok.SHA256, Reason: "malware"}, {Name: "p", Versions: []string{"0.9.0"}, Reason: "bug"}}
		}, ok)},
		{name: "format 1", index: idx(func(i *Index) { i.Format = 1 }), want: "format 1"},
		{name: "no serial", index: idx(func(i *Index) { i.Serial = 0 }), want: "serial"},
		{name: "no expiry", index: idx(func(i *Index) { i.Expires = time.Time{} }), want: "expires"},
		{name: "expires before issued", index: idx(func(i *Index) { i.Expires = i.IssuedAt.Add(-time.Hour) }), want: "expires"},
		{name: "bad tier", index: idx(func(i *Index) { i.Tier = "gold" }), want: "tier"},
		{name: "revocation without target", index: idx(func(i *Index) { i.Revoked = []Revocation{{Name: "p", Reason: "x"}} }), want: "revoked"},
		{name: "revocation without reason", index: idx(func(i *Index) { i.Revoked = []Revocation{{SHA256: ok.SHA256}} }), want: "reason"},
		{name: "unknown field", index: []byte(`{"format":2,"plugins":[],"extra":1}`), want: "unknown field"},
		{name: "exec", index: idx(nil, with(func(e *IndexEntry) { e.Runtime = RuntimeExec })), want: "wasm plugins only"},
		{name: "version", index: idx(nil, with(func(e *IndexEntry) { e.Version = "latest" })), want: "semantic version"},
		{name: "sha256", index: idx(nil, with(func(e *IndexEntry) { e.SHA256 = "abc" })), want: "sha256"},
		{name: "repo without id", index: idx(nil, with(func(e *IndexEntry) { e.Repo = "github.com/o/r" })), want: "repo"},
		{name: "repo with a tag", index: idx(nil, with(func(e *IndexEntry) { e.Repo, e.RepoID = "github.com/o/r@v1", 3 })), want: "repo"},
		{name: "climbing url", index: idx(nil, with(func(e *IndexEntry) { e.URL = "../x.wasm" })), want: "climb"},
		{name: "absolute url", index: idx(nil, with(func(e *IndexEntry) { e.URL = "/etc/x.wasm" })), want: "climb"},
		{name: "file url", index: idx(nil, with(func(e *IndexEntry) { e.URL = "file:///x.wasm" })), want: "url"},
		{name: "credentials", index: idx(nil, with(func(e *IndexEntry) { e.URL = "https://u:p@example.com/x.wasm" })), want: "credentials"},
		{name: "bad grant", index: idx(nil, with(func(e *IndexEntry) { e.Host.HTTP.Allow = []string{"no port here/x"} })), want: "host.http.allow"},
		{name: "bad class", index: idx(nil, with(func(e *IndexEntry) { e.Commands = []CommandSpec{{Name: "x", Class: "root"}} })), want: "class"},
		{name: "twice", index: idx(nil, ok, ok), want: "listed twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseIndex(tt.index)
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err %v, want %q", err, tt.want)
			}
		})
	}
}

func TestNewRegistry(t *testing.T) {
	pub, _ := newIndexKey(t)
	key := base64.StdEncoding.EncodeToString(pub)
	tests := []struct {
		name, source string
		keys         []string
		want         string
	}{
		{name: "file", source: "/srv/index.json", keys: []string{key}},
		{name: "https", source: "https://plugins.example.com/index.json", keys: []string{key}},
		{name: "no key", source: "https://plugins.example.com/index.json", want: "needs a key"},
		{name: "no index", keys: []string{key}, want: "location"},
		{name: "bad key", source: "/srv/index.json", keys: []string{"nope"}, want: "32-byte"},
		{name: "credentials", source: "https://u:p@example.com/index.json", keys: []string{key}, want: "credentials"}, //nolint:gosec // a test URL
		{name: "query", source: "https://example.com/index.json?t=1", keys: []string{key}, want: "query"},
		{name: "scheme", source: "ftp://example.com/index.json", keys: []string{key}, want: "https URL or a file path"},
		{name: "plain http", source: "http://plugins.example.com/index.json", keys: []string{key}, want: "plain http"},
		{name: "relative path", source: "index.json", keys: []string{key}, want: "absolute path"},
		{name: "named official", source: "official", keys: []string{key}, want: "built-in"},
		{name: "named community", source: "Community", keys: []string{key}, want: "built-in"},
		{name: "named bundled", source: "Bundled", keys: []string{key}, want: "built-in"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := NewRegistry(tt.source, tt.keys)
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("err %v, want %q", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// An index the admin adds is always custom.
			if r.TierName() != TierCustom || r.ID() != tt.source {
				t.Fatalf("registry %+v", r)
			}
		})
	}
}

func TestDownloadChecksTheModule(t *testing.T) {
	module := []byte("\x00asm module")
	e := testEntry("p", "1.0.0", "mods/p.wasm", module)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reg/mods/p.wasm":
			_, _ = w.Write(module)
		case "/reg/mods/bad.wasm":
			_, _ = w.Write([]byte("something else"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	r := &Registry{Source: srv.URL + "/reg/index.json"}
	if b, err := r.Download(t.Context(), e); err != nil || string(b) != string(module) {
		t.Fatalf("relative URL: %q, %v", b, err)
	}
	bad := e
	bad.URL = "mods/bad.wasm"
	if _, err := r.Download(t.Context(), bad); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("mismatch: %v", err)
	}
	abs := e
	abs.URL = srv.URL + "/reg/mods/p.wasm"
	if _, err := r.Download(t.Context(), abs); err != nil {
		t.Fatalf("absolute URL: %v", err)
	}
	// From a file index, relative to its directory.
	dir := tempDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "mods"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mods", "p.wasm"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	fr := &Registry{Source: filepath.Join(dir, "index.json")}
	if _, err := fr.Download(t.Context(), e); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("file mismatch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mods", "p.wasm"), module, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fr.Download(t.Context(), e); err != nil {
		t.Fatalf("file: %v", err)
	}
}

// TestSourcesRefuseALowerSerial: an index with a lower serial than the one
// the cluster read is refused (it may hide a revocation); the same or a
// higher one is read; an expired one is read with a warning.
func TestSourcesRefuseALowerSerial(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	s.idx.Serial = 4
	s.add("p", "1.0.0", []byte("m")) // serial 5
	if idx, warn, err := s.src.Fetch(ctx, s.reg); err != nil || idx.Serial != 5 || warn != "" {
		t.Fatalf("fetch: %v %q %v", idx, warn, err)
	}
	if ix, ok, _ := st.PluginIndexes().Get(ctx, s.reg.Source); !ok || ix.Serial != 5 || ix.Tier != TierCommunity {
		t.Fatalf("serial recorded: %+v %v", ix, ok)
	}
	// An old copy, served again.
	s.idx.Serial = 2
	s.publish() // serial 3
	if _, _, err := s.src.Fetch(ctx, s.reg); !errors.Is(err, ErrIndexReplay) {
		t.Fatalf("lower serial: %v", err)
	}
	// And a planned install from it is refused too.
	if _, err := s.plan.Index(ctx, TierCommunity, "p", ""); !errors.Is(err, ErrIndexReplay) {
		t.Fatalf("install from a lower serial: %v", err)
	}
	s.idx.Serial = 4
	s.publish() // serial 5 again: the same is fine
	if _, _, err := s.src.Fetch(ctx, s.reg); err != nil {
		t.Fatalf("same serial: %v", err)
	}
	// Installed while fresh, then the index expires.
	s.add("q", "1.0.0", []byte("q1")) // serial 6
	in := s.install(ctx, "q", "1.0.0")
	s.add("q", "1.1.0", []byte("q2"))
	// Expired: read, with a warning; its revocations still apply.
	s.idx.IssuedAt, s.idx.Expires = testIssued, testIssued.Add(24*time.Hour)
	s.idx.Revoked = []Revocation{{SHA256: s.idx.Plugins[len(s.idx.Plugins)-1].SHA256, Reason: "bad"}}
	s.publish()
	idx, warn, err := s.src.Fetch(ctx, s.reg)
	if err != nil || idx.Serial != 8 || !strings.Contains(warn, "expired") {
		t.Fatalf("expired: %v %q %v", idx, warn, err)
	}
	if _, ok := idx.revokes("q", "1.1.0", s.idx.Revoked[0].SHA256, true); !ok {
		t.Fatal("an expired index's revocation is not read")
	}
	// But nothing new installs or updates from it; what is installed stays.
	if _, err := s.plan.Index(ctx, TierCommunity, "p", ""); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("install from an expired index: %v", err)
	}
	if _, err := s.plan.Index(ctx, "", "p", ""); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("install from the first index, expired: %v", err)
	}
	if _, err := s.plan.Update(ctx, "q", "", false); !errors.Is(err, ErrIndexExpired) {
		t.Fatalf("update from an expired index: %v", err)
	}
	if got, ok, _ := s.plan.Installs.Get(ctx, "q"); !ok || got.Entry.SHA256 != in.Entry.SHA256 {
		t.Fatalf("installed q = %+v %v", got, ok)
	}
	// Its row removed (the index's tombstone), the serial it reached still
	// holds: an older copy is refused.
	if err := st.PluginIndexes().Remove(ctx, s.reg.Source); err != nil {
		t.Fatal(err)
	}
	s.idx.Serial = 2
	s.publish() // serial 3
	if _, _, err := s.src.Fetch(ctx, s.reg); !errors.Is(err, ErrIndexReplay) {
		t.Fatalf("lower serial after the index was removed: %v", err)
	}
}

func TestPlans(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	m1, m2, m0 := []byte("one"), []byte("two"), []byte("zero")
	s.add("p", "0.9.0", m0)
	s.add("p", "1.2.0", m2)
	s.add("p", "1.0.0", m1)
	if _, err := s.plan.Update(ctx, "p", "", false); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("update of nothing: %v", err)
	}
	c, err := s.plan.Index(ctx, "", "p", "1.0.0")
	if err != nil || c.Entry.Version != "1.0.0" || c.Action != policy.PluginRegistryInstall || c.Tier != TierCommunity ||
		c.Kind != KindIndex || c.Source != TierCommunity || !filepath.IsAbs(c.ModuleURL) {
		t.Fatalf("install: %+v, %v", c, err)
	}
	if _, err := s.plan.Index(ctx, "", "p", "3.0.0"); !errors.Is(err, ErrNotInIndex) {
		t.Fatalf("missing version: %v", err)
	}
	if _, err := s.plan.Index(ctx, "nope", "p", ""); !errors.Is(err, ErrRegistryOff) {
		t.Fatalf("unknown index: %v", err)
	}
	putChange(t, s.plan.Installs, c)
	if _, err := s.plan.Index(ctx, "", "p", ""); !errors.Is(err, ErrInstalled) {
		t.Fatalf("install twice: %v", err)
	}
	list, err := s.plan.Installs.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx, _, _ := s.src.Fetch(ctx, s.reg)
	if got := Updates(idx, TierCommunity, list); len(got) != 1 || got[0].Available != "1.2.0" {
		t.Fatalf("updates %+v", got)
	}
	if got := Updates(idx, "other", list); len(got) != 0 {
		t.Fatalf("updates from another index %+v", got)
	}
	c, err = s.plan.Update(ctx, "p", "", false)
	if err != nil || c.Entry.Version != "1.2.0" || c.Previous.Entry.Version != "1.0.0" || c.Action != policy.PluginRegistryUpdate {
		t.Fatalf("update: %+v, %v", c, err)
	}
	if _, err := s.plan.Update(ctx, "p", "0.9.0", false); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("downgrade: %v", err)
	}
	if c, err := s.plan.Update(ctx, "p", "0.9.0", true); err != nil || c.Entry.Version != "0.9.0" || !c.Downgrade() {
		t.Fatalf("explicit downgrade: %+v, %v", c, err)
	}
	if _, err := s.plan.Update(ctx, "p", "1.0.0", false); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("same version: %v", err)
	}
	// The same version with another module: only a changed index offers it.
	s.idx.Plugins[2].SHA256 = sum([]byte("other"))
	s.publish()
	if _, err := s.plan.Update(ctx, "p", "1.0.0", false); !errors.Is(err, ErrModuleChanged) {
		t.Fatalf("same version, other module: %v", err)
	}
}

func TestChangeConfirmedAndRequest(t *testing.T) {
	e := testEntry("p", "1.0.0", "p.wasm", []byte("m"))
	c := Change{Action: policy.PluginRegistryInstall, Entry: e, Tier: TierCommunity, Kind: KindIndex, Source: TierCommunity}
	if err := c.Confirmed("1.0.0", e.SHA256, c.Digest()); err != nil {
		t.Fatal(err)
	}
	if err := c.Confirmed("", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Confirmed("1.0.1", e.SHA256, ""); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("other version: %v", err)
	}
	if err := c.Confirmed("1.0.0", sum([]byte("x")), ""); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("other module: %v", err)
	}
	// The same module with wider grants is another entry.
	wider := c
	wider.Entry.Host = HostGrants{HTTP: &HTTPGrant{Allow: []string{"192.0.2.1:80", "203.0.113.5:443"}}}
	if err := wider.Confirmed("1.0.0", e.SHA256, c.Digest()); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("wider grants: %v", err)
	}
	// So is the same entry from another tier or source: what was reviewed
	// says where it came from.
	moved := c
	moved.Tier, moved.Source = TierCustom, "https://evil.example/index.json"
	if err := moved.Confirmed("1.0.0", e.SHA256, c.Digest()); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("another source: %v", err)
	}
	req := c.Request()
	if req.Action != policy.PluginRegistryInstall || req.Target != "p" {
		t.Fatalf("request %+v", req)
	}
	if got := req.Detail["http_allow"].([]string); !slices.Equal(got, []string{"192.0.2.1:80"}) {
		t.Fatalf("http_allow %v", got)
	}
	if got := req.Detail["commands"].([]string); !slices.Equal(got, []string{"echo:read", "http:safe"}) {
		t.Fatalf("commands %v", got)
	}
	if req.Detail["sha256"] != e.SHA256 || req.Detail["source"] != c.Source || req.Detail["memory"] != 32 ||
		req.Detail["tier"] != TierCommunity || req.Detail["kind"] != KindIndex {
		t.Fatalf("detail %v", req.Detail)
	}
}

// TestOfficialNamesAreReserved: a community or custom plugin may not take a
// name an official plugin has, the reserved ones or those the official
// index lists, whatever its case.
func TestOfficialNamesAreReserved(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	for _, tier := range []string{TierCommunity, TierCustom} {
		s := newTestSource(t, st, tier)
		s.add("Proxmox", "1.0.0", []byte("m"))
		if _, err := s.plan.Index(ctx, s.reg.ID(), "Proxmox", ""); !errors.Is(err, ErrReservedName) {
			t.Errorf("%s plugin named Proxmox: %v", tier, err)
		}
	}
	// The official index may use them, and the names it lists are reserved
	// once it has been read.
	off := newTestSource(t, st, TierOfficial)
	off.add("proxmox", "1.0.0", []byte("m"))
	off.add("zigbee", "1.0.0", []byte("z"))
	if _, err := off.plan.Index(ctx, TierOfficial, "proxmox", ""); err != nil {
		t.Fatalf("official proxmox: %v", err)
	}
	com := newTestSource(t, testStore(t), TierCommunity) // a store that has not seen it
	com.src.Builtin = append(com.src.Builtin, off.reg)
	com.add("zigbee", "1.0.0", []byte("y"))
	if _, err := com.plan.Index(ctx, TierCommunity, "zigbee", ""); err != nil {
		t.Fatalf("before the official index is read: %v", err)
	}
	if _, _, err := com.src.Fetch(ctx, off.reg); err != nil {
		t.Fatal(err)
	}
	if _, err := com.plan.Index(ctx, TierCommunity, "zigbee", ""); !errors.Is(err, ErrReservedName) {
		t.Fatalf("community zigbee once official lists it: %v", err)
	}
	// So on every hub of the cluster, and after a restart: the names are in
	// the store, so a hub that never read the official index refuses them
	// too, for a repo and a drop-in as well.
	fresh := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: tempDir(t)}
	if err := fresh.Sources.CheckName(ctx, TierCustom, "Zigbee"); !errors.Is(err, ErrReservedName) {
		t.Fatalf("custom zigbee on a hub that never read the official index: %v", err)
	}
	writeDropIn(t, fresh.DataDir, "zigbee", []byte("\x00asm\x01\x00\x00\x00"))
	if _, err := fresh.DropIn(ctx, "zigbee"); !errors.Is(err, ErrReservedName) {
		t.Fatalf("drop-in zigbee on a hub that never read the official index: %v", err)
	}

	if err := CheckName(TierCustom, "kubernetes", nil); !errors.Is(err, ErrReservedName) {
		t.Fatalf("custom kubernetes: %v", err)
	}
}

// TestInstalledPluginsRun installs, updates and removes a plugin, and checks
// that a master's sync runs what is installed, and nothing more; and that a
// member that is not a master runs none.
func TestInstalledPluginsRun(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	mgr, audit := startManager(t, policy.Config{}, helperManifest(t, "static", "ok"))
	master := true
	cache := NewModuleCache(tempDir(t))
	sync := &RegistrySync{Installs: s.plan.Installs, Cache: cache, Manager: mgr, Master: func() bool { return master }}

	s.add("guest", "1.0.0", module)
	s.install(ctx, "guest", "1.0.0")
	sync.Sync(ctx)
	waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
	if errs := sync.Errors(); len(errs) != 0 {
		t.Fatalf("errors %v", errs)
	}
	// Its grants are the entry's, and nothing else.
	if r, err := run(t, mgr, "guest", "echo", nil); err != nil || r.Output == "" {
		t.Fatalf("echo: %+v, %v", r, err)
	}
	if _, err := run(t, mgr, "guest", "files", nil); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("undeclared command: %v", err)
	}
	starts := audit.find(string(policy.PluginStart), "allow")
	if len(starts) < 2 || !strings.Contains(string(starts[len(starts)-1].Detail), `"tier":"community"`) {
		t.Fatalf("plugin.start not audited with its tier: %+v", starts)
	}

	s.add("guest", "1.1.0", module)
	c, err := s.plan.Update(ctx, "guest", "", false)
	if err != nil {
		t.Fatal(err)
	}
	putChange(t, s.plan.Installs, c)
	sync.Sync(ctx)
	waitFor(t, "guest 1.1.0 running", func() bool {
		s := status(mgr, "guest")
		return s.State == StateRunning && s.Version == "1.1.0"
	})
	if n := len(mgr.Plugins()); n != 2 {
		t.Fatalf("%d plugins, want 2", n)
	}

	// A storage-only member runs none; a master again runs it again.
	master = false
	sync.Sync(ctx)
	waitFor(t, "guest stopped off a master", func() bool { return status(mgr, "guest").Name == "" })
	master = true
	sync.Sync(ctx)
	waitFor(t, "guest back on a master", func() bool { return status(mgr, "guest").State == StateRunning })

	// The same name as a configured plugin is not run.
	clash := s.idx.Plugins[0]
	clash.Name = "static"
	if errs := mgr.Reconcile([]Manifest{clash.Manifest(cache.Dir)}); errs["static"] == nil {
		t.Fatal("a registry plugin replaced a configured one")
	}

	if err := s.plan.Installs.Remove(ctx, "guest"); err != nil {
		t.Fatal(err)
	}
	if err := s.plan.Installs.Remove(ctx, "guest"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("remove twice: %v", err)
	}
	sync.Sync(ctx)
	if s := status(mgr, "guest"); s.Name != "" {
		t.Fatalf("removed plugin still listed: %+v", s)
	}
	if status(mgr, "static").Name == "" {
		t.Fatal("the configured plugin went too")
	}
	if _, err := os.Stat(filepath.Join(cache.Dir, "guest")); !os.IsNotExist(err) {
		t.Fatalf("files left: %v", err)
	}
}

// fakeHolder serves modules as the master that installed them would.
type fakeHolder struct{ modules map[string][]byte }

func (f fakeHolder) FetchModule(_ context.Context, sum, holder string) ([]byte, error) {
	if holder != "hub-a" {
		return nil, errors.New("not a live master")
	}
	b, ok := f.modules[sum]
	if !ok {
		return nil, errors.New("not here")
	}
	return b, nil
}

// TestModulesComeFromTheHolderOrTheSource: a master that lacks a module
// gets it from the master that installed it, else from its source, and
// checks it either way.
func TestModulesComeFromTheHolderOrTheSource(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	mgr, _ := startManager(t, policy.Config{})
	e := s.add("guest", "1.0.0", module)
	c, err := s.plan.Index(ctx, TierCommunity, "guest", "")
	if err != nil {
		t.Fatal(err)
	}
	in := c.Installed("admin/test", "hub-a", time.Now())
	in.ModuleURL = "" // only the holder has it
	if err := s.plan.Installs.Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	evil := &RegistrySync{
		Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr, Now: func() time.Time { return now },
		Fetcher: fakeHolder{modules: map[string][]byte{e.SHA256: []byte("evil")}},
	}
	evil.Sync(ctx)
	if got := evil.Errors()["guest"]; !strings.Contains(got, ErrPinMismatch.Error()) {
		t.Fatalf("a holder serving other bytes: %q", got)
	}
	// It waits before it tries again.
	evil.Sync(ctx)
	if got := evil.Errors()["guest"]; !strings.Contains(got, "trying again") {
		t.Fatalf("retried at once: %q", got)
	}
	good := &RegistrySync{
		Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr,
		Fetcher: fakeHolder{modules: map[string][]byte{e.SHA256: module}},
	}
	good.Sync(ctx)
	waitFor(t, "guest from the holder", func() bool { return status(mgr, "guest").State == StateRunning })

	// From the source, with no holder.
	in.Holder, in.ModuleURL = "", c.ModuleURL
	if err := s.plan.Installs.Put(ctx, in); err != nil {
		t.Fatal(err)
	}
	fromSource := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr}
	fromSource.Sync(ctx)
	if errs := fromSource.Errors(); len(errs) != 0 {
		t.Fatalf("from the source: %v", errs)
	}
}

func TestModuleCacheFilesArePrivate(t *testing.T) {
	c := NewModuleCache(tempDir(t))
	e1 := testEntry("p", "1.0.0", "p.wasm", []byte("m"))
	if err := c.Put("p", e1.SHA256, []byte("not m")); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("other bytes cached: %v", err)
	}
	if err := c.Put("p", e1.SHA256, []byte("m")); err != nil {
		t.Fatal(err)
	}
	e2 := e1
	e2.Version, e2.SHA256 = "2.0.0", sum([]byte("n"))
	if err := c.Put("p", e2.SHA256, []byte("n")); err != nil {
		t.Fatal(err)
	}
	m, err := c.Manifest(e2)
	if err != nil || m.Version != "2.0.0" || m.SHA256 != e2.SHA256 {
		t.Fatalf("manifest %+v, %v", m, err)
	}
	c.Prune(map[string]string{"p": e2.SHA256})
	ents, err := os.ReadDir(filepath.Join(c.Dir, "p"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range ents {
		names = append(names, d.Name())
	}
	if !slices.Equal(names, []string{e2.SHA256}) {
		t.Fatalf("files %v: want only the new release", names)
	}
	for _, f := range []string{moduleFile, manifestFile} {
		fi, err := os.Stat(filepath.Join(c.Dir, "p", e2.SHA256, f))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", f, fi.Mode())
		}
	}
	c.Prune(nil)
	if _, err := os.Stat(filepath.Join(c.Dir, "p")); !os.IsNotExist(err) {
		t.Fatalf("pruned plugin left: %v", err)
	}
}
