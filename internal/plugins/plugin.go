// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Plugin states.
const (
	StateStarting   = "starting"
	StateRunning    = "running"
	StateRestarting = "restarting"
	StateStopped    = "stopped"
)

// Options bound a plugin's process. The zero value of a field means its
// default.
type Options struct {
	// BackoffMin and BackoffMax bound the wait before a restart, which
	// doubles after each failure. Defaults 1s and 5m.
	BackoffMin, BackoffMax time.Duration
	// HealthyAfter is how long a process must have run for the next
	// failure to start the backoff over. Default 1m.
	HealthyAfter time.Duration
	// StartTimeout is how long a started plugin has to answer hello.
	// Default 10s.
	StartTimeout time.Duration
	// PingEvery is how often the hub pings a running plugin, and
	// ReplyTimeout how long it waits for the pong before it restarts the
	// plugin as hung. Defaults 30s and 10s.
	PingEvery, ReplyTimeout time.Duration
	// DiscoverEvery is how often the hub asks a plugin with the discover
	// capability for its devices. Default 1m.
	DiscoverEvery time.Duration
	// CommandTimeout is how long a command, or a discover, may take.
	// Default 30s.
	CommandTimeout time.Duration
	// MaxLine is the longest line a plugin may print. Default 1 MiB.
	MaxLine int
	// MaxRate is the most lines a plugin may print in a second. Default 200.
	MaxRate int
	// ConnIdle is how long a WASM plugin's connection may carry nothing
	// before the hub closes it. Default 5m.
	ConnIdle time.Duration
	// HubAddrs are the hub's listening addresses (host:port): a static
	// host a WASM plugin's manifest grants is refused a dial to one of
	// this machine's addresses at one of their ports.
	HubAddrs []string

	// allowLocalStatic lets static hosts reach loopback: tests only.
	allowLocalStatic bool
	// rawCalls replaces maxRawCalls when set: tests only, to drive a
	// module past it.
	rawCalls int
	// interpreter runs WASM modules in wazero's interpreter, as on a
	// platform without its compiler (linux/armv7), and noStopOnCancel
	// without stop on cancel: tests only, to measure them
	// (official_kubernetes_bench_test.go).
	interpreter, noStopOnCancel bool
	// wasmCache shares compiled WASM modules between the plugins that share
	// it; withDefaults makes one.
	wasmCache *wasmCache
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.BackoffMin, time.Second)
	def(&o.BackoffMax, 5*time.Minute)
	def(&o.HealthyAfter, time.Minute)
	def(&o.StartTimeout, 10*time.Second)
	def(&o.PingEvery, 30*time.Second)
	def(&o.ReplyTimeout, 10*time.Second)
	def(&o.DiscoverEvery, time.Minute)
	def(&o.CommandTimeout, 30*time.Second)
	def(&o.ConnIdle, 5*time.Minute)
	if o.MaxLine <= 0 {
		o.MaxLine = 1 << 20
	}
	if o.MaxRate <= 0 {
		o.MaxRate = 200
	}
	if o.wasmCache == nil {
		o.wasmCache = &wasmCache{}
	}
	return o
}

// errViolation marks a plugin breaking the protocol: the hub restarts it.
var errViolation = errors.New("protocol violation")

func violation(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errViolation, fmt.Sprintf(format, args...))
}

// plugin supervises one plugin: it runs its process, restarts it with
// backoff, and keeps what it reported.
type plugin struct {
	m       Manifest
	o       Options
	pol     Policy
	log     *slog.Logger
	secrets SecretOpener
	now     func() time.Time

	mu        sync.Mutex
	state     string
	lastErr   string
	restarts  int
	startedAt time.Time
	devices   []Device
	stderr    []string
	proc      *proc
	// scrub scrubs the secrets of the instances it runs with from what it
	// writes: its stderr, its errors, its commands' output.
	scrub *Scrubber
	// opened are the secrets of the instances it runs with, by instance
	// and field: a tls.dial's client certificate is read from them.
	opened map[string]map[string]string
	// health is what the last read of each instance was answered, by
	// instance, since its process started (health.go).
	health map[string]InstanceHealth

	// wasm is a WASM plugin's runtime, once it started; only run's
	// goroutine and the module's host calls touch it.
	wasm *wasmRuntime

	// deps is what its host functions reach, and calls what they did
	// since it started (hostfuncs.go).
	deps  HostDeps
	calls hostCalls
	// notifyRate caps its notify.send calls (hostfuncs.go).
	notifyRate notifyLimit
	// net rolls up its allowed http calls (rollup.go).
	net netRollup
}

