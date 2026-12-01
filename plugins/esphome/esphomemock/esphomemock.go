// SPDX-License-Identifier: AGPL-3.0-only

// Package esphomemock is a fake ESPHome device for tests: it serves the
// native API on a loopback port, in plaintext or with Noise encryption, as
// the device side does (esphome/components/api/api_frame_helper_*.cpp). It
// lists entities, streams their states, answers and sends pings, and
// records the commands it receives. It can also misbehave as a device on a
// bad day does: stall, or send what the API does not allow. Its messages are
// encoded by hand (protowire), with the field numbers of ESPHome's
// api.proto.
package esphomemock

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"time"

	"github.com/flynn/noise"
	"google.golang.org/protobuf/encoding/protowire"
)

// Entity kinds.
const (
	Sensor       = "sensor"
	BinarySensor = "binary_sensor"
	Switch       = "switch"
	Button       = "button"
	TextSensor   = "text_sensor"
)

// Entity is one entity of the fake device.
type Entity struct {
	Key      uint32
	ObjectID string
	Name     string
	Kind     string
	Unit     string
	// Disabled is disabled_by_default: a client leaves it out.
	Disabled bool
	// State is float32 for a sensor, bool for a binary sensor or a switch,
	// string for a text sensor; nil for none yet.
	State any
}

// Config describes the fake device.
type Config struct {
	Name string
	MAC  string
	// Key is the API encryption key, base64 of 32 bytes; empty serves
	// plaintext.
	Key string
	// Password, for plaintext, is the legacy API password the device wants.
	Password string
	Entities []Entity
	// PingEvery makes the device ping each client this often, and drop one
	// that does not answer before the next ping. Zero sends no pings.
	PingEvery time.Duration
	// Addr is where it listens: 127.0.0.1:0 when empty.
	Addr string
}

// Command is a command the device received.
type Command struct {
	Key  uint32
	Kind string
	// On is the state a switch command asks for.
	On bool
}

// Device is a running fake device.
type Device struct {
	cfg Config
	psk []byte
	ln  net.Listener
	wg  sync.WaitGroup

	mu       sync.Mutex
	states   map[uint32]any
	commands []Command
	pongs    int
	accepted int
	conns    map[*conn]bool
	closed   bool
	stalled  bool
}

// Start serves cfg until Close.
func Start(cfg Config) (*Device, error) {
	d := &Device{cfg: cfg, states: map[uint32]any{}, conns: map[*conn]bool{}}
	if cfg.Key != "" {
		psk, err := base64.StdEncoding.DecodeString(cfg.Key)
		if err != nil || len(psk) != 32 {
			return nil, errors.New("esphomemock: key must be base64 of 32 bytes")
		}
		d.psk = psk
	}
	for _, e := range cfg.Entities {
		d.states[e.Key] = e.State
	}
	addr := cfg.Addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	d.ln = ln
	d.wg.Go(d.accept)
	return d, nil
}

// Addr is the address the device serves on.
func (d *Device) Addr() string { return d.ln.Addr().String() }

// Close stops the device and drops every client.
func (d *Device) Close() {
	d.mu.Lock()
	d.closed = true
	for c := range d.conns {
		_ = c.nc.Close()
	}
	d.mu.Unlock()
	_ = d.ln.Close()
	d.wg.Wait()
}

// DropClients closes every client's connection, as a reboot would.
func (d *Device) DropClients() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for c := range d.conns {
		_ = c.nc.Close()
	}
}

// Stall makes the device stop answering, as one that hangs does: it keeps
// its connections open, reads what comes, and sends nothing, pings and
// answers included. Stall(false) wakes it for new connections.
func (d *Device) Stall(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stalled = on
}

func (d *Device) isStalled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stalled
}

// Clients is how many clients are subscribed to states.
func (d *Device) Clients() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for c := range d.conns {
		if c.subscribed {
			n++
		}
	}
	return n
}

// Accepted is how many connections the device has taken so far.
func (d *Device) Accepted() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.accepted
}

