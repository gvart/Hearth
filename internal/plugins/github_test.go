// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// fakeGitHub serves a repo's API and its release assets.
type fakeGitHub struct {
	mu       sync.Mutex
	id       int64
	fullName string
	// releases are the assets of each tag, by name; latest the latest tag.
	releases map[string]map[string][]byte
	latest   string
	srv      *httptest.Server
}

func newFakeGitHub(t *testing.T, fullName string, id int64) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{id: id, fullName: fullName, releases: map[string]map[string][]byte{}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) client() *GitHub { return &GitHub{API: g.srv.URL} }

func (g *fakeGitHub) release(tag string, assets map[string][]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.releases[tag], g.latest = assets, tag
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := map[string]any{"id": g.id, "full_name": g.fullName}
	rel := func(tag string) {
		assets, ok := g.releases[tag]
		if !ok {
			http.NotFound(w, r)
			return
		}
		var list []map[string]string
		for name := range assets {
			list = append(list, map[string]string{"name": name, "browser_download_url": g.srv.URL + "/dl/" + tag + "/" + name})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": list})
	}
	p := r.URL.Path
	switch {
	case p == "/repos/"+g.fullName:
		_ = json.NewEncoder(w).Encode(repo)
	case p == fmt.Sprintf("/repositories/%d", g.id):
		_ = json.NewEncoder(w).Encode(repo)
	case p == "/repos/"+g.fullName+"/releases/latest":
		rel(g.latest)
	case strings.HasPrefix(p, "/repos/"+g.fullName+"/releases/tags/"):
		rel(strings.TrimPrefix(p, "/repos/"+g.fullName+"/releases/tags/"))
	case strings.HasPrefix(p, "/dl/"):
		parts := strings.SplitN(strings.TrimPrefix(p, "/dl/"), "/", 2)
		b, ok := g.releases[parts[0]][parts[1]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	default:
		http.NotFound(w, r)
	}
}

func repoManifest(name, version string) []byte {
	return []byte(fmt.Sprintf(`protocol: 1
name: %s
version: %s
runtime: wasm
command: ./%s.wasm
capabilities: [discover, state, command]
commands:
  - {name: echo, class: read}
`, name, version, name))
}

func TestParseRepoRef(t *testing.T) {
	for _, tt := range []struct {
		in, repo, tag string
	}{
		{"github.com/acme/lamp", "github.com/acme/lamp", ""},
		{"github.com/acme/lamp@v1.2.0", "github.com/acme/lamp", "v1.2.0"},
		{"https://github.com/acme/lamp", "github.com/acme/lamp", ""},
		{"github.com/acme/lamp/", "github.com/acme/lamp", ""},
		{"gitlab.com/acme/lamp", "", ""},
		{"github.com/acme", "", ""},
		{"github.com/acme/lamp/tree/main", "", ""},
		{"github.com/../lamp", "", ""},
		{"github.com/acme/..", "", ""},
		{"github.com/acme/lamp.git", "", ""},
		{"github.com/acme/lamp@v1 2", "", ""},
		{"github.com/-acme/lamp", "", ""},
	} {
		r, err := ParseRepoRef(tt.in)
		if tt.repo == "" {
			if err == nil {
				t.Errorf("%q parsed as %+v", tt.in, r)
			}
			continue
		}
		if err != nil || r.Repo() != tt.repo || r.Tag != tt.tag {
			t.Errorf("%q = %+v, %v", tt.in, r, err)
		}
	}
}

// TestRepoInstallPinsRepoIDAndSHA: a repo install pins the repo's id, the
// tag and the module's SHA-256; a release whose tag now holds another
// module, a repo id that changed, or a renamed repo, are refused.
func TestRepoInstallPinsRepoIDAndSHA(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	module := guestModule(t)
	g := newFakeGitHub(t, "acme/lamp", 4242)
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": module})
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, GitHub: g.client()}

	ref, _ := ParseRepoRef("github.com/acme/lamp")
	c, err := p.Repo(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if c.Tier != TierCustom || c.Kind != KindRepo || c.Source != "github.com/acme/lamp" || c.Tag != "v1.0.0" ||
		c.Entry.RepoID != 4242 || c.Entry.SHA256 != sum(module) || c.Action != policy.PluginRegistryInstall {
		t.Fatalf("change %+v", c)
	}
	if d := c.Request().Detail; d["repo_id"] != int64(4242) || d["tier"] != TierCustom || d["tag"] != "v1.0.0" {
		t.Fatalf("detail %v", d)
	}
	reviewed := c.Digest()

	// The tag moved to another module between review and confirm: the
	// change planned again is not the one reviewed.
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": append([]byte(nil), append(module, 0)...)})
	moved, err := p.Repo(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := moved.Confirmed("1.0.0", c.Entry.SHA256, reviewed); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("a moved tag confirmed: %v", err)
	}
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": module})
	in := putChange(t, p.Installs, c)
	if in.RepoID != 4242 || in.Tag != "v1.0.0" || in.Repo != "github.com/acme/lamp" {
		t.Fatalf("installed %+v", in)
	}

	// The asset swapped under the same tag after the install: a master
	// that downloads it refuses it, and an update is refused.
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": []byte("\x00asm evil")})
	if _, err := DownloadModule(ctx, in.ModuleURL, in.Entry.SHA256); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("a swapped asset downloaded: %v", err)
	}
	if _, err := p.Update(ctx, "lamp", "", false); !errors.Is(err, ErrModuleChanged) {
		t.Fatalf("update to a swapped asset: %v", err)
	}

	// A newer release of the same repo id is an update.
	g.release("v1.1.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.1.0"), "lamp.wasm": module})
	if u, err := p.Update(ctx, "lamp", "", false); err != nil || u.Entry.Version != "1.1.0" || u.Previous == nil {
		t.Fatalf("update: %+v, %v", u, err)
	}

	// The repo transferred or renamed: its id now names another repo.
	g.mu.Lock()
	g.fullName = "mallory/lamp"
	g.mu.Unlock()
	if _, err := p.Update(ctx, "lamp", "", false); !errors.Is(err, ErrRepoChanged) {
		t.Fatalf("update of a transferred repo: %v", err)
	}
	// The repo deleted and its name taken by a new repo, with another id:
	// the id pinned is gone, and no update comes from the newcomer.
	g.mu.Lock()
	g.fullName, g.id = "acme/lamp", 999
	g.mu.Unlock()
	if u, err := p.Update(ctx, "lamp", "", false); err == nil {
		t.Fatalf("update from a repo with another id: %+v", u)
	}
}

