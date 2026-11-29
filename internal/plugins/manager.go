// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// Errors of Manager.Command.
var (
	// ErrNotFound is a plugin that is not configured.
	ErrNotFound = errors.New("no such plugin")
	// ErrBadRequest is a malformed command request.
	ErrBadRequest = errors.New("bad plugin command")
	// ErrUnavailable is a plugin that is not running, or stopped while the
	// hub waited for it.
	ErrUnavailable = errors.New("plugin not running")
	// ErrBusy is a plugin with as many commands in flight as it is sent.
	// It matches ErrUnavailable.
	ErrBusy = fmt.Errorf("plugin busy: %w", ErrUnavailable)
	// ErrCommandFailed is a command the plugin ran and reported as failed.
	ErrCommandFailed = errors.New("plugin command failed")
)

// Policy decides and audits plugin starts and commands: *policy.Engine.
type Policy interface {
	Do(ctx context.Context, req policy.Request, fn func(context.Context) error) error
}

// SecretOpener opens the secrets of instance of plugin, by field: a
// protocol 2 plugin gets them with configure. It fails on a hub that cannot
// open them, one without the hub CA key.
type SecretOpener func(ctx context.Context, plugin, instance string) (map[string]string, error)

// Config holds a Manager's plugins and dependencies.
type Config struct {
	// Manifests are the plugins to run; none means none run.
	Manifests []Manifest
	Policy    Policy
	Log       *slog.Logger
	Options   Options
	// Secrets opens the secrets of a plugin's instances; nil runs no
	// instance with a secret.
	Secrets SecretOpener
}

// Manager runs the configured plugins, and those Reconcile adds.
type Manager struct {
	o       Options
	pol     Policy
	log     *slog.Logger
	secrets SecretOpener

	// reconcile serializes Reconcile.
	reconcile sync.Mutex

	mu      sync.Mutex
	plugins []*plugin
	// dynamic are the plugins Reconcile added, by plugin.
	dynamic map[*plugin]bool
	// handles stop the plugins running, by plugin.
	handles map[*plugin]handle
	// runCtx is Run's, once it runs; stopping is set once Run waits for
	// its plugins to stop, after which none starts.
	runCtx   context.Context
	stopping bool
	wg       sync.WaitGroup
}

// handle stops a running plugin: cancel it, then wait for done.
type handle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns a manager of cfg's plugins, which must be valid and named
// uniquely. Call Run to start them.
func New(cfg Config) (*Manager, error) {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	o := cfg.Options.withDefaults()
	m := &Manager{o: o, pol: cfg.Policy, log: log, secrets: cfg.Secrets, dynamic: map[*plugin]bool{}, handles: map[*plugin]handle{}}
	seen := map[string]bool{}
	for _, man := range cfg.Manifests {
		if err := man.Validate(); err != nil {
			return nil, fmt.Errorf("plugin %s: %w", man.Name, err)
		}
		if seen[man.Name] {
			return nil, fmt.Errorf("plugin %s configured twice", man.Name)
		}
		seen[man.Name] = true
		m.plugins = append(m.plugins, &plugin{
			m: man, o: o, pol: cfg.Policy, log: log, secrets: cfg.Secrets, now: time.Now, state: StateStopped,
		})
	}
	return m, nil
}

// Run runs every plugin until ctx is done. A plugin that fails is restarted
// with backoff; nothing a plugin does ends Run, which returns nil.
func (m *Manager) Run(ctx context.Context) error {
	m.mu.Lock()
	m.runCtx = ctx
	for _, p := range m.plugins {
		m.start(p)
	}
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	m.stopping = true
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}

// start runs p under Run's context; m.mu is held. Before Run, Run starts it.
func (m *Manager) start(p *plugin) {
	if m.runCtx == nil || m.stopping {
		return
	}
	ctx, cancel := context.WithCancel(m.runCtx)
	h := handle{cancel: cancel, done: make(chan struct{})}
	m.handles[p] = h
	m.wg.Go(func() {
		defer close(h.done)
		p.run(ctx)
	})
}

