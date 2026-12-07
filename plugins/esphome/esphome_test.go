// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/esphome/esphomemock"
)

// testKey is a key as ESPHome's YAML has it: base64 of 32 bytes.
const (
	testKey  = "px7tsbK3C7bpXHr2OevEV2ZMg/FrNBw2+O2pNPbedtA="
	otherKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
)

// fast is the timing of the tests: a stalled device is noticed in 150 ms.
var fast = timing{
	handshake: 2 * time.Second, write: 300 * time.Millisecond, keepalive: 50 * time.Millisecond, misses: 3,
	retryMin: 20 * time.Millisecond, retryMax: 200 * time.Millisecond, flush: 20 * time.Millisecond,
}

func testEntities() []esphomemock.Entity {
	return []esphomemock.Entity{
		{Key: 1, ObjectID: "temperature", Name: "Temperature", Kind: esphomemock.Sensor, Unit: "°C", State: float32(21.3)},
		{Key: 2, ObjectID: "motion", Name: "Motion", Kind: esphomemock.BinarySensor, State: true},
		{Key: 3, ObjectID: "relay", Name: "Relay", Kind: esphomemock.Switch, State: false},
		{Key: 4, ObjectID: "restart", Name: "Restart", Kind: esphomemock.Button},
		{Key: 5, ObjectID: "humidity", Name: "Humidity", Kind: esphomemock.Sensor, Unit: "%"},
		{Key: 6, ObjectID: "wifi_ssid", Name: "SSID", Kind: esphomemock.TextSensor, State: "lab"},
		{Key: 7, ObjectID: "hidden", Name: "Hidden", Kind: esphomemock.Sensor, Disabled: true},
	}
}

