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

// An update whose permissions did not grow needs no password again; one
// with a new permission atom, a wider one, or a command more actors may run
// does (plugin-ecosystem.md §2, Updates). The hub decides it on the change
// it planned, whatever the caller says.
func TestPluginRegistryUpdateAsksPasswordOnlyWhenPermissionsGrow(t *testing.T) {
	reg := newTestRegistry(t)
	v1, v2 := reg.module("1.0.0"), reg.module("1.1.0")
	reg.publish(v1)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", changeBody(v1, ""), fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	stale := staleSession(t, f)

	// The same permissions, a new module: a plain confirm.
	reg.publish(v1, v2)
	review := decode[RegistryReviewJSON](t, f.do(t, http.MethodPost, "/api/v1/plugin-registry/review",
		`{"action":"update","name":"lamp"}`, stale))
	if review.NeedsPassword || len(review.PermissionsAdded) != 0 || review.Entry.Risk.Level != plugins.RiskMedium {
		t.Fatalf("review of an update that grants nothing new = %+v", review)
	}
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", changeBody(v2, ""), stale)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update without new permissions, no password = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginRegistryUpdate); len(e) != 1 || e[0].Decision != policy.Allow ||
		!strings.Contains(string(e[0].Detail), `"needs_password":false`) {
		t.Fatalf("update audit = %+v", e)
	}

	// The caller cannot say the permissions did not grow.
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update",
		changeBody(v2, `,"needs_password":false`), stale); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("update claiming no growth = %d %s", resp.StatusCode, resp.body)
	}

	for _, tt := range []struct {
		name  string
		grow  func(e *plugins.IndexEntry)
		added string
	}{
		{"a new host", func(e *plugins.IndexEntry) {
			e.Host.HTTP = &plugins.HTTPGrant{Allow: []string{"192.0.2.7:80", "198.51.100.1:443"}}
		}, "net:198.51.100.1:443"},
		{"a command's class up", func(e *plugins.IndexEntry) {
			e.Commands = []plugins.CommandSpec{{Name: "turn_on", Class: policy.Dangerous}}
		}, "command:turn_on:dangerous"},
		{"more memory", func(e *plugins.IndexEntry) { e.Memory = 128 }, "memory:128MiB"},
		{"a new permission", func(e *plugins.IndexEntry) {
			e.Permissions = &plugins.Permissions{Devices: "read"}
		}, "devices:read"},
		{"a command more actors run", func(e *plugins.IndexEntry) {
			// Installed with no actors (all three), so start narrower.
			e.Commands = []plugins.CommandSpec{{Name: "turn_on", Class: policy.Safe, Actors: []string{policy.ActorWeb}}}
		}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next := reg.module("2.0.0")
			tt.grow(&next)
			reg.publish(v2, next)
			review := decode[RegistryReviewJSON](t, f.do(t, http.MethodPost, "/api/v1/plugin-registry/review",
				`{"action":"update","name":"lamp"}`, stale))
			if tt.added == "" {
				// Narrower: no growth, then widen it back from there.
				if review.NeedsPassword {
					t.Fatalf("narrowing the actors asks for the password: %+v", review)
				}
				return
			}
			if !review.NeedsPassword || !slices.Contains(review.PermissionsAdded, tt.added) {
				t.Fatalf("review = needs %v, added %v; want %s", review.NeedsPassword, review.PermissionsAdded, tt.added)
			}
			denied := len(auditOf(t, f, policy.PluginRegistryUpdate))
			resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", changeBody(next, ""), stale)
			if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
				t.Fatalf("update with %s, no password = %d %s", tt.added, resp.StatusCode, resp.body)
			}
			if e := auditOf(t, f, policy.PluginRegistryUpdate); len(e) != denied+1 || e[0].Decision != policy.Deny {
				t.Fatalf("refused update not audited: %+v", e)
			}
			if in, _, _ := installsOf(f).Get(t.Context(), "lamp"); in.Entry.Version != "1.1.0" {
				t.Fatalf("installed %s after a refused update", in.Entry.Version)
			}
		})
	}

	// With the password again, the update that grows goes through; then an
	// update that lets more actors run a command asks again.
	narrow := reg.module("2.0.0")
	narrow.Commands = []plugins.CommandSpec{{Name: "turn_on", Class: policy.Safe, Actors: []string{policy.ActorWeb}}}
	reg.publish(v2, narrow)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", changeBody(narrow, ""), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("narrowing update = %d %s", resp.StatusCode, resp.body)
	}
	wide := reg.module("2.1.0")
	reg.publish(narrow, wide)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", changeBody(wide, ""), stale); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("update widening a command's actors, no password = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", changeBody(wide, ""), fresh); resp.StatusCode != http.StatusOK {
		t.Fatalf("update with the password = %d %s", resp.StatusCode, resp.body)
	}
	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", fresh))
	if len(got.Installed) != 1 || !slices.Contains(got.Installed[0].Permissions, "command:turn_on:safe") {
		t.Fatalf("installed permissions = %+v", got.Installed)
	}

	// A downgrade always asks, whatever it grants.
	reg.publish(v2, wide)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update",
		changeBody(v2, `,"allow_downgrade":true`), stale); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("downgrade without the password = %d %s", resp.StatusCode, resp.body)
	}
}

// Args are no permission atom, but an update that changes them, or any of
// the settings installed, asks for the password again: --read-only to
// --allow-delete grows what the plugin does.
func TestPluginRegistryUpdateChangingArgsAsksPassword(t *testing.T) {
	reg := newTestRegistry(t)
	v1, v2 := reg.module("1.0.0"), reg.module("1.1.0")
	reg.publish(v1)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	fresh := registrySession(t, f)
	ro := `{"args":["--read-only"]}`
	rv := review(t, f, fresh, reviewBody("install", "lamp", "1.0.0", ro, ""))
	body := fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"settings":%s}`, v1.SHA256, rv.Entry.Digest, ro)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, fresh); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	reg.publish(v1, v2)
	stale := staleSession(t, f)
	update := func(settings string) apiResp {
		rv := review(t, f, stale, reviewBody("update", "lamp", "1.1.0", settings, ""))
		if want := settings != ro; rv.NeedsPassword != want {
			t.Fatalf("review with %s: needs_password %v, want %v", settings, rv.NeedsPassword, want)
		}
		body := fmt.Sprintf(`{"name":"lamp","version":"1.1.0","sha256":%q,"digest":%q,"settings":%s}`, v2.SHA256, rv.Entry.Digest, settings)
		return f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", body, stale)
	}
	for _, s := range []string{`{"args":["--allow-delete"]}`, `{}`, `{"add_hosts":["10.0.0.9:80"],"args":["--read-only"]}`} {
		if resp := update(s); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
			t.Fatalf("update with settings %s, no password = %d %s", s, resp.StatusCode, resp.body)
		}
	}
	if in, _, _ := installsOf(f).Get(t.Context(), "lamp"); in.Entry.Version != "1.0.0" || !slices.Equal(in.Effective().Args, []string{"--read-only"}) {
		t.Fatalf("installed %+v after refused updates", in)
	}
	if resp := update(ro); resp.StatusCode != http.StatusOK {
		t.Fatalf("update keeping the settings = %d %s", resp.StatusCode, resp.body)
	}
}
