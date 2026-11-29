// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

const (
	// typeCall is an exec plugin of protocol 2 calling a host function:
	// the hub answers typeCallResult with the same id.
	typeCall       = "call"
	typeCallResult = "call.result"
	// maxExecCalls caps an exec plugin's host calls in flight; one more is
	// answered busy.
	maxExecCalls = 4
)

// handleCall runs an exec plugin's call message, apart from its read loop,
// and answers it with a call.result. A WASM plugin calls through
// hearth.call; a plugin of protocol 1, or one on a device, has no call. The
// network functions are not offered: an exec plugin has its own network.
func (p *plugin) handleCall(pr *proc, m message) error {
	switch {
	case p.m.IsWasm():
		return violation("call from a WASM plugin: it calls through hearth.call")
	case p.m.Protocol < 2:
		return violation("call from a plugin of protocol %d", p.m.Protocol)
	case p.pol == nil:
		return violation("call where no host function is offered")
	case m.ID == "":
		return violation("call without an id")
	}
	if !pr.takeCall(p.now()) {
		return violation("more than %d host calls a second", maxHostRate)
	}
	select {
	case pr.calls <- struct{}{}:
	default:
		pr.reply(message{Type: typeCallResult, ID: m.ID, Error: "busy: too many host calls in flight"})
		return nil
	}
	fn, req := m.Fn, []byte(m.Req)
	go func() {
		defer func() { <-pr.calls }()
		var (
			result any
			err    error
		)
		if isHostFunc(fn) {
			result, err = p.hostService(pr.ctx, fn, req)
		} else {
			err = p.denyHostCall(pr.ctx, fn, "no host function %.64q for exec plugins", fn)
		}
		r := message{Type: typeCallResult, ID: m.ID, OK: err == nil}
		if err != nil {
			r.Error = err.Error()
		} else if b, merr := json.Marshal(result); merr == nil {
			r.Result = b
		}
		pr.reply(r)
	}()
	return nil
}

// denyHostCall audits a denied call of function name, which is no host
// function this plugin may call.
func (p *plugin) denyHostCall(ctx context.Context, name, format string, args ...any) error {
	scrub := p.scrubber()
	if !idRE().MatchString(name) || scrub.ScrubFold(name) != name {
		name = "invalid"
	}
	reason := scrub.ScrubFold(fmt.Sprintf(format, args...))
	return p.pol.Do(ctx, policy.Request{
		ActorKind: policy.ActorHub, ActorID: actorID, Action: policy.PluginHostCall,
		Target: p.m.Name + "/" + name,
		Detail: map[string]any{"plugin": p.m.Name, "version": p.m.Version, "function": name},
		Precheck: func(context.Context) error {
			return fmt.Errorf("plugin %s: %s: %w", p.m.Name, reason, policy.ErrDenied)
		},
	}, func(context.Context) error { return policy.ErrDenied })
}

// takeCall counts a host call against maxHostRate a second.
func (pr *proc) takeCall(now time.Time) bool {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	if now.Sub(pr.callStart) >= time.Second {
		pr.callStart, pr.callCount = now, 0
	}
	pr.callCount++
	return pr.callCount <= maxHostRate
}

// reply queues m for the plugin's stdin; a plugin that stopped reading it
// is stopped.
func (pr *proc) reply(m message) {
	select {
	case pr.send <- line(m):
	case <-pr.dead:
	default:
		pr.cancel(fmt.Errorf("plugin stopped reading its stdin"))
	}
}
