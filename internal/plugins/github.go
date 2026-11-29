// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

// Repo-URL installs (plugin-ecosystem.md §2): `hearth plugin install
// github.com/owner/repo[@tag]`, or Add from URL in the web UI. The hub asks
// the GitHub API for the release, takes its asset hearth-plugin.yaml (the
// manifest: in P1, today's protocol 1 manifest with runtime wasm) and the
// module the manifest's command names, downloads both and shows the review:
// tier Custom, the repo and its numeric id, the tag and the SHA-256. On
// confirm it pins all three. An update looks the repo up by its id: a
// rename or a transfer stops updates until the admin installs it again, and
// a release whose tag now holds another module is refused.

// RepoManifestAsset is the release asset that holds a plugin's manifest.
const RepoManifestAsset = "hearth-plugin.yaml"

// DefaultGitHubAPI is the GitHub API the hub asks.
const DefaultGitHubAPI = "https://api.github.com"

// Errors of repo installs.
var (
	// ErrRepoChanged is a repo whose numeric id or name is not the one
	// pinned: renamed, transferred, or taken over.
	ErrRepoChanged = errors.New("the GitHub repo is not the one installed from")
	// ErrNotPlugin is a release without a manifest asset, or whose module
	// is missing or not WASM.
	ErrNotPlugin = errors.New("the release is not a Hearth WASM plugin")
)

