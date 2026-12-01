// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/encoding/protowire"
)

// The few messages of ESPHome's api.proto (MIT) the plugin speaks, encoded
// and decoded by hand: a protobuf runtime would cost the module megabytes
// for some twenty small messages. Field numbers are api.proto's.

// fields is a decoded message: the last value of each field, by number.
// Varints and fixed32 values are numbers; length-delimited ones are bytes.
type fields struct {
	nums  map[protowire.Number]uint64
	bytes map[protowire.Number][]byte
}

// decode reads a message. A field of a type the plugin does not read is
// skipped; a message that does not parse is an error.
func decode(b []byte) (fields, error) {
	f := fields{nums: map[protowire.Number]uint64{}, bytes: map[protowire.Number][]byte{}}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return fields{}, fmt.Errorf("%w: %w", errProtocol, protowire.ParseError(n))
		}
		b = b[n:]
		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return fields{}, fmt.Errorf("%w: %w", errProtocol, protowire.ParseError(n))
			}
			f.nums[num], b = v, b[n:]
		case protowire.Fixed32Type:
			v, n := protowire.ConsumeFixed32(b)
			if n < 0 {
				return fields{}, fmt.Errorf("%w: %w", errProtocol, protowire.ParseError(n))
			}
			f.nums[num], b = uint64(v), b[n:]
		case protowire.BytesType:
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return fields{}, fmt.Errorf("%w: %w", errProtocol, protowire.ParseError(n))
			}
			f.bytes[num], b = v, b[n:]
		default:
			n := protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return fields{}, fmt.Errorf("%w: %w", errProtocol, protowire.ParseError(n))
			}
			b = b[n:]
		}
	}
	return f, nil
}

func (f fields) str(n protowire.Number) string { return string(f.bytes[n]) }
func (f fields) u32(n protowire.Number) uint32 { return uint32(f.nums[n]) } //nolint:gosec // a uint32 or fixed32 field
func (f fields) i32(n protowire.Number) int32  { return int32(f.nums[n]) }  //nolint:gosec // an int32 field, as protobuf truncates it
func (f fields) flag(n protowire.Number) bool  { return f.nums[n] != 0 }
func (f fields) f32(n protowire.Number) float32 {
	return math.Float32frombits(uint32(f.nums[n])) //nolint:gosec // a float field is a fixed32
}

// message builds a message. Zero values are left out, as protobuf does.
type message []byte

func (m message) str(n protowire.Number, s string) message {
	if s == "" {
		return m
	}
	return protowire.AppendString(protowire.AppendTag(m, n, protowire.BytesType), s)
}

func (m message) u32(n protowire.Number, v uint32) message {
	if v == 0 {
		return m
	}
	return protowire.AppendVarint(protowire.AppendTag(m, n, protowire.VarintType), uint64(v))
}

func (m message) fixed32(n protowire.Number, v uint32) message {
	if v == 0 {
		return m
	}
	return protowire.AppendFixed32(protowire.AppendTag(m, n, protowire.Fixed32Type), v)
}

func (m message) flag(n protowire.Number, v bool) message {
	if !v {
		return m
	}
	return protowire.AppendVarint(protowire.AppendTag(m, n, protowire.VarintType), 1)
}

// Messages the plugin sends.

func helloRequest() packet {
	return packet{typ: msgHelloRequest, data: message(nil).str(1, clientInfo).u32(2, apiVersionMajor).u32(3, apiVersionMinor)}
}

func authenticationRequest(password string) packet {
	return packet{typ: msgAuthenticationRequest, data: message(nil).str(1, password)}
}

func switchCommandRequest(key uint32, on bool) packet {
	return packet{typ: msgSwitchCommandRequest, data: message(nil).fixed32(1, key).flag(2, on)}
}

func buttonCommandRequest(key uint32) packet {
	return packet{typ: msgButtonCommandRequest, data: message(nil).fixed32(1, key)}
}

// empty is a message without fields, such as a ping.
func empty(typ uint16) packet { return packet{typ: typ} }
