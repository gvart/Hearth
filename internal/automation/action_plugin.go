// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// Plugins runs the commands of the hub's exec plugins: *plugins.Manager.
// RunGranted must not audit: the runtime runs it inside its own policy
// decision, and it refuses to run outside one.
type Plugins interface {
	// CommandPolicy is the policy action of a plugin's command, of the class
	// its manifest declares; declared is false for a plugin or command the
	// hub does not have.
	CommandPolicy(plugin, command string) (action policy.Action, declared bool)
	RunGranted(ctx context.Context, plugin string, req plugins.CommandRequest) (plugins.CommandResult, error)
	// AuditArgs are the args of a command its manifest names for the audit:
	// RunGranted records none, so the decision on it does.
	AuditArgs(plugin string, req plugins.CommandRequest) map[string]any
}

// argsAuditor is an action whose decision records some of its args.
type argsAuditor interface {
	auditArgs() map[string]any
}

// withAuditArgs puts the args impl names for the audit into detail.
func withAuditArgs(detail map[string]any, impl any) {
	if a, ok := impl.(argsAuditor); ok {
		if args := a.auditArgs(); args != nil {
			detail["args"] = args
		}
	}
}

// pluginAction runs a command an exec plugin's manifest declares. Its
// policy action is plugin.command.<class>, of the class the manifest
// declares: the automation never chooses it. A command the hub's plugins do
// not declare is plugin.command.dangerous, and denied. The class is looked
// up each time it is asked for, not when the file loads: a plugin installed,
// started or updated since is decided by the manifest the hub has now.
type pluginAction struct {
	plugins         Plugins
	plugin, command string
	// instance is the plugin's instance it is for: required by a plugin of
	// more than one.
	instance string
	device   Text
	// target is plugin/command, then @device when the action names one.
	target Text
	args   json.RawMessage
}

func buildPluginCommand(p Params, pl Plugins) (Action, error) {
	var cfg struct {
		Plugin   string         `yaml:"plugin"`
		Command  string         `yaml:"command"`
		Instance string         `yaml:"instance"`
		Device   string         `yaml:"device"`
		Args     map[string]any `yaml:"args"`
	}
	if err := p.Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.Plugin == "" {
		return nil, errors.New("plugin is required")
	}
	if strings.Contains(cfg.Instance, "{{") {
		return nil, errors.New("instance may not be a template")
	}
	if cfg.Command == "" {
		return nil, errors.New("command is required")
	}
	a := &pluginAction{plugins: pl, plugin: cfg.Plugin, command: cfg.Command, instance: cfg.Instance}
	// The class follows from these alone: neither may be a template.
	if strings.Contains(cfg.Plugin, "{{") || strings.Contains(cfg.Command, "{{") {
		return nil, errors.New("plugin and command may not be templates")
	}
	var err error
	if a.device, err = p.Text(cfg.Device, "device"); err != nil {
		return nil, err
	}
	target := cfg.Plugin + "/" + cfg.Command
	if cfg.Device != "" {
		target += "@" + cfg.Device
	}
	if a.target, err = p.Text(target, "device"); err != nil {
		return nil, err
	}
	if len(cfg.Args) > 0 {
		if a.args, err = json.Marshal(cfg.Args); err != nil {
			return nil, fmt.Errorf("args: %w", err)
		}
	}
	return a, nil
}

func (a *pluginAction) Describe() string {
	d := fmt.Sprintf("run command %s of plugin %s", a.command, a.plugin)
	if a.device.raw != "" {
		d += fmt.Sprintf(" on its device %s", a.device)
	}
	_, declared := a.class()
	switch {
	case a.plugins == nil:
		return d + "; its class is the one the plugin's manifest declares on the hub"
	case !declared:
		return d + "; this hub's plugins declare no such command, so it is denied"
	}
	return d
}

// auditArgs are the args the command's manifest names for the audit, as
// the web UI's command records them.
func (a *pluginAction) auditArgs() map[string]any {
	if a.plugins == nil {
		return nil
	}
	return a.plugins.AuditArgs(a.plugin, plugins.CommandRequest{Command: a.command, Instance: a.instance, Args: a.args})
}

func (a *pluginAction) Policy() policy.Action {
	action, _ := a.class()
	return action
}

// class is the policy action of the command, of the class the hub's plugins
// declare for it now, and whether they declare it: plugin.command.dangerous,
// and false, when they do not.
func (a *pluginAction) class() (policy.Action, bool) {
	if a.plugins == nil {
		return policy.PluginCommandDangerous, false
	}
	return a.plugins.CommandPolicy(a.plugin, a.command)
}

// Target is plugin/command, as the web UI's commands are audited, then
// @device, rendered, when the action names a device: the audit entry and an
// approval show what the command is for.
func (a *pluginAction) Target() Text  { return a.target }
func (a *pluginAction) texts() []Text { return []Text{a.device} }

// Precheck refuses, before policy decides, a command the hub's plugins do
// not declare: it is audited as a denied dangerous command, as the web UI's.
func (a *pluginAction) Precheck(context.Context, Event) error {
	if a.plugins == nil {
		return fmt.Errorf("this hub runs no plugin %s: %w", a.plugin, policy.ErrDenied)
	}
	if _, declared := a.class(); !declared {
		return fmt.Errorf("plugin %s declares no command %q on this hub: %w", a.plugin, a.command, policy.ErrDenied)
	}
	return nil
}

// Run sends the command. The runtime calls it inside the policy decision on
// it, which RunGranted checks.
func (a *pluginAction) Run(ctx context.Context, ev Event) error {
	if a.plugins == nil {
		return definiteFailure{fmt.Errorf("this hub runs no plugin %s", a.plugin)}
	}
	device, err := a.device.Render(ctx, ev)
	if err != nil {
		return err
	}
	if a.device.raw != "" && device == "" {
		// Sent without a device, it could act on more than the action names.
		return definiteFailure{fmt.Errorf("device %s rendered empty: the command was not sent", a.device)}
	}
	res, err := a.plugins.RunGranted(ctx, a.plugin, plugins.CommandRequest{Command: a.command, Instance: a.instance, Device: device, Args: a.args})
	switch {
	case err == nil && (res.Outcome == plugins.OutcomeUnknown || res.Outcome == plugins.OutcomePartial):
		// The plugin answered that it cannot tell whether it acted, or that
		// it did only some of it, such as a drain that evicted some pods:
		// a person looks before anything runs again.
		return fmt.Errorf("%w: plugin %s command %s answered %s: %s", ErrOutcomeUnknown, a.plugin, a.command, res.Outcome, res.Output)
	case err == nil, errors.Is(err, policy.ErrDenied):
		return err
	case errors.Is(err, plugins.ErrNotFound), errors.Is(err, plugins.ErrNotStarted), errors.Is(err, plugins.ErrBadRequest),
		errors.Is(err, plugins.ErrBusy), errors.Is(err, plugins.ErrCommandFailed):
		// The plugin never got it (it is not running here yet, say), or
		// answered that it failed.
		return definiteFailure{err}
	}
	// Sent and not answered: the plugin stopped or did not answer in time,
	// maybe after it acted.
	return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
}
