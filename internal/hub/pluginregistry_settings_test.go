// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

func reviewBody(action, name, version, settings string, extra string) string {
	return fmt.Sprintf(`{"action":%q,"name":%q,"version":%q,"settings":%s%s}`, action, name, version, settings, extra)
}

// review asks the hub what a change would run, and returns it.
func review(t *testing.T, f *apiFixture, cookie *http.Cookie, body string) RegistryReviewJSON {
	t.Helper()
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/review", body, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("review %s = %d %s", body, resp.StatusCode, resp.body)
	}
	return decode[RegistryReviewJSON](t, resp)
}

// TestPluginRegistrySettings installs a plugin with settings, changes them
// and updates it: each only with the password again, only as reviewed (the
// digest review answered), audited with every host the operator added.
func TestPluginRegistrySettings(t *testing.T) {
	reg := newTestRegistry(t)
	v1, v2, v0 := reg.module("1.0.0"), reg.module("1.1.0"), reg.module("0.9.0")
	reg.publish(v0, v1, v2)
	dataDir := t.TempDir()
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, dataDir))
	f.api.argon = testArgon
	st := plugins.NewInstalledStore(dataDir)
	cookie := registrySession(t, f)

	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if len(got.Available) != 1 || !slices.Equal(got.Available[0].Versions, []string{"1.1.0", "1.0.0", "0.9.0"}) ||
		got.Decisions["settings"] != policy.Allow {
		t.Fatalf("registry %+v", got)
	}

	settings := `{"args":["--relay","192.168.1.50"],"add_hosts":["Relay.lan:8080"],"drop_hosts":["192.0.2.7:80"]}`
	rv := review(t, f, cookie, reviewBody("install", "lamp", "1.0.0", settings, ""))
	if !slices.Equal(rv.AddedHosts, []string{"relay.lan:8080"}) || !slices.Equal(rv.DroppedHosts, []string{"192.0.2.7:80"}) ||
		!slices.Equal(rv.Entry.HTTPAllow, []string{"relay.lan:8080"}) || !slices.Equal(rv.IndexHTTPAllow, []string{"192.0.2.7:80"}) ||
		!slices.Equal(rv.Entry.Args, []string{"--relay", "192.168.1.50"}) || rv.Entry.Digest == v1.Digest() || rv.Downgrade {
		t.Fatalf("review %+v", rv)
	}
	if plain := review(t, f, cookie, reviewBody("install", "lamp", "1.0.0", "{}", "")); plain.Entry.Digest != v1.Digest() {
		t.Fatalf("review without settings: digest %s, want the index entry's", plain.Entry.Digest)
	}

	for _, tt := range []struct {
		name, path, body, code string
		status                 int
	}{
		{"wildcard host", "review", reviewBody("install", "lamp", "1.0.0", `{"add_hosts":["*.lan:80"]}`, ""), "invalid_settings", http.StatusBadRequest},
		{"host without port", "review", reviewBody("install", "lamp", "1.0.0", `{"add_hosts":["relay"]}`, ""), "invalid_settings", http.StatusBadRequest},
		{"bad action", "review", reviewBody("delete", "lamp", "", "{}", ""), "bad_request", http.StatusBadRequest},
		{"settings of nothing", "review", reviewBody("settings", "lamp", "", "{}", ""), "not_installed", http.StatusNotFound},
		// Settings sent with the index entry's digest: not what was shown.
		{"host not reviewed", "install", changeBody(v1, `,"settings":`+settings), "index_changed", http.StatusConflict},
		// The digest of other settings.
		{"other host", "install", fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"settings":{"add_hosts":["evil.lan:80"]}}`,
			v1.SHA256, rv.Entry.Digest), "index_changed", http.StatusConflict},
		{"invalid host", "install", changeBody(v1, `,"settings":{"add_hosts":["*:80"]}`), "invalid_settings", http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/"+tt.path, tt.body, cookie)
			if resp.StatusCode != tt.status || errorCode(t, resp) != tt.code {
				t.Fatalf("= %d %s, want %d %s", resp.StatusCode, resp.body, tt.status, tt.code)
			}
		})
	}
	if l, _ := st.List(); len(l) != 0 {
		t.Fatalf("installed %+v", l)
	}

	body := fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"settings":%s}`, v1.SHA256, rv.Entry.Digest, settings)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, staleSession(t, f)); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("install with settings without re-auth = %d %s", resp.StatusCode, resp.body)
	}
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	if j := decode[RegistryEntryJSON](t, resp); !slices.Equal(j.HTTPAllow, []string{"relay.lan:8080"}) {
		t.Fatalf("installed entry %+v", j)
	}
	ms, errs := st.Manifests()
	if len(errs) != 0 || len(ms) != 1 || !slices.Equal(ms[0].Host.HTTP.Allow, []string{"relay.lan:8080"}) || !slices.Equal(ms[0].Args, []string{"--relay", "192.168.1.50"}) {
		t.Fatalf("manifests %+v %v", ms, errs)
	}
	e := auditOf(t, f, policy.PluginRegistryInstall)
	if len(e) != 2 || e[0].Decision != policy.Allow || !strings.Contains(string(e[0].Detail), `"added_hosts":["relay.lan:8080"]`) ||
		!strings.Contains(string(e[0].Detail), `"index_digest":"`+v1.Digest()) {
		t.Fatalf("install audit = %+v", e)
	}
	got = decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if in := got.Installed[0]; !slices.Equal(in.HTTPAllow, []string{"relay.lan:8080"}) || !slices.Equal(in.IndexHTTPAllow, []string{"192.0.2.7:80"}) ||
		!slices.Equal(in.Settings.AddHosts, []string{"relay.lan:8080"}) {
		t.Fatalf("installed %+v", in)
	}

	// Its settings changed: its own dangerous action.
	next := `{"add_hosts":["relay.lan:8080","10.0.0.9:80"]}`
	rs := review(t, f, cookie, reviewBody("settings", "lamp", "", next, ""))
	if rs.PreviousVersion != "1.0.0" || !slices.Equal(rs.Entry.HTTPAllow, []string{"192.0.2.7:80", "10.0.0.9:80", "relay.lan:8080"}) {
		t.Fatalf("settings review %+v", rs)
	}
	setBody := func(digest, s string) string {
		return fmt.Sprintf(`{"name":"lamp","sha256":%q,"digest":%q,"settings":%s}`, v1.SHA256, digest, s)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/settings", setBody(rs.Entry.Digest, next), staleSession(t, f)); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("settings without re-auth = %d %s", resp.StatusCode, resp.body)
	}
	if a := auditOf(t, f, policy.PluginRegistrySettings); len(a) != 1 || a[0].Decision != policy.Deny {
		t.Fatalf("refused settings audit = %+v", a)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/settings", setBody(v1.Digest(), next), cookie); errorCode(t, resp) != "index_changed" {
		t.Fatalf("settings not reviewed = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/settings", setBody(rv.Entry.Digest, settings), cookie); errorCode(t, resp) != "settings_unchanged" {
		t.Fatalf("unchanged settings = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/settings", setBody(rs.Entry.Digest, next), cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("settings = %d %s", resp.StatusCode, resp.body)
	}
	if a := auditOf(t, f, policy.PluginRegistrySettings); len(a) != 2 || a[0].Decision != policy.Allow ||
		!strings.Contains(string(a[0].Detail), `"added_hosts":["10.0.0.9:80","relay.lan:8080"]`) ||
		!strings.Contains(string(a[0].Detail), `"previous_http_allow":["relay.lan:8080"]`) {
		t.Fatalf("settings audit = %+v", a)
	}
	if in, _, _ := st.Get("lamp"); in.Settings.Args != nil || len(in.Settings.DropHosts) != 0 {
		t.Fatalf("settings %+v", in.Settings)
	}

	// An update carries settings as sent: none here, so the index's grants.
	ru := review(t, f, cookie, reviewBody("update", "lamp", "1.1.0", "{}", ""))
	if ru.Entry.Digest != v2.Digest() || ru.PreviousVersion != "1.0.0" {
		t.Fatalf("update review %+v", ru)
	}
	// A downgrade is reviewed as one, and refused unless asked for.
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/review", reviewBody("update", "lamp", "0.9.0", "{}", ""), cookie); errorCode(t, resp) != "downgrade" {
		t.Fatalf("downgrade review = %d %s", resp.StatusCode, resp.body)
	}
	rd := review(t, f, cookie, reviewBody("update", "lamp", "0.9.0", next, `,"allow_downgrade":true`))
	if !rd.Downgrade {
		t.Fatalf("downgrade review %+v", rd)
	}
	body = fmt.Sprintf(`{"name":"lamp","version":"0.9.0","sha256":%q,"digest":%q,"allow_downgrade":true,"settings":%s}`, v0.SHA256, rd.Entry.Digest, next)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", body, cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("downgrade = %d %s", resp.StatusCode, resp.body)
	}
	if a := auditOf(t, f, policy.PluginRegistryUpdate); len(a) != 1 || !strings.Contains(string(a[0].Detail), `"downgrade":true`) {
		t.Fatalf("downgrade audit = %+v", a)
	}
}

