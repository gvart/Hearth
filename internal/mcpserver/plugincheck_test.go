// SPDX-License-Identifier: AGPL-3.0-only

package mcpserver

import (
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

func (p *fakePlugins) CommandPolicy(name, command string) (policy.Action, bool) {
	if name != "lamp" {
		return policy.PluginCommandDangerous, false
	}
	for _, c := range lampCommands {
		if c.Name == command {
			return policy.Action("plugin.command." + string(c.Class)), true
		}
	}
	return policy.PluginCommandDangerous, false
}

// plugin_check runs read commands only: any other class is refused before
// it is decided, and never reaches the plugin.
func TestPluginCheckReadsOnly(t *testing.T) {
	f, pl := pluginFixture(t, policy.Config{})
	c := f.mustConnect(t, "admin-token")
	text, isErr := call(t, c, "plugin_check", map[string]any{"plugin": "lamp", "command": "status", "instance": "home"})
	if isErr || !strings.Contains(text, `"outcome": "done"`) {
		t.Fatalf("plugin_check status = %q (error %v)", text, isErr)
	}
	if e := f.lastAudit(t); e.Action != string(policy.PluginCommandRead) || e.Decision != policy.Allow {
		t.Errorf("audit = %+v", e)
	}
	for _, cmd := range []string{"turn_on", "reflash"} {
		if text, isErr := call(t, c, "plugin_check", map[string]any{"plugin": "lamp", "command": cmd}); !isErr {
			t.Errorf("plugin_check %s = %q, want refused", cmd, text)
		}
	}
	if got := pl.calls(); len(got) != 1 {
		t.Errorf("ran %q, want status only", got)
	}
}

func TestPluginState(t *testing.T) {
	f, _ := pluginFixture(t, policy.Config{})
	c := f.mustConnect(t, "reader-token")
	text, isErr := call(t, c, "plugin_state", map[string]any{"plugin": "lamp", "device": "desk"})
	if isErr || !strings.Contains(text, `"entity": "on"`) || !strings.Contains(text, `"state": true`) {
		t.Fatalf("plugin_state = %q (error %v)", text, isErr)
	}
	if e := f.lastAudit(t); e.Action != string(policy.DeviceRead) || e.Target != "plugins/lamp" || e.Decision != policy.Allow {
		t.Errorf("audit = %+v", e)
	}
	if text, isErr := call(t, c, "plugin_state", map[string]any{"plugin": "nope"}); !isErr {
		t.Errorf("plugin_state of no plugin = %q", text)
	}
}