// proc is one running process of a plugin, once it said hello.
type proc struct {
	// send queues lines for the plugin's stdin; a full queue means the
	// plugin stopped reading, and stops it.
	send chan []byte
	// slots caps the commands in flight; while any is, a plugin that
	// handles one message at a time cannot answer a ping, and is not taken
	// for hung.
	slots  chan struct{}
	dead   <-chan struct{}
	cancel context.CancelCauseFunc
	seq    atomic.Uint64
	// ctx ends with the process: an exec plugin's host calls run in it,
	// at most maxExecCalls at once (calls).
	ctx   context.Context
	calls chan struct{}

	mu      sync.Mutex
	pending map[string]pendingReply
	// callStart and callCount pace its host calls.
	callStart time.Time
	callCount int
}

type pendingReply struct {
	want string
	ch   chan message
}

// run runs the plugin until ctx is done, restarting it with backoff
// whenever it stops.
func (p *plugin) run(ctx context.Context) {
	defer p.closeWasm()
	delay := p.o.BackoffMin
	for {
		started := p.now()
		err := p.runOnce(ctx)
		if ctx.Err() != nil {
			p.setState(StateStopped, "")
			return
		}
		if p.now().Sub(started) >= p.o.HealthyAfter {
			delay = p.o.BackoffMin
		}
		msg := p.scrubber().Scrub(err.Error())
		p.mu.Lock()
		p.restarts++
		p.state, p.lastErr = StateRestarting, msg
		p.devices = nil
		p.mu.Unlock()
		p.log.WarnContext(ctx, "plugin stopped; restarting", "plugin", p.m.Name, "err", msg, "in", delay)
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			p.setState(StateStopped, "")
			return
		case <-t.C:
		}
		delay = min(delay*2, p.o.BackoffMax)
	}
}

// scrubber is the plugin's Scrubber: nil scrubs nothing.
func (p *plugin) scrubber() *Scrubber {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.scrub
}

// openInstances opens the secrets of the instances the plugin runs with,
// by instance, and scrubs them from what it writes from now on. It fails,
// naming no secret, on a hub that cannot open them.
func (p *plugin) openInstances(ctx context.Context) (map[string]map[string]string, error) {
	out := make(map[string]map[string]string, len(p.m.Instances))
	var values []string
	for _, in := range p.m.Instances {
		if len(in.Secrets) == 0 {
			continue
		}
		if p.secrets == nil {
			return nil, fmt.Errorf("plugin %s instance %s: this hub cannot open its secrets", p.m.Name, in.ID)
		}
		s, err := p.secrets(ctx, p.m.Name, in.ID)
		if err != nil {
			return nil, fmt.Errorf("plugin %s instance %s: open its secrets: %w", p.m.Name, in.ID, err)
		}
		out[in.ID] = s
		for _, v := range s {
			values = append(values, v)
		}
	}
	p.mu.Lock()
	p.scrub = NewScrubber(values...)
	p.opened = out
	p.mu.Unlock()
	return out, nil
}

func (p *plugin) setState(state, lastErr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state, p.lastErr = state, lastErr
}