// Reconcile makes manifests the plugins m runs besides those it was
// configured with: it starts the new ones, restarts those whose manifest
// changed (once the one before stopped) and stops those not named any more.
// A manifest that is invalid, or names a configured plugin, is not run: its
// error is returned by name.
func (m *Manager) Reconcile(manifests []Manifest) map[string]error {
	m.reconcile.Lock()
	defer m.reconcile.Unlock()
	errs := map[string]error{}
	m.mu.Lock()
	want := map[string]Manifest{}
	for _, man := range manifests {
		switch {
		case man.Validate() != nil:
			errs[man.Name] = fmt.Errorf("plugin %s: %w", man.Name, man.Validate())
		case slices.ContainsFunc(m.plugins, func(p *plugin) bool { return !m.dynamic[p] && p.m.Name == man.Name }):
			errs[man.Name] = fmt.Errorf("plugin %s is configured twice", man.Name)
		case want[man.Name].Name != "":
			errs[man.Name] = fmt.Errorf("plugin %s named twice", man.Name)
		default:
			want[man.Name] = man
		}
	}
	var stop []*plugin
	keep := m.plugins[:0:0]
	for _, p := range m.plugins {
		if man, ok := want[p.m.Name]; m.dynamic[p] && (!ok || !reflect.DeepEqual(man, p.m)) {
			stop = append(stop, p)
			continue
		}
		if m.dynamic[p] {
			delete(want, p.m.Name)
		}
		keep = append(keep, p)
	}
	m.plugins = keep
	handles := make([]handle, 0, len(stop))
	for _, p := range stop {
		delete(m.dynamic, p)
		if h, ok := m.handles[p]; ok {
			handles = append(handles, h)
			delete(m.handles, p)
		}
	}
	m.mu.Unlock()
	// Stopped before its successor starts: never two of one plugin.
	for _, h := range handles {
		h.cancel()
		<-h.done
	}
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	slices.Sort(names)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range names {
		p := &plugin{m: want[n], o: m.o, pol: m.pol, log: m.log, secrets: m.secrets, now: time.Now, state: StateStopped}
		m.plugins = append(m.plugins, p)
		m.dynamic[p] = true
		m.start(p)
	}
	return errs
}

// Status is what the hub knows of a plugin.
type Status struct {
	Name         string        `json:"name"`
	Version      string        `json:"version"`
	State        string        `json:"state"`
	Error        string        `json:"error,omitempty"`
	Restarts     int           `json:"restarts"`
	StartedAt    *time.Time    `json:"started_at"`
	Capabilities []string      `json:"capabilities"`
	Commands     []CommandSpec `json:"commands"`
	Devices      []Device      `json:"devices"`
	// Stderr is the tail of what the plugin printed on stderr, each line
	// cut short.
	Stderr []string `json:"stderr"`
}

// Running are the manifests of the plugins Reconcile runs now.
func (m *Manager) Running() []Manifest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Manifest
	for _, p := range m.plugins {
		if m.dynamic[p] {
			out = append(out, p.m)
		}
	}
	return out
}

// Plugins returns the status of every plugin, in configuration order.
func (m *Manager) Plugins() []Status {
	m.mu.Lock()
	list := slices.Clone(m.plugins)
	m.mu.Unlock()
	out := make([]Status, 0, len(list))
	for _, p := range list {
		out = append(out, p.status())
	}
	return out
}

func (p *plugin) status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := Status{
		Name: p.m.Name, Version: p.m.Version, State: p.state, Error: p.lastErr, Restarts: p.restarts,
		Capabilities: slices.Clone(p.m.Capabilities), Commands: slices.Clone(p.m.Commands),
		Devices: make([]Device, 0, len(p.devices)), Stderr: slices.Clone(p.stderr),
	}
	if s.Capabilities == nil {
		s.Capabilities = []string{}
	}
	if s.Commands == nil {
		s.Commands = []CommandSpec{}
	}
	if s.Stderr == nil {
		s.Stderr = []string{}
	}
	if p.state == StateRunning {
		t := p.startedAt
		s.StartedAt = &t
	}
	for _, d := range p.devices {
		d.Entities = slices.Clone(d.Entities)
		if d.Entities == nil {
			d.Entities = []Entity{}
		}
		s.Devices = append(s.Devices, d)
	}
	return s
}

// CommandRequest is a command for a plugin.
type CommandRequest struct {
	// Command is a command the plugin's manifest declares.
	Command string `json:"command"`
	// Device is the device the command is for, if any.
	Device string `json:"device,omitempty"`
	// Args are the command's arguments: a JSON object, or empty.
	Args json.RawMessage `json:"args,omitempty"`
	// Instance is the instance of a protocol 2 plugin the command is for,
	// if any.
	Instance string `json:"instance,omitempty"`
	// DryRun asks a protocol 2 plugin to say what the command would do,
	// and do nothing: only for a command whose manifest declares dry_run.
	DryRun bool `json:"dry_run,omitempty"`
}

