// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/store"
)

// An HLC id is past 2^53: as a JSON number a browser would round it, so the
// API sends ids as strings, exactly.
func TestAuditJSONIDsAreStrings(t *testing.T) {
	const big = int64(1)<<62 + 1 // 4611686018427387905, not a double
	tests := []struct {
		name string
		page AuditPageJSON
		want []string
		not  []string
	}{
		{
			name: "entry id and cursor",
			page: AuditPageJSON{Entries: []AuditEntryJSON{{ID: big, Detail: json.RawMessage(`{}`)}}, NextBefore: big - 1},
			want: []string{`"id":"4611686018427387905"`, `"next_before":"4611686018427387904"`},
		},
		{
			name: "last page",
			page: AuditPageJSON{Entries: []AuditEntryJSON{{ID: 1, Detail: json.RawMessage(`{}`)}}},
			want: []string{`"id":"1"`},
			not:  []string{"next_before"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.page)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("%s lacks %s", b, w)
				}
			}
			for _, n := range tt.not {
				if strings.Contains(string(b), n) {
					t.Errorf("%s has %s", b, n)
				}
			}
			var back AuditPageJSON
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatal(err)
			}
			if back.Entries[0].ID != tt.page.Entries[0].ID || back.NextBefore != tt.page.NextBefore {
				t.Errorf("round trip = %+v, want %+v", back, tt.page)
			}
		})
	}
}

func TestAPIAudit(t *testing.T) {
	f := newAPIFixture(t, true)
	// Audits admin.set_password (1, its outcome 2) and admin.login (3, its outcome 4).
	c := sessionCookie(t, f.login(t, testPassword))
	if err := f.st.Devices().Upsert(t.Context(), store.Device{
		ID: "d1", Name: "pi", Hostname: "pi.lan", Status: store.StatusUnknown,
	}); err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for i, e := range []store.AuditEntry{
		{ActorKind: "admin", ActorID: "root", Action: "device.revoke", Target: "d1", Decision: "deny", Result: "nope"},  // 5
		{ActorKind: "automation", ActorID: "fix-dns", Action: "automation.restart", Target: "pi", Decision: "allow"},    // 6
		{ActorKind: "automation", ActorID: "fix-dns", Action: "automation.exec", Target: "pi.lan", Decision: "confirm"}, // 7
		{ActorKind: "automation", ActorID: "other", Action: "automation.log", Decision: "allow"},                        // 8
	} {
		e.TS = base.Add(time.Duration(i) * time.Minute)
		if _, err := f.st.Audit().Append(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(p AuditPageJSON) []int64 {
		var out []int64
		for _, e := range p.Entries {
			out = append(out, e.ID)
		}
		return out
	}

	if resp := f.do(t, http.MethodGet, "/api/v1/audit", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d", resp.StatusCode)
	}
	tests := []struct {
		query string
		want  []int64
		next  int64
	}{
		{"", []int64{8, 7, 6, 5, 3, 1}, 0},
		{"?limit=2", []int64{8, 7}, 7},
		{"?limit=2&before=7", []int64{6, 5}, 5},
		{"?limit=2&before=5", []int64{3, 1}, 0}, // the outcomes 4 and 2 take no place on a page
		{"?actor_kind=automation&actor=fix", []int64{7, 6}, 0},
		{"?class=dangerous", []int64{7, 5, 1}, 0},
		{"?class=read", []int64{8}, 0},
		{"?class=safe,dangerous", []int64{7, 6, 5, 3, 1}, 0}, // everything but the views
		{"?class=read,dangerous", []int64{8, 7, 5, 1}, 0},
		{"?action=automation.restart", []int64{6}, 0},
		{"?action=automation.restart&class=dangerous", nil, 0},
		{"?decision=deny", []int64{5}, 0},
		{"?device=d1", []int64{7, 6, 5}, 0}, // by id, name and hostname
		{"?device=unknown", nil, 0},
		{"?since=" + base.Add(2*time.Minute).Format(time.RFC3339), []int64{8, 7, 3, 1}, 0},
		{"?until=" + base.Add(time.Minute).Format(time.RFC3339), []int64{5}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			resp := f.do(t, http.MethodGet, "/api/v1/audit"+tt.query, "", c)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d %s", resp.StatusCode, resp.body)
			}
			p := decode[AuditPageJSON](t, resp)
			if !slices.Equal(ids(p), tt.want) || p.NextBefore != tt.next {
				t.Errorf("ids = %v next %d, want %v next %d", ids(p), p.NextBefore, tt.want, tt.next)
			}
			if p.Entries == nil || !slices.Contains(p.Actions, "automation.exec") {
				t.Errorf("entries %v / actions %v", p.Entries, p.Actions)
			}
		})
	}
	p := decode[AuditPageJSON](t, f.do(t, http.MethodGet, "/api/v1/audit?action=device.revoke", "", c))
	if e := p.Entries[0]; e.Class != "dangerous" || e.Result != "nope" || e.ActorID != "root" || e.Target != "d1" {
		t.Errorf("entry = %+v", e)
	}
	// On the wire, entry ids and the next_before cursor are strings.
	var raw struct {
		Entries    []map[string]any `json:"entries"`
		NextBefore any              `json:"next_before"`
	}
	if err := json.Unmarshal(f.do(t, http.MethodGet, "/api/v1/audit?limit=2", "", c).body, &raw); err != nil {
		t.Fatal(err)
	}
	if id, ok := raw.Entries[0]["id"].(string); !ok || id != "8" {
		t.Errorf("id on the wire = %#v, want \"8\"", raw.Entries[0]["id"])
	}
	if raw.NextBefore != "7" {
		t.Errorf("next_before on the wire = %#v, want \"7\"", raw.NextBefore)
	}
	for _, q := range []string{"?class=risky", "?class=safe,", "?class=safe,risky", "?since=yesterday", "?before=-1", "?limit=0", "?limit=501"} {
		if resp := f.do(t, http.MethodGet, "/api/v1/audit"+q, "", c); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", q, resp.StatusCode)
		}
	}
}
