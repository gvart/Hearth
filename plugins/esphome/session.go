// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// Message type IDs, the "(id)" options of ESPHome's api.proto.
const (
	msgHelloRequest           = 1
	msgHelloResponse          = 2
	msgAuthenticationRequest  = 3
	msgAuthenticationResponse = 4
	msgDisconnectRequest      = 5
	msgDisconnectResponse     = 6
	msgPingRequest            = 7
	msgPingResponse           = 8
	msgDeviceInfoRequest      = 9
	msgDeviceInfoResponse     = 10
	msgListEntitiesRequest    = 11
	msgListBinarySensor       = 12
	msgListSensor             = 16
	msgListSwitch             = 17
	msgListTextSensor         = 18
	msgListEntitiesDone       = 19
	msgSubscribeStatesRequest = 20
	msgBinarySensorState      = 21
	msgSensorState            = 25
	msgSwitchState            = 26
	msgTextSensorState        = 27
	msgSwitchCommandRequest   = 33
	msgListButton             = 61
	msgButtonCommandRequest   = 62
	apiVersionMajor           = 1
	apiVersionMinor           = 10
	clientInfo                = "Hearth"
	// maxListed bounds the entities a device may list: more is a protocol
	// error. maxEntities, fewer, is how many the hub is shown.
	maxListed = 256
	// maxText is the most bytes of a name, unit or text state kept: the
	// hub takes names of 128 bytes at most.
	maxText = 128
)

// Entity kinds.
const (
	kindSensor       = "sensor"
	kindBinarySensor = "binary_sensor"
	kindSwitch       = "switch"
	kindButton       = "button"
	kindTextSensor   = "text_sensor"
)

// Errors of a session.
var (
	// errInvalidPassword is firmware older than ESPHome 2026.1 rejecting
	// the API password.
	errInvalidPassword = errors.New("the device rejected the API password")
	// errClosed is the device closing the session.
	errClosed = errors.New("the device closed the connection")
	// errStalled is a device that sent nothing for keepaliveMisses pings.
	errStalled = errors.New("the device stopped answering")
)

// entity is one thing of an ESPHome device: a sensor, a binary sensor, a
// switch, a button or a text sensor.
type entity struct {
	// ID is the entity's id in Hearth: its kind and object ID, as
	// switch.relay.
	ID string
	// Key is the device's ID of the entity, a hash of its object ID.
	Key      uint32
	ObjectID string
	Name     string
	Kind     string
	Unit     string
	// Decimals is how many decimals the device shows of a sensor's value.
	Decimals int
	// State is a number for a sensor, a boolean for a binary sensor or a
	// switch, text for a text sensor; nil while the device has none, and
	// always for a button.
	State any
}

// deviceInfo is what a device says of itself.
type deviceInfo struct {
	Name, FriendlyName, MAC, Version, Model, Manufacturer string
}

// timing is how long a session waits; tests shorten it.
type timing struct {
	// handshake bounds the dial and the set-up, and write each send.
	handshake, write time.Duration
	// keepalive is how often the plugin pings a device; a device that sends
	// nothing for keepaliveMisses of them is given up on.
	keepalive time.Duration
	misses    int
	// retryMin and retryMax bound the wait before connecting again; a
	// rejected key or password waits retryMax at once.
	retryMin, retryMax time.Duration
	// flush is how often states are pushed to the hub.
	flush time.Duration
}

var defaultTiming = timing{
	handshake: 10 * time.Second, write: 5 * time.Second, keepalive: 20 * time.Second, misses: 3,
	retryMin: time.Second, retryMax: time.Minute, flush: 500 * time.Millisecond,
}

// session is one connection to a device, once it is set up.
type session struct {
	conn net.Conn
	f    framer
	info deviceInfo
	// entities are those the device listed and the hub is shown, in the
	// device's order.
	entities []entity
	t        timing

	wmu sync.Mutex
}