func startFake(t *testing.T, cfg esphomemock.Config) *esphomemock.Device {
	t.Helper()
	if cfg.Name == "" {
		cfg.Name = "kitchen"
	}
	if cfg.MAC == "" {
		cfg.MAC = "AC:BC:32:89:0E:A9"
	}
	if cfg.Entities == nil {
		cfg.Entities = testEntities()
	}
	d, err := esphomemock.Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func plainDial(ctx context.Context, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
}

// newTest is the plugin with the tests' timing, dialling directly, its
// pacer at 1 ms.
func newTest(t *testing.T, dial dialer) *esphome {
	t.Helper()
	if dial == nil {
		dial = plainDial
	}
	e := newPlugin(dial, fast)
	e.pace.gap = time.Millisecond
	return e
}

// add configures instance id of e for dev, as the hub's configure does.
func add(ctx context.Context, t *testing.T, e *esphome, id string, set map[string]any, secrets map[string]string) error {
	t.Helper()
	b, _ := json.Marshal(set)
	return e.configure(ctx, sdk.Instance{ID: id, Settings: b, Secrets: secrets})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// state is instance id's state and reason.
func (e *esphome) stateOfInstance(id string) (string, string) {
	in := e.get(id)
	if in == nil {
		return "", ""
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.state, in.reason
}

func entityValue(e *esphome, id, ent string) any {
	v, _ := e.get(id).stateOf(ent)
	return v
}

// stop cancels ctx and waits for every instance's loop.
func stop(e *esphome, cancel context.CancelFunc) {
	cancel()
	for _, in := range e.sorted() {
		<-in.done
	}
}

// The plugin reads a device over Noise and over plaintext: what it says of
// itself, the entities it does not disable with their states, live changes,
// and its pings answered.
func TestReadDevice(t *testing.T) {
	for _, tc := range []struct{ name, key string }{{"noise", testKey}, {"plaintext", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			dev := startFake(t, esphomemock.Config{Key: tc.key, PingEvery: 30 * time.Millisecond})
			e := newTest(t, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer stop(e, cancel)
			if err := add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, map[string]string{"encryption_key": tc.key}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "connected", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected })
			waitFor(t, "the first states", func() bool { return entityValue(e, "kitchen", "text_sensor.wifi_ssid") == "lab" })
			d := e.devices()[0]
			if d.ID != "kitchen" || d.Instance != "kitchen" || d.Name != "kitchen" || d.Links["ip"] != "127.0.0.1" || d.Links["mac"] != "ac:bc:32:89:0e:a9" {
				t.Errorf("device = %+v", d)
			}
			var ids []string
			for _, en := range d.Entities {
				ids = append(ids, en.ID)
			}
			want := "status error sensor.temperature binary_sensor.motion switch.relay button.restart sensor.humidity text_sensor.wifi_ssid"
			if got := strings.Join(ids, " "); got != want {
				t.Errorf("entities = %s, want %s (the disabled one left out)", got, want)
			}
			if v := entityValue(e, "kitchen", "sensor.temperature"); v != 21.3 {
				t.Errorf("temperature = %v, want 21.3", v)
			}
			if v := entityValue(e, "kitchen", "sensor.humidity"); v != nil {
				t.Errorf("humidity = %v, want none yet", v)
			}
			dev.SetState(1, float32(22.5))
			waitFor(t, "the new temperature", func() bool { return entityValue(e, "kitchen", "sensor.temperature") == 22.5 })
			waitFor(t, "the device's pings answered", func() bool { return dev.Pongs() >= 3 })
			if s, _ := e.stateOfInstance("kitchen"); s != stateConnected {
				t.Errorf("state = %s after pings", s)
			}
			res, err := e.handle(ctx, sdk.Command{Name: "info", Instance: "kitchen"})
			if err != nil || !strings.Contains(fmt.Sprint(res.Data), "2026.11.0") || !strings.Contains(fmt.Sprint(res.Data), "esp32dev") {
				t.Errorf("info = %+v, %v", res, err)
			}
		})
	}
}

// What a device or the settings refuse shows as the device's error, and
// the key or the password never shows anywhere: not in the reason, the
// status, or the error of configure.
func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		device   esphomemock.Config
		address  string // empty: the device's
		key, pw  string
		want     string
		noDevice bool
	}{
		{name: "wrong key", device: esphomemock.Config{Key: testKey}, key: otherKey, want: errInvalidKey.Error()},
		{name: "no key for a noise device", device: esphomemock.Config{Key: testKey}, want: errNeedsKey.Error()},
		{name: "a key for a plaintext device", key: testKey, want: errNotEncrypted.Error()},
		{name: "wrong password", device: esphomemock.Config{Password: "hunter2"}, pw: "letmein", want: "rejected the API password"},
		{name: "no password", device: esphomemock.Config{Password: "hunter2"}, want: "rejected the API password"},
		{name: "malformed key", key: "c2hvcnRrZXk=", want: "base64 of 32 bytes", noDevice: true},
		{name: "a key and a password", key: testKey, pw: "letmein", want: "plaintext devices only", noDevice: true},
		{name: "a host name", address: "kitchen.local:6053", want: "not a host name", noDevice: true},
		{name: "no address", address: " ", want: "address is required", noDevice: true},
		{name: "bad port", address: "10.0.0.5:0", want: "invalid port", noDevice: true},
		{name: "nothing listens", address: "127.0.0.1:1", want: "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := tc.address
			var dev *esphomemock.Device
			if addr == "" {
				dev = startFake(t, tc.device)
				addr = dev.Addr()
			}
			e := newTest(t, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer stop(e, cancel)
			cerr := add(ctx, t, e, "kitchen", map[string]any{"address": addr}, map[string]string{"encryption_key": tc.key, "password": tc.pw})
			if tc.noDevice != (cerr != nil) {
				t.Errorf("configure = %v", cerr)
			}
			waitFor(t, "unavailable", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateUnavailable })
			_, reason := e.stateOfInstance("kitchen")
			if !strings.Contains(reason, tc.want) {
				t.Errorf("reason = %q, want %q", reason, tc.want)
			}
			res, _ := e.handle(ctx, sdk.Command{Name: "status", Instance: "kitchen"})
			b, _ := json.Marshal(res)
			for _, secret := range []string{tc.key, tc.pw, "hunter2"} {
				if secret != "" && (strings.Contains(reason, secret) || strings.Contains(string(b), secret) || (cerr != nil && strings.Contains(cerr.Error(), secret))) {
					t.Errorf("a secret shows: %q / %s / %v", reason, b, cerr)
				}
			}
			if dev != nil && dev.Clients() != 0 {
				t.Errorf("%d clients subscribed with bad credentials", dev.Clients())
			}
		})
	}
}

