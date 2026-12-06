// SPDX-License-Identifier: AGPL-3.0-only

// Command esphome is the official ESPHome plugin of Hearth
// (docs/esphome.md). Each instance is one ESPHome device, read through its
// native API: framed protobuf over TCP 6053, encrypted with Noise (the
// device's API encryption key) or, on older setups, in plaintext.
//
//   - As an integration, one device per instance, with the sensors, binary
//     sensors, switches, buttons and text sensors the device lists as
//     entities. The plugin keeps a connection to the device and pushes each
//     state the device sends as it comes.
//   - Commands: status, entities and info (read), and call (safe): turn a
//     switch on or off, or press a button, on a device whose settings allow
//     calls. Only an admin of the web UI may call.
//
// The connection is held by the hub (net.dial, docs/plugins.md
// "Connections"): the module reads and writes it as a net.Conn, and does
// the Noise handshake itself, so the key never leaves the plugin and the
// device. It reaches only the address an admin typed into the instance's
// settings. It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm),
// and imports pkg/sdk, flynn/noise and protowire.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

// Device states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

const (
	// defaultPort is the port of the ESPHome native API.
	defaultPort = 6053
	// maxEntities is how many of a device's entities the hub is shown: the
	// hub takes 64 a device, and the plugin adds status and error.
	maxEntities = 62
	// maxStatePush is the most states pushed one by one at a flush; more
	// go as one devices message. The hub takes 200 lines a second of a
	// plugin, all its devices together.
	maxStatePush = 40
	// maxDevicesJSON bounds the devices message: the hub takes lines of up
	// to 1 MiB of a plugin, and 256 devices of 62 entities each can be more.
	maxDevicesJSON = 768 << 10
	// dialGap spaces the plugin's dials: each, and the close of one that
	// failed, is a host call, and the hub stops a plugin making more than
	// ten a second. A dozen devices that reboot together reconnect within
	// seconds, one after the other.
	dialGap = 400 * time.Millisecond
)

// Calls of the call command.
const (
	actionOn    = "on"
	actionOff   = "off"
	actionPress = "press"
)

func main() {
	e := newPlugin(nil, defaultTiming)
	if err := e.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// dialer opens a connection to addr: the hub's, through the SDK.
type dialer func(ctx context.Context, addr string) (net.Conn, error)

// esphome is the plugin: its instances, by ID.
type esphome struct {
	p    *sdk.Plugin
	dial dialer
	t    timing
	pace *pacer

	start sync.Once

	mu        sync.Mutex
	instances map[string]*instance
	// pushDevices asks the next flush for every device; dirty are the
	// entities whose state changed since the last one, by device.
	pushDevices bool
	dirty       map[string]map[string]bool
	// push wakes the flusher at once, for a device's change.
	push chan struct{}
}

// instance is one configured ESPHome device.
type instance struct {
	id string
	// addr is the device's IP and port; psk and password its secrets,
	// never in an error, a log line or a result.
	addr     string
	psk      []byte
	password string
	control  bool
	// err is why its settings cannot be used: it does not connect.
	err    error
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	state    string
	reason   string
	info     deviceInfo
	entities []entity
	index    map[uint32]int
	sess     *session
}

func newPlugin(dial dialer, t timing) *esphome {
	e := &esphome{t: t, pace: &pacer{gap: dialGap}, instances: map[string]*instance{}, dirty: map[string]map[string]bool{}, push: make(chan struct{}, 1)}
	e.p = &sdk.Plugin{Name: "esphome", Version: version, Configure: e.configure, Discover: e.discover, Handle: e.handle}
	e.dial = dial
	if e.dial == nil {
		e.dial = e.p.Dial
	}
	return e
}

// settings are an instance's settings, but its secrets.
type settings struct {
	Address string `json:"address"`
	Control bool   `json:"control"`
}

// configure takes an instance's settings: the device's address and
// whether it takes calls, and its API encryption key or legacy password
// (secrets). It starts connecting to the device; settings that cannot be
// used show as the device's error.
func (e *esphome) configure(ctx context.Context, in sdk.Instance) error {
	e.start.Do(func() { go e.flusher(ctx) })
	var set settings
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return errors.New("settings: not the settings of an ESPHome device")
		}
	}
	inst := &instance{id: in.ID, control: set.Control, state: stateConnecting, done: make(chan struct{})}
	inst.addr, inst.err = normalizeAddress(set.Address)
	if inst.err == nil {
		inst.psk, inst.password, inst.err = credentials(in.Secrets["encryption_key"], in.Secrets["password"])
	}
	e.mu.Lock()
	old := e.instances[in.ID]
	e.instances[in.ID] = inst
	e.mu.Unlock()
	if old != nil && old.cancel != nil {
		old.cancel()
		<-old.done
	}
	if inst.err != nil {
		inst.state, inst.reason = stateUnavailable, inst.err.Error()
		close(inst.done)
	} else {
		lctx, cancel := context.WithCancel(ctx)
		inst.cancel = cancel
		go func() {
			defer close(inst.done)
			e.connectLoop(lctx, inst)
		}()
	}
	e.changed()
	return inst.err
}