// CommandResult is what a plugin answered to a command.
type CommandResult struct {
	Output string `json:"output"`
	// Data is a protocol 2 plugin's JSON result, and Outcome done, unknown
	// (the plugin cannot tell whether it acted) or partial.
	Data    json.RawMessage `json:"data,omitempty"`
	Outcome string          `json:"outcome,omitempty"`
}

// Command runs a command of plugin name for actorKind/actorID, through
// policy: the action is plugin.command.<class>, of the class the plugin's
// manifest declares for the command. A command the manifest does not
// declare is denied, and audited as a denied dangerous command. Policy
// errors match policy.ErrDenied. The arguments are not audited: they may
// hold secrets.
func (m *Manager) Command(ctx context.Context, actorKind, actorID, name string, req CommandRequest) (CommandResult, error) {
	p, err := m.lookup(name, req)
	if err != nil {
		return CommandResult{}, err
	}
	action, declared := p.m.commandPolicy(req.Command)
	preq := policy.Request{
		ActorKind: actorKind, ActorID: actorID, Action: action,
		Target: name + "/" + req.Command,
		Detail: map[string]any{"plugin": name, "version": p.m.Version, "command": req.Command, "device": req.Device},
	}
	if req.Instance != "" {
		preq.Detail["instance"] = req.Instance
	}
	if req.DryRun {
		preq.Detail["dry_run"] = true
	}
	if !declared {
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s declares no command %q: %w", name, req.Command, policy.ErrDenied)
		}
	} else if spec, _ := p.m.command(req.Command); !spec.AllowsActor(actorKind) {
		// The manifest names who may run it: any other actor is denied
		// before policy runs, and audited.
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s command %s: actor %s may not run it: %w", name, req.Command, actorKind, policy.ErrDenied)
		}
	}
	var res CommandResult
	err = p.pol.Do(ctx, preq, func(ctx context.Context) error {
		var err error
		res, err = p.command(ctx, req)
		return err
	})
	return res, err
}

// CommandPolicy returns the policy action of plugin name's command:
// plugin.command.<class>, of the class its manifest declares. A plugin that
// is not configured, or a command its manifest does not declare, is
// plugin.command.dangerous, and declared is false: such a command is
// denied. The caller never chooses the class. A nil Manager has no plugins.
func (m *Manager) CommandPolicy(name, command string) (action policy.Action, declared bool) {
	p := m.find(name)
	if p == nil {
		return policy.PluginCommandDangerous, false
	}
	return p.m.commandPolicy(command)
}

// RunGranted runs a command of plugin name as Command does, but neither
// decides nor audits it: it is for a caller that runs it inside a policy
// decision of its own, such as an automation's. It refuses unless ctx carries
// policy's grant of the action CommandPolicy returns for the command
// (policy.Granted), and it refuses a command the manifest does not declare.
func (m *Manager) RunGranted(ctx context.Context, name string, req CommandRequest) (CommandResult, error) {
	p, err := m.lookup(name, req)
	if err != nil {
		return CommandResult{}, err
	}
	action, declared := p.m.commandPolicy(req.Command)
	if !declared {
		return CommandResult{}, fmt.Errorf("plugin %s declares no command %q: %w", name, req.Command, policy.ErrDenied)
	}
	if spec, _ := p.m.command(req.Command); !spec.AllowsActor(policy.ActorAutomation) {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: an automation may not run it: %w", name, req.Command, policy.ErrDenied)
	}
	if !policy.Granted(ctx, action) {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: %s was not granted by policy: %w",
			name, req.Command, action, policy.ErrDenied)
	}
	return p.command(ctx, req)
}

// Configured reports whether plugin name is one m was configured with, not
// one Reconcile added.
func (m *Manager) Configured(name string) bool {
	p := m.find(name)
	if p == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.dynamic[p]
}

// find returns the configured plugin named name, or nil.
func (m *Manager) find(name string) *plugin {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.plugins, func(p *plugin) bool { return p.m.Name == name })
	if i < 0 {
		return nil
	}
	return m.plugins[i]
}

// lookup returns plugin name, once req is well formed.
func (m *Manager) lookup(name string, req CommandRequest) (*plugin, error) {
	p := m.find(name)
	if p == nil {
		return nil, ErrNotFound
	}
	if err := checkRequest(req); err != nil {
		return nil, err
	}
	if err := p.m.checkV2Request(req); err != nil {
		return nil, err
	}
	return p, nil
}