// running is a started plugin: the hub's ends of its stdio pipes, and how
// to wait for it and to stop it.
type running struct {
	stdin          *os.File
	stdout, stderr *os.File
	// wait returns once the plugin stopped, and why.
	wait func() error
	// stop kills it; wait still has to be called.
	stop func()
	// release, if set, is called once the plugin and the hub's loops ended.
	release func()
	// events are lines for the plugin's stdin the runtime sends on its
	// own, such as a WASM plugin's io events: written as they come, never
	// taken for a plugin that stopped reading.
	events <-chan []byte
}

// stdioPipes returns three pipes: the plugin's stdin, stdout and stderr, as
// (stdin's read end, stdin's write end, stdout's read end, ...). The hub
// holds them itself, so that closing its ends unblocks every read and write
// whatever the plugin (or a child it left behind) does with its own.
func stdioPipes(name string) ([6]*os.File, error) {
	pipes := make([]*os.File, 0, 6)
	for range 3 {
		r, w, err := os.Pipe()
		if err != nil {
			for _, f := range pipes {
				_ = f.Close()
			}
			return [6]*os.File{}, fmt.Errorf("plugin %s: pipe: %w", name, err)
		}
		pipes = append(pipes, r, w)
	}
	return [6]*os.File(pipes), nil
}

// runOnce starts the plugin through policy and runs it until it stops or
// ctx is done. It returns why it stopped.
func (p *plugin) runOnce(ctx context.Context) error {
	p.setState(StateStarting, "")
	// What the last process subscribed to and counted ends with it.
	p.resetHostCalls()
	defer p.resetHostCalls()
	defer p.flushRollup(ctx)
	secrets, err := p.openInstances(ctx)
	if err != nil {
		return err
	}
	pctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	start := p.startExec
	if p.m.IsWasm() {
		start = p.startWasm
	}
	// Checked before every start: a restart runs what is on disk now.
	r, err := start(ctx, pctx)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.startedAt = p.now()
	p.mu.Unlock()

	pr := &proc{
		send: make(chan []byte, maxInFlight+maxExecCalls+8), dead: pctx.Done(), cancel: cancel,
		pending: map[string]pendingReply{}, slots: make(chan struct{}, maxInFlight),
		ctx: pctx, calls: make(chan struct{}, maxExecCalls),
	}
	hello := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		err := r.wait()
		if err == nil {
			err = errors.New("exited")
		}
		cancel(fmt.Errorf("plugin process: %w", err))
	})
	// A plugin that exits closes its pipes as it does, and the loops may see
	// that before the hub sees its exit: a pipe's failure waits a moment for
	// the exit to be why it stopped. A protocol violation is why at once.
	afterExit := func(err error) error {
		if err != nil && !errors.Is(err, errViolation) {
			t := time.NewTimer(exitGrace)
			defer t.Stop()
			select {
			case <-pctx.Done():
			case <-t.C:
			}
		}
		return err
	}
	wg.Go(func() { cancel(afterExit(p.readLoop(pctx, pr, r.stdout, hello))) })
	wg.Go(func() { p.stderrLoop(r.stderr) })
	wg.Go(func() { cancel(afterExit(writeLoop(pctx, pr, r.stdin, r.events))) })

	// Offered the protocol its manifest names: it answers with it.
	pr.send <- line(message{Type: typeHello, Protocol: p.m.Protocol})
	t := time.NewTimer(p.o.StartTimeout)
	select {
	case <-hello:
		t.Stop()
		// Each instance's settings and secrets, before any command.
		configured := true
		for _, in := range p.m.Instances {
			m := message{Type: typeConfigure, Instance: in.ID, Settings: in.Settings, Secrets: secrets[in.ID]}
			select {
			case pr.send <- line(m):
			case <-pctx.Done():
				configured = false
			}
			if !configured {
				break
			}
		}
		if !configured {
			break
		}
		p.mu.Lock()
		p.state, p.proc = StateRunning, pr
		p.deliverEventsLocked()
		p.mu.Unlock()
		p.log.InfoContext(ctx, "plugin running", "plugin", p.m.Name, "version", p.m.Version)
		wg.Go(func() { cancel(p.keepalive(pctx, pr)) })
	case <-pctx.Done():
		t.Stop()
	case <-t.C:
		cancel(fmt.Errorf("no hello within %s", p.o.StartTimeout))
	}
	<-pctx.Done()

	p.mu.Lock()
	p.proc = nil
	// What its last process answered says nothing of the next one.
	p.health = nil
	p.mu.Unlock()
	// The hub stops a plugin by killing it; closing its ends of the pipes
	// ends the loops.
	r.stop()
	_, _, _ = r.stdin.Close(), r.stdout.Close(), r.stderr.Close()
	wg.Wait()
	if r.release != nil {
		r.release()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return context.Cause(pctx)
}

