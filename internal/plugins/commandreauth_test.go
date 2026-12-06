// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// webSession is ctx carrying the re-authentication of a web session that
// entered the admin password again, as the hub's web API puts it there.
func webSession(ctx context.Context) context.Context {
	return policy.WithReauth(ctx, func(context.Context) error { return nil })
}

// Command asks for re-authentication for a dangerous command only, by the class of
// the manifest it runs by: a refusal is a denial, audited, and the plugin
// never sees the command; a safe one never asks; a passing check runs it.
func TestCommandReauth(t *testing.T) {
	man := helperManifest(t, "p", "good")
	m, audit := startManager(t, policy.Config{}, man)
	waitFor(t, "the plugin's devices", func() bool { return commandsRun(m, "p") == "0" })

	errNoPassword := fmt.Errorf("no password again: %w", policy.ErrDenied)
	asked := 0
	refuse := func(context.Context) error { asked++; return errNoPassword }
	pass := func(context.Context) error { asked++; return nil }

	_, err := m.Command(policy.WithReauth(t.Context(), refuse), policy.ActorWeb, "10.0.0.1", "p", CommandRequest{Command: "wipe", Device: "lamp"})
	if !errors.Is(err, errNoPassword) || asked != 1 {
		t.Fatalf("dangerous without the password: %v (asked %d), want the reauth refusal", err, asked)
	}
	if d := audit.find(string(policy.PluginCommandDangerous), policy.Deny); len(d) != 1 || d[0].Target != "p/wipe" ||
		!strings.Contains(d[0].Result, "no password again") {
		t.Fatalf("denied = %+v", d)
	}
	if commandsRun(m, "p") != "0" {
		t.Fatalf("the plugin ran a refused command")
	}

	// A safe command never asks.
	if _, err := m.Command(policy.WithReauth(t.Context(), refuse), policy.ActorWeb, "10.0.0.1", "p", CommandRequest{Command: "toggle", Device: "lamp"}); err != nil || asked != 1 {
		t.Fatalf("safe: %v (asked %d)", err, asked)
	}

	// With the password again it runs.
	if _, err := m.Command(policy.WithReauth(t.Context(), pass), policy.ActorWeb, "10.0.0.1", "p", CommandRequest{Command: "wipe", Device: "lamp"}); errors.Is(err, policy.ErrDenied) || asked != 2 {
		t.Fatalf("dangerous with the password: %v (asked %d)", err, asked)
	}
	if a := audit.find(string(policy.PluginCommandDangerous), policy.Allow); len(a) == 0 || a[len(a)-1].Result != "ok" {
		t.Fatalf("allowed = %+v", a)
	}
}

// An MCP client has no session to enter the password again in: its
// dangerous command is decided by policy alone, which by default holds it
// for an approval (and approving takes the password); a policy that allows
// it outright runs it.
func TestCommandMCPDangerous(t *testing.T) {
	m, audit := startManager(t, policy.Config{}, helperManifest(t, "p", "good"))
	waitFor(t, "the plugin's devices", func() bool { return commandsRun(m, "p") == "0" })
	if _, err := m.Command(t.Context(), policy.ActorMCP, "client", "p", CommandRequest{Command: "wipe", Device: "lamp"}); err == nil {
		t.Fatal("mcp dangerous ran without an approval")
	}
	if a := audit.find(string(policy.PluginCommandDangerous), policy.Allow); len(a) != 0 {
		t.Fatalf("allowed = %+v", a)
	}

	allow := policy.Config{Actors: map[string]map[policy.Class]policy.Mode{policy.ActorMCP: {policy.Dangerous: policy.ModeAllow}}}
	m, _ = startManager(t, allow, helperManifest(t, "p", "good"))
	waitFor(t, "the plugin's devices", func() bool { return commandsRun(m, "p") == "0" })
	if _, err := m.Command(t.Context(), policy.ActorMCP, "client", "p", CommandRequest{Command: "wipe", Device: "lamp"}); err != nil {
		t.Fatalf("mcp dangerous, allowed by policy: %v", err)
	}
}

// An actor the manifest does not let run the command is denied for that,
// before the password is asked.
func TestCommandReauthAfterActors(t *testing.T) {
	man := helperManifest(t, "p", "good")
	for i := range man.Commands {
		if man.Commands[i].Name == "wipe" {
			man.Commands[i].Actors = []string{policy.ActorMCP}
		}
	}
	m, _ := startManager(t, policy.Config{}, man)
	waitFor(t, "the plugin's devices", func() bool { return commandsRun(m, "p") == "0" })
	asked := false
	ctx := policy.WithReauth(t.Context(), func(context.Context) error { asked = true; return nil })
	_, err := m.Command(ctx, policy.ActorWeb, "10.0.0.1", "p", CommandRequest{Command: "wipe", Device: "lamp"})
	if !errors.Is(err, policy.ErrDenied) || !strings.Contains(err.Error(), "may not run it") || asked {
		t.Fatalf("web on an mcp-only command: %v (asked %v)", err, asked)
	}
}