// checkV2Request checks a request's instance and dry run against m: only a
// protocol 2 plugin takes them, an instance it runs, and a dry run of a
// command that declares one.
func (m Manifest) checkV2Request(req CommandRequest) error {
	if (req.Instance != "" || req.DryRun) && m.Protocol < 2 {
		return fmt.Errorf("%w: plugin %s speaks protocol %d: no instance or dry run", ErrBadRequest, m.Name, m.Protocol)
	}
	if req.Instance != "" && !slices.ContainsFunc(m.Instances, func(i RunInstance) bool { return i.ID == req.Instance }) {
		return fmt.Errorf("%w: plugin %s runs no instance %q", ErrBadRequest, m.Name, req.Instance)
	}
	if spec, ok := m.command(req.Command); req.DryRun && ok && !spec.DryRun {
		return fmt.Errorf("%w: command %s has no dry run", ErrBadRequest, req.Command)
	}
	return nil
}

// checkRequest checks that req is well formed: a command name, a device id
// if any, and args that are a JSON object of at most 16 KiB.
func checkRequest(req CommandRequest) error {
	if !idRE().MatchString(req.Command) {
		return fmt.Errorf("%w: invalid command name", ErrBadRequest)
	}
	if req.Instance != "" && !idRE().MatchString(req.Instance) {
		return fmt.Errorf("%w: invalid instance id", ErrBadRequest)
	}
	if req.Device != "" && !idRE().MatchString(req.Device) {
		return fmt.Errorf("%w: invalid device id", ErrBadRequest)
	}
	if len(req.Args) > maxArgs {
		return fmt.Errorf("%w: args larger than %d bytes", ErrBadRequest, maxArgs)
	}
	if len(req.Args) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(req.Args, &obj); err != nil || obj == nil {
			return fmt.Errorf("%w: args must be a JSON object", ErrBadRequest)
		}
	}
	return nil
}

// CheckRequest checks that req is well formed, as Command does before it
// decides on it, for a device plugin: protocol 1, so a request naming an
// instance or a dry run is refused, never run for real. Errors match
// ErrBadRequest.
func CheckRequest(req CommandRequest) error {
	if req.Instance != "" || req.DryRun {
		return fmt.Errorf("%w: a device plugin has no instances or dry runs", ErrBadRequest)
	}
	return checkRequest(req)
}

// command sends req to the running plugin and waits for its result.
func (p *plugin) command(ctx context.Context, req CommandRequest) (CommandResult, error) {
	p.mu.Lock()
	pr := p.proc
	p.mu.Unlock()
	if pr == nil {
		return CommandResult{}, ErrUnavailable
	}
	select {
	case pr.slots <- struct{}{}:
		defer func() { <-pr.slots }()
	default:
		return CommandResult{}, fmt.Errorf("%w: %d commands in flight", ErrBusy, maxInFlight)
	}
	r, err := pr.request(ctx, message{
		Type: typeCommand, Command: req.Command, Device: req.Device, Args: req.Args, Instance: req.Instance, DryRun: req.DryRun,
	}, typeResult, p.o.CommandTimeout)
	if err != nil {
		if errors.Is(err, errNoReply) && p.m.IsWasm() {
			// A WASM plugin runs one thing at a time: one that does not
			// answer in time is spinning or stuck, and is stopped.
			pr.cancel(fmt.Errorf("command %s: no reply within %s", req.Command, p.o.CommandTimeout))
		}
		return CommandResult{}, fmt.Errorf("plugin %s command %s: %w", p.m.Name, req.Command, err)
	}
	// What the plugin wrote is shown, logged and audited: its secrets are
	// scrubbed first.
	scrub := p.scrubber()
	if !r.OK {
		return CommandResult{}, fmt.Errorf("%w: %s", ErrCommandFailed, truncate(scrub.Scrub(r.Error), 1024))
	}
	res := CommandResult{Output: truncate(scrub.Scrub(r.Output), maxOutput)}
	if p.m.Protocol >= 2 {
		switch r.Outcome {
		case "", OutcomeDone, OutcomeUnknown, OutcomePartial:
			res.Outcome = r.Outcome
		default:
			return CommandResult{}, fmt.Errorf("%w: outcome %.32q", ErrCommandFailed, r.Outcome)
		}
		if len(r.Data) > maxData {
			return CommandResult{}, fmt.Errorf("%w: data larger than %d bytes", ErrCommandFailed, maxData)
		}
		if len(r.Data) > 0 {
			res.Data = json.RawMessage(scrub.Scrub(string(r.Data)))
			if !json.Valid(res.Data) {
				return CommandResult{}, fmt.Errorf("%w: data is not JSON once its secrets are scrubbed", ErrCommandFailed)
			}
		}
	}
	return res, nil
}