// startExec starts an exec plugin's process through policy.
func (p *plugin) startExec(ctx, _ context.Context) (*running, error) {
	path, err := p.resolve()
	if err != nil {
		return nil, err
	}
	path, digest, err := p.trustedProgram(path)
	if err != nil {
		return nil, err
	}
	if p.m.SHA256 != "" && digest != p.m.SHA256 {
		return nil, fmt.Errorf("plugin %s: %s is %s: %w", p.m.Name, path, digest, ErrPinMismatch)
	}
	pipes, err := stdioPipes(p.m.Name)
	if err != nil {
		return nil, err
	}
	inR, inW, outR, outW, errR, errW := pipes[0], pipes[1], pipes[2], pipes[3], pipes[4], pipes[5]
	// The operator's manifest names the program and its args; no shell.
	cmd := exec.Command(path, p.m.Args...)
	cmd.Dir, cmd.Env = p.m.Dir, p.env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	inOwnGroup(cmd)

	err = p.pol.Do(ctx, policy.Request{
		ActorKind: policy.ActorHub,
		ActorID:   actorID,
		Action:    policy.PluginStart,
		Target:    p.m.Name,
		Detail:    p.m.originDetail(map[string]any{"version": p.m.Version, "command": path, "sha256": digest}),
	}, func(context.Context) error { return cmd.Start() })
	// The child holds its ends now, if it started.
	_, _, _ = inR.Close(), outW.Close(), errW.Close()
	if err != nil {
		if cmd.Process != nil {
			// It started, but its outcome could not be audited.
			killTree(cmd.Process)
			_ = cmd.Wait()
		}
		_, _, _ = inW.Close(), outR.Close(), errR.Close()
		return nil, fmt.Errorf("start plugin %s: %w", p.m.Name, err)
	}
	// The hub kills the plugin with whatever it started in its process
	// group.
	return &running{stdin: inW, stdout: outR, stderr: errR, wait: cmd.Wait, stop: func() { killTree(cmd.Process) }}, nil
}

// exitGrace is how long a plugin whose pipe failed has to exit, so that its
// exit status, not the closed pipe, is why it stopped.
const exitGrace = time.Second

// actorID is the audit actor of a plugin start.
const actorID = "hub/plugins"

// resolve returns the program to run.
func (p *plugin) resolve() (string, error) {
	c := p.m.Command
	var path string
	switch {
	case filepath.IsAbs(c):
		path = c
	case strings.ContainsRune(c, '/') || strings.ContainsRune(c, filepath.Separator):
		path = filepath.Join(p.m.Dir, c)
	default:
		var err error
		if path, err = exec.LookPath(c); err != nil {
			return "", fmt.Errorf("plugin %s: %w", p.m.Name, err)
		}
	}
	return path, nil
}

// env is the plugin's environment: none of the hub's own, except what it
// needs to find programs.
func (p *plugin) env() []string {
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HEARTH_PLUGIN=" + p.m.Name}
	if runtime.GOOS == "windows" {
		env = []string{"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "HEARTH_PLUGIN=" + p.m.Name}
	}
	keys := make([]string, 0, len(p.m.Env))
	for k := range p.m.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		env = append(env, k+"="+p.m.Env[k])
	}
	return env
}

func line(m message) []byte {
	b, _ := json.Marshal(m) // a message always marshals
	return append(b, '\n')
}

