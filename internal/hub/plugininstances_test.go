// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/seal"
	"github.com/gvart/hearth/internal/store"
)

// withPluginSecrets seals plugin secrets with a key of its own.
func withPluginSecrets(t *testing.T) (func(*Config), *seal.Sealer) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	s, err := seal.New(key, plugins.SecretSealInfo)
	if err != nil {
		t.Fatal(err)
	}
	return func(c *Config) { c.PluginSecrets = s }, s
}

// pveEntry is a plugin of many instances, each with a server URL that
// grants its host, and an API token.
func pveEntry(reg *testRegistry) plugins.IndexEntry {
	e := reg.module("1.0.0")
	e.Name, e.Instances = "lamp", plugins.InstancesMany
	e.Schema = &plugins.SettingsSchema{
		Type: "object", Required: []string{"url", "token"},
		Properties: map[string]plugins.SettingField{
			"url":   {Type: "string", Format: plugins.FormatURL, Title: "Server URL"},
			"token": {Type: "string", Secret: true, Title: "API token"},
			"tls":   {Type: "string", Enum: []string{"system", "fingerprint"}, Default: "system"},
		},
	}
	e.Permissions = &plugins.Permissions{Net: []plugins.NetGrant{{Setting: "url"}}}
	return e
}

// A secret is sealed at rest and never appears in the API, the hub's logs,
// or the audit log; an instance's settings fields grant their hosts; and
// creating or updating one needs the password again.
func TestPluginInstanceSecretsNeverShow(t *testing.T) {
	const secret, secret2 = "s3cr3t-token-value-41", "an0ther-s3cret-value-42"
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	reg.publish(e)
	withSecrets, sealer := withPluginSecrets(t)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()), withSecrets)
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", fresh))
	if in := got.Installed[0]; !slices.Equal(in.SecretFields, []string{"token"}) || in.Instances != "many" ||
		in.SettingsSchema == nil || in.Risk.Level != plugins.RiskMedium || !slices.Contains(in.Permissions, "net:setting:url") {
		t.Fatalf("installed %+v", in)
	}

	var bodies []string
	do := func(method, path, body string, c *http.Cookie) apiResp {
		resp := f.do(t, method, path, body, c)
		bodies = append(bodies, string(resp.body))
		return resp
	}
	body := fmt.Sprintf(`{"instance":"pve1","settings":{"url":"https://10.0.0.5:8006","token":%q}}`, secret)
	stale := staleSession(t, f)
	if resp := do(http.MethodPost, "/api/v1/plugins/lamp/instances", body, stale); resp.StatusCode != http.StatusForbidden ||
		errorCode(t, resp) != "reauth_required" {
		t.Fatalf("create without the password = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginInstanceCreate); len(e) != 1 || e[0].Decision != policy.Deny {
		t.Fatalf("refused create audit = %+v", e)
	}
	review := decode[PluginInstanceReviewJSON](t, do(http.MethodPost, "/api/v1/plugins/lamp/instances/review", body, stale))
	if !slices.Equal(review.HostsAdded, []string{"10.0.0.5:8006"}) || !slices.Equal(review.SecretsSet, []string{"token"}) ||
		review.Settings["tls"] != "system" || review.Settings["token"] != nil {
		t.Fatalf("review = %+v", review)
	}
	resp := do(http.MethodPost, "/api/v1/plugins/lamp/instances", body, fresh)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, resp.body)
	}
	inst := decode[PluginInstanceJSON](t, resp)
	if inst.Secrets["token"] != "set" || !slices.Equal(inst.Hosts, []string{"10.0.0.5:8006"}) {
		t.Fatalf("instance = %+v", inst)
	}
	if resp := do(http.MethodPost, "/api/v1/plugins/lamp/instances", body, fresh); errorCode(t, resp) != "instance_exists" {
		t.Fatalf("create twice = %d %s", resp.StatusCode, resp.body)
	}

	// Sealed at rest, bound to its row: it opens as the plugin's.
	sealed, err := f.st.PluginInstances().Secrets(t.Context(), "lamp", "pve1")
	if err != nil || len(sealed) != 1 || strings.Contains(string(sealed[0].Sealed), secret) {
		t.Fatalf("sealed = %+v %v", sealed, err)
	}
	if open, err := plugins.OpenSecrets(t.Context(), f.st, sealer, "lamp", "pve1"); err != nil || open["token"] != secret {
		t.Fatalf("open = %v %v", open, err)
	}
	if _, err := sealer.Open(store.PluginSecretID("lamp", "pve2", "token"), sealed[0].Sealed); err == nil {
		t.Fatal("a secret opened as another instance's")
	}

	// Replaced by a new value; a field left out keeps its secret; a new
	// URL is a new host grant.
	upd := fmt.Sprintf(`{"settings":{"url":"https://10.0.0.6:8006","token":%q}}`, secret2)
	if resp := do(http.MethodPut, "/api/v1/plugins/lamp/instances/pve1", upd, stale); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("update without the password = %d %s", resp.StatusCode, resp.body)
	}
	if resp := do(http.MethodPut, "/api/v1/plugins/lamp/instances/pve1", upd, fresh); resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginInstanceUpdate); len(e) != 2 || e[0].Decision != policy.Allow ||
		!strings.Contains(string(e[0].Detail), `"hosts_added":["10.0.0.6:8006"]`) {
		t.Fatalf("update audit = %+v", e)
	}
	if resp := do(http.MethodPut, "/api/v1/plugins/lamp/instances/pve1", `{"settings":{"url":"https://10.0.0.6:8006"}}`, fresh); resp.StatusCode != http.StatusOK {
		t.Fatalf("update keeping the secret = %d %s", resp.StatusCode, resp.body)
	}
	if open, _ := plugins.OpenSecrets(t.Context(), f.st, sealer, "lamp", "pve1"); open["token"] != secret2 {
		t.Fatalf("the secret after an update leaving it out = %q", open["token"])
	}
	// Another host drops the stored secret: the review says so, and a
	// required one must be given again. The secret is still the old one.
	moved := `{"instance":"pve1","settings":{"url":"https://10.0.0.9:8006"}}`
	if resp := do(http.MethodPost, "/api/v1/plugins/lamp/instances/review", moved, stale); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(string(resp.body), "enter it again") {
		t.Fatalf("review of a move keeping the secret = %d %s", resp.StatusCode, resp.body)
	}
	movedWith := fmt.Sprintf(`{"instance":"pve1","settings":{"url":"https://10.0.0.9:8006","token":%q}}`, secret2)
	review = decode[PluginInstanceReviewJSON](t, do(http.MethodPost, "/api/v1/plugins/lamp/instances/review", movedWith, stale))
	if !review.HostsChanged || len(review.SecretsCleared) != 0 || !slices.Equal(review.SecretsSet, []string{"token"}) {
		t.Fatalf("review of a move with the secret = %+v", review)
	}
	if resp := do(http.MethodPut, "/api/v1/plugins/lamp/instances/pve1", `{"settings":{"url":"https://10.0.0.9:8006"}}`, fresh); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(string(resp.body), "enter it again") {
		t.Fatalf("a move keeping the secret = %d %s", resp.StatusCode, resp.body)
	}
	if open, _ := plugins.OpenSecrets(t.Context(), f.st, sealer, "lamp", "pve1"); open["token"] != secret2 {
		t.Fatalf("the secret after a refused move = %q", open["token"])
	}
	list := decode[PluginInstancesJSON](t, do(http.MethodGet, "/api/v1/plugins/lamp/instances", "", stale))
	if len(list.List) != 1 || list.List[0].Secrets["token"] != "set" || list.List[0].Settings["url"] != "https://10.0.0.6:8006" {
		t.Fatalf("list = %+v", list)
	}

	// Refused: a URL with credentials, a required secret cleared, an
	// unknown field, a secret where a plain field is.
	for _, tt := range []struct{ name, method, path, body string }{
		{
			"credentials in a URL", http.MethodPost, "/api/v1/plugins/lamp/instances",
			fmt.Sprintf(`{"instance":"x","settings":{"url":"https://u:%s@10.0.0.7","token":"abcd"}}`, secret),
		},
		{"required secret cleared", http.MethodPut, "/api/v1/plugins/lamp/instances/pve1", `{"settings":{},"clear_secrets":["token"]}`},
		{"unknown field", http.MethodPost, "/api/v1/plugins/lamp/instances", `{"instance":"x","settings":{"url":"https://10.0.0.7","token":"abcd","nope":1}}`},
		{"no token", http.MethodPost, "/api/v1/plugins/lamp/instances", `{"instance":"x","settings":{"url":"https://10.0.0.7"}}`},
		{"bad id", http.MethodPost, "/api/v1/plugins/lamp/instances", `{"instance":"../x","settings":{"url":"https://10.0.0.7","token":"abcd"}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := do(tt.method, tt.path, tt.body, fresh)
			if resp.StatusCode != http.StatusBadRequest || errorCode(t, resp) != "invalid_instance" {
				t.Fatalf("= %d %s", resp.StatusCode, resp.body)
			}
		})
	}

	// Removed with the plugin, its secrets too.
	if resp := do(http.MethodDelete, "/api/v1/plugins/lamp/instances/nope", "", stale); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("remove of nothing = %d", resp.StatusCode)
	}
	if resp := do(http.MethodDelete, "/api/v1/plugin-registry/lamp", "", stale); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove plugin = %d %s", resp.StatusCode, resp.body)
	}
	if left, _ := f.st.PluginInstances().List(t.Context(), "lamp"); len(left) != 0 {
		t.Fatalf("instances left after the plugin's removal: %+v", left)
	}
	if left, _ := f.st.PluginInstances().Secrets(t.Context(), "lamp", "pve1"); len(left) != 0 {
		t.Fatal("secrets left after the plugin's removal")
	}

	// Nowhere in clear: every answer, the logs, the audit log.
	audit, err := f.st.Audit().List(t.Context(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	auditJSON, _ := json.Marshal(audit)
	for _, s := range []string{secret, secret2} {
		for i, b := range bodies {
			if strings.Contains(b, s) {
				t.Errorf("answer %d holds a secret: %s", i, b)
			}
		}
		if strings.Contains(f.logs.String(), s) {
			t.Errorf("the hub's log holds a secret")
		}
		if strings.Contains(string(auditJSON), s) {
			t.Errorf("the audit log holds a secret")
		}
	}
}

// A plugin that runs one instance takes only the default one.
func TestPluginInstanceOne(t *testing.T) {
	reg := newTestRegistry(t)
	e := pveEntry(reg)
	e.Instances = ""
	reg.publish(e)
	withSecrets, _ := withPluginSecrets(t)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()), withSecrets)
	f.api.argon = testArgon
	c := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(e, ""), c); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugins/lamp/instances",
		`{"instance":"other","settings":{"url":"https://10.0.0.5","token":"abcd"}}`, c); errorCode(t, resp) != "invalid_instance" {
		t.Fatalf("a second id = %d %s", resp.StatusCode, resp.body)
	}
	resp := f.do(t, http.MethodPost, "/api/v1/plugins/lamp/instances", `{"settings":{"url":"https://10.0.0.5","token":"abcd"}}`, c)
	if resp.StatusCode != http.StatusCreated || decode[PluginInstanceJSON](t, resp).Instance != plugins.DefaultInstance {
		t.Fatalf("default = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodDelete, "/api/v1/plugins/lamp/instances/default", "", c); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginInstanceRemove); len(e) != 1 || e[0].Decision != policy.Allow {
		t.Fatalf("remove audit = %+v", e)
	}
}
