// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

var testPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")

// validModule publishes a lamp whose module is a valid one, with docs if
// docs is not nil.
func validModule(t *testing.T, reg *testRegistry, docs *plugins.Docs) plugins.IndexEntry {
	t.Helper()
	e := reg.module("1.0.0")
	mod := []byte("\x00asm\x01\x00\x00\x00")
	if docs != nil {
		var err error
		if mod, err = plugins.PackDocs(mod, docs); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(reg.dir, e.URL), mod, 0o600); err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(mod)
	e.SHA256 = hex.EncodeToString(s[:])
	reg.publish(e)
	return e
}

// readmeEntry publishes a lamp whose module carries a README and an image.
func readmeEntry(t *testing.T, reg *testRegistry) plugins.IndexEntry {
	t.Helper()
	return validModule(t, reg, &plugins.Docs{Readme: "# Lamp\n\n![arch](docs/arch.png)\n", Images: map[string][]byte{"docs/arch.png": testPNG}})
}

// An installed plugin's README and the images of its package are served,
// decided as plugin.readme, the README audited; an image is served only
// by its package's digest, only if the package holds it, as an image that
// runs nothing; and a policy that denies reads refuses both.
func TestPluginReadme(t *testing.T) {
	reg := newTestRegistry(t)
	e := readmeEntry(t, reg)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodGet, "/api/v1/plugins/lamp/readme", "", fresh); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("README of a plugin not installed = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	f.api.registryPlugins.Sync(t.Context()) // its copy of the module
	resp := f.do(t, http.MethodGet, "/api/v1/plugins/lamp/readme", "", fresh)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readme = %d %s", resp.StatusCode, resp.body)
	}
	got := decode[PluginReadmeJSON](t, resp)
	if got.Readme != "# Lamp\n\n![arch](docs/arch.png)\n" || got.Digest != e.SHA256 || len(got.Images) != 1 || got.Images[0] != "docs/arch.png" {
		t.Fatalf("readme = %+v", got)
	}
	img := f.do(t, http.MethodGet, "/api/v1/plugins/lamp/files/"+e.SHA256+"/docs/arch.png", "", fresh)
	if img.StatusCode != http.StatusOK || string(img.body) != string(testPNG) {
		t.Fatalf("image = %d %q", img.StatusCode, img.body)
	}
	h := img.Header
	if h.Get("Content-Type") != "image/png" || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("image headers = %v", h)
	}
	for _, p := range []string{
		"/api/v1/plugins/lamp/files/" + strings.Repeat("0", 64) + "/docs/arch.png", // another release
		"/api/v1/plugins/lamp/files/" + e.SHA256 + "/docs/other.png",               // not in the package
		"/api/v1/plugins/lamp/files/" + e.SHA256 + "/README.md",                    // not an image
		"/api/v1/plugins/lamp/files/" + e.SHA256 + "/..%2fplugin.yaml",             // out of the package
		"/api/v1/plugins/lamp/files/" + e.SHA256 + "/docs%2f..%2f..%2fplugin.wasm",
		"/api/v1/plugins/other/files/" + e.SHA256 + "/docs/arch.png",
	} {
		if resp := f.do(t, http.MethodGet, p, "", fresh); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s = %d %s", p, resp.StatusCode, resp.body)
		}
	}
	// Audited once per README read (before the install, and after), not
	// once per image it shows.
	reads := auditOf(t, f, policy.PluginReadme)
	if len(reads) != 2 || reads[0].Decision != policy.Allow {
		t.Fatalf("audit = %+v", reads)
	}
	for _, e := range reads {
		if !strings.Contains(string(e.Detail), `"README.md"`) {
			t.Fatalf("an image read audited: %s", e.Detail)
		}
	}
	// Signed out: nothing.
	if resp := f.do(t, http.MethodGet, "/api/v1/plugins/lamp/readme", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out = %d", resp.StatusCode)
	}
}

// A policy that denies reads from the web UI refuses the README and its
// images; the README read audited.
func TestPluginReadmeDenied(t *testing.T) {
	reg := newTestRegistry(t)
	e := readmeEntry(t, reg)
	deny := policy.Config{Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Read: policy.ModeDeny}}}
	f := newAPIFixture(t, true, withPolicy(deny), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	for _, p := range []string{"/api/v1/plugins/lamp/readme", "/api/v1/plugins/lamp/files/" + e.SHA256 + "/docs/arch.png"} {
		if resp := f.do(t, http.MethodGet, p, "", fresh); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s = %d %s", p, resp.StatusCode, resp.body)
		}
	}
	// The README's denial is audited; an image is refused by the same decision, unaudited.
	if got := auditOf(t, f, policy.PluginReadme); len(got) != 1 || got[0].Decision != policy.Deny {
		t.Fatalf("audit = %+v", got)
	}
}

// A plugin without a README says so; one whose docs are refused says why.
func TestPluginReadmeNone(t *testing.T) {
	reg := newTestRegistry(t)
	e := validModule(t, reg, nil)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	f.api.registryPlugins.Sync(t.Context())
	resp := f.do(t, http.MethodGet, "/api/v1/plugins/lamp/readme", "", fresh)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(resp.body), "no_readme") {
		t.Fatalf("no README = %d %s", resp.StatusCode, resp.body)
	}
}