// Policy denies a settings change: audited, nothing changes.
func TestPluginRegistrySettingsDenied(t *testing.T) {
	reg := newTestRegistry(t)
	v1 := reg.module("1.0.0")
	reg.publish(v1)
	dataDir := t.TempDir()
	f := newAPIFixture(t, true, withPolicy(policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorWeb: {policy.Dangerous: policy.ModeDeny},
	}}), withPluginRegistry(reg, dataDir))
	f.api.argon = testArgon
	cookie := registrySession(t, f)
	st := plugins.NewInstalledStore(dataDir)
	b, _ := os.ReadFile(filepath.Join(reg.dir, v1.URL))
	if err := st.Put(v1, plugins.Settings{}, b, reg.index, "admin/root", f.api.now()); err != nil {
		t.Fatal(err)
	}
	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if got.Decisions["settings"] != policy.Deny {
		t.Fatalf("decisions %v", got.Decisions)
	}
	s := `{"add_hosts":["relay.lan:80"]}`
	rv := review(t, f, cookie, reviewBody("settings", "lamp", "", s, ""))
	body, _ := json.Marshal(map[string]any{"name": "lamp", "sha256": v1.SHA256, "digest": rv.Entry.Digest, "settings": json.RawMessage(s)})
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/settings", string(body), cookie)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Fatalf("denied settings = %d %s", resp.StatusCode, resp.body)
	}
	if in, _, _ := st.Get("lamp"); !in.Settings.IsZero() {
		t.Fatalf("a denied settings change changed %+v", in.Settings)
	}
	if a := auditOf(t, f, policy.PluginRegistrySettings); len(a) != 1 || a[0].Decision != policy.Deny ||
		!strings.Contains(string(a[0].Detail), "relay.lan:80") {
		t.Fatalf("denied settings audit = %+v", a)
	}
}
