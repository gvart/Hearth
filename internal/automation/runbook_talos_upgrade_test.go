// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// talosNode is a node as the official Talos plugin's node_check sees it.
type talosNode struct {
	address, hostname, version string
	healthy                    bool
}

// fakeTalosPlugin stands in for the official Talos plugin of the recipes:
// its read command node_check passes when the node is among nodes, runs the
// version asked for, and is healthy when asked; otherwise it fails as the
// plugin does. It runs only inside a plugin.command.read decision, as
// *plugins.Manager does, and records the node of each check.
type fakeTalosPlugin struct {
	nodes []talosNode
	mu    sync.Mutex
	runs  []string
}

func (f *fakeTalosPlugin) CommandPolicy(plugin, command string) (policy.Action, bool) {
	if plugin != "talos" || command != "node_check" {
		return policy.PluginCommandDangerous, false
	}
	return policy.PluginCommandRead, true
}

// AuditArgs are node and version, as the plugin's manifest names them.
func (f *fakeTalosPlugin) AuditArgs(plugin string, req plugins.CommandRequest) map[string]any {
	if _, ok := f.CommandPolicy(plugin, req.Command); !ok {
		return nil
	}
	return pickArgs(req.Args, []string{"node", "version"})
}

func (f *fakeTalosPlugin) RunGranted(ctx context.Context, plugin string, req plugins.CommandRequest) (plugins.CommandResult, error) {
	if a, ok := f.CommandPolicy(plugin, req.Command); !ok || !policy.Granted(ctx, a) {
		return plugins.CommandResult{}, policy.ErrDenied
	}
	if req.Instance != "homelab" {
		return plugins.CommandResult{}, fmt.Errorf("no instance %q", req.Instance)
	}
	var args struct {
		Node, Version string
		Healthy       bool
	}
	if err := json.Unmarshal(req.Args, &args); err != nil {
		return plugins.CommandResult{}, err
	}
	f.mu.Lock()
	f.runs = append(f.runs, args.Node)
	f.mu.Unlock()
	for _, n := range f.nodes {
		if n.address != args.Node && n.hostname != args.Node {
			continue
		}
		switch {
		case args.Version != "" && n.version != args.Version:
			return plugins.CommandResult{}, fmt.Errorf("Talos node %s runs %s, not %s", args.Node, n.version, args.Version)
		case args.Healthy && !n.healthy:
			return plugins.CommandResult{}, fmt.Errorf("Talos node %s is not healthy", args.Node)
		}
		return plugins.CommandResult{Outcome: plugins.OutcomeDone}, nil
	}
	return plugins.CommandResult{}, errors.New("not among the nodes read")
}

func (f *fakeTalosPlugin) checked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.runs)
}

// nodeCheck is the plugin_check of the recipes: the talos plugin's
// node_check, of instance homelab, with args.
func nodeCheck(args string) pluginCheck {
	return pluginCheck{plugin: "talos", instance: "homelab", command: "node_check", args: json.RawMessage(args)}
}

// isNodeCheck reports whether c is the recipe's node_check with args.
func isNodeCheck(c *checkTrigger, args string) bool {
	if c == nil || c.pluginCheck == nil {
		return false
	}
	want, got := nodeCheck(args), *c.pluginCheck
	return got.plugin == want.plugin && got.instance == want.instance && got.command == want.command &&
		string(got.args) == string(want.args) && got.field == ""
}

// talosUpgradeHarness runs the upgrade-talos-node recipe as shipped, with the
// cluster renamed to the fake's "lab", plus the changes in edits: nothing else
// of the file changes. The Talos plugin answers that the node runs version,
// with every service healthy. talosctl never runs: a recording agent stands in for
// the device.
func talosUpgradeHarness(t *testing.T, version string, edits map[string]string) (*rbHarness, *recordingAgents, *fakeTalosPlugin) {
	t.Helper()
	return talosUpgradeHarnessWith(t, version, edits, policy.Config{DangerousAutomations: []string{"runbook/upgrade-talos-node"}})
}

// talosUpgradeHarnessWith is talosUpgradeHarness under the policy cfg.
func talosUpgradeHarnessWith(t *testing.T, version string, edits map[string]string, cfg policy.Config) (*rbHarness, *recordingAgents, *fakeTalosPlugin) {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(recipesDir), "upgrade-talos-node.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	edits["  cluster: homelab\n"] = "  cluster: lab\n"
	for old, repl := range edits {
		if !strings.Contains(src, old) {
			t.Fatalf("recipe has no %q", old)
		}
		src = strings.Replace(src, old, repl, 1)
	}
	agents := &recordingAgents{}
	h := newRBHarness(t, src, cfg)
	maps.Copy(h.kinds.Actions, Actions(ActionDeps{Agents: agents}))
	tal := &fakeTalosPlugin{nodes: []talosNode{{address: "192.0.2.50", hostname: "talos-worker-1", version: version, healthy: true}}}
	h.plugins = pluginsByName{"talos": tal, "kubernetes": &fakeKubePlugin{ready: []string{"talos-worker-1"}}}
	h.rb = h.engine()
	h.run(h.rb)
	return h, agents, tal
}

