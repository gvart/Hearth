// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// helperArg makes the test binary run as a plugin, in the mode after it.
const helperArg = "hearth-test-plugin"

// helperExe is a copy of the test binary the hub trusts whatever the umask:
// go test may build it in a group-writable directory.
var helperExe string

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == helperArg {
		os.Exit(runHelper(os.Args[2]))
	}
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "hearth-plugins-test") // 0700
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	exe, err := os.Executable()
	if err == nil {
		var b []byte
		if b, err = os.ReadFile(exe); err == nil {
			helperExe = filepath.Join(dir, "plugin")
			err = os.WriteFile(helperExe, b, 0o700) //nolint:gosec // an executable
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Every test's WASM plugins share one cache, which precompile fills.
	wasmCacheDir = filepath.Join(dir, "wazero")
	cache, err := wazero.NewCompilationCacheWithDir(wasmCacheDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fastOptions.wasmCache.once.Do(func() { fastOptions.wasmCache.cache = cache })
	code := m.Run()
	// wazero keeps a directory per version: a second one means precompile
	// filled a cache the tests never read, and they compiled under -race.
	if ents, _ := filepath.Glob(filepath.Join(wasmCacheDir, "wazero-*")); len(ents) > 1 && code == 0 {
		fmt.Fprintf(os.Stderr, "precompiled WASM modules missed: %v\n", ents)
		return 1
	}
	return code
}

// wasmCacheDir is the directory of the tests' compiled WASM modules.
var wasmCacheDir string

// tempDir is t.TempDir, owner-only whatever the umask, as the hub wants a
// plugin's directory.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a directory
		t.Fatal(err)
	}
	return dir
}

// runHelper is a plugin that behaves well, or misbehaves as mode says.
func runHelper(mode string) int {
	name := os.Getenv("HEARTH_PLUGIN")
	out := bufio.NewWriter(os.Stdout)
	var outMu sync.Mutex
	send := func(m map[string]any) {
		b, _ := json.Marshal(m)
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = out.Write(append(b, '\n'))
		_ = out.Flush()
	}
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() || mode == "silent" {
		time.Sleep(time.Hour)
	}
	if mode == "badhello" {
		name = "someone-else"
	}
	proto := 1
	if mode == "v2" {
		proto = 2 // configure and other protocol 2 messages are ignored
	}
	send(map[string]any{"type": "hello", "protocol": proto, "name": name, "version": "test"})
	switch mode {
	case "crash":
		fmt.Fprintln(os.Stderr, "about to crash")
		return 3
	case "hang":
		time.Sleep(time.Hour)
	case "junk":
		_, _ = out.WriteString("this is not json\n")
		_ = out.Flush()
		time.Sleep(time.Hour)
	case "huge":
		_, _ = out.WriteString(`{"type":"pong","id":"` + strings.Repeat("x", 2<<20) + "\"}\n")
		_ = out.Flush()
		time.Sleep(time.Hour)
	case "flood":
		for {
			_, _ = out.WriteString(`{"type":"pong","id":"0"}` + "\n")
		}
	}
	commands := 0
	// calls are the commands waiting for a host call's result, by call id.
	calls := map[string]string{}
	for in.Scan() {
		var m struct {
			Type, ID, Command, Device, Instance, Error string
			OK                                         bool
			Args, Result, Data                         json.RawMessage
		}
		if json.Unmarshal(in.Bytes(), &m) != nil {
			return 2
		}
		switch m.Type {
		case "ping":
			if mode == "nopong" {
				continue
			}
			send(map[string]any{"type": "pong", "id": m.ID})
		case "discover":
			send(map[string]any{"type": "devices", "id": m.ID, "devices": []any{map[string]any{
				"id": "lamp", "name": "Lamp", "kind": "light",
				"entities": []any{map[string]any{"id": "commands", "name": "Commands run", "state": commands}},
			}}})
		case "notify", "hosts", "metrics.query", "complete":
			// A kind's request: the answer says what came.
			data := map[string]any{
				"got": m.Type, "instance": m.Instance, "req": m.Data,
				"hosts": []any{map[string]any{"ip": "10.0.0.9", "name": "nas"}}, "text": "done " + string(m.Data),
			}
			send(map[string]any{"type": "result", "id": m.ID, "ok": true, "data": data})
		case "call.result":
			// The command that made the call answers what it got.
			out := "ok " + string(m.Result)
			if !m.OK {
				out = "error " + m.Error
			}
			send(map[string]any{"type": "result", "id": calls[m.ID], "ok": true, "output": out})
			delete(calls, m.ID)
		case "command":
			if m.Command == "call" {
				// A host call, by the exec protocol: args {fn, req}.
				var a struct {
					Fn  string          `json:"fn"`
					Req json.RawMessage `json:"req"`
				}
				_ = json.Unmarshal(m.Args, &a)
				calls["c"+m.ID] = m.ID
				send(map[string]any{"type": "call", "id": "c" + m.ID, "fn": a.Fn, "req": a.Req})
				continue
			}
			commands++
			send(map[string]any{"type": "state", "device": "lamp", "entity": "commands", "state": commands})
			switch m.Command {
			case "slow":
				// One message at a time: no pong while it sleeps.
				time.Sleep(15 * time.Second)
			case "async":
				go func(id string) {
					time.Sleep(300 * time.Millisecond)
					send(map[string]any{"type": "result", "id": id, "ok": true})
				}(m.ID)
				continue
			}
			if m.Command == "status" {
				// A status view: instance b cannot reach what it connects to.
				data := map[string]any{"state": "connected"}
				if m.Instance == "b" {
					data = map[string]any{"state": "error", "error": "no credential"}
				}
				send(map[string]any{"type": "result", "id": m.ID, "ok": true, "data": data})
				continue
			}
			if m.Command == "fail" {
				send(map[string]any{"type": "result", "id": m.ID, "ok": false, "error": "boom"})
				continue
			}
			send(map[string]any{"type": "result", "id": m.ID, "ok": true, "output": strings.Join(strings.Fields(m.Command+" "+m.Device+" "+m.Instance), " ")})
		}
	}
	return 0
}

