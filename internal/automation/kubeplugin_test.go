// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// manualAutomation is an automation id with a manual trigger and action.
func manualAutomation(id, action string) string {
	return "id: " + id + "\ntriggers:\n  - id: go\n    type: manual\nactions:\n" + action
}

// pluginsByName stands in for the hub's plugins, each by its name.
type pluginsByName map[string]Plugins

func (f pluginsByName) CommandPolicy(plugin, command string) (policy.Action, bool) {
	if p, ok := f[plugin]; ok {
		return p.CommandPolicy(plugin, command)
	}
	return policy.PluginCommandDangerous, false
}

func (f pluginsByName) RunGranted(ctx context.Context, plugin string, req plugins.CommandRequest) (plugins.CommandResult, error) {
	if p, ok := f[plugin]; ok {
		return p.RunGranted(ctx, plugin, req)
	}
	return plugins.CommandResult{}, fmt.Errorf("no plugin %q", plugin)
}

func (f pluginsByName) AuditArgs(plugin string, req plugins.CommandRequest) map[string]any {
	if p, ok := f[plugin]; ok {
		return p.AuditArgs(plugin, req)
	}
	return nil
}

// fakeKubePlugin stands in for the official Kubernetes plugin of the
// recipes, its instance lab: node_check (read) passes for a node in ready,
// and delete_node (dangerous) records the node. Each runs only inside its
// decision, as *plugins.Manager does.
type fakeKubePlugin struct {
	ready   []string
	mu      sync.Mutex
	deleted []string
}

func (f *fakeKubePlugin) CommandPolicy(plugin, command string) (policy.Action, bool) {
	switch {
	case plugin != "kubernetes":
		return policy.PluginCommandDangerous, false
	case command == "node_check":
		return policy.PluginCommandRead, true
	case command == "delete_node":
		return policy.PluginCommandDangerous, true
	}
	return policy.PluginCommandDangerous, false
}

// AuditArgs are the node, as the plugin's manifest names it.
func (f *fakeKubePlugin) AuditArgs(plugin string, req plugins.CommandRequest) map[string]any {
	if _, ok := f.CommandPolicy(plugin, req.Command); !ok {
		return nil
	}
	return pickArgs(req.Args, []string{"node"})
}

func (f *fakeKubePlugin) RunGranted(ctx context.Context, plugin string, req plugins.CommandRequest) (plugins.CommandResult, error) {
	if a, ok := f.CommandPolicy(plugin, req.Command); !ok || !policy.Granted(ctx, a) {
		return plugins.CommandResult{}, policy.ErrDenied
	}
	if req.Instance != "lab" {
		return plugins.CommandResult{}, fmt.Errorf("no instance %q", req.Instance)
	}
	var args struct{ Node string }
	if err := json.Unmarshal(req.Args, &args); err != nil {
		return plugins.CommandResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Command == "delete_node" {
		f.deleted = append(f.deleted, args.Node)
		return plugins.CommandResult{Outcome: plugins.OutcomeDone}, nil
	}
	if !slices.Contains(f.ready, args.Node) {
		return plugins.CommandResult{}, fmt.Errorf("node %s is not Ready", args.Node)
	}
	return plugins.CommandResult{Outcome: plugins.OutcomeDone}, nil
}

// auditedOn are the audit entries of action on target.
func (h *rbHarness) auditedOn(action policy.Action, target string) []store.AuditEntry {
	var out []store.AuditEntry
	for _, e := range h.audited(action) {
		if e.Target == target {
			out = append(out, e)
		}
	}
	return out
}