// normalizeAddress accepts an IP address, with or without a port. Host names
// are refused: the hub cannot resolve .local names, and a name that
// resolves elsewhere would send the device's password there.
func normalizeAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("the address is required: the device's IP, as 192.168.1.50:6053")
	}
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return netip.AddrPortFrom(ip.Unmap(), defaultPort).String(), nil
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return "", errors.New("the address must be an IP address, optionally with a port")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", errors.New("the address must be an IP address, not a host name: give the device a fixed IP")
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil || p == 0 {
		return "", fmt.Errorf("invalid port %q", port)
	}
	return netip.AddrPortFrom(ip.Unmap(), uint16(p)).String(), nil
}

// credentials checks the key and the password: a key is the base64 of 32
// bytes, as the device's YAML has it, and a password is for a plaintext
// device only. No error quotes either.
func credentials(key, password string) ([]byte, string, error) {
	key = strings.TrimSpace(key)
	if len(password) > 255 {
		return nil, "", errors.New("the API password is too long")
	}
	if key == "" {
		return nil, password, nil
	}
	psk, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(psk) != 32 {
		return nil, "", errors.New("the encryption key must be the base64 of 32 bytes, as in the device's YAML")
	}
	if password != "" {
		return nil, "", errors.New("a password is for plaintext devices only: give the encryption key alone")
	}
	return psk, "", nil
}