// answerAt waits for the run to ask step, and answers it.
func answerAt(h *rbHarness, id, step, value string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.get(id).Awaiting != step {
		if time.Now().After(deadline) {
			h.t.Fatalf("no prompt %s: %+v", step, h.get(id).Steps)
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.answer(id, step, value)
}

func (a *recordingAgents) all() [][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.argv)
}

var (
	talosctl      = []string{"/usr/local/bin/talosctl", "--talosconfig", "/etc/talos/talosconfig", "--nodes"}
	talosHealth   = append(slices.Clone(talosctl), "192.0.2.10", "health", "--wait-timeout", "5m")
	talosUpgrade  = append(slices.Clone(talosctl), "192.0.2.50", "upgrade", "--image", "ghcr.io/siderolabs/installer:v1.12.8", "--preserve", "--wait", "--timeout", "9m")
	talosRollback = append(slices.Clone(talosctl), "192.0.2.50", "rollback")
)

// The upgrade runs its steps in order: the quorum prompt, health, the node's
// own checks, the go-ahead prompt, the upgrade, the checks that the node runs
// the new version and is Ready, health again. Nobody is asked to confirm the
// version.
func TestTalosUpgradeRecipeRunsInOrder(t *testing.T) {
	h, agents, tal := talosUpgradeHarness(t, "v1.12.8", map[string]string{})
	id := h.start("upgrade-talos-node")
	answerAt(h, id, "ready", ConfirmYes)
	answerAt(h, id, "quorum", ConfirmYes)
	answerAt(h, id, "approve", ConfirmYes)
	run := h.await(id, RunbookSucceeded)
	if got := agents.all(); !reflect.DeepEqual(got, [][]string{talosHealth, talosUpgrade, talosHealth}) {
		t.Errorf("ran %q; want health, upgrade, health", got)
	}
	var order []string
	for _, s := range run.Steps {
		order = append(order, s.ID)
	}
	want := []string{
		"ready", "quorum", "health-before", "node-healthy-before", "node-ready-before", "approve", "upgrade",
		"version-after", "node-ready-after", "health-after", "done",
	}
	if !slices.Equal(order, want) {
		t.Errorf("steps %v; want %v", order, want)
	}
	// Every talosctl run was decided as automation.exec, which is dangerous.
	if c, _ := policy.ClassOf(policy.AutomationExec); c != policy.Dangerous {
		t.Errorf("automation.exec is %s; want dangerous", c)
	}
	if n := len(h.audited(policy.AutomationExec)); n < 3 {
		t.Errorf("%d automation.exec audit entries; want one per talosctl run", n)
	}
	// Each node_check was one plugin.command.read decision, as the runbook,
	// on the plugin's command, and checked the node.
	reads := h.auditedOn(policy.PluginCommandRead, "talos/node_check")
	if len(reads) != 2 {
		t.Fatalf("plugin.command.read entries = %+v; want one per node_check", reads)
	}
	for _, e := range reads {
		if e.ActorKind != policy.ActorAutomation || e.ActorID != RunbookActor("upgrade-talos-node") || e.Target != "talos/node_check" {
			t.Errorf("plugin.command.read entry = %+v", e)
		}
		// The node checked is in the entry: the args the plugin's
		// manifest audits, node and version, not healthy.
		var d struct{ Args map[string]any }
		if err := json.Unmarshal(e.Detail, &d); err != nil || d.Args["node"] != "192.0.2.50" || len(d.Args) > 2 {
			t.Errorf("plugin.command.read detail = %s; want the node checked", e.Detail)
		}
	}
	if d := string(reads[1].Detail); !strings.Contains(d, `"version":"v1.12.8"`) {
		t.Errorf("version-after detail = %s; want the version checked", d)
	}
	if got := tal.checked(); !slices.Equal(got, []string{"192.0.2.50", "192.0.2.50"}) {
		t.Errorf("checked %v; want the node twice", got)
	}
}

// Answering no on the quorum prompt, as for the only control-plane node,
// stops the run before anything runs on a device.
func TestTalosUpgradeRecipeRefusesWithoutQuorumConfirmation(t *testing.T) {
	h, agents, _ := talosUpgradeHarness(t, "v1.12.8", map[string]string{})
	id := h.start("upgrade-talos-node")
	answerAt(h, id, "ready", ConfirmYes)
	answerAt(h, id, "quorum", ConfirmNo)
	h.await(id, RunbookFailed)
	if got := agents.all(); len(got) != 0 {
		t.Errorf("ran %q; want nothing", got)
	}
}

// A version that does not match stops the run at the version check, which
// says what the node runs; rolling back runs talosctl rollback on the node,
// after nothing else. The check's 20 minutes are cut to 2 seconds.
func TestTalosUpgradeRecipeRollsBack(t *testing.T) {
	h, agents, _ := talosUpgradeHarness(t, "v1.12.7", map[string]string{
		"        healthy: true\n    within: 20m\n": "        healthy: true\n    within: 2s\n",
	})
	id := h.start("upgrade-talos-node")
	answerAt(h, id, "ready", ConfirmYes)
	answerAt(h, id, "quorum", ConfirmYes)
	answerAt(h, id, "approve", ConfirmYes)
	run := h.await(id, RunbookFailed)
	var failed []string
	for _, s := range run.Steps {
		if s.Status == stepFailed {
			failed = append(failed, s.ID)
			if !strings.Contains(s.Error, "runs v1.12.7, not v1.12.8") {
				t.Errorf("step %s failed with %q; want the version the node runs", s.ID, s.Error)
			}
		}
	}
	if !slices.Equal(failed, []string{"version-after"}) {
		t.Errorf("failed steps %v; want version-after", failed)
	}
	h.rollback(id)
	h.await(id, RunbookRolledBack)
	if got := agents.all(); !reflect.DeepEqual(got, [][]string{talosHealth, talosUpgrade, talosRollback}) {
		t.Errorf("ran %q; want health, upgrade, rollback", got)
	}
}

// The upgrade step waits for talosctl, so the checks after it cannot pass on
// a node that has not rebooted yet; the approval names the node's address and
// warns against rolling back a node that never rebooted, as does the version
// check; the version is checked through the Talos API, not asked for; the
// quorum prompt is still there.
func TestTalosUpgradeRecipeWaitsAndWarns(t *testing.T) {
	rb, err := LoadRunbookFile(recipesDir+"/upgrade-talos-node.yaml", recipeKinds())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, s := range rb.Steps {
		seen[s.ID] = true
		switch s.ID {
		case "approve":
			if s.Type != RunbookStepPrompt {
				t.Fatalf("approve is a %s step; want a prompt", s.Type)
			}
			if !strings.Contains(s.Prompt.Message, "192.0.2.50") || !strings.Contains(s.Prompt.Message, "talos-worker-1") {
				t.Errorf("approve prompt %q does not name the node and its address", s.Prompt.Message)
			}
			if !strings.Contains(s.Prompt.Message, "do NOT roll back") {
				t.Errorf("approve prompt %q does not warn against a rollback", s.Prompt.Message)
			}
		case "quorum":
			if s.Type != RunbookStepPrompt || !strings.Contains(s.Prompt.Message, "control-plane") {
				t.Errorf("quorum step is not the control-plane prompt: %+v", s)
			}
		case "version-after":
			if s.Type != RunbookStepCheck || !isNodeCheck(s.Check, `{"healthy":true,"node":"192.0.2.50","version":"v1.12.8"}`) {
				t.Errorf("version-after is not a node_check of the version and health: %+v", s)
			} else if !strings.Contains(s.Description, "do NOT roll back") {
				t.Errorf("version check %q does not warn against a rollback", s.Description)
			}
		}
		if s.Type == RunbookStepPrompt && s.ID != "approve" && strings.Contains(strings.ReplaceAll(s.Prompt.Message, "installer:v1.12.8", ""), "v1.12.8") {
			t.Errorf("step %s asks a person about the version: %q", s.ID, s.Prompt.Message)
		}
		if s.Type == RunbookStepWait {
			t.Errorf("step %s: a fixed wait could end before the node reboots", s.ID)
		}
	}
	for _, id := range []string{"quorum", "approve", "version-after"} {
		if !seen[id] {
			t.Errorf("no step %s", id)
		}
	}
}

// Policy that denies an automation read commands denies the recipe's
// node_check: the step fails as denied, the plugin is never asked, and the
// denial is audited with the node it was for. talosctl ran only before it.
func TestTalosUpgradeRecipeNodeCheckDenied(t *testing.T) {
	h, agents, tal := talosUpgradeHarnessWith(t, "v1.12.8", map[string]string{}, policy.Config{
		DangerousAutomations: []string{"runbook/upgrade-talos-node"},
		Actors:               map[string]map[policy.Class]policy.Mode{policy.ActorAutomation: {policy.Read: policy.ModeDeny}},
	})
	id := h.start("upgrade-talos-node")
	answerAt(h, id, "ready", ConfirmYes)
	answerAt(h, id, "quorum", ConfirmYes)
	run := h.await(id, RunbookFailed)
	var denied []string
	for _, s := range run.Steps {
		if s.Status == stepDenied || s.Status == stepFailed {
			denied = append(denied, s.Status+" "+s.ID)
		}
	}
	if !slices.Equal(denied, []string{"denied node-healthy-before"}) {
		t.Errorf("steps %v; want node-healthy-before denied", denied)
	}
	if got := tal.checked(); len(got) != 0 {
		t.Errorf("the plugin checked %v; want nothing", got)
	}
	if got := agents.all(); !reflect.DeepEqual(got, [][]string{talosHealth}) {
		t.Errorf("ran %q; want the health check before it only", got)
	}
	reads := h.auditedOn(policy.PluginCommandRead, "talos/node_check")
	if len(reads) != 1 || reads[0].Decision != string(policy.Deny) || reads[0].Target != "talos/node_check" ||
		!strings.Contains(string(reads[0].Detail), `"args":{"node":"192.0.2.50"}`) {
		t.Fatalf("plugin.command.read entries = %+v; want one denial naming the node", reads)
	}
}
