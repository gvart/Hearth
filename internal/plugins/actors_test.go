// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// A command the manifest lets only some actors run is denied, and audited,
// for any other, before policy decides; RunGranted refuses it for an
// automation.
func TestCommandActors(t *testing.T) {
	man := helperManifest(t, "p", "good")
	man.Commands[0].Actors = []string{policy.ActorWeb}
	m, audit := startManager(t, policy.Config{}, man)
	waitFor(t, "the plugin's devices", func() bool { return commandsRun(m, "p") == "0" })
	_, err := m.Command(t.Context(), policy.ActorMCP, "client", "p", CommandRequest{Command: "toggle", Device: "lamp"})
	if !errors.Is(err, policy.ErrDenied) || !strings.Contains(err.Error(), "may not run it") {
		t.Fatalf("mcp err = %v", err)
	}
	if d := audit.find(string(policy.PluginCommandSafe), policy.Deny); len(d) != 1 || d[0].ActorKind != policy.ActorMCP {
		t.Fatalf("denied = %+v", d)
	}
	if _, err := m.RunGranted(t.Context(), "p", CommandRequest{Command: "toggle"}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("RunGranted err = %v", err)
	}
	if _, err := m.Command(t.Context(), policy.ActorWeb, "10.0.0.1", "p", CommandRequest{Command: "toggle", Device: "lamp"}); err != nil {
		t.Fatalf("web: %v", err)
	}
}