// connectLoop keeps a session with in's device until ctx is done, connecting
// again after a wait that doubles on each failure.
func (e *esphome) connectLoop(ctx context.Context, in *instance) {
	wait := e.t.retryMin
	for {
		if e.pace.wait(ctx) != nil {
			return
		}
		connected, err := e.readOnce(ctx, in)
		if ctx.Err() != nil {
			return
		}
		in.mu.Lock()
		// What was read before may no longer be true: show none of it.
		in.state, in.reason, in.sess, in.entities, in.index = stateUnavailable, err.Error(), nil, nil, nil
		in.mu.Unlock()
		e.changed()
		switch {
		case errors.Is(err, errInvalidKey), errors.Is(err, errInvalidPassword), errors.Is(err, errNeedsKey), errors.Is(err, errNotEncrypted):
			// Trying the same key again soon changes nothing, and each try
			// costs the device a handshake.
			wait = e.t.retryMax
		case connected:
			wait = e.t.retryMin
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		wait = min(wait*2, e.t.retryMax)
	}
}

// readOnce connects once and reads the device until the connection ends;
// connected says whether it got that far.
func (e *esphome) readOnce(ctx context.Context, in *instance) (bool, error) {
	dctx, cancel := context.WithTimeout(ctx, e.t.handshake)
	conn, err := e.dial(dctx, in.addr)
	timedOut := errors.Is(dctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil {
		if ctx.Err() == nil && timedOut {
			return false, errors.New("no answer in time")
		}
		return false, err
	}
	s, err := setUp(ctx, conn, in.psk, in.password, e.t)
	if err != nil {
		_ = conn.Close()
		return false, err
	}
	defer s.close()
	index := make(map[uint32]int, len(s.entities))
	for i, en := range s.entities {
		index[en.Key] = i
	}
	in.mu.Lock()
	in.state, in.reason, in.sess, in.info = stateConnected, "", s, s.info
	in.entities, in.index = s.entities, index
	in.mu.Unlock()
	e.changed()
	err = s.run(ctx, func(u stateUpdate) {
		in.mu.Lock()
		i, ok := in.index[u.key]
		if ok && in.sess == s && in.entities[i].Kind != kindButton {
			in.entities[i].State = u.state
		}
		id := ""
		if ok {
			id = in.entities[i].ID
		}
		in.mu.Unlock()
		if id != "" {
			e.stateChanged(in.id, id)
		}
	})
	if err == nil {
		err = errClosed
	}
	return true, err
}

// pacer spaces dials by gap, across every instance.
type pacer struct {
	gap  time.Duration
	mu   sync.Mutex
	next time.Time
}

// wait waits for the next dial's turn: gap after the turn before it, as it
// happened. A turn is taken only when it comes, not booked ahead: a waiter
// that wakes late would otherwise dial just before the next one, on time.
func (p *pacer) wait(ctx context.Context) error {
	for {
		p.mu.Lock()
		now := time.Now()
		d := p.next.Sub(now)
		if d <= 0 {
			p.next = now.Add(p.gap)
			p.mu.Unlock()
			return ctx.Err()
		}
		p.mu.Unlock()
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// changed says a device's state or entities changed: the next flush, now,
// pushes every device.
func (e *esphome) changed() {
	e.mu.Lock()
	e.pushDevices = true
	e.mu.Unlock()
	select {
	case e.push <- struct{}{}:
	default:
	}
}

// stateChanged marks entity of device dev for the next flush.
func (e *esphome) stateChanged(dev, ent string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.dirty[dev] == nil {
		e.dirty[dev] = map[string]bool{}
	}
	e.dirty[dev][ent] = true
}

// flusher pushes what changed to the hub every flush: the states of the
// entities that changed, each once whatever how often, or every device when
// one connected or failed, or when too many states changed for one flush.
// A device that sends a state every 100 ms costs the hub two lines a second.
func (e *esphome) flusher(ctx context.Context) {
	t := time.NewTicker(e.t.flush)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.push:
		}
		e.flush()
	}
}

func (e *esphome) flush() {
	e.mu.Lock()
	all, dirty := e.pushDevices, e.dirty
	e.pushDevices, e.dirty = false, map[string]map[string]bool{}
	n := 0
	for _, ents := range dirty {
		n += len(ents)
	}
	e.mu.Unlock()
	if all || n > maxStatePush {
		// Before the hub greeted the plugin: dropped, and sent at its
		// discover.
		_ = e.p.SetDevices(e.devices())
		return
	}
	for dev, ents := range dirty {
		in := e.get(dev)
		if in == nil {
			continue
		}
		for ent := range ents {
			if v, ok := in.stateOf(ent); ok {
				_ = e.p.SetState(dev, ent, v)
			}
		}
	}
}

// get is instance id, or nil.
func (e *esphome) get(id string) *instance {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.instances[id]
}

// stateOf is entity id's state, if in has it.
func (in *instance) stateOf(id string) (any, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, en := range in.entities {
		if en.ID == id {
			return en.State, true
		}
	}
	return nil, false
}

// sorted are the instances, by ID.
func (e *esphome) sorted() []*instance {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*instance, 0, len(e.instances))
	for _, in := range e.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command is for: the one it names, the one whose
// device it names (a device's ID is its instance's), or the only one.
func (e *esphome) find(id, device string) (*instance, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(e.instances) == 1 {
		for k := range e.instances {
			id = k
		}
	}
	in := e.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the device: this plugin has several")
		}
		return nil, fmt.Errorf("no ESPHome device %q", id)
	}
	return in, nil
}

// discover reports a device per instance, as last read: it never dials.
func (e *esphome) discover(context.Context) ([]sdk.Device, error) {
	return e.devices(), nil
}

// devices are the instances' devices.
func (e *esphome) devices() []sdk.Device {
	list := e.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		devs = append(devs, in.device())
	}
	return fitDevices(devs)
}

// fitDevices trims the devices' own entities, the same number for each,
// until the devices message fits maxDevicesJSON; status and error stay.
// The entities command still lists them all.
func fitDevices(devs []sdk.Device) []sdk.Device {
	for keep := maxEntities; ; keep = keep * 3 / 4 {
		if b, err := json.Marshal(devs); err != nil || len(b) <= maxDevicesJSON || keep < 1 {
			return devs
		}
		for i := range devs {
			if len(devs[i].Entities) > 2+keep {
				devs[i].Entities = devs[i].Entities[:2+keep]
			}
		}
	}
}

