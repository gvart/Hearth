// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// The views of the installed plugins carry each one's declared ui, as the
// plugin wrote it, its commands and tier; each read is decided and audited
// as plugin.view, and a policy that denies reads refuses it, audited too.
func TestPluginViews(t *testing.T) {
	const ui = `{"nav":{"label":"Lamps"},"pages":[{"id":"lamps","title":"Lamps","sections":[{"type":"table","view":"devices"}]}]}`
	tests := []struct {
		name     string
		policy   policy.Config
		wantCode int
		wantDec  string
	}{
		{name: "allowed", wantCode: http.StatusOK, wantDec: policy.Allow},
		{
			name:     "denied",
			policy:   policy.Config{Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Read: policy.ModeDeny}}},
			wantCode: http.StatusForbidden, wantDec: policy.Deny,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := newTestRegistry(t)
			e := pveEntry(reg)
			e.UI = json.RawMessage(ui)
			e.Kinds, e.Protocol = []string{plugins.PluginKindIntegration}, 2
			reg.publish(e)
			f := newAPIFixture(t, true, withPolicy(tt.policy), withPluginRegistry(reg, t.TempDir()))
			f.api.argon = testArgon
			fresh := registrySession(t, f)
			if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
				t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
			}
			resp := f.do(t, http.MethodGet, "/api/v1/plugin-views", "", fresh)
			if resp.StatusCode != tt.wantCode {
				t.Fatalf("plugin-views = %d %s", resp.StatusCode, resp.body)
			}
			if got := auditOf(t, f, policy.PluginView); len(got) != 1 || got[0].Decision != tt.wantDec {
				t.Fatalf("audit = %+v, want one %s", got, tt.wantDec)
			}
			if tt.wantCode != http.StatusOK {
				return
			}
			got := decode[PluginViewsJSON](t, resp)
			if len(got.Plugins) != 1 {
				t.Fatalf("plugins = %+v", got.Plugins)
			}
			p := got.Plugins[0]
			if p.Name != "lamp" || p.Tier != plugins.TierCustom || p.Instances != plugins.InstancesMany || !p.Settings || p.Configured != 0 || p.Protocol != 2 ||
				len(p.Kinds) != 1 || p.Kinds[0] != plugins.PluginKindIntegration || string(p.UI) != ui {
				t.Fatalf("view = %+v (ui %s)", p, p.UI)
			}
		})
	}
}

// An installed plugin whose row cannot be read is left out, and the answer
// says the list is partial rather than passing for whole.
func TestPluginViewsPartial(t *testing.T) {
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	reg.publish(e)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	// A row whose entry names another plugin: it cannot be read.
	if err := f.api.store.PluginInstalls().Set(t.Context(), store.PluginInstall{
		Name: "broken", Tier: plugins.TierCustom, Kind: "wasm", Version: "1.0.0", SHA256: "ab",
		Entry: json.RawMessage(`{"name":"other"}`),
	}); err != nil {
		t.Fatal(err)
	}
	resp := f.do(t, http.MethodGet, "/api/v1/plugin-views", "", fresh)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plugin-views = %d %s", resp.StatusCode, resp.body)
	}
	got := decode[PluginViewsJSON](t, resp)
	if len(got.Plugins) != 1 || got.Plugins[0].Name != "lamp" || got.Partial == "" {
		t.Fatalf("views = %+v, want lamp only and partial", got)
	}
}

// Without hub plugins the list is empty, and still decided.
func TestPluginViewsNone(t *testing.T) {
	f := newAPIFixture(t, true, withPolicy(policy.Config{}))
	c := sessionCookie(t, f.login(t, testPassword))
	resp := f.do(t, http.MethodGet, "/api/v1/plugin-views", "", c)
	if resp.StatusCode != http.StatusOK || string(resp.body) != "{\"plugins\":[]}\n" {
		t.Fatalf("plugin-views = %d %q", resp.StatusCode, resp.body)
	}
	if got := auditOf(t, f, policy.PluginView); len(got) != 1 || got[0].Decision != policy.Allow {
		t.Fatalf("audit = %+v", got)
	}
}
