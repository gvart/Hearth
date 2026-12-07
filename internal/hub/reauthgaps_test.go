// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/gvart/hearth/internal/automation"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// Every dangerous action of the web UI asks for the admin password again
// (decision 8 of docs/design/iam-policies.md). These are the ones that did
// not before: opening a terminal, saving an automation, and the config
// editors' runbook files and automation deletion. The cluster's role changes
// are in TestClusterChangesNeedReauth.

// decidedBy is what decided an audit entry.
func decidedBy(t *testing.T, e store.AuditEntry) string {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(e.Detail, &d); err != nil {
		t.Fatalf("detail of %+v: %v", e, err)
	}
	by, _ := d[policy.DetailDecidedBy].(string)
	return by
}

// dialShellAt opens dev-1's terminal WebSocket, not recorded, at srv from
// origin, with cookie and header.
func dialShellAt(t *testing.T, srv *httptest.Server, origin string, cookie *http.Cookie, header http.Header) *websocket.Conn {
	t.Helper()
	cfg, err := websocket.NewConfig(strings.Replace(srv.URL, "http", "ws", 1)+"/api/v1/devices/dev-1/shell", origin)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Header = header.Clone()
	if cfg.Header == nil {
		cfg.Header = http.Header{}
	}
	cfg.Header.Set("Cookie", cookie.String())
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

// A terminal from a session that did not enter the password again is
// refused before any shell opens: the WebSocket's first message says
// reauth_required (a browser cannot read an HTTP refusal of the upgrade), and
// the refusal is audited as a denial by the re-authentication floor. One that
// did opens.
func TestTerminalNeedsReauth(t *testing.T) {
	f := newTerminalFixture(t, false)
	stale := staleSession(t, f.apiFixture)
	ws := dialShellAt(t, f.srv, f.srv.URL, stale, nil)
	if m, _ := next(t, ws); m.Type != "error" || m.Code != "reauth_required" {
		t.Fatalf("stale session: message = %+v, want reauth_required", m)
	}
	e := waitShellAudit(t, f.st, 1)
	if len(e) != 1 || e[0].Decision != policy.Deny || decidedBy(t, e[0]) != policy.ByReauth {
		t.Fatalf("audit = %+v, want one denial by the re-authentication floor", e)
	}
	f.noRequest(t)

	ws = dialShellAt(t, f.srv, f.srv.URL, f.cookie, nil)
	if m, _ := next(t, ws); m.Type != "started" {
		t.Fatalf("fresh session: message = %+v, want started", m)
	}
}

// A terminal refused for how it was asked (cross-origin here) is audited with
// that reason, ahead of the password: a stale session's refusal does not
// read as a missing password.
func TestTerminalTransportRefusalComesFirst(t *testing.T) {
	f := newTerminalFixture(t, false)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/devices/dev-1/shell", nil)
	r.Host, r.RemoteAddr = "hub.lan:7443", "192.168.2.50:50000"
	r.Header.Set("Origin", "https://evil.example")
	r.AddCookie(staleSession(t, f.apiFixture))
	w := httptest.NewRecorder()
	f.srv.Config.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
	e := waitShellAudit(t, f.st, 1)[0]
	if e.Decision != policy.Deny || !strings.Contains(e.Result, "cross-origin") || decidedBy(t, e) != policy.ByRefusal {
		t.Errorf("entry = %+v (by %q), want a denial that says cross-origin", e, decidedBy(t, e))
	}
}

// In a cluster the password is entered on the hub the browser talks to,
// which proxies the terminal to the hub holding the device's stream. That hub
// believes the re-authentication the proxy carries only from a master that
// proved it holds the hub CA key, as for a recorded terminal.
func TestProxiedTerminalCarriesReauth(t *testing.T) {
	f := newTerminalFixture(t, false)
	f.api.masterPeer = func(ctx context.Context) string {
		id, _ := ctx.Value(provenPeerKey{}).(string)
		return id
	}
	proxied := ProxiedHandler(f.srv.Config.Handler)
	link := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), provenPeerKey{}, "a")))
	}))
	t.Cleanup(link.Close)
	unproven := httptest.NewServer(proxied)
	t.Cleanup(unproven.Close)
	stale := staleSession(t, f.apiFixture)
	carried := http.Header{reauthHeader: {f.api.now().Add(2 * time.Minute).Format(time.RFC3339Nano)}}

	for name, tc := range map[string]struct {
		srv    *httptest.Server
		header http.Header
	}{
		"none carried":     {link, nil},
		"an unproven peer": {unproven, carried},
		"not on the link":  {f.srv, carried},
	} {
		ws := dialShellAt(t, tc.srv, tc.srv.URL, stale, tc.header)
		if m, _ := next(t, ws); m.Type != "error" || m.Code != "reauth_required" {
			t.Fatalf("%s: message = %+v, want reauth_required", name, m)
		}
	}
	ws := dialShellAt(t, link, link.URL, stale, carried)
	if m, _ := next(t, ws); m.Type != "started" {
		t.Fatalf("proxied with the password carried: message = %+v, want started", m)
	}
}

