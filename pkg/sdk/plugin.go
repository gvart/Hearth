// SPDX-License-Identifier: Apache-2.0

package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
)

// ProtocolVersion is the newest plugin protocol this SDK speaks. It answers
// the hub's hello with the version the hub offers, which is the one the
// plugin's manifest names, up to this one.
const ProtocolVersion = 2

// maxLine is the longest line the SDK reads from the hub.
const maxLine = 1 << 20

// Device is a device a plugin reports, with its entities.
type Device struct {
	// ID is unique within the plugin: letters, digits, '.', '_' and '-';
	// up to 64.
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind,omitempty"`
	Entities []Entity `json:"entities"`
	// Links are keys the hub links the device to a Hearth device by:
	// "mac", "ip", "hostname", "serial" or "k8s_node", up to 128 bytes
	// each.
	Links map[string]string `json:"links,omitempty"`
	// Instance is the instance the device belongs to, which its commands
	// go to (protocol 2): one this plugin runs. Left empty, the hub sets
	// the only one it runs; PutInventory sets the one it names.
	Instance string `json:"instance,omitempty"`
}

// Entity is one thing of a device: a sensor, a switch.
type Entity struct {
	// ID is unique within the device, as a device's ID is.
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
	// Unit is the state's unit, such as W or °C.
	Unit string `json:"unit,omitempty"`
	// State is any JSON value, up to 4 KiB; nil if none yet.
	State any `json:"state"`
}

// Command is a command the hub sends, once policy allowed it. It is always
// one the plugin's manifest declares.
type Command struct {
	Name string
	// Device is the device the command is for, if the caller named one.
	Device string
	// Args are the command's arguments: a JSON object, or empty.
	Args json.RawMessage
	// Instance is the instance the command is for, if the caller named one
	// (protocol 2).
	Instance string
	// DryRun asks the plugin to say what the command would do, and do
	// nothing (protocol 2): only for a command whose manifest declares
	// dry_run, and only to Handle.
	DryRun bool
}

// Result is what a command did (protocol 2).
type Result struct {
	// Output is shown to whoever ran the command, up to 64 KiB.
	Output string
	// Data is any JSON value, up to 256 KiB: what an automation's
	// plugin_check reads.
	Data any
	// Outcome is OutcomeDone (also when empty), OutcomeUnknown when the
	// plugin cannot tell whether the command acted, or OutcomePartial.
	Outcome string
}

// Outcomes of a Result.
const (
	OutcomeDone    = "done"
	OutcomeUnknown = "unknown"
	OutcomePartial = "partial"
)

// Instance is one configured instance of a plugin of protocol 2: a
// connection to one server, with its settings and secrets.
type Instance struct {
	ID string
	// Settings are its settings, a JSON object, as the manifest's settings
	// schema says; never a secret.
	Settings json.RawMessage
	// Secrets are its secret fields that are set, by name. The hub never
	// shows them, and scrubs them from what the plugin writes on stderr and
	// in its commands' output and errors.
	Secrets map[string]string
}

// ErrNotStarted is a state or devices update sent before the hub greeted
// the plugin: it is dropped.
var ErrNotStarted = errors.New("sdk: the hub has not greeted the plugin yet")

