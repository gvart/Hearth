// SPDX-License-Identifier: AGPL-3.0-only

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// Plugins are the hub's exec plugins: *plugins.Manager.
type Plugins interface {
	Plugins() []plugins.Status
	Command(ctx context.Context, actorKind, actorID, name string, req plugins.CommandRequest) (plugins.CommandResult, error)
	CommandPolicy(name, command string) (action policy.Action, declared bool)
}

// pluginTools are the tools of the hub's exec plugins; none without them.
func (s *session) pluginTools() []tool {
	if s.cfg.Plugins == nil {
		return nil
	}
	return []tool{
		newTool(policy.Read, "list_plugins",
			"List the hub's exec plugins: their state, the devices and entities (with their last state) each reports, "+
				"and the commands each declares with its policy class.",
			s.listPlugins),
		// Read: the lowest class a command may have. The class of each
		// command is its manifest's, and the token's scope caps it.
		newTool(policy.Read, "plugin_command",
			"Run a command an exec plugin declares, optionally for one of its devices. The command's policy class is "+
				"the one its manifest declares (list_plugins shows it): a dangerous one is usually held until an operator approves it.",
			s.pluginCommand),
		newTool(policy.Read, "plugin_check",
			"Run a read command a hub plugin declares, for one of its instances, and return its JSON data and outcome: "+
				"what a runbook's plugin_check step reads. Refused for a command of any other class.",
			s.pluginCheck),
		newTool(policy.Read, "plugin_state",
			"Read the last state of the entities a plugin's devices report, optionally of one device or entity, with the "+
				"Hearth device each plugin device is linked to.",
			s.pluginState),
	}
}

// pluginView is a plugin as list_plugins shows it: its status without the
// tail of its stderr, which only signed-in admins see.
type pluginView struct {
	Name     string                `json:"name"`
	Version  string                `json:"version"`
	State    string                `json:"state"`
	Error    string                `json:"error,omitempty"`
	Commands []plugins.CommandSpec `json:"commands"`
	Devices  []plugins.Device      `json:"devices"`
}

func (s *session) listPlugins(ctx context.Context, _ struct{}) (any, error) {
	out := []pluginView{}
	err := s.do(ctx, policy.Request{Action: policy.DeviceRead, Target: "plugins"}, func(context.Context) error {
		for _, p := range s.cfg.Plugins.Plugins() {
			out = append(out, pluginView{
				Name: p.Name, Version: p.Version, State: p.State, Error: p.Error, Commands: p.Commands, Devices: p.Devices,
			})
		}
		return nil
	})
	return out, err
}

type pluginCommandIn struct {
	Plugin   string         `json:"plugin" jsonschema:"the plugin's name, as list_plugins shows it"`
	Command  string         `json:"command" jsonschema:"a command the plugin declares"`
	Device   string         `json:"device,omitempty" jsonschema:"the plugin's device id the command is for, if any"`
	Instance string         `json:"instance,omitempty" jsonschema:"the plugin instance the command is for, if any (protocol 2 plugins)"`
	DryRun   bool           `json:"dry_run,omitempty" jsonschema:"say what the command would do, and do nothing: only for a command that declares dry_run"`
	Args     map[string]any `json:"args,omitempty" jsonschema:"the command's arguments: a JSON object"`
}

func (s *session) pluginCommand(ctx context.Context, in pluginCommandIn) (any, error) {
	var args json.RawMessage
	if len(in.Args) > 0 {
		var err error
		if args, err = json.Marshal(in.Args); err != nil {
			return nil, err
		}
	}
	// The manager decides and audits it, as this token, with the class the
	// manifest declares; the token's scope caps it.
	res, err := s.cfg.Plugins.Command(s.scoped(ctx), policy.ActorMCP, s.tok.Name, in.Plugin, plugins.CommandRequest{
		Command: in.Command, Device: in.Device, Instance: in.Instance, DryRun: in.DryRun, Args: args,
	})
	if err != nil {
		return nil, err
	}
	if len(res.Data) > 0 || res.Outcome != "" {
		return res, nil
	}
	if res.Output == "" {
		return "(the command printed nothing)", nil
	}
	return res.Output, nil
}

type pluginCheckIn struct {
	Plugin   string         `json:"plugin" jsonschema:"the plugin's name, as list_plugins shows it"`
	Command  string         `json:"command" jsonschema:"a read command the plugin declares"`
	Instance string         `json:"instance,omitempty" jsonschema:"the plugin instance the command is for, if any"`
	Args     map[string]any `json:"args,omitempty" jsonschema:"the command's arguments: a JSON object"`
}

// pluginCheck runs a read command, decided and audited as plugin.command.read
// for this token. A command of another class is refused before it is
// decided: plugin_check reads only.
func (s *session) pluginCheck(ctx context.Context, in pluginCheckIn) (any, error) {
	if action, declared := s.cfg.Plugins.CommandPolicy(in.Plugin, in.Command); declared && action != policy.PluginCommandRead {
		return nil, fmt.Errorf("plugin %s command %s is not a read command: use plugin_command", in.Plugin, in.Command)
	}
	var args json.RawMessage
	if len(in.Args) > 0 {
		var err error
		if args, err = json.Marshal(in.Args); err != nil {
			return nil, err
		}
	}
	res, err := s.cfg.Plugins.Command(s.scoped(ctx), policy.ActorMCP, s.tok.Name, in.Plugin, plugins.CommandRequest{
		Command: in.Command, Instance: in.Instance, Args: args,
	})
	if err != nil {
		return nil, err
	}
	outcome := res.Outcome
	if outcome == "" {
		outcome = plugins.OutcomeDone
	}
	return struct {
		Outcome string          `json:"outcome"`
		Data    json.RawMessage `json:"data,omitempty"`
		Output  string          `json:"output,omitempty"`
	}{outcome, res.Data, res.Output}, nil
}

type pluginStateIn struct {
	Plugin string `json:"plugin" jsonschema:"the plugin's name, as list_plugins shows it"`
	Device string `json:"device,omitempty" jsonschema:"one of its devices, by id; all if left out"`
	Entity string `json:"entity,omitempty" jsonschema:"one entity of that device, by id; all if left out"`
}

// pluginEntityState is an entity's state as plugin_state answers it.
type pluginEntityState struct {
	Device       string          `json:"device"`
	LinkedDevice string          `json:"linked_device,omitempty"`
	Entity       string          `json:"entity"`
	Name         string          `json:"name"`
	Unit         string          `json:"unit,omitempty"`
	State        json.RawMessage `json:"state"`
}

// pluginState reads what the plugin reported, decided and audited as a
// device read of the plugin.
func (s *session) pluginState(ctx context.Context, in pluginStateIn) (any, error) {
	out := []pluginEntityState{}
	err := s.do(ctx, policy.Request{Action: policy.DeviceRead, Target: "plugins/" + in.Plugin}, func(context.Context) error {
		for _, p := range s.cfg.Plugins.Plugins() {
			if p.Name != in.Plugin {
				continue
			}
			for _, d := range p.Devices {
				if in.Device != "" && d.ID != in.Device {
					continue
				}
				for _, e := range d.Entities {
					if in.Entity != "" && e.ID != in.Entity {
						continue
					}
					state := e.State
					if len(state) == 0 {
						state = json.RawMessage("null")
					}
					out = append(out, pluginEntityState{
						Device: d.ID, LinkedDevice: d.LinkedDevice, Entity: e.ID, Name: e.Name, Unit: e.Unit, State: state,
					})
				}
			}
			return nil
		}
		return fmt.Errorf("no plugin %q", in.Plugin)
	})
	return out, err
}