// setUp runs the handshake on conn, says hello, logs in on firmware that
// takes a password, and reads the device's info and entities. It then
// subscribes to their states: call run to receive them.
func setUp(ctx context.Context, conn net.Conn, psk []byte, password string, t timing) (*session, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(t.handshake))
	s := &session{conn: conn, t: t}
	if psk == nil {
		s.f = newPlainFramer(conn)
	} else {
		nf, _, err := noiseHandshake(conn, psk)
		if err != nil {
			return nil, setUpError(ctx, err)
		}
		s.f = nf
	}
	// As aioesphomeapi does, the login goes with the hello: firmware older
	// than ESPHome 2026.1 needs it, even without a password, and answers
	// only a wrong password; newer firmware ignores it.
	if err := s.send(helloRequest(), authenticationRequest(password), empty(msgDeviceInfoRequest), empty(msgListEntitiesRequest)); err != nil {
		return nil, setUpError(ctx, err)
	}
	hello, listed := false, 0
	for {
		p, err := s.f.read()
		if err != nil {
			return nil, setUpError(ctx, err)
		}
		done, err := s.setUpPacket(p, &hello, &listed)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
	}
	if !hello {
		return nil, fmt.Errorf("%w: entities listed before the hello", errProtocol)
	}
	if err := s.send(empty(msgSubscribeStatesRequest)); err != nil {
		return nil, setUpError(ctx, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return s, nil
}

// setUpError says what a read that failed during set-up means: a device that
// closes the connection on a wrong password, before it answers, is told
// apart by the caller.
func setUpError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case closedByDevice(err):
		return errClosed
	case errors.Is(err, os.ErrDeadlineExceeded):
		return errors.New("no answer in time")
	}
	return err
}

// closedByDevice is whether a read failed because the device closed the
// connection: cleanly, or with a reset when it closes with unread data or
// reboots.
func closedByDevice(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}

// setUpPacket handles one packet before the entity list is done, and reports
// whether it was its end.
func (s *session) setUpPacket(p packet, hello *bool, listed *int) (bool, error) {
	switch p.typ {
	case msgHelloResponse:
		m, err := decode(p.data)
		if err != nil {
			return false, fmt.Errorf("hello: %w", err)
		}
		if m.u32(1) != apiVersionMajor {
			return false, fmt.Errorf("%w: incompatible API version %d.%d", errProtocol, m.u32(1), m.u32(2))
		}
		*hello = true
	case msgAuthenticationResponse:
		m, err := decode(p.data)
		if err != nil {
			return false, fmt.Errorf("login: %w", err)
		}
		if m.flag(1) {
			return false, errInvalidPassword
		}
	case msgDeviceInfoResponse:
		m, err := decode(p.data)
		if err != nil {
			return false, fmt.Errorf("device info: %w", err)
		}
		s.info = deviceInfo{
			Name: clip(m.str(2)), FriendlyName: clip(m.str(13)), MAC: clip(m.str(3)),
			Version: clip(m.str(4)), Model: clip(m.str(6)), Manufacturer: clip(m.str(12)),
		}
	case msgListEntitiesDone:
		return true, nil
	case msgPingRequest, msgDisconnectRequest:
		return false, s.answer(p)
	default:
		e, ok, err := listedEntity(p)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
		if *listed++; *listed > maxListed {
			return false, fmt.Errorf("%w: more than %d entities", errProtocol, maxListed)
		}
		if len(s.entities) < maxEntities && !s.has(e.ID) {
			s.entities = append(s.entities, e)
		}
	}
	return false, nil
}

// has reports whether an entity of the session has id.
func (s *session) has(id string) bool {
	for _, e := range s.entities {
		if e.ID == id {
			return true
		}
	}
	return false
}

// answer answers the device's ping or disconnect request.
func (s *session) answer(p packet) error {
	switch p.typ {
	case msgPingRequest:
		return s.send(empty(msgPingResponse))
	case msgDisconnectRequest:
		_ = s.send(empty(msgDisconnectResponse))
		return errClosed
	}
	return nil
}

// stateUpdate is one entity's new state.
type stateUpdate struct {
	key   uint32
	state any
}

// run reads the session until ctx is done or the connection fails, handing
// each state to onState and answering the device's pings. It pings the device
// itself every keepalive, and gives up when nothing arrives for misses of
// them: a device that lost power never closes the connection.
func (s *session) run(ctx context.Context, onState func(stateUpdate)) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { _ = s.conn.SetReadDeadline(time.Now()) })
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
		stop()
	}()
	wg.Go(func() {
		t := time.NewTicker(s.t.keepalive)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.send(empty(msgPingRequest)) != nil {
					// The read fails too, or stalls until its deadline.
					return
				}
			}
		}
	})
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(time.Duration(s.t.misses) * s.t.keepalive))
		p, err := s.f.read()
		if err != nil {
			switch {
			case ctx.Err() != nil:
				return nil
			case closedByDevice(err):
				return errClosed
			case errors.Is(err, os.ErrDeadlineExceeded):
				return errStalled
			}
			return err
		}
		switch p.typ {
		case msgPingRequest, msgDisconnectRequest:
			if err := s.answer(p); err != nil {
				return err
			}
			continue
		}
		u, ok, err := decodeState(p)
		if err != nil {
			return err
		}
		if ok {
			onState(u)
		}
	}
}

