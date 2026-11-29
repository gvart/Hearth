// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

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