// writeLoop writes queued lines, and the runtime's events, to the plugin's
// stdin until pctx is done.
func writeLoop(pctx context.Context, pr *proc, w io.Writer, events <-chan []byte) error {
	for {
		var b []byte
		select {
		case <-pctx.Done():
			return nil
		case b = <-pr.send:
		case b = <-events:
		}
		if _, err := w.Write(b); err != nil {
			return fmt.Errorf("write to plugin: %w", err)
		}
	}
}

// readLoop reads the plugin's stdout until it fails or the plugin breaks
// the protocol. It closes hello once the plugin said hello.
func (p *plugin) readLoop(pctx context.Context, pr *proc, r io.Reader, hello chan struct{}) error {
	br := bufio.NewReaderSize(r, 64<<10)
	greeted := false
	windowStart, count := p.now(), 0
	for {
		b, err := readLine(br, p.o.MaxLine)
		if err != nil {
			if pctx.Err() != nil {
				return nil
			}
			if errors.Is(err, io.EOF) {
				return errors.New("plugin closed its stdout")
			}
			return err
		}
		if now := p.now(); now.Sub(windowStart) >= time.Second {
			windowStart, count = now, 0
		}
		if count++; count > p.o.MaxRate {
			return violation("more than %d lines a second", p.o.MaxRate)
		}
		if len(b) == 0 {
			continue
		}
		var m message
		if err := json.Unmarshal(b, &m); err != nil {
			return violation("a line is not a JSON message (%d bytes)", len(b))
		}
		// No secret of its instances goes further: what it wrote is
		// scrubbed once decoded, field by field (handle, command), and
		// before a violation quotes it cut short.
		scrub := p.scrubber()
		if !greeted {
			if m.Type != typeHello {
				return violation("first message is %.32q, not hello", scrub.Scrub(m.Type))
			}
			if m.Protocol != p.m.Protocol {
				return violation("plugin speaks protocol %d, its manifest %d", m.Protocol, p.m.Protocol)
			}
			if m.Name != p.m.Name {
				return violation("plugin says it is %.64q, its manifest %q", scrub.Scrub(m.Name), p.m.Name)
			}
			greeted = true
			close(hello)
			continue
		}
		if err := p.handle(pr, m); err != nil {
			return err
		}
	}
}

// readLine reads one line of at most limit bytes, without its newline.
func readLine(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(buf)+len(chunk) > limit+1 {
			return nil, violation("a line is longer than %d bytes", limit)
		}
		switch {
		case err == nil:
			buf = append(buf, chunk...)
			return buf[:len(buf)-1], nil
		case errors.Is(err, bufio.ErrBufferFull):
			buf = append(buf, chunk...)
		default:
			return nil, err
		}
	}
}

// handle applies one message of a greeted plugin.
func (p *plugin) handle(pr *proc, m message) error {
	switch m.Type {
	case typePong:
		return pr.deliver(m)
	case typeDevices:
		if !p.m.Has(CapDiscover) {
			return violation("devices without the discover capability")
		}
		scrub := p.scrubber()
		devs := scrubDevices(scrub, m.Devices)
		if err := validDevices(devs); err != nil {
			return violation("devices: %v", err)
		}
		if err := p.ownDevices(devs); err != nil {
			return violation("devices: %v", err)
		}
		p.mu.Lock()
		p.devices = devs
		p.mu.Unlock()
		if m.ID != "" {
			return pr.deliver(m)
		}
		return nil
	case typeState:
		if !p.m.Has(CapState) {
			return violation("state without the state capability")
		}
		if len(m.State) > maxState {
			return violation("state larger than %d bytes", maxState)
		}
		p.setEntityState(m.Device, m.Entity, p.scrubber().ScrubJSON(m.State))
		return nil
	case typeResult:
		// A kind's request answered after the hub stopped waiting is a late
		// reply, dropped as any other: not a result it was never asked for.
		if !p.m.Has(CapCommand) && !pr.wants(m.ID) && !pr.issued(m.ID) {
			return violation("result without the command capability")
		}
		return pr.deliver(m)
	case typeCall:
		return p.handleCall(pr, m)
	}
	return violation("unknown message type %.32q", p.scrubber().Scrub(m.Type))
}