// Plugin is a Hearth plugin: fill in its fields and call Run. The same
// plugin builds as an exec plugin (any GOOS) and as a WASM plugin
// (GOOS=wasip1 GOARCH=wasm).
type Plugin struct {
	// Name is the name in the plugin's manifest. Empty means the
	// HEARTH_PLUGIN environment variable, which the hub sets.
	Name string
	// Version is the plugin's own version.
	Version string
	// Discover returns every device of the plugin; nil reports none. It
	// needs the discover capability in the manifest. An error ends Serve.
	Discover func(ctx context.Context) ([]Device, error)
	// Command runs a command and returns its output, up to 64 KiB, or why
	// it failed. It needs the command capability in the manifest. It is
	// never given a dry run: one fails unless Handle is set, so that a
	// handler written before dry runs never acts for real on one.
	Command func(ctx context.Context, c Command) (string, error)
	// Handle runs a command as Command does, with a Result: data and an
	// outcome besides the output (protocol 2). When set, Command is not
	// called. It is given dry runs, Command.DryRun set, for the commands
	// whose manifest declares dry_run: it must then do nothing.
	Handle func(ctx context.Context, c Command) (Result, error)
	// Configure takes one instance's settings and secrets (protocol 2): at
	// start, once for each instance, before any command. A discover or a
	// command waits until every Configure begun before it returned; the
	// hub's pings and connection events are answered meanwhile, so
	// Configure may dial. An error is printed on stderr; the plugin keeps
	// running.
	Configure func(ctx context.Context, in Instance) error

	// The handlers of the requests of the plugin's kinds (protocol 2), each
	// called only if the manifest declares its kind: notifier, metrics-
	// source, discovery-source, llm. HandleMetricsQuery's answer is sent
	// as JSON.
	HandleNotify       func(ctx context.Context, n Notification) error
	HandleMetricsQuery func(ctx context.Context, q MetricsQuery) (any, error)
	HandleHosts        func(ctx context.Context, instance string) ([]NetworkHost, error)
	HandleComplete     func(ctx context.Context, c Completion) (Answer, error)
	// HandleEvent gets the events Subscribe asked for.
	HandleEvent func(ctx context.Context, e Event)

	mu      sync.Mutex
	w       io.Writer
	greeted bool
	// proto is the protocol of the session, once greeted.
	proto int
	// fail ends Serve with an error a handler of protocol 2 returned.
	fail func(error)
	// configuring are the Configure calls begun, each closed once it
	// returned: only Serve's loop touches it.
	configuring []chan struct{}
	// running cancels the context of each command running, by id: the hub
	// sends cancel when it no longer waits for one (protocol 2).
	running map[string]context.CancelFunc
	// hostPages keeps the hosts list a paging hub is reading (hostpages.go).
	hostPages hostsPages
	// conns are the connections the plugin dialled, by handle (protocol 2,
	// WASM).
	conns connRouter
	// calls are an exec plugin's host calls waiting for their call.result,
	// by id.
	calls map[string]chan message
	// secrets are the secrets of each instance configured, by instance:
	// an exec plugin's DialTLS reads a client certificate from them.
	secrets map[string]map[string]string
}

// message is one line of the protocol, in either direction.
type message struct {
	Type     string          `json:"type"`
	ID       string          `json:"id,omitempty"`
	Protocol int             `json:"protocol,omitempty"`
	Name     string          `json:"name,omitempty"`
	Version  string          `json:"version,omitempty"`
	Devices  *[]Device       `json:"devices,omitempty"`
	Device   string          `json:"device,omitempty"`
	Entity   string          `json:"entity,omitempty"`
	State    any             `json:"state,omitempty"`
	Command  string          `json:"command,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	OK       bool            `json:"ok,omitempty"`
	Output   string          `json:"output,omitempty"`
	Error    string          `json:"error,omitempty"`

	Instance string            `json:"instance,omitempty"`
	DryRun   bool              `json:"dry_run,omitempty"`
	Data     any               `json:"data,omitempty"`
	Outcome  string            `json:"outcome,omitempty"`
	Settings json.RawMessage   `json:"settings,omitempty"`
	Secrets  map[string]string `json:"secrets,omitempty"`
	Conn     int               `json:"conn,omitempty"`
	Event    string            `json:"event,omitempty"`
	ALPN     string            `json:"alpn,omitempty"`
	// An exec plugin's host call, and its call.result.
	Fn     string          `json:"fn,omitempty"`
	Req    json.RawMessage `json:"req,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// Run serves the hub on stdin and stdout until the hub closes stdin, or ctx
// is done.
func (p *Plugin) Run(ctx context.Context) error { return p.Serve(ctx, stdin(), os.Stdout) }

// Serve serves the hub's messages read from r, writing the plugin's to w,
// until r ends, or ctx is done (checked between messages: a read waiting
// for the hub is not interrupted). With protocol 1, messages are handled
// one at a time, with ctx. With protocol 2, Configure, Discover and each
// command run on goroutines of their own, so that a handler may wait on a
// connection while the hub's pings and other messages are answered: they
// must be safe to run at once. A discover or a command still starts only
// once every Configure before it returned. SetState and SetDevices may be called from
// other goroutines meanwhile.
func (p *Plugin) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	p.mu.Lock()
	p.w, p.greeted, p.proto = w, false, 0
	p.mu.Unlock()
	p.configuring = nil
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer p.conns.closeAll()
	defer p.endCalls()
	failed := make(chan error, 1)
	p.fail = func(err error) {
		select {
		case failed <- err:
		default:
		}
	}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		select {
		case err := <-failed:
			return err
		default:
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := readLine(br)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sdk: read: %w", err)
		}
		if len(b) == 0 {
			continue
		}
		var m message
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("sdk: a line from the hub is not JSON: %w", err)
		}
		if err := p.handle(ctx, m); err != nil {
			return err
		}
	}
}

