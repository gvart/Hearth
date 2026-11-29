// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// errNoPluginChecks fails a plugin_check on a hub that runs no hub plugins.
var errNoPluginChecks = errors.New("this hub runs no hub plugins")

// pluginCheck is a runbook check that runs a read command a hub plugin
// declares and reads its result: it passes when the command did what it was
// asked (outcome done) and, with a field, when that field of its data has
// the value equals names (true by default). An outcome unknown or partial
// fails it, and it is polled again.
type pluginCheck struct {
	plugin, instance, command string
	args                      json.RawMessage
	// field is a dot path into the result's data; "" checks only that the
	// command succeeded.
	field  string
	equals json.RawMessage
}

// run runs the command once. A plugin or command that is not there, or a
// command of a class other than read, is refused: the decision was on
// plugin.command.read.
func (c *pluginCheck) run(ctx context.Context, p Plugins) (bool, error) {
	action, declared := p.CommandPolicy(c.plugin, c.command)
	switch {
	case !declared:
		return false, fmt.Errorf("plugin %s declares no command %s", c.plugin, c.command)
	case action != policy.PluginCommandRead:
		return false, fmt.Errorf("plugin %s command %s is not a read command: a plugin_check runs read commands only", c.plugin, c.command)
	}
	res, err := p.RunGranted(ctx, c.plugin, plugins.CommandRequest{Command: c.command, Instance: c.instance, Args: c.args})
	if err != nil {
		return true, fmt.Errorf("plugin %s command %s: %w", c.plugin, c.command, err)
	}
	if res.Outcome != "" && res.Outcome != plugins.OutcomeDone {
		return true, fmt.Errorf("plugin %s command %s: outcome %s", c.plugin, c.command, res.Outcome)
	}
	if c.field == "" {
		return true, nil
	}
	got, ok := dataField(res.Data, c.field)
	if !ok {
		return true, fmt.Errorf("plugin %s command %s: its data has no %s", c.plugin, c.command, c.field)
	}
	if !bytes.Equal(compactJSON(got), c.equals) {
		return true, fmt.Errorf("plugin %s command %s: %s is %s, not %s", c.plugin, c.command, c.field, truncateText(string(compactJSON(got)), 128), c.equals)
	}
	return true, nil
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// dataField is the value at the dot path field of the JSON object data.
func dataField(data json.RawMessage, field string) (json.RawMessage, bool) {
	cur := data
	for _, part := range strings.Split(field, ".") {
		var obj map[string]json.RawMessage
		if json.Unmarshal(cur, &obj) != nil {
			return nil, false
		}
		v, ok := obj[part]
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// buildPluginCheck builds a runbook's plugin_check. It runs on the hub (the
// plugin's instance may run on another master: the command is forwarded
// there).
func buildPluginCheck(p Params) (Trigger, error) {
	var cfg struct {
		Plugin   string         `yaml:"plugin"`
		Instance string         `yaml:"instance"`
		Command  string         `yaml:"command"`
		Args     map[string]any `yaml:"args"`
		Field    string         `yaml:"field"`
		Equals   yaml.Node      `yaml:"equals"`
	}
	if err := p.Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.Plugin == "" || cfg.Command == "" {
		return nil, errors.New("plugin and command are required: a read command the plugin declares")
	}
	c := &pluginCheck{plugin: cfg.Plugin, instance: cfg.Instance, command: cfg.Command, field: cfg.Field}
	if len(cfg.Args) > 0 {
		b, err := json.Marshal(cfg.Args)
		if err != nil {
			return nil, fmt.Errorf("args: %w", err)
		}
		c.args = b
	}
	if err := plugins.CheckRequest(plugins.CommandRequest{Command: c.command, Args: c.args}); err != nil {
		return nil, err
	}
	switch {
	case !cfg.Equals.IsZero() && cfg.Field == "":
		return nil, errors.New("equals needs field: the field of the command's data it compares")
	case cfg.Field != "" && cfg.Equals.IsZero():
		c.equals = json.RawMessage("true")
	case cfg.Field != "":
		var v any
		if err := cfg.Equals.Decode(&v); err != nil {
			return nil, fmt.Errorf("equals: %w", err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("equals: want a JSON value: %w", err)
		}
		c.equals = b
	}
	what := fmt.Sprintf("plugin %s command %s succeeds", c.plugin, c.command)
	if c.field != "" {
		what = fmt.Sprintf("plugin %s command %s gives %s = %s", c.plugin, c.command, c.field, c.equals)
	}
	return &checkTrigger{what: what, target: c.plugin + "/" + c.command, pluginCheck: c}, nil
}
