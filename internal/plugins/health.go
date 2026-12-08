// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Instance health: whether an instance of a hub plugin answers, as the last
// read of it said. The hub never runs a command for it: it keeps what the
// reads someone ran (a plugin page's status view, an automation, MCP) were
// answered, so a platform is shown Connected only once its plugin answered.

// Health statuses.
const (
	HealthOK    = "ok"
	HealthError = "error"
)

// InstanceHealth is what the last read command of an instance was answered.
type InstanceHealth struct {
	// Status is ok or error.
	Status string `json:"status"`
	// Error is why, for error: the plugin's error, scrubbed of its secrets.
	Error string `json:"error,omitempty"`
	// Command is the read it is from, and At when it was answered.
	Command string    `json:"command"`
	At      time.Time `json:"at"`
}

// recordHealth keeps what the plugin answered req, a command of it, as the
// health of req's instance: only a read of the whole instance (no device,
// no args) counts, so a write refused, a device not found, or a read of one
// thing that is gone (the logs of a deleted pod, a node checked during a
// drain) never marks a connection down. err is the command's error, nil if
// it was answered; a command the hub never sent (busy, not running), or
// whose caller's ctx ended (it gave up, or its deadline passed), says
// nothing of the instance.
func (p *plugin) recordHealth(ctx context.Context, req CommandRequest, res CommandResult, err error) {
	spec, ok := p.m.command(req.Command)
	if !ok || spec.Class != policy.Read || req.Device != "" || req.DryRun || !noArgs(req.Args) {
		return
	}
	if ctx.Err() != nil || errors.Is(err, ErrBusy) || errors.Is(err, ErrUnavailable) || errors.Is(err, context.Canceled) {
		return
	}
	h := InstanceHealth{Status: HealthOK, Command: req.Command, At: p.now()}
	switch {
	case err != nil:
		h.Status, h.Error = HealthError, err.Error()
	default:
		if reason := dataError(res.Data); reason != "" {
			h.Status, h.Error = HealthError, reason
		}
	}
	id := req.Instance
	if id == "" {
		id = DefaultInstance
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.health == nil {
		p.health = map[string]InstanceHealth{}
	}
	p.health[id] = h
}

// noArgs reports whether args name nothing: absent, null or {}.
func noArgs(args json.RawMessage) bool {
	switch string(bytes.TrimSpace(args)) {
	case "", "null", "{}":
		return true
	}
	var m map[string]json.RawMessage
	return json.Unmarshal(args, &m) == nil && len(m) == 0
}

// dataError is the error a protocol 2 result's data names at its top level
// ({"error": "..."}), as a status view answers an instance that cannot reach
// what it connects to; "" for none.
func dataError(data json.RawMessage) string {
	var d struct {
		Error any `json:"error"`
	}
	if len(data) == 0 || json.Unmarshal(data, &d) != nil {
		return ""
	}
	s, _ := d.Error.(string)
	return truncate(s, 1024)
}

// healthOf is the health of instance id, nil if no read answered it since
// the plugin started.
func (p *plugin) healthOf(id string) *InstanceHealth {
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.health[id]
	if !ok {
		return nil
	}
	return &h
}