// A rejected key is tried again at the longest wait at once: each try
// costs the device a handshake. Other failures back off from the shortest.
func TestBackoff(t *testing.T) {
	dev := startFake(t, esphomemock.Config{Key: testKey})
	e := newTest(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	if err := add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, map[string]string{"encryption_key": otherKey}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * fast.retryMin)
	// retryMax is ten retryMin: a doubling backoff would have tried 3 times.
	if n := dev.Accepted(); n != 1 {
		t.Errorf("a rejected key was tried %d times in %s, want once", n, 10*fast.retryMin)
	}

	// Nothing listening: tries at 20, 40, 80 ms… not more.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	var dials atomic.Int32
	e2 := newTest(t, func(ctx context.Context, a string) (net.Conn, error) { dials.Add(1); return plainDial(ctx, a) })
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer stop(e2, cancel2)
	_ = add(ctx2, t, e2, "porch", map[string]any{"address": addr}, nil)
	time.Sleep(300 * time.Millisecond)
	if n := dials.Load(); n < 3 || n > 6 {
		t.Errorf("%d dials in 300 ms, want a doubling backoff from 20 ms to 200 ms", n)
	}
}

// A device that drops its clients, as a reboot does, is unavailable, then
// read again; a device that stops answering is given up on after its
// keepalive misses, and so is one that takes the connection and says
// nothing.
func TestDropAndStall(t *testing.T) {
	dev := startFake(t, esphomemock.Config{Key: testKey})
	e := newTest(t, nil)
	e.t.handshake = 150 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	if err := add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, map[string]string{"encryption_key": testKey}); err != nil {
		t.Fatal(err)
	}
	connected := func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected }
	waitFor(t, "connected", connected)
	dev.DropClients()
	waitFor(t, "unavailable after the drop", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateUnavailable })
	waitFor(t, "connected again", connected)
	if n := dev.Accepted(); n != 2 {
		t.Errorf("%d connections, want 2", n)
	}
	waitFor(t, "states again", func() bool { return entityValue(e, "kitchen", "sensor.temperature") == 21.3 })

	dev.Stall(true)
	waitFor(t, "a stalled device given up on", func() bool {
		_, r := e.stateOfInstance("kitchen")
		return r == errStalled.Error()
	})
	if v, ok := e.get("kitchen").stateOf("sensor.temperature"); ok || v != nil {
		t.Errorf("a stalled device still shows its states: %v", v)
	}
	// Its next connections hang at the handshake, and time out.
	waitFor(t, "the handshake timing out", func() bool {
		_, r := e.stateOfInstance("kitchen")
		return r == "no answer in time"
	})
	dev.Stall(false)
	waitFor(t, "connected once it answers again", connected)
}

// What the API does not allow ends the session as a protocol error, and
// the plugin connects again: a message that does not parse, a plaintext
// frame over 64 KiB, a bad preamble, and too many entities.
func TestMalformed(t *testing.T) {
	big := binary.AppendUvarint([]byte{0x00}, 100_000)
	for _, tc := range []struct {
		name string
		send func(d *esphomemock.Device)
		want string
	}{
		{"a state that does not parse", func(d *esphomemock.Device) { d.SendPacket(25, []byte{0x0d, 0x01}) }, "state: esphome protocol error"},
		{"an oversize frame", func(d *esphomemock.Device) { d.SendRaw(append(big, 1)) }, "frame of 100000 bytes"},
		{"a bad preamble", func(d *esphomemock.Device) { d.SendRaw([]byte{0x7f}) }, "bad preamble 0x7f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := startFake(t, esphomemock.Config{})
			e := newTest(t, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer stop(e, cancel)
			_ = add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, nil)
			waitFor(t, "subscribed", func() bool { return dev.Clients() == 1 })
			tc.send(dev)
			waitFor(t, "the protocol error", func() bool { _, r := e.stateOfInstance("kitchen"); return strings.Contains(r, tc.want) })
			waitFor(t, "connected again", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected })
		})
	}

	t.Run("too many entities", func(t *testing.T) {
		var many []esphomemock.Entity
		for i := range 300 {
			many = append(many, esphomemock.Entity{Key: uint32(i + 1), ObjectID: fmt.Sprintf("s%d", i), Name: "s", Kind: esphomemock.Sensor})
		}
		dev := startFake(t, esphomemock.Config{Entities: many})
		e := newTest(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer stop(e, cancel)
		_ = add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, nil)
		waitFor(t, "refused", func() bool {
			_, r := e.stateOfInstance("kitchen")
			return strings.Contains(r, "more than 256 entities")
		})
	})
}