// Saving an automation from a stale session is refused, audited as a denial
// by the re-authentication floor, and never held for approval, even when
// policy would hold the save (#511): the password is asked first. With it,
// the save is held as before.
func TestAutomationSaveNeedsReauthBeforeHold(t *testing.T) {
	revision := automation.Revision([]byte(nightlyLogYAML))
	// The class allowed for every actor: the save of a dangerous step is held.
	f := newAutomationFixture(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeAllow}})
	f.write(t, "nightly.yaml", nightlyLogYAML)
	stale := staleSession(t, f.apiFixture)

	resp := f.do(t, http.MethodPut, "/api/v1/automations/nightly", saveBody(t, nightlyExecYAML, revision), stale)
	if e := decode[ErrorJSON](t, resp); resp.StatusCode != http.StatusForbidden || e.Code != "reauth_required" || e.By != policy.ByReauth {
		t.Fatalf("stale save = %d %+v, want 403 reauth_required", resp.StatusCode, e)
	}
	if pending, err := f.st.Approvals().List(t.Context(), store.ApprovalPending, 10); err != nil || len(pending) != 0 {
		t.Fatalf("approvals = %+v, %v; want none", pending, err)
	}
	if got := f.read(t, "nightly.yaml"); got != nightlyLogYAML {
		t.Fatalf("written without the password:\n%s", got)
	}
	entries := f.applyAudit(t)
	if len(entries) != 1 || entries[0].Decision != policy.Deny || decidedBy(t, entries[0]) != policy.ByReauth {
		t.Fatalf("audit = %+v, want one denial by the re-authentication floor", entries)
	}
	// A new file, the same.
	resp = f.do(t, http.MethodPost, "/api/v1/automations", saveBody(t, helloYAML, ""), stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("stale create = %d %s, want 403 reauth_required", resp.StatusCode, resp.body)
	}

	// The fixture's session entered the password: held, then approved.
	id, done := heldSave(t, f, http.MethodPut, "/api/v1/automations/nightly", saveBody(t, nightlyExecYAML, revision))
	if err := f.api.policy.Decide(t.Context(), policy.ActorAdmin, "op", id, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if resp := <-done; resp.StatusCode != http.StatusOK {
		t.Fatalf("approved save = %d %s", resp.StatusCode, resp.body)
	}
}

// The config editors' writes that did not ask for the password (a runbook
// file, deleting one, deleting an automation) ask now: a stale session is
// refused, audited, and nothing changes; a fresh one goes through.
func TestConfigWritesNeedReauth(t *testing.T) {
	f := newConfigFixture(t, policy.Config{})
	if err := f.st.ConfigDocs().Put(t.Context(), "test", []store.ConfigDoc{
		{Kind: store.ConfigAutomation, Name: "nightly.yaml", Content: []byte(nightlyLogYAML)},
		{Kind: store.ConfigRunbook, Name: "old.yaml", Content: []byte(strings.Replace(testRunbook, "id: rb", "id: old", 1))},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	stale := staleSession(t, f)
	writes := []struct {
		name, method, path, body string
		kind, doc                string // the document that must stay as it was
	}{
		{"put a runbook file", http.MethodPut, "/api/v1/runbook-files/rb.yaml", docBodyJSON(testRunbook, ""), store.ConfigRunbook, "rb.yaml"},
		{"delete a runbook file", http.MethodDelete, "/api/v1/runbook-files/old.yaml", "", store.ConfigRunbook, "old.yaml"},
		{"delete an automation", http.MethodDelete, "/api/v1/automations/nightly", "", store.ConfigAutomation, "nightly.yaml"},
	}
	for _, w := range writes {
		before, beforeErr := f.st.ConfigDocs().Get(t.Context(), w.kind, w.doc)
		resp := f.do(t, w.method, w.path, w.body, stale)
		if e := decode[ErrorJSON](t, resp); resp.StatusCode != http.StatusForbidden || e.Code != "reauth_required" || e.By != policy.ByReauth {
			t.Fatalf("%s on a stale session = %d %+v, want 403 reauth_required", w.name, resp.StatusCode, e)
		}
		after, afterErr := f.st.ConfigDocs().Get(t.Context(), w.kind, w.doc)
		if (beforeErr == nil) != (afterErr == nil) || string(before.Content) != string(after.Content) {
			t.Fatalf("%s changed the document without the password", w.name)
		}
	}
	entries := auditOf(t, f, policy.ConfigImport)
	if len(entries) != len(writes) {
		t.Fatalf("audit = %+v, want %d denials", entries, len(writes))
	}
	for _, e := range entries {
		if e.Decision != policy.Deny || decidedBy(t, e) != policy.ByReauth {
			t.Errorf("entry = %+v, want a denial by the re-authentication floor", e)
		}
	}

	c := sessionCookie(t, f.login(t, testPassword))
	for _, w := range writes {
		want := http.StatusNoContent
		if w.method == http.MethodPut {
			want = http.StatusCreated
		}
		if resp := f.do(t, w.method, w.path, w.body, c); resp.StatusCode != want {
			t.Fatalf("%s after login = %d %s, want %d", w.name, resp.StatusCode, resp.body, want)
		}
	}
}