// Commands returns the commands received so far.
func (d *Device) Commands() []Command {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Command(nil), d.commands...)
}

// Pongs is how many of the device's pings were answered.
func (d *Device) Pongs() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pongs
}

// SetState changes an entity's state and sends it to every subscribed
// client.
func (d *Device) SetState(key uint32, state any) {
	d.mu.Lock()
	d.states[key] = state
	subs := d.subscribed()
	d.mu.Unlock()
	for _, c := range subs {
		if p, ok := d.statePacket(key); ok {
			_ = c.send(p)
		}
	}
}

// subscribed are the clients subscribed to states. mu is held.
func (d *Device) subscribed() []*conn {
	var subs []*conn
	for c := range d.conns {
		if c.subscribed {
			subs = append(subs, c)
		}
	}
	return subs
}

// SendPacket sends every subscribed client a message of type typ whose
// encoding is data, framed (and encrypted) as the session is: a message
// whose content is malformed, or one of a type the client does not know.
func (d *Device) SendPacket(typ uint16, data []byte) {
	d.mu.Lock()
	subs := d.subscribed()
	d.mu.Unlock()
	for _, c := range subs {
		_ = c.send(packet{typ: typ, data: data})
	}
}

// SendRaw writes b as it is to every subscribed client: a frame the API
// does not allow.
func (d *Device) SendRaw(b []byte) {
	d.mu.Lock()
	subs := d.subscribed()
	d.mu.Unlock()
	for _, c := range subs {
		c.wmu.Lock()
		_, _ = c.nc.Write(b)
		c.wmu.Unlock()
	}
}

func (d *Device) accept() {
	for {
		nc, err := d.ln.Accept()
		if err != nil {
			return
		}
		c := &conn{d: d, nc: nc, r: bufio.NewReader(nc)}
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			_ = nc.Close()
			return
		}
		d.conns[c] = true
		d.accepted++
		d.mu.Unlock()
		d.wg.Go(func() {
			defer func() {
				d.mu.Lock()
				delete(d.conns, c)
				d.mu.Unlock()
				_ = nc.Close()
			}()
			_ = c.serve()
		})
	}
}

// packet is one message.
type packet struct {
	typ  uint16
	data []byte
}

// Field is one field of a message: its number and value (string, uint32,
// int32, bool, float32 or Fixed32). Zero values are left out, as protobuf
// does.
type Field struct {
	num protowire.Number
	v   any
}

// Fixed32 is a fixed32 field's value, such as an entity's key.
type Fixed32 uint32

// Encode encodes fields as a message, for SendPacket.
func Encode(fields ...Field) []byte { return msg(0, fields...).data }

// F is a field of number num, for Encode.
func F(num int, v any) Field { return Field{protowire.Number(num), v} } //nolint:gosec // test field numbers

func msg(typ uint16, fields ...Field) packet {
	var b []byte
	for _, f := range fields {
		switch v := f.v.(type) {
		case string:
			if v != "" {
				b = protowire.AppendTag(b, f.num, protowire.BytesType)
				b = protowire.AppendString(b, v)
			}
		case uint32:
			if v != 0 {
				b = protowire.AppendTag(b, f.num, protowire.VarintType)
				b = protowire.AppendVarint(b, uint64(v))
			}
		case int32:
			if v != 0 {
				b = protowire.AppendTag(b, f.num, protowire.VarintType)
				b = protowire.AppendVarint(b, uint64(int64(v))) //nolint:gosec // as protobuf encodes a negative int32
			}
		case bool:
			if v {
				b = protowire.AppendTag(b, f.num, protowire.VarintType)
				b = protowire.AppendVarint(b, 1)
			}
		case float32:
			if v != 0 || math.Signbit(float64(v)) {
				b = protowire.AppendTag(b, f.num, protowire.Fixed32Type)
				b = protowire.AppendFixed32(b, math.Float32bits(v))
			}
		case Fixed32:
			if v != 0 {
				b = protowire.AppendTag(b, f.num, protowire.Fixed32Type)
				b = protowire.AppendFixed32(b, uint32(v))
			}
		default:
			panic(fmt.Sprintf("esphomemock: field %d: %T", f.num, f.v))
		}
	}
	return packet{typ: typ, data: b}
}