// The hub is shown 62 entities of a device at most, each id one it takes:
// an object ID too long for one is named by its key, and one listed twice
// is shown once.
func TestEntityLimits(t *testing.T) {
	var many []esphomemock.Entity
	for i := range 100 {
		many = append(many, esphomemock.Entity{Key: uint32(i + 1), ObjectID: fmt.Sprintf("s%d", i), Name: "s", Kind: esphomemock.Sensor})
	}
	many[0].ObjectID = strings.Repeat("x", 80)
	many[0].Name = strings.Repeat("é", 100)
	many[2].ObjectID = "s1"
	dev := startFake(t, esphomemock.Config{Entities: many})
	e := newTest(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	_ = add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr()}, nil)
	waitFor(t, "connected", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected })
	d := e.devices()[0]
	if len(d.Entities) != 64 {
		t.Fatalf("%d entities, want 64 (status, error and 62)", len(d.Entities))
	}
	if d.Entities[2].ID != "sensor.k00000001" || len(d.Entities[2].Name) > maxText {
		t.Errorf("first = %q %d bytes", d.Entities[2].ID, len(d.Entities[2].Name))
	}
	seen := map[string]bool{}
	for _, en := range d.Entities {
		if seen[en.ID] || !entityIDRE.MatchString(en.ID) {
			t.Errorf("entity id %q twice or not one the hub takes", en.ID)
		}
		seen[en.ID] = true
	}
}