// displayName is the device's name: the one it gives, once read, else its
// instance's. mu is held.
func (in *instance) displayName() string {
	switch {
	case in.info.FriendlyName != "":
		return in.info.FriendlyName
	case in.info.Name != "":
		return in.info.Name
	}
	return in.id
}

// device is in as a device: its status, why it is unavailable, and the
// entities it listed with their states.
func (in *instance) device() sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	d := sdk.Device{ID: in.id, Instance: in.id, Name: in.displayName(), Kind: "esphome"}
	if ap, err := netip.ParseAddrPort(in.addr); err == nil {
		d.Links = map[string]string{"ip": ap.Addr().String()}
		if in.info.MAC != "" {
			d.Links["mac"] = strings.ToLower(in.info.MAC)
		}
	}
	status := map[string]string{stateConnecting: "connecting", stateConnected: "online", stateUnavailable: "offline"}[in.state]
	var errText any
	if in.reason != "" {
		errText = in.reason
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "error", Name: "Error", Kind: "text", State: errText},
	}
	for _, en := range in.entities {
		d.Entities = append(d.Entities, sdk.Entity{ID: en.ID, Name: en.Name, Kind: en.Kind, Unit: en.Unit, State: en.State})
	}
	return d
}

func (e *esphome) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := e.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	switch c.Name {
	case "status":
		return in.status(), nil
	case "entities":
		return in.entityRows(), nil
	case "info":
		return in.card(), nil
	case "call":
		return in.call(ctx, c.Args)
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// call turns a switch on or off, or presses a button. The hub decided it
// already (plugin.command.safe, the web UI only); the device's settings
// must allow calls too. The entity is found again on the live session:
// an approval can be minutes old, and the device flashed with other
// entities since.
func (in *instance) call(ctx context.Context, args json.RawMessage) (sdk.Result, error) {
	var a struct {
		Entity string `json:"entity"`
		Action string `json:"action"`
	}
	if len(args) == 0 || json.Unmarshal(args, &a) != nil || a.Entity == "" {
		return sdk.Result{}, errors.New(`call takes {"entity": "switch.relay", "action": "on"}: on or off for a switch, press for a button`)
	}
	in.mu.Lock()
	control, state, name, s := in.control, in.state, in.displayName(), in.sess
	var en *entity
	for i := range in.entities {
		if in.entities[i].ID == a.Entity {
			found := in.entities[i]
			en = &found
		}
	}
	in.mu.Unlock()
	switch {
	case !control:
		return sdk.Result{}, fmt.Errorf("%s was added read-only: turn on Allow switch and button calls in its settings to call it", in.id)
	case state != stateConnected || s == nil:
		return sdk.Result{}, fmt.Errorf("%s is unavailable: nothing was sent", name)
	case en == nil:
		return sdk.Result{}, fmt.Errorf("no entity %q on %s", a.Entity, name)
	case en.Kind == kindSwitch && (a.Action == actionOn || a.Action == actionOff):
	case en.Kind == kindButton && a.Action == actionPress:
	default:
		return sdk.Result{}, fmt.Errorf("%s is a %s: want on or off for a switch, press for a button", en.Name, strings.ReplaceAll(en.Kind, "_", " "))
	}
	if ctx.Err() != nil {
		return sdk.Result{}, ctx.Err()
	}
	p := buttonCommandRequest(en.Key)
	if en.Kind == kindSwitch {
		p = switchCommandRequest(en.Key, a.Action == actionOn)
	}
	if err := s.send(p); err != nil {
		// Part of it may have gone: whether the device acted is not known.
		return sdk.Result{Outcome: sdk.OutcomeUnknown}, fmt.Errorf("%s %s: %w", a.Action, en.Name, err)
	}
	target := in.id + "/" + en.ObjectID
	return sdk.Result{
		Output: fmt.Sprintf("sent %s to %s: its state shows the device's answer", a.Action, target),
		Data:   map[string]any{"device": in.id, "entity": en.ID, "kind": en.Kind, "action": a.Action},
	}, nil
}

// status is the status command's answer: the device's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	enc := "Plaintext"
	if in.psk != nil {
		enc = "Noise"
	}
	calls := map[bool]string{true: "allowed", false: "read-only"}[in.control]
	stats := []map[string]any{
		{"label": "State", "value": in.state, "status": tone, "format": "status"},
		{"label": "Entities", "value": len(in.entities), "format": "number"},
		{"label": "Encryption", "value": enc},
		{"label": "Calls", "value": calls},
	}
	if in.info.Version != "" {
		stats = append(stats, map[string]any{"label": "ESPHome", "value": in.info.Version})
	}
	data := map[string]any{"state": in.state, "device": in.id, "entities": len(in.entities), "encryption": strings.ToLower(enc), "control": in.control, "stats": stats}
	out := fmt.Sprintf("%s is %s: %d entities", in.displayName(), in.state, len(in.entities))
	if in.reason != "" {
		data["error"] = in.reason
		out = fmt.Sprintf("%s is %s: %s", in.displayName(), in.state, in.reason)
	}
	return sdk.Result{Output: out, Data: data}
}