func TestRepoReleaseMustBeAWasmPlugin(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	module := guestModule(t)
	g := newFakeGitHub(t, "acme/lamp", 7)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, GitHub: g.client()}
	ref, _ := ParseRepoRef("github.com/acme/lamp")
	for name, assets := range map[string]map[string][]byte{
		"no manifest":   {"lamp.wasm": module},
		"no module":     {RepoManifestAsset: repoManifest("lamp", "1.0.0")},
		"not wasm":      {RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": []byte("#!/bin/sh")},
		"exec manifest": {RepoManifestAsset: []byte("protocol: 1\nname: lamp\nversion: 1.0.0\ncommand: ./lamp\n"), "lamp": module},
		"env":           {RepoManifestAsset: append(repoManifest("lamp", "1.0.0"), []byte("env: {TOKEN: x}\n")...), "lamp.wasm": module},
	} {
		g.release("v1.0.0", assets)
		if _, err := p.Repo(ctx, ref); err == nil {
			t.Errorf("%s: installed", name)
		}
	}
	// An official name is refused from a repo.
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("talos", "1.0.0"), "talos.wasm": module})
	if _, err := p.Repo(ctx, ref); !errors.Is(err, ErrReservedName) {
		t.Fatalf("custom talos: %v", err)
	}
	// An asset elsewhere than GitHub is refused.
	if err := (&GitHub{}).checkAssetURL("https://evil.example/lamp.wasm"); !errors.Is(err, ErrNotPlugin) {
		t.Fatalf("asset off GitHub: %v", err)
	}
}