// call turns a switch and presses a button on a device that allows calls,
// on the live session, and nothing else: a read-only device, an unknown
// entity, the wrong action, an unavailable device are refused, and nothing
// is sent.
func TestCall(t *testing.T) {
	dev := startFake(t, esphomemock.Config{Key: testKey})
	ro := startFake(t, esphomemock.Config{Key: testKey, Name: "porch"})
	e := newTest(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	_ = add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr(), "control": true}, map[string]string{"encryption_key": testKey})
	_ = add(ctx, t, e, "porch", map[string]any{"address": ro.Addr()}, map[string]string{"encryption_key": testKey})
	for _, id := range []string{"kitchen", "porch"} {
		waitFor(t, id+" connected", func() bool { s, _ := e.stateOfInstance(id); return s == stateConnected })
	}
	call := func(id, ent, action string) (sdk.Result, error) {
		args, _ := json.Marshal(map[string]string{"entity": ent, "action": action})
		return e.handle(ctx, sdk.Command{Name: "call", Instance: id, Args: args})
	}
	if _, err := call("kitchen", "switch.relay", "on"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the relay on", func() bool { return entityValue(e, "kitchen", "switch.relay") == true })
	res, err := call("kitchen", "button.restart", "press")
	if err != nil || !strings.Contains(res.Output, "sent press to kitchen/restart") {
		t.Fatalf("press = %+v, %v", res, err)
	}
	waitFor(t, "the press", func() bool { return len(dev.Commands()) == 2 })
	if got := dev.Commands(); got[0] != (esphomemock.Command{Key: 3, Kind: esphomemock.Switch, On: true}) || got[1] != (esphomemock.Command{Key: 4, Kind: esphomemock.Button}) {
		t.Errorf("commands = %+v", got)
	}

	// The entities view offers what each entity takes.
	rows := e.get("kitchen").entityRows().Data.(map[string]any)["rows"].([]map[string]any)
	for _, r := range rows {
		switch r["id"] {
		case "switch.relay":
			if r["can_turn_on"] != false || r["can_turn_off"] != true || r["state"] != "on" {
				t.Errorf("relay row = %v", r)
			}
		case "button.restart":
			if r["can_press"] != true {
				t.Errorf("button row = %v", r)
			}
		case "sensor.temperature":
			if r["state"] != "21.3 °C" || r["can_turn_on"] != false || r["can_press"] != false {
				t.Errorf("sensor row = %v", r)
			}
		}
	}

	for _, tc := range []struct{ id, ent, action, want string }{
		{"porch", "switch.relay", "on", "added read-only"},
		{"kitchen", "switch.nope", "on", `no entity "switch.nope"`},
		{"kitchen", "switch.relay", "press", "want on or off for a switch"},
		{"kitchen", "sensor.temperature", "on", "is a sensor"},
		{"kitchen", "button.restart", "off", "is a button"},
		{"attic", "switch.relay", "on", `no ESPHome device "attic"`},
	} {
		if _, err := call(tc.id, tc.ent, tc.action); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s %s = %v, want %q", tc.id, tc.ent, tc.action, err, tc.want)
		}
	}
	if _, err := e.handle(ctx, sdk.Command{Name: "call", Instance: "kitchen", Args: json.RawMessage(`[]`)}); err == nil {
		t.Error("call without its args went")
	}
	for _, r := range e.get("porch").entityRows().Data.(map[string]any)["rows"].([]map[string]any) {
		if r["can_turn_on"] == true || r["can_turn_off"] == true || r["can_press"] == true {
			t.Errorf("a read-only device offers a call: %v", r)
		}
	}
	dev.Close()
	waitFor(t, "kitchen unavailable", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateUnavailable })
	if _, err := call("kitchen", "switch.relay", "off"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Errorf("a call to an unavailable device = %v", err)
	}
	if n := len(ro.Commands()); n != 0 {
		t.Errorf("the read-only device got %d commands", n)
	}
}

// stuckConn takes nothing written once stuck: as a device that stopped
// reading, or a hub with 256 KiB queued, whose write waits for its
// deadline.
type stuckConn struct {
	net.Conn
	stuck atomic.Bool
	mu    sync.Mutex
	dl    time.Time
}

func (c *stuckConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.dl = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *stuckConn) Write(b []byte) (int, error) {
	if !c.stuck.Load() {
		return c.Conn.Write(b)
	}
	c.mu.Lock()
	dl := c.dl
	c.mu.Unlock()
	if dl.IsZero() {
		select {} // the busy loop of a write without a deadline: the test hangs
	}
	time.Sleep(time.Until(dl))
	return 0, os.ErrDeadlineExceeded
}

// A call to a device that takes nothing more fails within the write
// timeout, its outcome unknown, and holds nothing up.
func TestCallWriteTimeout(t *testing.T) {
	dev := startFake(t, esphomemock.Config{})
	var conn *stuckConn
	e := newTest(t, func(ctx context.Context, a string) (net.Conn, error) {
		c, err := plainDial(ctx, a)
		if err != nil {
			return nil, err
		}
		conn = &stuckConn{Conn: c}
		return conn, nil
	})
	e.t.keepalive = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	_ = add(ctx, t, e, "kitchen", map[string]any{"address": dev.Addr(), "control": true}, nil)
	waitFor(t, "connected", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected })
	conn.stuck.Store(true)
	start := time.Now()
	res, err := e.handle(ctx, sdk.Command{Name: "call", Instance: "kitchen", Args: json.RawMessage(`{"entity":"switch.relay","action":"on"}`)})
	if err == nil || !strings.Contains(err.Error(), "does not take what is sent") || res.Outcome != sdk.OutcomeUnknown {
		t.Errorf("call = %+v, %v", res, err)
	}
	if d := time.Since(start); d > 2*fast.write {
		t.Errorf("the call took %s", d)
	}
}

