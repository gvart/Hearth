// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.yaml.in/yaml/v3"
)

// PluginStates reads the state of an entity a hub plugin reports, for the
// plugin_state trigger: the hub's plugins, as the cluster runs them.
type PluginStates interface {
	// EntityState is the last state of entity of device of plugin, and
	// whether the plugin reports that entity now.
	EntityState(ctx context.Context, plugin, device, entity string) (json.RawMessage, bool)
}

// defaultPluginStateEvery is how often a plugin_state trigger reads the
// state when its every is not set.
const defaultPluginStateEvery = 10 * time.Second

// pluginStateTrigger fires when an entity of a plugin's device changes state:
// to any new state, or to the one its to names. The first state it reads is
// where it starts from, and fires nothing; an entity the plugin stops
// reporting changes nothing.
type pluginStateTrigger struct {
	plugin, device, entity string
	// to is the state, as JSON, it fires on; nil for any change.
	to     json.RawMessage
	every  time.Duration
	states PluginStates
	clock  Clock
	log    *slog.Logger
}

func buildPluginState(p Params, deps TriggerDeps) (Trigger, error) {
	var cfg struct {
		Plugin string        `yaml:"plugin"`
		Device string        `yaml:"device"`
		Entity string        `yaml:"entity"`
		To     yaml.Node     `yaml:"to"`
		Every  time.Duration `yaml:"every"`
	}
	if err := p.Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.Plugin == "" || cfg.Device == "" || cfg.Entity == "" {
		return nil, errors.New("plugin, device and entity are required: as the plugin reports them")
	}
	t := &pluginStateTrigger{
		plugin: cfg.Plugin, device: cfg.Device, entity: cfg.Entity, every: cfg.Every,
		states: deps.PluginStates, clock: deps.Clock, log: deps.Log,
	}
	if t.every == 0 {
		t.every = defaultPluginStateEvery
	}
	if t.every < minEvery {
		return nil, fmt.Errorf("every must be at least %s", minEvery)
	}
	if !cfg.To.IsZero() {
		var v any
		if err := cfg.To.Decode(&v); err != nil {
			return nil, fmt.Errorf("to: %w", err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("to: want a JSON value: %w", err)
		}
		t.to = b
	}
	return t, nil
}

func (t *pluginStateTrigger) Describe() string {
	to := "changes"
	if t.to != nil {
		to = "becomes " + string(t.to)
	}
	return fmt.Sprintf("fires when entity %s of %s/%s %s (read every %s)", t.entity, t.plugin, t.device, to, t.every)
}

func (t *pluginStateTrigger) Sample() map[string]any {
	return map[string]any{"Plugin": t.plugin, "Device": t.device, "Entity": t.entity, "State": "true", "Previous": "false"}
}

func (t *pluginStateTrigger) Watch(ctx context.Context, fire FireFunc) error {
	if t.states == nil {
		return errors.New("this hub runs no hub plugins")
	}
	var last json.RawMessage
	seen := false
	for {
		if state, ok := t.states.EntityState(ctx, t.plugin, t.device, t.entity); ok {
			state = compactJSON(state)
			if seen && !bytes.Equal(state, last) && (t.to == nil || bytes.Equal(state, t.to)) {
				fire(map[string]any{
					"Plugin": t.plugin, "Device": t.device, "Entity": t.entity,
					"State": string(state), "Previous": string(last),
				})
			}
			last, seen = state, true
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.clock.After(t.every):
		}
	}
}

// compactJSON is v compacted, so that the same state compares equal however
// it is spaced; v as it is if it is not JSON.
func compactJSON(v json.RawMessage) json.RawMessage {
	if len(v) == 0 {
		return json.RawMessage("null")
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, v); err != nil {
		return v
	}
	return buf.Bytes()
}
