// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// Add to <plugin> on the Network page reads the plugin views: the field that
// takes a host (its atoms and schema), the hosts the manifest suggests it
// for, and the hosts each instance reaches, never a secret. The instance it
// prefills is created as any other: without the password again it is
// refused, and audited.
func TestPluginViewsForAddToPlugin(t *testing.T) {
	const secret = "s3cr3t-token-value-43"
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	e.Protocol = 2 // suggest is a manifest 2 field
	e.Suggest = &plugins.Suggest{MDNS: []string{"_lamp._tcp"}}
	reg.publish(e)
	withSecrets, _ := withPluginSecrets(t)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()), withSecrets)
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	views := decode[PluginViewsJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-views", "", fresh))
	v := views.Plugins[0]
	if v.Suggest == nil || !slices.Equal(v.Suggest.MDNS, []string{"_lamp._tcp"}) || !slices.Contains(v.Permissions, "net:setting:url") ||
		v.SettingsSchema == nil || v.SettingsSchema.Properties["url"].Format != plugins.FormatURL || len(v.InstanceHosts) != 0 {
		t.Fatalf("view = %+v", v)
	}

	// The form's body: the address the host prefilled, the secret typed.
	body := fmt.Sprintf(`{"instance":"lamp-hall","settings":{"url":"https://192.168.1.50","token":%q}}`, secret)
	stale := staleSession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugins/lamp/instances", body, stale); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "reauth_required" {
		t.Fatalf("add without the password = %d %s", resp.StatusCode, resp.body)
	}
	if got := auditOf(t, f, policy.PluginInstanceCreate); len(got) != 1 || got[0].Decision != policy.Deny {
		t.Fatalf("refused add audit = %+v", got)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugins/lamp/instances", body, fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("add = %d %s", resp.StatusCode, resp.body)
	}
	resp := f.do(t, http.MethodGet, "/api/v1/plugin-views", "", fresh)
	if strings.Contains(string(resp.body), secret) {
		t.Fatal("the plugin views show a secret")
	}
	v = decode[PluginViewsJSON](t, resp).Plugins[0]
	if !slices.Equal(v.InstanceHosts["lamp-hall"], []string{"192.168.1.50:443"}) {
		t.Fatalf("instance hosts = %v", v.InstanceHosts)
	}
}