func readLine(br *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf)+len(chunk) > maxLine+1 {
			return nil, fmt.Errorf("a line is longer than %d bytes", maxLine)
		}
		switch {
		case err == nil:
			return append(buf, chunk[:len(chunk)-1]...), nil
		case errors.Is(err, bufio.ErrBufferFull):
			buf = append(buf, chunk...)
		default:
			return nil, err
		}
	}
}

// handle answers one message of the hub. Types it does not know are
// ignored: newer hubs may send more.
func (p *Plugin) handle(ctx context.Context, m message) error {
	switch m.Type {
	case "hello":
		name := p.Name
		if name == "" {
			name = os.Getenv("HEARTH_PLUGIN")
		}
		// The version the hub offers, which its manifest names; a hub of
		// protocol 1 says 1, or nothing.
		proto := min(max(m.Protocol, 1), ProtocolVersion)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.greeted, p.proto = true, proto
		return p.writeLocked(message{Type: "hello", Protocol: proto, Name: name, Version: p.Version})
	case "ping":
		return p.write(message{Type: "pong", ID: m.ID})
	case "io":
		p.conns.event(m)
		return nil
	case "call.result":
		p.callResult(m)
		return nil
	case "cancel":
		// The hub no longer waits for the command: its context is done.
		p.mu.Lock()
		stop := p.running[m.ID]
		p.mu.Unlock()
		if stop != nil {
			stop()
		}
		return nil
	case "event":
		if p.HandleEvent != nil {
			go p.HandleEvent(ctx, Event{Name: m.Event, Device: m.Device})
		}
		return nil
	case "notify", "metrics.query", "hosts", "complete":
		// A request of one of the plugin's kinds: on a goroutine, as a
		// command, once configured.
		wait := p.unconfigured()
		go func() {
			for _, ch := range wait {
				select {
				case <-ch:
				case <-ctx.Done():
					return
				}
			}
			if err := p.runKind(ctx, m); err != nil {
				p.fail(err)
			}
		}()
		return nil
	case "discover", "command", "configure":
		if p.protocol() < 2 {
			return p.run(ctx, m)
		}
		// On a goroutine of its own: the loop goes on reading, and answers
		// pings and connection events while the handler waits. A discover
		// or a command waits for the configures before it first.
		var wait []chan struct{}
		var done chan struct{}
		if m.Type == "configure" {
			done = make(chan struct{})
			p.configuring = append(p.configuring, done)
		} else {
			wait = p.unconfigured()
		}
		var finish func()
		if m.Type == "command" && m.ID != "" {
			// Its own context, which the hub's cancel ends.
			var stop context.CancelFunc
			ctx, stop = context.WithCancel(ctx)
			p.mu.Lock()
			if p.running == nil {
				p.running = map[string]context.CancelFunc{}
			}
			p.running[m.ID] = stop
			p.mu.Unlock()
			finish = func() {
				p.mu.Lock()
				delete(p.running, m.ID)
				p.mu.Unlock()
				stop()
			}
		}
		go func() {
			if done != nil {
				defer close(done)
			}
			if finish != nil {
				defer finish()
			}
			for _, ch := range wait {
				select {
				case <-ch:
				case <-ctx.Done():
					return
				}
			}
			if err := p.run(ctx, m); err != nil {
				p.fail(err)
			}
		}()
	}
	return nil
}

