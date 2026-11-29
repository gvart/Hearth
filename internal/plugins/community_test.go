// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func communityEntry(name, sha string) string {
	return fmt.Sprintf("name: %s\nrepo: github.com/acme/lamp\nrepo_id: 4242\ntag: v1.0.0\nsha256: %s\nmaintainer: acme\n", name, sha)
}

// writeCommunityDir makes a plugins-index/ of files.
func writeCommunityDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := tempDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestCommunityIndexBadEntryFails: the check a pull request to
// plugins-index/ runs refuses every kind of bad entry, so the PR fails CI.
func TestCommunityIndexBadEntryFails(t *testing.T) {
	good := sum([]byte("m"))
	ok := communityEntry("lamp", good)
	if d, err := CheckCommunityDir(writeCommunityDir(t, map[string]string{"plugins/lamp.yaml": ok, "revoked.yaml": ""})); err != nil || len(d.Entries) != 1 {
		t.Fatalf("good dir: %+v %v", d, err)
	}
	for name, tt := range map[string]struct {
		files map[string]string
		want  string
	}{
		"file named otherwise":  {map[string]string{"plugins/fan.yaml": ok}, "plugins/lamp.yaml"},
		"official name":         {map[string]string{"plugins/proxmox.yaml": communityEntry("proxmox", good)}, "reserved"},
		"official name, case":   {map[string]string{"plugins/Talos.yaml": communityEntry("Talos", good)}, "reserved"},
		"no sha256":             {map[string]string{"plugins/lamp.yaml": communityEntry("lamp", "")}, "sha256"},
		"short sha256":          {map[string]string{"plugins/lamp.yaml": communityEntry("lamp", "abc")}, "sha256"},
		"no repo id":            {map[string]string{"plugins/lamp.yaml": strings.Replace(ok, "repo_id: 4242\n", "", 1)}, "repo_id"},
		"repo off github":       {map[string]string{"plugins/lamp.yaml": strings.Replace(ok, "github.com/acme/lamp", "gitlab.com/acme/lamp", 1)}, "repo"},
		"repo with a tag":       {map[string]string{"plugins/lamp.yaml": strings.Replace(ok, "github.com/acme/lamp", "github.com/acme/lamp@v1", 1)}, "repo"},
		"no tag":                {map[string]string{"plugins/lamp.yaml": strings.Replace(ok, "tag: v1.0.0\n", "", 1)}, "tag"},
		"no maintainer":         {map[string]string{"plugins/lamp.yaml": strings.Replace(ok, "maintainer: acme\n", "", 1)}, "maintainer"},
		"unknown field":         {map[string]string{"plugins/lamp.yaml": ok + "url: https://evil.example/x.wasm\n"}, "not found"},
		"not yaml":              {map[string]string{"plugins/lamp.yaml": "{"}, "yaml"},
		"other file":            {map[string]string{"plugins/lamp.json": "{}"}, "only <name>.yaml"},
		"revocation no reason":  {map[string]string{"revoked.yaml": "- sha256: " + good + "\n"}, "reason"},
		"revocation no target":  {map[string]string{"revoked.yaml": "- name: lamp\n  reason: bad\n"}, "revoked"},
		"revocation bad field":  {map[string]string{"revoked.yaml": "- sha: x\n  reason: bad\n"}, "not found"},
		"revocations not alist": {map[string]string{"revoked.yaml": "sha256: x\n"}, "revoked.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CheckCommunityDir(writeCommunityDir(t, tt.files))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err %v, want %q", err, tt.want)
			}
		})
	}
}

// TestCommunityIndexInRepo checks plugins-index/ as CI does, offline.
func TestCommunityIndexInRepo(t *testing.T) {
	if _, err := CheckCommunityDir(filepath.Join("..", "..", "plugins-index")); err != nil {
		t.Fatal(err)
	}
}

// TestBuildCommunityIndex builds the index from the releases the entries
// name, and refuses one whose module or repo is not the one pinned.
func TestBuildCommunityIndex(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	g := newFakeGitHub(t, "acme/lamp", 4242)
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": module})
	d, err := CheckCommunityDir(writeCommunityDir(t, map[string]string{
		"plugins/lamp.yaml": communityEntry("lamp", sum(module)) + "description: A lamp\n",
		"revoked.yaml":      "- name: lamp\n  versions: [0.9.0]\n  reason: leaks the token\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	idx, err := BuildCommunityIndex(ctx, g.client(), d, 7, now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Tier != TierCommunity || idx.Serial != 7 || len(idx.Plugins) != 1 || len(idx.Revoked) != 1 {
		t.Fatalf("index %+v", idx)
	}
	if e := idx.Plugins[0]; e.RepoID != 4242 || e.Author != "acme" || e.Description != "A lamp" || e.SHA256 != sum(module) {
		t.Fatalf("entry %+v", e)
	}
	// Signed, it reads as the community tier.
	pub, priv := newIndexKey(t)
	idx.Format = IndexFormat
	src := writeIndex(t, tempDir(t), priv, idx)
	r := &Registry{Name: TierCommunity, Tier: TierCommunity, Source: src, Keys: []ed25519.PublicKey{pub}}
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("built index does not read: %v", err)
	}

	// The tag now holds another module: the build fails.
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": append(module, 0)})
	if _, err := BuildCommunityIndex(ctx, g.client(), d, 8, now, time.Hour); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("swapped module: %v", err)
	}
	// The repo is another one by now.
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("lamp", "1.0.0"), "lamp.wasm": module})
	g.mu.Lock()
	g.id = 1
	g.mu.Unlock()
	if _, err := BuildCommunityIndex(ctx, g.client(), d, 8, now, time.Hour); !errors.Is(err, ErrRepoChanged) {
		t.Fatalf("other repo: %v", err)
	}
	// The release's manifest names another plugin.
	g.mu.Lock()
	g.id = 4242
	g.mu.Unlock()
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: repoManifest("fan", "1.0.0"), "fan.wasm": module})
	if _, err := BuildCommunityIndex(ctx, g.client(), d, 8, now, time.Hour); err == nil || !strings.Contains(err.Error(), "names plugin fan") {
		t.Fatalf("other plugin: %v", err)
	}
}
