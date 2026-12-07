// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/esphome/esphomemock"
)

// The keys of the fake devices: base64 of 32 bytes, as in a device's YAML.
const (
	espKey   = "px7tsbK3C7bpXHr2OevEV2ZMg/FrNBw2+O2pNPbedtA="
	espOther = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	espPass  = "hunter2-legacy"
)

// esphomeRun is the official ESPHome plugin, built for WASM and run by the
// manager as the hub runs it, its connections held by the hub: kitchen
// (Noise, calls allowed), porch (plaintext with a legacy password, read
// only) and attic (Noise, given the wrong key).
type esphomeRun struct {
	m       *Manager
	kitchen *esphomemock.Device
	porch   *esphomemock.Device
	audit   *memAudit
	logs    *syncBuffer
}

func espEntities() []esphomemock.Entity {
	return []esphomemock.Entity{
		{Key: 1, ObjectID: "temperature", Name: "Temperature", Kind: esphomemock.Sensor, Unit: "°C", State: float32(21.3)},
		{Key: 3, ObjectID: "relay", Name: "Relay", Kind: esphomemock.Switch, State: false},
		{Key: 4, ObjectID: "restart", Name: "Restart", Kind: esphomemock.Button},
	}
}

func runESPHome(t *testing.T, cfg policy.Config, opts Options) *esphomeRun {
	t.Helper()
	start := func(c esphomemock.Config) *esphomemock.Device {
		c.Entities, c.MAC = espEntities(), "AC:BC:32:89:0E:A9"
		d, err := esphomemock.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		return d
	}
	r := &esphomeRun{
		kitchen: start(esphomemock.Config{Name: "kitchen", Key: espKey}),
		porch:   start(esphomemock.Config{Name: "porch", Password: espPass}),
		audit:   &memAudit{}, logs: &syncBuffer{},
	}
	attic := start(esphomemock.Config{Name: "attic", Key: espKey})

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "esphome", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/esphome"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, addr string, control bool, secrets ...string) RunInstance {
		settings, _ := json.Marshal(map[string]any{"address": addr, "control": control})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{addr}, Secrets: secrets, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{
		instance("kitchen", r.kitchen.Addr(), true, "encryption_key"),
		instance("porch", r.porch.Addr(), false, "password"),
		instance("attic", attic.Addr(), true, "encryption_key"),
	}
	secrets := map[string]map[string]string{
		"kitchen": {"encryption_key": espKey}, "porch": {"password": espPass}, "attic": {"encryption_key": espOther},
	}
	r.m, err = New(Config{
		Policy: policy.NewWithConfig(r.audit, nil, cfg), Options: opts,
		Log: slog.New(slog.NewTextHandler(r.logs, nil)),
		Secrets: func(_ context.Context, _, instance string) (map[string]string, error) {
			return secrets[instance], nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := r.m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, id := range []string{"kitchen", "porch"} {
		waitFor(t, id+" online", func() bool { return entityState(r.m, "esphome", id, "status") == `"online"` })
	}
	return r
}

// The plugin reads its devices over connections the hub holds, Noise done
// in the module: entities and live states, the wrong key refused, the dials
// decided and audited. Calls are for the web UI only, and only on a device
// whose settings allow them; the key and the password show nowhere.
func TestOfficialESPHomePlugin(t *testing.T) {
	r := runESPHome(t, policy.Config{}, v2Options())
	m := r.m
	waitFor(t, "kitchen's temperature", func() bool { return entityState(m, "esphome", "kitchen", "sensor.temperature") == "21.3" })
	waitFor(t, "the wrong key offline", func() bool { return entityState(m, "esphome", "attic", "status") == `"offline"` })
	if got := entityState(m, "esphome", "attic", "error"); !strings.Contains(got, "rejected the encryption key") {
		t.Errorf("attic error = %s, want the key rejected", got)
	}
	// A state the device sends reaches the hub as it comes.
	r.kitchen.SetState(1, float32(23.5))
	waitFor(t, "the new temperature", func() bool { return entityState(m, "esphome", "kitchen", "sensor.temperature") == "23.5" })
	if n := len(r.audit.find(string(policy.PluginHostCall), policy.Allow)); n < 3 {
		t.Errorf("%d dials audited, want one a device at least", n)
	}

	call := func(actor, instance, entity, action string) (CommandResult, error) {
		args, _ := json.Marshal(map[string]string{"entity": entity, "action": action})
		return m.Command(t.Context(), actor, "a", "esphome", CommandRequest{Command: "call", Instance: instance, Args: args})
	}
	// Neither an automation nor an MCP client may call, as before.
	for _, actor := range []string{policy.ActorAutomation, policy.ActorMCP} {
		if _, err := call(actor, "kitchen", "switch.relay", "on"); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s call: err = %v, want ErrDenied", actor, err)
		}
	}
	if len(r.kitchen.Commands()) != 0 {
		t.Fatal("a denied call reached the device")
	}
	res, err := call(policy.ActorWeb, "kitchen", "switch.relay", "on")
	if err != nil || !strings.Contains(res.Output, "sent on to kitchen/relay") {
		t.Fatalf("call = %+v, %v", res, err)
	}
	waitFor(t, "the relay on", func() bool { return entityState(m, "esphome", "kitchen", "switch.relay") == "true" })
	if _, err := call(policy.ActorWeb, "kitchen", "button.restart", "press"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "two commands", func() bool { return len(r.kitchen.Commands()) == 2 })
	if got := r.kitchen.Commands(); got[0] != (esphomemock.Command{Key: 3, Kind: esphomemock.Switch, On: true}) || got[1] != (esphomemock.Command{Key: 4, Kind: esphomemock.Button}) {
		t.Errorf("commands = %+v", got)
	}
	// The safe call is audited as the class the manifest declares.
	// Each names the entity and the action, from the args the manifest
	// lists for it.
	var started []string
	for _, e := range r.audit.find(string(policy.PluginCommandSafe), policy.Allow) {
		if e.Result == "started" {
			started = append(started, string(e.Detail))
		}
	}
	if len(started) != 2 || !strings.Contains(started[0], `"args":{"action":"on","entity":"switch.relay"}`) ||
		!strings.Contains(started[1], `"args":{"action":"press","entity":"button.restart"}`) {
		t.Errorf("safe commands audited as started: %q", started)
	}
	// A device added read-only takes no call.
	if _, err := call(policy.ActorWeb, "porch", "switch.relay", "on"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("porch call = %v, want refused as read-only", err)
	}
	if len(r.porch.Commands()) != 0 {
		t.Error("the read-only device got a command")
	}
	if s := status(m, "esphome"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}

	// The key and the password show nowhere: not in the plugin's devices
	// and stderr, the hub's logs, or the audit log.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), r.logs.String()}
	r.audit.mu.Lock()
	for _, e := range r.audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	r.audit.mu.Unlock()
	for _, s := range shown {
		for _, secret := range []string{espKey, espOther, espPass} {
			if strings.Contains(s, secret) {
				t.Errorf("%.300q shows a secret", s)
			}
		}
	}
}

// A device that drops its clients, as a reboot does, is offline, then read
// again over a new connection; the plugin keeps running.
func TestOfficialESPHomeReconnect(t *testing.T) {
	r := runESPHome(t, policy.Config{}, v2Options())
	r.kitchen.DropClients()
	waitFor(t, "kitchen offline", func() bool { return entityState(r.m, "esphome", "kitchen", "status") == `"offline"` })
	waitFor(t, "kitchen online again", func() bool { return entityState(r.m, "esphome", "kitchen", "status") == `"online"` })
	if n := r.kitchen.Accepted(); n != 2 {
		t.Errorf("%d connections, want 2", n)
	}
	if s := status(r.m, "esphome"); s.State != StateRunning || s.Restarts != 0 {
		t.Errorf("state %s, %d restarts: the drop stopped the plugin", s.State, s.Restarts)
	}
}

// The hub closes a connection idle for longer than it allows, as a stalled
// device's: the plugin sees it end, says why, and connects again. The close
// is audited with what went through.
func TestOfficialESPHomeIdleClose(t *testing.T) {
	opts := v2Options()
	opts.ConnIdle = 400 * time.Millisecond
	r := runESPHome(t, policy.Config{}, opts)
	r.kitchen.Stall(true)
	// What the device showed instead, should it never say idle (#533).
	var seen []string
	defer func() {
		if t.Failed() {
			s := status(r.m, "esphome")
			t.Logf("kitchen's errors meanwhile: %q; the plugin %s, %d restarts (%s)", seen, s.State, s.Restarts, s.Error)
		}
	}()
	waitFor(t, "the idle connection closed", func() bool {
		e := entityState(r.m, "esphome", "kitchen", "error")
		if len(seen) == 0 || seen[len(seen)-1] != e {
			seen = append(seen, e)
		}
		return strings.Contains(e, "idle")
	})
	r.kitchen.Stall(false)
	waitFor(t, "kitchen online again", func() bool { return entityState(r.m, "esphome", "kitchen", "status") == `"online"` })
	closed := false
	for _, e := range r.audit.find(string(policy.PluginHostCall), policy.Allow) {
		if e.Target == "esphome/net.close" && strings.Contains(string(e.Detail), `"reason":"idle"`) {
			closed = true
		}
	}
	if !closed {
		t.Error("the idle close was not audited")
	}
}

// A policy that holds safe commands for approval holds the call; with no
// one to approve it, it is refused and audited, and the device never sees
// it.
func TestOfficialESPHomeCallHeld(t *testing.T) {
	r := runESPHome(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Safe: policy.ModeConfirm}}, v2Options())
	_, err := r.m.Command(t.Context(), policy.ActorWeb, "x", "esphome", CommandRequest{
		Command: "call", Instance: "kitchen", Args: json.RawMessage(`{"entity":"switch.relay","action":"on"}`),
	})
	if !errors.Is(err, policy.ErrDenied) {
		t.Errorf("call = %v, want held and refused", err)
	}
	if len(r.kitchen.Commands()) != 0 {
		t.Error("a held call reached the device")
	}
	if len(r.audit.find(string(policy.PluginCommandSafe), policy.Deny)) == 0 {
		t.Error("the refusal was not audited")
	}
}
