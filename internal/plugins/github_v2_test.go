// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"slices"
	"testing"
)

// A GitHub release with a manifest of format 2 installs with its kinds,
// permissions and settings; one of the exec runtime, or whose module is
// not an asset of the release, is refused.
func TestRepoReleaseManifestV2(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	module := guestModule(t)
	g := newFakeGitHub(t, "acme/lamp", 7)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, GitHub: g.client()}
	ref, _ := ParseRepoRef("github.com/acme/lamp")
	man := []byte("manifest: 2\nname: lamp\nversion: 1.0.0\nmodule: lamp.wasm\nkinds: [integration]\ninstances: many\n" +
		"permissions:\n  net: [{setting: url}]\n  inventory: write\n" +
		"settings:\n  type: object\n  properties:\n    url: {type: string, format: url}\n    token: {type: string, secret: true}\n")
	g.release("v1.0.0", map[string][]byte{RepoManifestAsset: man, "lamp.wasm": module})
	c, err := p.Repo(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	e := c.Effective()
	if e.Runtime != RuntimeWasm || e.SHA256 != sum(module) || e.InstanceMode() != InstancesMany ||
		!slices.Equal(e.Kinds, []string{PluginKindIntegration}) || !slices.Equal(e.Schema.SecretFields(), []string{"token"}) ||
		e.Risk().Level != RiskMedium {
		t.Fatalf("entry %+v", e)
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	for name, assets := range map[string]map[string][]byte{
		"exec": {RepoManifestAsset: []byte("manifest: 2\nname: lamp\nversion: 1.0.0\nruntime: exec\nmodule: lamp\n"), "lamp": module},
		"module in a directory": {
			RepoManifestAsset: []byte("manifest: 2\nname: lamp\nversion: 1.0.0\nmodule: bin/lamp.wasm\n"), "lamp.wasm": module,
		},
	} {
		g.release("v1.0.1", assets)
		if _, err := p.Repo(ctx, ref); err == nil {
			t.Errorf("%s: installed", name)
		}
	}
}