// numbers reads a message's varint and fixed32 fields, by number: the last
// value of each. Its other fields are skipped.
func numbers(b []byte) (map[protowire.Number]uint64, error) {
	out := map[protowire.Number]uint64{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return nil, protowire.ParseError(n)
			}
			out[num], b = v, b[n:]
		case protowire.Fixed32Type:
			v, n := protowire.ConsumeFixed32(b)
			if n < 0 {
				return nil, protowire.ParseError(n)
			}
			out[num], b = uint64(v), b[n:]
		default:
			n := protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return nil, protowire.ParseError(n)
			}
			b = b[n:]
		}
	}
	return out, nil
}

// text is the string field want of b, if any.
func text(b []byte, want protowire.Number) string {
	s := ""
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return s
		}
		b = b[n:]
		if num == want && typ == protowire.BytesType {
			if v, n := protowire.ConsumeString(b); n >= 0 {
				s = v
			}
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return s
		}
		b = b[n:]
	}
	return s
}

// conn is one client.
type conn struct {
	d  *Device
	nc net.Conn
	r  *bufio.Reader

	wmu     sync.Mutex
	encrypt *noise.CipherState
	decrypt *noise.CipherState

	// subscribed and pinged are guarded by d.mu.
	subscribed bool
	pinged     bool
}

func (c *conn) serve() error {
	if c.d.isStalled() {
		// A hung device takes the connection and says nothing.
		_, err := io.Copy(io.Discard, c.nc)
		return err
	}
	if c.d.psk != nil {
		if err := c.handshake(); err != nil {
			return err
		}
	}
	stop := make(chan struct{})
	defer close(stop)
	if every := c.d.cfg.PingEvery; every > 0 {
		c.d.wg.Go(func() { c.pingLoop(every, stop) })
	}
	authed := c.d.cfg.Password == ""
	for {
		p, err := c.read()
		if err != nil {
			return err
		}
		if c.d.isStalled() {
			continue
		}
		switch p.typ {
		case 1: // HelloRequest
			if err := c.send(msg(2, F(1, uint32(1)), F(2, uint32(10)), F(3, "esphomemock"), F(4, c.d.cfg.Name))); err != nil {
				return err
			}
		case 3: // AuthenticationRequest
			if text(p.data, 1) != c.d.cfg.Password {
				_ = c.send(msg(4, F(1, true)))
				return errors.New("invalid password")
			}
			authed = true
		case 5: // DisconnectRequest
			_ = c.send(msg(6))
			return nil
		case 7: // PingRequest
			if err := c.send(msg(8)); err != nil {
				return err
			}
		case 8: // PingResponse
			c.d.mu.Lock()
			c.d.pongs++
			c.pinged = false
			c.d.mu.Unlock()
		case 9: // DeviceInfoRequest
			if err := c.send(msg(10, F(2, c.d.cfg.Name), F(3, c.d.cfg.MAC), F(4, "2026.11.0"), F(6, "esp32dev"),
				F(12, "Espressif"), F(13, c.d.cfg.Name))); err != nil {
				return err
			}
		case 11, 20, 33, 62:
			if !authed {
				// A device drops a client that skips the login.
				return errors.New("unauthenticated")
			}
			if err := c.handle(p); err != nil {
				return err
			}
		}
	}
}