// kindNames are the entity kinds as a table shows them.
var kindNames = map[string]string{
	kindSensor: "Sensor", kindBinarySensor: "Binary sensor", kindSwitch: "Switch", kindButton: "Button", kindTextSensor: "Text sensor",
}

// entityRows is the entities command's answer: a row per entity, with its
// state as text and the calls it takes (none on a device added read-only).
func (in *instance) entityRows() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	rows := make([]map[string]any, 0, len(in.entities))
	live := in.state == stateConnected && in.control
	for _, en := range in.entities {
		on, isBool := en.State.(bool)
		rows = append(rows, map[string]any{
			"id": en.ID, "name": en.Name, "kind": kindNames[en.Kind], "object_id": en.ObjectID, "state": showState(en),
			"value":        en.State,
			"can_turn_on":  live && en.Kind == kindSwitch && (!isBool || !on),
			"can_turn_off": live && en.Kind == kindSwitch && (!isBool || on),
			"can_press":    live && en.Kind == kindButton,
		})
	}
	out := fmt.Sprintf("%d entities of %s", len(rows), in.displayName())
	if in.state != stateConnected {
		out = fmt.Sprintf("%s is %s: no entities to show", in.displayName(), in.state)
	}
	return sdk.Result{Output: out, Data: map[string]any{"rows": rows, "total": len(rows)}}
}

// showState is an entity's state as a table shows it: a sensor's value with
// the decimals the device shows and its unit, on or off, or the text.
func showState(en entity) string {
	switch v := en.State.(type) {
	case nil:
		if en.Kind == kindButton {
			return "—"
		}
		return "unknown"
	case float64:
		s := strconv.FormatFloat(v, 'f', en.Decimals, 64)
		if en.Unit != "" {
			s += " " + en.Unit
		}
		return s
	case bool:
		return map[bool]string{true: "on", false: "off"}[v]
	case string:
		return v
	}
	return fmt.Sprint(en.State)
}

// card is the info command's answer: what the device says of itself, and
// how the plugin reaches it.
func (in *instance) card() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	status := map[string]string{stateConnecting: "connecting", stateConnected: "online", stateUnavailable: "offline"}[in.state]
	fields := []map[string]any{{"label": "Status", "value": status, "format": "status"}}
	if in.reason != "" {
		fields = append(fields, map[string]any{"label": "Error", "value": in.reason})
	}
	enc := "Plaintext"
	if in.psk != nil {
		enc = "Noise (API encryption key)"
	}
	for _, f := range []struct{ label, value string }{
		{"Name", in.info.Name},
		{"Friendly name", in.info.FriendlyName},
		{"ESPHome", in.info.Version},
		{"Board", in.info.Model},
		{"Manufacturer", in.info.Manufacturer},
		{"MAC", in.info.MAC},
		{"Address", in.addr},
		{"Encryption", enc},
		{"Calls", map[bool]string{true: "allowed", false: "read-only"}[in.control]},
	} {
		if f.value != "" {
			fields = append(fields, map[string]any{"label": f.label, "value": f.value})
		}
	}
	return sdk.Result{Output: in.displayName() + " is " + in.state, Data: map[string]any{"fields": fields}}
}
