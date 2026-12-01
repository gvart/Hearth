// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// Message types of protocol version 1. Every line on the plugin's stdin and
// stdout is one JSON object with a "type".
const (
	// typeHello opens a session: the hub sends its protocol version, the
	// plugin answers with its own, its name and its version.
	typeHello = "hello"
	// typePing asks a plugin to show it is alive: it answers typePong with
	// the same id.
	typePing = "ping"
	typePong = "pong"
	// typeDiscover asks a plugin for its devices: it answers typeDevices
	// with the same id. A plugin may also send typeDevices on its own, with
	// no id, whenever its devices change.
	typeDiscover = "discover"
	typeDevices  = "devices"
	// typeState is an entity's new state, pushed by the plugin.
	typeState = "state"
	// typeCommand runs a declared command: the plugin answers typeResult
	// with the same id.
	typeCommand = "command"
	typeResult  = "result"
)

// Message types protocol version 2 adds (docs/plugins.md, Protocol 2).
const (
	// typeConfigure gives the plugin one instance's settings and secrets,
	// after hello.
	typeConfigure = "configure"
	// typeCancel tells the plugin the hub no longer waits for the command
	// of its id: the plugin may stop it. Nothing answers it.
	typeCancel = "cancel"
	// typeIO is an event of a connection a WASM plugin dialled: open,
	// readable, eof or error.
	typeIO = "io"
	// typeEvent is a hub event a plugin subscribed to (events.subscribe).
	typeEvent = "event"
)

// Events of a typeIO message.
const (
	ioOpen     = "open"
	ioReadable = "readable"
	ioEOF      = "eof"
	ioError    = "error"
)

// Outcomes a protocol 2 result may carry: the command did what it was
// asked, the plugin cannot tell whether it did, or it did part of it.
const (
	OutcomeDone    = "done"
	OutcomeUnknown = "unknown"
	OutcomePartial = "partial"
)

// Limits on what a plugin reports.
const (
	maxDevices  = 256
	maxEntities = 64
	maxName     = 128
	maxState    = 4 << 10
	maxOutput   = 64 << 10
	maxArgs     = 16 << 10
	// maxStderrLine and stderrLines bound the tail of a plugin's stderr the
	// hub keeps.
	maxStderrLine = 512
	stderrLines   = 20
)

// message is one line of the protocol, in either direction.
type message struct {
	Type     string          `json:"type"`
	ID       string          `json:"id,omitempty"`
	Protocol int             `json:"protocol,omitempty"`
	Name     string          `json:"name,omitempty"`
	Version  string          `json:"version,omitempty"`
	Devices  []Device        `json:"devices,omitempty"`
	Device   string          `json:"device,omitempty"`
	Entity   string          `json:"entity,omitempty"`
	State    json.RawMessage `json:"state,omitempty"`
	Command  string          `json:"command,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	OK       bool            `json:"ok,omitempty"`
	Output   string          `json:"output,omitempty"`
	Error    string          `json:"error,omitempty"`

	// Protocol 2: a command's instance and dry run, and a result's data
	// and outcome.
	Instance string          `json:"instance,omitempty"`
	DryRun   bool            `json:"dry_run,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
	Outcome  string          `json:"outcome,omitempty"`
	// Protocol 2: configure's settings and secrets.
	Settings json.RawMessage   `json:"settings,omitempty"`
	Secrets  map[string]string `json:"secrets,omitempty"`
	// Protocol 2: an io event's connection, event and negotiated ALPN.
	Conn  int    `json:"conn,omitempty"`
	Event string `json:"event,omitempty"`
	ALPN  string `json:"alpn,omitempty"`
	// Protocol 2, exec plugins: a call's host function and request, and
	// its call.result's result.
	Fn     string          `json:"fn,omitempty"`
	Req    json.RawMessage `json:"req,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// maxData bounds a protocol 2 result's data.
const maxData = 256 << 10

// Device is a device a plugin reports.
type Device struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind,omitempty"`
	Entities []Entity `json:"entities"`
	// Links are its link keys (link.go): mac, ip, hostname, serial,
	// k8s_node.
	Links map[string]string `json:"links,omitempty"`
	// LinkedDevice is the Hearth device its link keys name, set by the hub
	// when it lists it; never the plugin's.
	LinkedDevice string `json:"linked_device,omitempty"`
	// Instance is the instance of a protocol 2 plugin the device belongs
	// to, which its commands go to: the one inventory.put named, or one a
	// devices message names that runs here (ownDevices). Empty for a plugin
	// without instances.
	Instance string `json:"instance,omitempty"`
}

// Entity is one thing of a device a plugin reports: a sensor, a switch.
type Entity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
	Unit string `json:"unit,omitempty"`
	// State is the entity's last state, any JSON value; null if none yet.
	State json.RawMessage `json:"state"`
}

// validDevices checks the devices a plugin reports.
func validDevices(devs []Device) error {
	if len(devs) > maxDevices {
		return fmt.Errorf("more than %d devices", maxDevices)
	}
	seen := make(map[string]bool, len(devs))
	for _, d := range devs {
		if !idRE().MatchString(d.ID) {
			return fmt.Errorf("invalid device id %.64q", d.ID)
		}
		if seen[d.ID] {
			return fmt.Errorf("device %q reported twice", d.ID)
		}
		seen[d.ID] = true
		if err := validText(d.Name, d.Kind); err != nil {
			return fmt.Errorf("device %q: %w", d.ID, err)
		}
		if err := validLinks(d.Links); err != nil {
			return fmt.Errorf("device %q: %w", d.ID, err)
		}
		if d.LinkedDevice != "" {
			return fmt.Errorf("device %q: linked_device is the hub's", d.ID)
		}
		if len(d.Entities) > maxEntities {
			return fmt.Errorf("device %q: more than %d entities", d.ID, maxEntities)
		}
		ents := make(map[string]bool, len(d.Entities))
		for _, e := range d.Entities {
			if !idRE().MatchString(e.ID) {
				return fmt.Errorf("device %q: invalid entity id %.64q", d.ID, e.ID)
			}
			if ents[e.ID] {
				return fmt.Errorf("device %q: entity %q reported twice", d.ID, e.ID)
			}
			ents[e.ID] = true
			if err := validText(e.Name, e.Kind, e.Unit); err != nil {
				return fmt.Errorf("device %q entity %q: %w", d.ID, e.ID, err)
			}
			if len(e.State) > maxState {
				return fmt.Errorf("device %q entity %q: state larger than %d bytes", d.ID, e.ID, maxState)
			}
		}
	}
	return nil
}

func validText(ss ...string) error {
	for _, s := range ss {
		if len(s) > maxName || !utf8.ValidString(s) {
			return errors.New("name, kind or unit too long or not UTF-8")
		}
	}
	return nil
}

// truncate cuts s to at most n bytes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