// scrubDevices are devs with their secrets scrubbed from their names,
// kinds, units and states. A device or an entity whose id holds a secret is
// dropped: its id is how it is addressed, and is shown.
func scrubDevices(scrub *Scrubber, devs []Device) []Device {
	if scrub.MaxLen() == 0 {
		return devs
	}
	holds := func(s string) bool { return scrub.Scrub(s) != s }
	out := make([]Device, 0, len(devs))
	for _, d := range devs {
		if holds(d.ID) {
			continue
		}
		d.Name, d.Kind = scrub.Scrub(d.Name), scrub.Scrub(d.Kind)
		if len(d.Links) > 0 {
			// A link key that holds a secret links nothing.
			links := make(map[string]string, len(d.Links))
			for k, v := range d.Links {
				if !holds(k) && !holds(v) {
					links[k] = v
				}
			}
			d.Links = links
		}
		ents := make([]Entity, 0, len(d.Entities))
		for _, e := range d.Entities {
			if holds(e.ID) {
				continue
			}
			e.Name, e.Kind, e.Unit = scrub.Scrub(e.Name), scrub.Scrub(e.Kind), scrub.Scrub(e.Unit)
			e.State = scrub.ScrubJSON(e.State)
			ents = append(ents, e)
		}
		d.Entities = ents
		out = append(out, d)
	}
	return out
}

// setEntityState sets an entity's state. A state of a device or entity the
// plugin has not reported is dropped.
func (p *plugin) setEntityState(dev, ent string, state json.RawMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.devices {
		if p.devices[i].ID != dev {
			continue
		}
		// Copied on write: snapshots share the old slices.
		ents := slices.Clone(p.devices[i].Entities)
		for j := range ents {
			if ents[j].ID == ent {
				ents[j].State = state
				devs := slices.Clone(p.devices)
				devs[i].Entities = ents
				p.devices = devs
				return
			}
		}
		return
	}
}