// handle serves the messages that need a login.
func (c *conn) handle(p packet) error {
	switch p.typ {
	case 11: // ListEntitiesRequest
		var pkts []packet
		for _, e := range c.d.cfg.Entities {
			pkts = append(pkts, listPacket(e))
		}
		pkts = append(pkts, msg(19))
		return c.send(pkts...)
	case 20: // SubscribeStatesRequest
		c.d.mu.Lock()
		c.subscribed = true
		c.d.mu.Unlock()
		var pkts []packet
		for _, e := range c.d.cfg.Entities {
			if sp, ok := c.d.statePacket(e.Key); ok {
				pkts = append(pkts, sp)
			}
		}
		return c.send(pkts...)
	case 33: // SwitchCommandRequest
		m, err := numbers(p.data)
		if err != nil {
			return err
		}
		key, on := uint32(m[1]), m[2] != 0 //nolint:gosec // a fixed32
		c.d.mu.Lock()
		c.d.commands = append(c.d.commands, Command{Key: key, Kind: Switch, On: on})
		c.d.mu.Unlock()
		// A switch reports its new state, as a real one does.
		c.d.SetState(key, on)
	case 62: // ButtonCommandRequest
		m, err := numbers(p.data)
		if err != nil {
			return err
		}
		c.d.mu.Lock()
		c.d.commands = append(c.d.commands, Command{Key: uint32(m[1]), Kind: Button}) //nolint:gosec // a fixed32
		c.d.mu.Unlock()
	}
	return nil
}

func (c *conn) pingLoop(every time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		if c.d.isStalled() {
			continue
		}
		c.d.mu.Lock()
		missed := c.pinged
		c.pinged = true
		c.d.mu.Unlock()
		if missed {
			// No answer to the last ping: drop the client, as a device does.
			_ = c.nc.Close()
			return
		}
		if c.send(msg(7)) != nil {
			return
		}
	}
}

func listPacket(e Entity) packet {
	common := []Field{F(1, e.ObjectID), F(2, Fixed32(e.Key)), F(3, e.Name)}
	switch e.Kind {
	case Sensor:
		return msg(16, append(common, F(6, e.Unit), F(7, int32(1)), F(12, e.Disabled))...)
	case BinarySensor:
		return msg(12, append(common, F(7, e.Disabled))...)
	case Switch:
		return msg(17, append(common, F(7, e.Disabled))...)
	case Button:
		return msg(61, append(common, F(6, e.Disabled))...)
	case TextSensor:
		return msg(18, append(common, F(6, e.Disabled))...)
	}
	panic(fmt.Sprintf("esphomemock: unknown kind %q", e.Kind))
}

// statePacket is entity key's current state message; ok is false for a
// button, which has none.
func (d *Device) statePacket(key uint32) (packet, bool) {
	d.mu.Lock()
	state := d.states[key]
	d.mu.Unlock()
	for _, e := range d.cfg.Entities {
		if e.Key != key {
			continue
		}
		k := F(1, Fixed32(key))
		switch e.Kind {
		case Sensor:
			v, ok := state.(float32)
			return msg(25, k, F(2, v), F(3, !ok)), true
		case BinarySensor:
			v, ok := state.(bool)
			return msg(21, k, F(2, v), F(3, !ok)), true
		case Switch:
			v, ok := state.(bool)
			return msg(26, k, F(2, v), F(4, !ok)), true
		case TextSensor:
			v, ok := state.(string)
			return msg(27, k, F(2, v), F(3, !ok)), true
		}
	}
	return packet{}, false
}

// The framing, the device's side of it.

func (c *conn) read() (packet, error) {
	if c.decrypt == nil {
		return c.readPlain()
	}
	frame, err := c.readNoiseFrame()
	if err != nil {
		return packet{}, err
	}
	m, err := c.decrypt.Decrypt(nil, nil, frame)
	if err != nil || len(m) < 4 {
		return packet{}, errors.New("bad encrypted frame")
	}
	n := int(binary.BigEndian.Uint16(m[2:4]))
	if n > len(m)-4 {
		return packet{}, errors.New("bad encrypted frame length")
	}
	return packet{typ: binary.BigEndian.Uint16(m[:2]), data: m[4 : 4+n]}, nil
}

