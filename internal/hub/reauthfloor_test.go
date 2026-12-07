// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// A refusal says why: the re-authentication floor for a session that did
// not enter the password again, the policy file's rule for one that did,
// both in the API error and in the audit entry.
func TestDenialSaysWhy(t *testing.T) {
	f := newWebAdminFixture(t, policy.Config{})
	stale := staleSession(t, f)

	resp := f.do(t, http.MethodPost, "/api/v1/devices/pi/revoke", "", stale)
	if e := decode[ErrorJSON](t, resp); resp.StatusCode != http.StatusForbidden || e.Code != "reauth_required" || e.By != policy.ByReauth {
		t.Fatalf("without re-auth = %d %+v, want 403 reauth_required by %s", resp.StatusCode, e, policy.ByReauth)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/session/reauth", passwordBody(testPassword), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d %s", resp.StatusCode, resp.body)
	}
	// Re-authenticated, it is refused by a policy that denies dangerous actions.
	f.api.policy.SetConfig(policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeDeny}})
	resp = f.do(t, http.MethodPost, "/api/v1/devices/pi/revoke", "", stale)
	if e := decode[ErrorJSON](t, resp); resp.StatusCode != http.StatusForbidden || e.Code != "forbidden" || e.By != policy.ByClassMode(policy.Dangerous) {
		t.Fatalf("denied by the file = %d %+v, want 403 forbidden by %s", resp.StatusCode, e, policy.ByClassMode(policy.Dangerous))
	}

	entries := auditOf(t, f, policy.DeviceRevoke)
	if len(entries) != 2 {
		t.Fatalf("audit = %+v, want two denials", entries)
	}
	var got []string
	for _, e := range entries {
		var d map[string]any
		_ = json.Unmarshal(e.Detail, &d)
		by, _ := d[policy.DetailDecidedBy].(string)
		got = append(got, by)
	}
	slices.Sort(got)
	if want := []string{policy.ByClassMode(policy.Dangerous), policy.ByReauth}; !slices.Equal(got, want) {
		t.Fatalf("audited as decided by %v, want %v", got, want)
	}
}

// The policy page is told which actions ask for the password again, from
// the action table, for Test a request.
func TestPolicyDocListsReauth(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	doc := decode[PolicyDocJSON](t, f.do(t, http.MethodGet, "/api/v1/policy", "", staleSession(t, f)))
	when := map[string]policy.Reauth{}
	for _, a := range doc.Reauth {
		when[a.Action] = a.When
	}
	if when[string(policy.DeviceRevoke)] != policy.ReauthAlways || when[string(policy.TokenRevoke)] != policy.ReauthSensitive ||
		when[string(policy.DeviceShell)] != policy.ReauthAlways {
		t.Fatalf("reauth = %+v", doc.Reauth)
	}
	if _, ok := when[string(policy.TokenCreate)]; ok {
		t.Fatalf("token.create listed as asking for the password: %+v", doc.Reauth)
	}
}
