// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"errors"
	"net/http"
	"net/netip"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// TestHubAddresses: the hub's LAN addresses, each saying whether the hub
// certificate names it, as one audited read; refused without a session, and
// refused and audited when the policy denies web reads.
func TestHubAddresses(t *testing.T) {
	lan := func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("192.168.2.124"), netip.MustParseAddr("10.0.0.5")}, nil
	}
	lastAudit := func(t *testing.T, f *apiFixture) (string, string) {
		t.Helper()
		es, err := f.st.Audit().List(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(es) == 0 {
			t.Fatal("no audit entry")
		}
		return es[0].Action, es[0].Decision
	}

	t.Run("allowed", func(t *testing.T) {
		f := newAPIFixture(t, true, func(c *Config) {
			c.AgentHosts = []string{"localhost", "127.0.0.1", "192.168.2.124"}
		})
		f.api.lanAddrs = lan
		c := sessionCookie(t, f.login(t, testPassword))
		resp := f.do(t, http.MethodGet, "/api/v1/hub/addresses", "", c)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d %s", resp.StatusCode, resp.body)
		}
		got := decode[struct {
			Addresses []HubAddressJSON `json:"addresses"`
		}](t, resp).Addresses
		want := []HubAddressJSON{{"192.168.2.124", true}, {"10.0.0.5", false}}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("addresses = %+v, want %+v", got, want)
		}
		if action, decision := lastAudit(t, f); action != string(policy.HubAddresses) || decision != "allow" {
			t.Errorf("last audit entry = %s %s, want an allowed %s", action, decision, policy.HubAddresses)
		}
	})

	t.Run("none", func(t *testing.T) {
		f := newAPIFixture(t, true)
		f.api.lanAddrs = func() ([]netip.Addr, error) { return nil, nil }
		c := sessionCookie(t, f.login(t, testPassword))
		resp := f.do(t, http.MethodGet, "/api/v1/hub/addresses", "", c)
		if resp.StatusCode != http.StatusOK || string(resp.body) != "{\"addresses\":[]}\n" {
			t.Errorf("no addresses = %d %q, want an empty list", resp.StatusCode, resp.body)
		}
	})

	t.Run("error", func(t *testing.T) {
		f := newAPIFixture(t, true)
		f.api.lanAddrs = func() ([]netip.Addr, error) { return nil, errors.New("no interfaces") }
		c := sessionCookie(t, f.login(t, testPassword))
		if resp := f.do(t, http.MethodGet, "/api/v1/hub/addresses", "", c); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("failed listing = %d, want 500", resp.StatusCode)
		}
	})

	t.Run("no session", func(t *testing.T) {
		f := newAPIFixture(t, true)
		f.api.lanAddrs = lan
		if resp := f.do(t, http.MethodGet, "/api/v1/hub/addresses", "", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("without a session = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("denied", func(t *testing.T) {
		f := newAPIFixture(t, true, withPolicy(policy.Config{
			Actors: map[string]map[policy.Class]policy.Mode{policy.ActorWeb: {policy.Read: policy.ModeDeny}},
		}))
		f.api.lanAddrs = lan
		c := sessionCookie(t, f.login(t, testPassword))
		if resp := f.do(t, http.MethodGet, "/api/v1/hub/addresses", "", c); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("denied read = %d, want 403", resp.StatusCode)
		}
		if action, decision := lastAudit(t, f); action != string(policy.HubAddresses) || decision != "deny" {
			t.Errorf("last audit entry = %s %s, want a denied %s", action, decision, policy.HubAddresses)
		}
	})
}