func (c *conn) readPlain() (packet, error) {
	b, err := c.r.ReadByte()
	if err != nil {
		return packet{}, err
	}
	if b != 0x00 {
		// A Noise client on a plaintext device: answer as the device does,
		// in plaintext, and close.
		_ = c.send(msg(5))
		return packet{}, errors.New("not plaintext")
	}
	size, err := binary.ReadUvarint(c.r)
	if err != nil {
		return packet{}, err
	}
	typ, err := binary.ReadUvarint(c.r)
	if err != nil {
		return packet{}, err
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return packet{}, err
	}
	return packet{typ: uint16(typ), data: data}, nil //nolint:gosec // a test fake
}

func (c *conn) readNoiseFrame() ([]byte, error) {
	var hdr [3]byte
	if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 0x01 {
		return nil, fmt.Errorf("bad indicator byte %d", hdr[0])
	}
	frame := make([]byte, binary.BigEndian.Uint16(hdr[1:]))
	if _, err := io.ReadFull(c.r, frame); err != nil {
		return nil, err
	}
	return frame, nil
}

func (c *conn) writeNoiseFrame(frame []byte) error {
	out := binary.BigEndian.AppendUint16([]byte{0x01}, uint16(len(frame))) //nolint:gosec // a test fake
	_, err := c.nc.Write(append(out, frame...))
	return err
}

// handshake is the responder's side of the Noise handshake.
func (c *conn) handshake() error {
	hello, err := c.readNoiseFrame()
	if err != nil {
		// A plaintext client: the device rejects it in a Noise frame.
		_ = c.writeNoiseFrame(append([]byte{0x01}, "Bad indicator byte"...))
		return err
	}
	prologue := binary.BigEndian.AppendUint16([]byte("NoiseAPIInit"), uint16(len(hello))) //nolint:gosec // a test fake
	prologue = append(prologue, hello...)
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:     noise.HandshakeNN, Initiator: false, Prologue: prologue,
		PresharedKey: c.d.psk, PresharedKeyPlacement: 0,
	})
	if err != nil {
		return err
	}
	var sh bytes.Buffer
	sh.WriteByte(0x01)
	sh.WriteString(c.d.cfg.Name)
	sh.WriteByte(0)
	sh.WriteString(c.d.cfg.MAC)
	sh.WriteByte(0)
	if err := c.writeNoiseFrame(sh.Bytes()); err != nil {
		return err
	}
	frame, err := c.readNoiseFrame()
	if err != nil {
		return err
	}
	if len(frame) == 0 || frame[0] != 0x00 {
		_ = c.writeNoiseFrame(append([]byte{0x01}, "Bad handshake error byte"...))
		return errors.New("bad handshake error byte")
	}
	if _, _, _, err := hs.ReadMessage(nil, frame[1:]); err != nil {
		_ = c.writeNoiseFrame(append([]byte{0x01}, "Handshake MAC failure"...))
		return errors.New("handshake MAC failure")
	}
	out, recv, send, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return err
	}
	if err := c.writeNoiseFrame(append([]byte{0x00}, out...)); err != nil {
		return err
	}
	c.encrypt, c.decrypt = send, recv
	return nil
}

func (c *conn) send(pkts ...packet) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.encrypt == nil {
		var buf bytes.Buffer
		for _, p := range pkts {
			buf.WriteByte(0x00)
			buf.Write(binary.AppendUvarint(nil, uint64(len(p.data))))
			buf.Write(binary.AppendUvarint(nil, uint64(p.typ)))
			buf.Write(p.data)
		}
		_, err := c.nc.Write(buf.Bytes())
		return err
	}
	var out []byte
	for _, p := range pkts {
		m := binary.BigEndian.AppendUint16(nil, p.typ)
		m = binary.BigEndian.AppendUint16(m, uint16(len(p.data))) //nolint:gosec // a test fake
		frame, err := c.encrypt.Encrypt(nil, nil, append(m, p.data...))
		if err != nil {
			return err
		}
		out = binary.BigEndian.AppendUint16(append(out, 0x01), uint16(len(frame))) //nolint:gosec // a test fake
		out = append(out, frame...)
	}
	_, err := c.nc.Write(out)
	return err
}