// Dials are spaced across every instance: twelve devices rebooting at once
// make no burst of host calls.
func TestDialPacing(t *testing.T) {
	var mu sync.Mutex
	var at []time.Time
	e := newPlugin(func(context.Context, string) (net.Conn, error) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		return nil, errors.New("refused")
	}, fast)
	e.pace.gap = 25 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer stop(e, cancel)
	start := time.Now()
	for i := range 12 {
		_ = add(ctx, t, e, fmt.Sprintf("d%d", i), map[string]any{"address": fmt.Sprintf("10.0.0.%d:6053", i+1)}, nil)
	}
	waitFor(t, "twelve dials", func() bool { mu.Lock(); defer mu.Unlock(); return len(at) >= 12 })
	mu.Lock()
	defer mu.Unlock()
	// Each dial follows a turn, and turns come a gap apart: the i-th dial
	// comes i gaps after the start at the earliest. The machine stopping a
	// goroutine between its turn and its dial only makes the dial later
	// (#515), so this holds under any load, and fails with any shorter gap.
	for i := range 12 {
		if d, want := at[i].Sub(start), time.Duration(i)*e.pace.gap; d < want {
			t.Errorf("dial %d came %s after the start, before %s", i, d, want)
		}
	}
}

// hubSim plays the hub over the SDK's stdio: it greets the plugin,
// configures its instances, and counts what the plugin writes.
type hubSim struct {
	in     *io.PipeWriter
	mu     sync.Mutex
	lines  map[string]int
	states map[string]any
}

func runHub(t *testing.T, e *esphome, instances ...sdk.Instance) *hubSim {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	h := &hubSim{in: inW, lines: map[string]int{}, states: map[string]any{}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.p.Serve(ctx, inR, outW)
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var m struct {
				Type, Device, Entity string
				State                any
			}
			_ = json.Unmarshal(sc.Bytes(), &m)
			h.mu.Lock()
			h.lines[m.Type]++
			if m.Type == "state" {
				h.states[m.Device+"/"+m.Entity] = m.State
			}
			h.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		<-done
		_ = outW.Close()
		for _, in := range e.sorted() {
			<-in.done
		}
	})
	h.send(t, map[string]any{"type": "hello", "protocol": 2})
	for _, in := range instances {
		h.send(t, map[string]any{"type": "configure", "instance": in.ID, "settings": in.Settings, "secrets": in.Secrets})
	}
	return h
}

func (h *hubSim) send(t *testing.T, m map[string]any) {
	t.Helper()
	b, _ := json.Marshal(m)
	if _, err := h.in.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (h *hubSim) count(typ string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lines[typ]
}

// States go to the hub as they come, each entity's at most once a flush
// however often the device sends it: a chatty device never takes the 200
// lines a second the hub allows a plugin. A device connecting pushes every
// device.
func TestStatePush(t *testing.T) {
	dev := startFake(t, esphomemock.Config{})
	e := newTest(t, nil)
	e.t.flush = 100 * time.Millisecond
	h := runHub(t, e, sdk.Instance{ID: "kitchen", Settings: json.RawMessage(`{"address":"` + dev.Addr() + `"}`)})
	waitFor(t, "connected", func() bool { s, _ := e.stateOfInstance("kitchen"); return s == stateConnected })
	waitFor(t, "devices pushed", func() bool { return h.count("devices") >= 1 })
	dev.SetState(1, float32(30))
	waitFor(t, "the state pushed", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.states["kitchen/sensor.temperature"] == 30.0
	})
	before := h.count("state")
	start := time.Now()
	for i := range 500 {
		dev.SetState(1, float32(i))
		dev.SetState(3, i%2 == 0)
	}
	time.Sleep(300 * time.Millisecond)
	lines := h.count("state") - before
	if perSecond := float64(lines) / time.Since(start).Seconds(); lines == 0 || perSecond > 40 {
		t.Errorf("%d state lines in %s for 1000 states", lines, time.Since(start))
	}
	waitFor(t, "the last state", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.states["kitchen/sensor.temperature"] == 499.0
	})
}