// helperManifest is a manifest that runs the test binary in mode.
func helperManifest(t *testing.T, name, mode string) Manifest {
	t.Helper()
	return Manifest{
		Protocol: 1, Name: name, Version: "test", Command: helperExe, Args: []string{helperArg, mode},
		Capabilities: []string{CapDiscover, CapState, CapCommand},
		Commands: []CommandSpec{
			{Name: "toggle", Class: policy.Safe},
			{Name: "fail", Class: policy.Read},
			{Name: "wipe", Class: policy.Dangerous},
			{Name: "slow", Class: policy.Read},
			{Name: "async", Class: policy.Read},
		},
		Dir: tempDir(t),
	}
}

// fastOptions make failures and restarts quick.
var fastOptions = Options{
	BackoffMin: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond,
	StartTimeout: 5 * time.Second, PingEvery: 50 * time.Millisecond, ReplyTimeout: 500 * time.Millisecond,
	CommandTimeout: 2 * time.Second, MaxLine: 64 << 10, MaxRate: 100,
	// Every test's WASM plugins share one: each module compiles once.
	wasmCache: &wasmCache{},
	// Test servers listen on loopback; the dial guard's tests set it false.
	allowLocalStatic: true,
}

// memAudit is an in-memory audit log.
type memAudit struct {
	mu      sync.Mutex
	entries []store.AuditEntry
}

func (a *memAudit) Append(_ context.Context, e store.AuditEntry) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, e)
	return int64(len(a.entries)), nil
}

func (a *memAudit) find(action, decision string) []store.AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []store.AuditEntry
	for _, e := range a.entries {
		if e.Action == action && e.Decision == decision {
			out = append(out, e)
		}
	}
	return out
}

// startManager runs a manager of manifests with cfg's policy until the test
// ends, and checks that Run is still running then.
func startManager(t *testing.T, cfg policy.Config, manifests ...Manifest) (*Manager, *memAudit) {
	t.Helper()
	return startManagerWith(t, cfg, HostDeps{}, manifests...)
}

// startManagerWith is startManager, its host functions reaching deps.
func startManagerWith(t *testing.T, cfg policy.Config, deps HostDeps, manifests ...Manifest) (*Manager, *memAudit) {
	t.Helper()
	audit := &memAudit{}
	m, err := New(Config{Manifests: manifests, Policy: policy.NewWithConfig(audit, nil, cfg), Options: fastOptions, Host: deps})
	if err != nil {
		t.Fatal(err)
	}
	// Not t.Context(): it is cancelled before cleanups run, which would end
	// Run before the check below.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Run(ctx)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
			t.Error("Run returned before the test ended")
		default:
		}
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not return after cancel")
		}
	})
	return m, audit
}

func status(m *Manager, name string) Status {
	for _, s := range m.Plugins() {
		if s.Name == name {
			return s
		}
	}
	return Status{}
}

// waitFor polls cond until it holds or fails the test after 30s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	waitWithin(t, 30*time.Second, what, cond)
}

// waitWithin waits up to d for cond.
func waitWithin(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// commandsRun is the state the helper plugin keeps of how many commands it
// got.
func commandsRun(m *Manager, name string) string {
	for _, d := range status(m, name).Devices {
		for _, e := range d.Entities {
			if e.ID == "commands" {
				return string(e.State)
			}
		}
	}
	return ""
}