// unconfigured are the Configure calls begun that have not returned yet.
func (p *Plugin) unconfigured() []chan struct{} {
	open := p.configuring[:0]
	for _, ch := range p.configuring {
		select {
		case <-ch:
		default:
			open = append(open, ch)
		}
	}
	clear(p.configuring[len(open):])
	p.configuring = open
	return slices.Clone(open)
}

func (p *Plugin) protocol() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.proto
}

// run handles a discover, a command or a configure.
func (p *Plugin) run(ctx context.Context, m message) error {
	switch m.Type {
	case "discover":
		devs := []Device{}
		if p.Discover != nil {
			d, err := p.Discover(ctx)
			if err != nil {
				return fmt.Errorf("sdk: discover: %w", err)
			}
			devs = append(devs, d...)
		}
		return p.write(message{Type: "devices", ID: m.ID, Devices: &devs})
	case "configure":
		p.mu.Lock()
		if p.secrets == nil {
			p.secrets = map[string]map[string]string{}
		}
		p.secrets[m.Instance] = m.Secrets
		p.mu.Unlock()
		if p.Configure == nil {
			return nil
		}
		if err := p.Configure(ctx, Instance{ID: m.Instance, Settings: m.Settings, Secrets: m.Secrets}); err != nil {
			// Its own stderr: the hub scrubs the secrets from it.
			_, _ = fmt.Fprintf(os.Stderr, "configure %s: %v\n", m.Instance, err)
		}
		return nil
	}
	c := Command{Name: m.Command, Device: m.Device, Args: m.Args, Instance: m.Instance, DryRun: m.DryRun}
	res := message{Type: "result", ID: m.ID}
	switch {
	case p.Handle != nil:
		if r, err := p.Handle(ctx, c); err != nil {
			res.Error = err.Error()
		} else {
			res.OK, res.Output, res.Data, res.Outcome = true, r.Output, r.Data, r.Outcome
		}
	case c.DryRun:
		// Command predates dry runs: it could act for real.
		res.Error = "sdk: this plugin takes no dry run: its Handle is not set"
	case p.Command != nil:
		if out, err := p.Command(ctx, c); err != nil {
			res.Error = err.Error()
		} else {
			res.OK, res.Output = true, out
		}
	default:
		res.Error = "the plugin has no commands"
	}
	return p.write(res)
}

// SetState pushes an entity's new state; it needs the state capability in
// the manifest. The hub drops a state of a device or entity the plugin has
// not reported.
func (p *Plugin) SetState(device, entity string, state any) error {
	return p.push(message{Type: "state", Device: device, Entity: entity, State: state})
}

// SetDevices reports the plugin's devices, replacing those before, without
// waiting for the hub to ask; it needs the discover capability.
func (p *Plugin) SetDevices(devs []Device) error {
	if devs == nil {
		devs = []Device{}
	}
	return p.push(message{Type: "devices", Devices: &devs})
}

func (p *Plugin) push(m message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.greeted {
		return ErrNotStarted
	}
	return p.writeLocked(m)
}

func (p *Plugin) write(m message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.writeLocked(m)
}

func (p *Plugin) writeLocked(m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("sdk: %s: %w", m.Type, err)
	}
	if _, err := p.w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("sdk: write: %w", err)
	}
	return nil
}
