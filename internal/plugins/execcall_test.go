// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// An exec plugin's host calls beyond maxExecCalls in flight are answered
// busy; beyond maxHostRate a second, the plugin is stopped (a violation).
func TestExecCallLimits(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	p, _ := hostPlugin(t, "p", &Permissions{KV: "1KiB"}, HostDeps{KV: &fakeKV{}})
	p.m.Runtime = RuntimeExec
	p.now = func() time.Time { return now }
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	pr := &proc{send: make(chan []byte, 64), dead: make(chan struct{}), cancel: cancel, ctx: ctx, calls: make(chan struct{}, maxExecCalls)}
	for range maxExecCalls {
		pr.calls <- struct{}{} // maxExecCalls in flight
	}
	for i := range maxHostRate {
		if err := p.handleCall(pr, message{Type: typeCall, ID: fmt.Sprint(i), Fn: hostKVGet, Req: json.RawMessage(`{"key":"k"}`)}); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		var r message
		if err := json.Unmarshal(<-pr.send, &r); err != nil || r.Type != typeCallResult || r.OK || !strings.HasPrefix(r.Error, "busy") {
			t.Fatalf("call %d with %d in flight answered %+v, want busy", i, maxExecCalls, r)
		}
	}
	err := p.handleCall(pr, message{Type: typeCall, ID: "over", Fn: hostKVGet, Req: json.RawMessage(`{"key":"k"}`)})
	if err == nil || !strings.Contains(err.Error(), "a second") {
		t.Fatalf("call %d in a second = %v, want a violation", maxHostRate+1, err)
	}
	// The next second, with a call slot free, a call runs.
	now = now.Add(time.Second)
	<-pr.calls
	if err := p.handleCall(pr, message{Type: typeCall, ID: "next", Fn: hostKVGet, Req: json.RawMessage(`{"key":"k"}`)}); err != nil {
		t.Fatal(err)
	}
	var r message
	if err := json.Unmarshal(<-pr.send, &r); err != nil || r.ID != "next" || !r.OK {
		t.Errorf("a call within the limits answered %+v", r)
	}
}

// An exec plugin of protocol 2 calls the host functions its manifest grants
// with a call message; the network functions are not offered to it, and one
// of protocol 1 has no call.
func TestExecCall(t *testing.T) {
	kv := &fakeKV{}
	man := helperManifest(t, "execp", "v2")
	man.Protocol = 2
	man.Commands = append(man.Commands, CommandSpec{Name: "call", Class: policy.Read})
	man.Permissions = &Permissions{KV: "1KiB"}
	old := helperManifest(t, "execold", "v1")
	old.Commands = append(old.Commands, CommandSpec{Name: "call", Class: policy.Read})
	m, audit := startManagerWith(t, policy.Config{}, HostDeps{KV: kv}, man, old)
	waitFor(t, "the plugins", func() bool {
		return status(m, "execp").State == StateRunning && status(m, "execold").State == StateRunning
	})
	callFn := func(plugin, fn string, req map[string]any) (string, error) {
		res, err := run(t, m, plugin, "call", map[string]any{"fn": fn, "req": req})
		return res.Output, err
	}
	if out, err := callFn("execp", hostKVPut, map[string]any{"key": "k", "value": []byte("v")}); err != nil || out != "ok {}" {
		t.Fatalf("kv.put = %q, %v", out, err)
	}
	if out, err := callFn("execp", hostKVGet, map[string]any{"key": "k"}); err != nil || out != `ok {"found":true,"value":"dg=="}` {
		t.Errorf("kv.get = %q, %v", out, err)
	}
	for _, fn := range []string{hostHTTP, hostNetDial, hostTLSDial, hostNotifySend} {
		if out, err := callFn("execp", fn, map[string]any{"url": "http://127.0.0.1:1"}); err != nil || !strings.HasPrefix(out, "error ") {
			t.Errorf("%s from an exec plugin = %q, %v, want refused", fn, out, err)
		}
	}
	if d := audit.find(string(policy.PluginHostCall), policy.Deny); len(d) != 4 {
		t.Errorf("denials audited = %d, want 4", len(d))
	}
	// Protocol 1: a call is a protocol violation, and restarts it.
	restarts := status(m, "execold").Restarts
	if out, err := callFn("execold", hostKVGet, map[string]any{"key": "k"}); err == nil {
		t.Errorf("a call from a protocol 1 plugin answered %q", out)
	}
	waitFor(t, "the protocol 1 plugin restarted", func() bool { return status(m, "execold").Restarts > restarts })
}