// close says goodbye and closes the connection.
func (s *session) close() {
	_ = s.send(empty(msgDisconnectRequest))
	_ = s.conn.Close()
}

// send writes pkts in one go, within the write timeout: a device that stops
// reading, or a hub with as much queued as it takes, fails it rather than
// hold it. It is safe for concurrent use.
func (s *session) send(pkts ...packet) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(s.t.write))
	err := s.f.write(pkts...)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return errors.New("the device does not take what is sent")
	}
	return err
}

// entityIDRE is what the hub takes as an entity's id.
var entityIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// entityID is the id of the entity of kind with objectID and key: its kind
// and object ID, or its kind and key when the object ID does not make an
// id the hub takes.
func entityID(kind, objectID string, key uint32) string {
	if id := kind + "." + objectID; entityIDRE.MatchString(id) {
		return id
	}
	return fmt.Sprintf("%s.k%08x", kind, key)
}

// listedEntity decodes a ListEntities*Response the hub shows; ok is false
// for the other kinds, and for an entity the device keeps disabled.
func listedEntity(p packet) (entity, bool, error) {
	// The field numbers of each kind's response: its unit and decimals (a
	// sensor's only), its disabled_by_default.
	var kind string
	var unitField, decimalsField, disabledField protowire.Number
	switch p.typ {
	case msgListSensor:
		kind, unitField, decimalsField, disabledField = kindSensor, 6, 7, 12
	case msgListBinarySensor:
		kind, disabledField = kindBinarySensor, 7
	case msgListSwitch:
		kind, disabledField = kindSwitch, 7
	case msgListButton:
		kind, disabledField = kindButton, 6
	case msgListTextSensor:
		kind, disabledField = kindTextSensor, 6
	default:
		return entity{}, false, nil
	}
	m, err := decode(p.data)
	if err != nil {
		return entity{}, false, fmt.Errorf("entity: %w", err)
	}
	e := entity{Key: m.u32(2), ObjectID: m.str(1), Name: clip(m.str(3)), Kind: kind}
	if unitField != 0 {
		e.Unit, e.Decimals = clip(m.str(unitField)), int(m.i32(decimalsField))
	}
	if m.flag(disabledField) || e.ObjectID == "" || !utf8.ValidString(e.ObjectID) {
		return entity{}, false, nil
	}
	if e.Decimals < 0 || e.Decimals > 10 {
		e.Decimals = 0
	}
	if e.Name == "" {
		e.Name = clip(e.ObjectID)
	}
	e.ID = entityID(kind, e.ObjectID, e.Key)
	return e, true, nil
}

// decodeState decodes a *StateResponse; ok is false for any other message.
func decodeState(p packet) (stateUpdate, bool, error) {
	missingField := protowire.Number(3)
	switch p.typ {
	case msgSensorState, msgBinarySensorState, msgTextSensorState:
	case msgSwitchState:
		missingField = 4
	default:
		return stateUpdate{}, false, nil
	}
	m, err := decode(p.data)
	if err != nil {
		return stateUpdate{}, false, fmt.Errorf("state: %w", err)
	}
	u := stateUpdate{key: m.u32(1)}
	if m.flag(missingField) {
		return u, true, nil
	}
	switch p.typ {
	case msgSensorState:
		u.state = sensorValue(m.f32(2))
	case msgBinarySensorState, msgSwitchState:
		u.state = m.flag(2)
	case msgTextSensorState:
		u.state = clip(m.str(2))
	}
	return u, true, nil
}

// sensorValue is a sensor's state as JSON can carry it: ESPHome sends NaN
// for "unknown", and JSON has no NaN or infinity.
func sensorValue(v float32) any {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	// The shortest decimal that reads back as the float32: 21.3, not
	// 21.299999237060547.
	out, err := strconv.ParseFloat(strconv.FormatFloat(f, 'g', -1, 32), 64)
	if err != nil {
		return nil
	}
	return out
}

// clip cuts what a device says to maxText bytes of valid UTF-8.
func clip(s string) string {
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	if len(s) <= maxText {
		return s
	}
	s = s[:maxText]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
