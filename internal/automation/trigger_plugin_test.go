// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// fakeStates is entity on of device desk of plugin lamp.
type fakeStates struct {
	mu    sync.Mutex
	state json.RawMessage
	ok    bool
}

func (f *fakeStates) set(state string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state, f.ok = json.RawMessage(state), ok
}

func (f *fakeStates) EntityState(_ context.Context, plugin, device, entity string) (json.RawMessage, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if plugin != "lamp" || device != "desk" || entity != "on" {
		return nil, false
	}
	return f.state, f.ok
}

func TestPluginStateTrigger(t *testing.T) {
	clock := newFakeClock(time.Unix(0, 0))
	states := &fakeStates{}
	states.set("false", true)
	deps := TriggerDeps{Clock: clock, PluginStates: states}
	tr := mustBuildTrigger(t, deps, "type: plugin_state\nplugin: lamp\ndevice: desk\nentity: \"on\"\nto: true\n")
	w := watch(t, tr)
	step := func(state string, ok bool) {
		clock.waitForWaiter(t)
		states.set(state, ok)
		clock.Advance(defaultPluginStateEvery)
	}
	step("false", true) // unchanged
	step("true", true)  // fires
	step("true", false) // not reported: nothing
	step(" true ", true)
	step("false", true) // a change, but not to true
	clock.waitForWaiter(t)
	got := w.fired()
	if len(got) != 1 || got[0]["State"] != "true" || got[0]["Previous"] != "false" {
		t.Errorf("fired %v, want once, false to true", got)
	}
	for _, src := range []string{
		"type: plugin_state\nplugin: lamp\ndevice: desk\n",
		"type: plugin_state\nplugin: lamp\ndevice: desk\nentity: x\nevery: 10ms\n",
	} {
		if _, err := buildTrigger(t, deps, src); err == nil {
			t.Errorf("built %q", src)
		}
	}
	if err := mustBuildTrigger(t, TriggerDeps{Clock: clock}, "type: plugin_state\nplugin: a\ndevice: b\nentity: c\n").
		Watch(t.Context(), func(map[string]any) {}); err == nil {
		t.Error("watched without plugins")
	}
}

// runCheck runs c once under a decision on action.
func runPluginCheck(t *testing.T, c *pluginCheck, p Plugins, action policy.Action) error {
	t.Helper()
	pol := policy.NewWithConfig(&auditLog{}, nil, policy.Config{})
	return pol.Do(t.Context(), policy.Request{ActorKind: policy.ActorAutomation, ActorID: "rb", Action: action},
		func(ctx context.Context) error {
			_, err := c.run(ctx, p)
			return err
		})
}

// resultPlugins answers every command with res.
type resultPlugins struct {
	*fakePlugins
	res plugins.CommandResult
}

func (r resultPlugins) RunGranted(ctx context.Context, plugin string, req plugins.CommandRequest) (plugins.CommandResult, error) {
	if _, err := r.fakePlugins.RunGranted(ctx, plugin, req); err != nil {
		return plugins.CommandResult{}, err
	}
	return r.res, nil
}

func TestPluginCheck(t *testing.T) {
	build := func(src string) *pluginCheck {
		t.Helper()
		tr := mustBuildRunbookCheck(t, src)
		return tr.pluginCheck
	}
	data := plugins.CommandResult{Data: json.RawMessage(`{"node":{"ready":true,"version":"1.2"}}`)}
	ok := resultPlugins{lampPlugins(), data}
	for _, tc := range []struct {
		name, src string
		p         Plugins
		want      string
	}{
		{"succeeds", "plugin: lamp\ncommand: status\n", ok, ""},
		{"field true", "plugin: lamp\ncommand: status\nfield: node.ready\n", ok, ""},
		{"field equals", "plugin: lamp\ncommand: status\nfield: node.version\nequals: \"1.2\"\n", ok, ""},
		{"field differs", "plugin: lamp\ncommand: status\nfield: node.version\nequals: \"1.3\"\n", ok, `is "1.2", not "1.3"`},
		{"no field", "plugin: lamp\ncommand: status\nfield: node.gone\n", ok, "has no node.gone"},
		{"unknown outcome", "plugin: lamp\ncommand: status\n", resultPlugins{lampPlugins(), plugins.CommandResult{Outcome: plugins.OutcomeUnknown}}, "outcome unknown"},
		{"not a read command", "plugin: lamp\ncommand: turn_on\n", ok, "not a read command"},
		{"undeclared", "plugin: lamp\ncommand: nope\n", ok, "declares no command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runPluginCheck(t, build(tc.src), tc.p, policy.PluginCommandRead)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("check = %v, want %q", err, tc.want)
			}
		})
	}
	// Outside a read decision the plugin refuses it.
	if err := runPluginCheck(t, build("plugin: lamp\ncommand: status\n"), ok, policy.RunbookCheck); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("check without the grant = %v", err)
	}
	if c := build("plugin: lamp\ncommand: status\n"); c == nil {
		t.Fatal("no check")
	}
	if a, target := checkAction(&checkTrigger{pluginCheck: &pluginCheck{}, target: "lamp/status"}); a != policy.PluginCommandRead || target != "lamp/status" {
		t.Errorf("checkAction = %s %s", a, target)
	}
}

// mustBuildRunbookCheck builds a plugin_check from its YAML fields.
func mustBuildRunbookCheck(t *testing.T, src string) *checkTrigger {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("type: plugin_check\n"+src), &doc); err != nil {
		t.Fatal(err)
	}
	var errs []error
	c, _ := parseRunbookCheck(doc.Content[0], &RunbookStep{ID: "s"}, &errs)
	if len(errs) > 0 || c == nil {
		t.Fatalf("build %q: %v", src, errs)
	}
	return c
}
