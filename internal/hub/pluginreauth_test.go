// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	agentv1 "github.com/gvart/hearth/internal/proto/hearth/agent/v1"
	"github.com/gvart/hearth/internal/store"
)

// withLampPlugin gives the hub a plugin, lamp, with a command of each class;
// its program does not exist, so a command policy allows answers 503.
func withLampPlugin(t *testing.T) func(*Config) {
	return func(c *Config) {
		mgr, err := plugins.New(plugins.Config{Policy: c.Policy, Manifests: []plugins.Manifest{{
			Protocol: 1, Name: "lamp", Version: "1", Command: filepath.Join(t.TempDir(), "missing"),
			Capabilities: []string{plugins.CapCommand},
			Commands: []plugins.CommandSpec{
				{Name: "status", Class: policy.Read},
				{Name: "turn_on", Class: policy.Safe},
				{Name: "reboot", Class: policy.Dangerous},
			},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		c.Plugins = mgr
	}
}

const rebootPath = "/api/v1/plugins/lamp/commands"

// A dangerous plugin command from the web needs the admin password again: a
// session without it, or with a wrong one, is refused and audited as a
// denial; with it, the command goes to policy. Read and safe commands never
// ask.
func TestPluginCommandReauth(t *testing.T) {
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withLampPlugin(t))
	f.api.argon = testArgon
	stale := staleSession(t, f)

	denials := func() int {
		n := 0
		for _, e := range auditOf(t, f, policy.PluginCommandDangerous) {
			if e.Decision == policy.Deny && e.Target == "lamp/reboot" {
				n++
			}
		}
		return n
	}
	reboot := func(want int, code string) {
		t.Helper()
		resp := f.do(t, http.MethodPost, rebootPath, `{"command":"reboot","args":{"force":true}}`, stale)
		if resp.StatusCode != want || (code != "" && errorCode(t, resp) != code) {
			t.Fatalf("reboot = %d %s, want %d %s", resp.StatusCode, resp.body, want, code)
		}
	}

	// Without the password again: refused, audited.
	reboot(http.StatusForbidden, "reauth_required")
	if n := denials(); n != 1 {
		t.Fatalf("denials after a refusal = %d, want 1", n)
	}
	if e := auditOf(t, f, policy.PluginCommandDangerous); !strings.Contains(e[0].Result, "password") {
		t.Errorf("denial result = %q, want the reason", e[0].Result)
	}

	// Read and safe commands do not ask: they reach the (missing) plugin.
	for _, cmd := range []string{"status", "turn_on"} {
		if resp := f.do(t, http.MethodPost, rebootPath, `{"command":"`+cmd+`"}`, stale); resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s on a stale session = %d %s, want 503 (allowed, not running)", cmd, resp.StatusCode, resp.body)
		}
	}
	// An undeclared command stays denied by policy, not a password prompt.
	if resp := f.do(t, http.MethodPost, rebootPath, `{"command":"format_disk"}`, stale); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Errorf("undeclared = %d %s, want 403 forbidden", resp.StatusCode, resp.body)
	}

	// A wrong password: refused and audited as admin.reauth, and the command
	// still is.
	if resp := f.do(t, http.MethodPost, "/api/v1/session/reauth", passwordBody("wrong-guess-77aa"), stale); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_failed" {
		t.Fatalf("wrong password = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.AdminReauth); len(e) == 0 || !strings.Contains(e[0].Result, "wrong password") {
		t.Errorf("admin.reauth audit = %+v", e)
	}
	reboot(http.StatusForbidden, "reauth_required")
	if n := denials(); n != 2 {
		t.Fatalf("denials after a wrong password = %d, want 2", n)
	}

	// With the password again, policy allows it: it reaches the plugin.
	if resp := f.do(t, http.MethodPost, "/api/v1/session/reauth", passwordBody(testPassword), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d %s", resp.StatusCode, resp.body)
	}
	reboot(http.StatusServiceUnavailable, "unavailable")
	allowed := false
	for _, e := range auditOf(t, f, policy.PluginCommandDangerous) {
		allowed = allowed || (e.Decision == policy.Allow && e.Target == "lamp/reboot")
	}
	if !allowed || denials() != 2 {
		t.Errorf("after the password: allowed %v, denials %d", allowed, denials())
	}
}

// Where policy holds dangerous web commands for approval, a session without
// the password again is refused before the hold: no approval is opened.
func TestPluginCommandReauthBeforeHold(t *testing.T) {
	f := newAPIFixture(t, true, withPolicy(policy.Config{Actors: map[string]map[policy.Class]policy.Mode{
		policy.ActorWeb: {policy.Dangerous: policy.ModeConfirm},
	}}), withLampPlugin(t))
	stale := staleSession(t, f)
	resp := f.do(t, http.MethodPost, rebootPath, `{"command":"reboot"}`, stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("reboot = %d %s, want 403 reauth_required", resp.StatusCode, resp.body)
	}
	pending, err := f.st.Approvals().List(t.Context(), store.ApprovalPending, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("a refused command was held: %+v", pending)
	}
}

// A dangerous command of a device plugin from the web needs the password
// again too; past it, the device's grants still decide.
func TestDevicePluginCommandReauth(t *testing.T) {
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withDevicePlugins(t.TempDir()))
	f.api.argon = testArgon
	enrollDevice(t, f.st, "pi")
	reportHello(t, f, "pi", piHello(14, false, &agentv1.Ceiling{}))
	sha := strings.Repeat("a", 64)
	f.api.agents.mu.Lock()
	f.api.agents.sessions["pi"] = &agentSession{minor: 14, ceiling: &agentv1.Ceiling{}, pluginStatus: &agentv1.PluginStatus{
		Os: "linux", Arch: "arm64",
		Plugins: []*agentv1.PluginState{{Name: "go-lamp", Version: "1", Sha256: sha, Release: &agentv1.PluginBinary{
			Name: "go-lamp", Version: "1", Sha256: sha,
			Commands: []*agentv1.PluginCommandSpec{{Name: "on", Class: "safe"}, {Name: "reboot", Class: "dangerous"}},
		}}},
	}}
	f.api.agents.mu.Unlock()
	stale := staleSession(t, f)
	const path = "/api/v1/devices/pi/plugins/go-lamp/commands"

	resp := f.do(t, http.MethodPost, path, `{"command":"reboot"}`, stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "reauth_required" {
		t.Fatalf("reboot = %d %s, want 403 reauth_required", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.DevicePluginCommandDangerous); len(e) != 1 || e[0].Decision != policy.Deny {
		t.Fatalf("audit = %+v, want a denial", e)
	}
	// A safe command does not ask: the grants refuse it (none set).
	if resp := f.do(t, http.MethodPost, path, `{"command":"on"}`, stale); resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Errorf("safe = %d %s, want 403 forbidden by the grants", resp.StatusCode, resp.body)
	}
	// With the password again, the grants decide: still none.
	if resp := f.do(t, http.MethodPost, "/api/v1/session/reauth", passwordBody(testPassword), stale); resp.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d", resp.StatusCode)
	}
	resp = f.do(t, http.MethodPost, path, `{"command":"reboot"}`, stale)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "forbidden" {
		t.Fatalf("reboot after the password = %d %s, want 403 forbidden by the grants", resp.StatusCode, resp.body)
	}
}