// stderrLoop keeps the tail of the plugin's stderr, each line cut short,
// its secrets scrubbed.
func (p *plugin) stderrLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 4<<10)
	scrub := p.scrubber()
	// Kept beyond the cut by the longest secret: one that starts before the
	// cut is scrubbed whole before the line is cut.
	keep := maxStderrLine + scrub.MaxLen()
	var cur []byte
	cut := false
	for {
		chunk, err := br.ReadSlice('\n')
		if n := min(len(chunk), keep-len(cur)); n < len(chunk) {
			cut = true
			cur = append(cur, chunk[:max(n, 0)]...)
		} else {
			cur = append(cur, chunk...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		s := strings.TrimRight(scrub.Scrub(string(cur)), "\r\n")
		if len(s) > maxStderrLine {
			s, cut = s[:maxStderrLine], true
		}
		if cut {
			// Cut, it may end in the start of a secret.
			s = scrub.TrimPartial(s)
		}
		cut = false
		if s != "" {
			p.mu.Lock()
			p.stderr = append(p.stderr, s)
			if len(p.stderr) > stderrLines {
				p.stderr = slices.Clone(p.stderr[len(p.stderr)-stderrLines:])
			}
			p.mu.Unlock()
		}
		cur = cur[:0]
		if err != nil {
			return
		}
	}
}

// keepalive pings the plugin and asks for its devices until pctx is done
// or the plugin fails to answer.
func (p *plugin) keepalive(pctx context.Context, pr *proc) error {
	ping := time.NewTicker(p.o.PingEvery)
	defer ping.Stop()
	disc := time.NewTicker(p.o.DiscoverEvery)
	defer disc.Stop()
	discover := func() error {
		if !p.m.Has(CapDiscover) {
			return nil
		}
		if _, err := pr.request(pctx, message{Type: typeDiscover}, typeDevices, p.o.CommandTimeout); err != nil {
			return fmt.Errorf("discover: %w", err)
		}
		return nil
	}
	if err := discover(); err != nil {
		return err
	}
	for {
		select {
		case <-pctx.Done():
			return nil
		case <-ping.C:
			if pr.busy() {
				continue // a command has its own timeout
			}
			if _, err := pr.request(pctx, message{Type: typePing}, typePong, p.o.ReplyTimeout); err != nil {
				if errors.Is(err, errNoReply) && pr.busy() {
					continue
				}
				return fmt.Errorf("ping: %w", err)
			}
		case <-disc.C:
			if pr.busy() {
				continue
			}
			if err := discover(); err != nil {
				if errors.Is(err, errNoReply) && pr.busy() {
					continue
				}
				return err
			}
		}
	}
}

// maxInFlight is the most commands a plugin is sent at once.
const maxInFlight = 32

// busy reports whether a command is in flight.
func (pr *proc) busy() bool { return len(pr.slots) > 0 }

// errNoReply is a request the plugin did not answer in time.
var errNoReply = errors.New("no reply in time")

// request sends m with a new id and waits for the reply of type want.
func (pr *proc) request(ctx context.Context, m message, want string, timeout time.Duration) (message, error) {
	m.ID = strconv.FormatUint(pr.seq.Add(1), 10)
	ch := make(chan message, 1)
	pr.mu.Lock()
	pr.pending[m.ID] = pendingReply{want: want, ch: ch}
	pr.mu.Unlock()
	defer func() {
		pr.mu.Lock()
		delete(pr.pending, m.ID)
		pr.mu.Unlock()
	}()
	select {
	case pr.send <- line(m):
	case <-pr.dead:
		return message{}, ErrUnavailable
	default:
		// Commands are capped well below the queue's size: only a plugin
		// that stopped reading its stdin fills it.
		pr.cancel(errors.New("plugin stopped reading its stdin"))
		return message{}, ErrUnavailable
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r, nil
	case <-pr.dead:
		return message{}, ErrUnavailable
	case <-t.C:
		return message{}, errNoReply
	case <-ctx.Done():
		if m.Type == typeCommand {
			// The caller gave up: the plugin may stop the command too. A
			// plugin that does not know cancel ignores it.
			select {
			case pr.send <- line(message{Type: typeCancel, ID: m.ID}):
			default:
			}
		}
		return message{}, ctx.Err()
	}
}

// deliver hands a reply to the request waiting for it. A reply nobody waits
// for, such as one that came too late, is dropped.
// wants reports whether a request of id waits for its reply: a kind's
// request (kinds.go) is answered with a result whatever its capabilities.
func (pr *proc) wants(id string) bool {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	_, ok := pr.pending[id]
	return ok
}

// issued reports whether id is one the hub gave a request of pr.
func (pr *proc) issued(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n > 0 && n <= pr.seq.Load()
}

func (pr *proc) deliver(m message) error {
	pr.mu.Lock()
	w, ok := pr.pending[m.ID]
	pr.mu.Unlock()
	if !ok {
		return nil
	}
	if w.want != m.Type {
		return violation("reply %.32q to a request that wants %s", m.Type, w.want)
	}
	select {
	case w.ch <- m:
	default:
		return violation("two replies to request %s", m.ID)
	}
	return nil
}

// ownDevices sets the instance each of devs belongs to: the one it names,
// which must run here, or the only one that does. A plugin without
// instances has none.
func (p *plugin) ownDevices(devs []Device) error {
	ids := p.instanceIDs()
	for i := range devs {
		switch {
		case len(p.m.Instances) == 0:
			devs[i].Instance = ""
		case devs[i].Instance == "" && len(ids) == 1:
			devs[i].Instance = ids[0]
		case devs[i].Instance != "" && !slices.Contains(ids, devs[i].Instance):
			return fmt.Errorf("device %q: instance %.64q does not run here", devs[i].ID, devs[i].Instance)
		}
	}
	return nil
}