// repoRefRE is github.com/owner/repo[@tag], strictly.
var repoRefRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^github\.com/([A-Za-z0-9](?:[A-Za-z0-9-]{0,38}))/([A-Za-z0-9._-]{1,100})(?:@([A-Za-z0-9._+-]{1,128}))?$`)
})

// RepoRef names a GitHub repo and, optionally, a release tag.
type RepoRef struct {
	Owner, Name, Tag string
}

// Repo is github.com/owner/name.
func (r RepoRef) Repo() string { return "github.com/" + r.Owner + "/" + r.Name }

// IsRepoRef reports whether s looks like a repo URL rather than a plugin
// name.
func IsRepoRef(s string) bool {
	return strings.HasPrefix(s, "github.com/") || strings.HasPrefix(s, "https://github.com/")
}

// ParseRepoRef parses github.com/owner/repo[@tag]; https:// in front is
// allowed.
func ParseRepoRef(s string) (RepoRef, error) {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "https://"), "/")
	m := repoRefRE().FindStringSubmatch(s)
	if m == nil || m[2] == "." || m[2] == ".." || strings.HasSuffix(m[2], ".git") {
		return RepoRef{}, fmt.Errorf("%q: want github.com/owner/repo, or github.com/owner/repo@tag", s)
	}
	return RepoRef{Owner: m[1], Name: m[2], Tag: m[3]}, nil
}

// GitHub reads releases from the GitHub API.
type GitHub struct {
	// API is the API's base URL; default DefaultGitHubAPI.
	API string
	// Client makes the requests; default one that times out.
	Client *http.Client
	// Token, if set, authenticates the API requests (not the downloads):
	// CI's, for its rate limit. Never logged.
	Token string
}

// RepoRelease is a plugin a GitHub release offers.
type RepoRelease struct {
	// Repo is github.com/owner/name as GitHub names it now, RepoID its id.
	Repo   string
	RepoID int64
	Tag    string
	// Entry is what the plugin runs with: its manifest, and its module's
	// location (URL) and SHA-256.
	Entry IndexEntry
	// Module is the module's bytes, checked against Entry.SHA256.
	Module []byte
}

func (g *GitHub) api() string {
	if g == nil || g.API == "" {
		return DefaultGitHubAPI
	}
	return strings.TrimSuffix(g.API, "/")
}

func (g *GitHub) client() *http.Client {
	if g != nil && g.Client != nil {
		return g.Client
	}
	return (&Registry{}).client()
}

// get reads the JSON at the API path p into v.
func (g *GitHub) get(ctx context.Context, p string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.api()+p, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if g != nil && g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	resp, err := g.client().Do(req)
	if err != nil {
		return fmt.Errorf("GitHub API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub API %s: %s", p, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxIndex)).Decode(v)
}

type ghRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// RepoByID is the repo of id, github.com/owner/name as GitHub names it now.
func (g *GitHub) RepoByID(ctx context.Context, id int64) (string, error) {
	var r ghRepo
	if err := g.get(ctx, "/repositories/"+strconv.FormatInt(id, 10), &r); err != nil {
		return "", err
	}
	if r.ID != id {
		return "", fmt.Errorf("GitHub API: repo %d answered as %d: %w", id, r.ID, ErrRepoChanged)
	}
	return "github.com/" + r.FullName, nil
}

// Resolve reads the release ref names (the latest one if it names no
// tag), its manifest and its module.
func (g *GitHub) Resolve(ctx context.Context, ref RepoRef) (RepoRelease, error) {
	var repo ghRepo
	if err := g.get(ctx, "/repos/"+url.PathEscape(ref.Owner)+"/"+url.PathEscape(ref.Name), &repo); err != nil {
		return RepoRelease{}, err
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.FullName, ref.Owner+"/"+ref.Name) {
		// GitHub answers a renamed repo under its new name: install that.
		return RepoRelease{}, fmt.Errorf("%s is now github.com/%s: %w", ref.Repo(), repo.FullName, ErrRepoChanged)
	}
	rp := "/repos/" + url.PathEscape(ref.Owner) + "/" + url.PathEscape(ref.Name) + "/releases/latest"
	if ref.Tag != "" {
		rp = "/repos/" + url.PathEscape(ref.Owner) + "/" + url.PathEscape(ref.Name) + "/releases/tags/" + url.PathEscape(ref.Tag)
	}
	var rel ghRelease
	if err := g.get(ctx, rp, &rel); err != nil {
		return RepoRelease{}, err
	}
	if ref.Tag != "" && rel.TagName != ref.Tag {
		return RepoRelease{}, fmt.Errorf("GitHub API: asked for release %s, got %s", ref.Tag, rel.TagName)
	}
	asset := func(name string) (string, error) {
		i := slices.IndexFunc(rel.Assets, func(a ghAsset) bool { return a.Name == name })
		if i < 0 {
			return "", fmt.Errorf("release %s of %s has no asset %s: %w", rel.TagName, ref.Repo(), name, ErrNotPlugin)
		}
		u := rel.Assets[i].URL
		if err := g.checkAssetURL(u); err != nil {
			return "", err
		}
		return u, nil
	}
	mu, err := asset(RepoManifestAsset)
	if err != nil {
		return RepoRelease{}, err
	}
	r := &Registry{Client: g.client()}
	mb, err := r.read(ctx, mu, maxManifest)
	if err != nil {
		return RepoRelease{}, fmt.Errorf("read %s of %s %s: %w", RepoManifestAsset, ref.Repo(), rel.TagName, err)
	}
	m, err := ParseHubManifest(mb)
	if err != nil {
		return RepoRelease{}, fmt.Errorf("%s %s: %w", ref.Repo(), rel.TagName, err)
	}
	modURL, err := asset(path.Base(m.Command))
	if err != nil {
		return RepoRelease{}, err
	}
	module, err := r.read(ctx, modURL, MaxProgramSize)
	if err != nil {
		return RepoRelease{}, fmt.Errorf("download the module of %s %s: %w", ref.Repo(), rel.TagName, err)
	}
	if !bytes.HasPrefix(module, []byte("\x00asm")) {
		return RepoRelease{}, fmt.Errorf("%s %s: %s is not a WebAssembly module: %w", ref.Repo(), rel.TagName, path.Base(m.Command), ErrNotPlugin)
	}
	e := IndexEntry{
		Name: m.Name, Version: m.Version, Runtime: RuntimeWasm, URL: modURL, SHA256: sha256Hex(module),
		Homepage: "https://" + ref.Repo(), Repo: "github.com/" + repo.FullName, RepoID: repo.ID,
		Memory: m.Memory, Args: m.Args, Capabilities: m.Capabilities, Commands: m.Commands, Host: m.Host,
	}
	if err := e.Validate(); err != nil {
		return RepoRelease{}, err
	}
	return RepoRelease{Repo: e.Repo, RepoID: repo.ID, Tag: rel.TagName, Entry: e, Module: module}, nil
}

// checkAssetURL allows a release asset only from GitHub, or from the API's
// own host (a test, or GitHub Enterprise).
func (g *GitHub) checkAssetURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return fmt.Errorf("release asset URL %q: %w", s, ErrNotPlugin)
	}
	api, _ := url.Parse(g.api())
	if api != nil && u.Scheme == api.Scheme && u.Host == api.Host {
		return nil
	}
	if u.Scheme == "https" && u.Host == "github.com" {
		return nil
	}
	return fmt.Errorf("release asset URL %s is not on github.com: %w", redact(s), ErrNotPlugin)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// ParseHubManifest parses a hub plugin's manifest published with a release:
// protocol 1, runtime wasm, no env (it would be stored and shown).
func ParseHubManifest(b []byte) (Manifest, error) {
	if len(b) > maxManifest {
		return Manifest{}, fmt.Errorf("plugin manifest: larger than %d bytes", maxManifest)
	}
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("plugin manifest: %w", err)
	}
	if m.Runtime != RuntimeWasm {
		return Manifest{}, fmt.Errorf("plugin manifest: runtime %q: a plugin from a repo or an index is WASM only: %w", m.Runtime, ErrNotPlugin)
	}
	if len(m.Env) > 0 {
		return Manifest{}, errors.New("plugin manifest: env is not allowed: it would be stored and shown on every hub")
	}
	if c := m.Command; c == "" || path.Base(c) != strings.TrimPrefix(c, "./") || !strings.HasSuffix(c, ".wasm") {
		return Manifest{}, fmt.Errorf("plugin manifest: command %q: name the module, a .wasm asset of the same release: %w", c, ErrNotPlugin)
	}
	m.SHA256 = "" // the hub pins what it downloads
	if err := m.Validate(); err != nil {
		return Manifest{}, fmt.Errorf("plugin manifest: %w", err)
	}
	return m, nil
}
