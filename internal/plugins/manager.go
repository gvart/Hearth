// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	// ErrNotStarted is a plugin installed that does not run on this hub
	// yet, as at the hub's start: the command was not sent. It matches
	// ErrUnavailable.
	ErrNotStarted = fmt.Errorf("%w yet", ErrUnavailable)
	// ErrBusy is a plugin with as many commands in flight as it is sent.
	// It matches ErrUnavailable.
	ErrBusy = fmt.Errorf("plugin busy: %w", ErrUnavailable)
	// ErrCommandFailed is a command the plugin ran and reported as failed.
	ErrCommandFailed = errors.New("plugin command failed")
	// ErrOutcomeNotDone is a command the plugin answered with outcome
	// unknown or partial: it is audited as not done, and the caller still
	// gets the result.
	ErrOutcomeNotDone = errors.New("plugin command not done")
)

// Policy decides and audits plugin starts and commands: *policy.Engine.
type Policy interface {
	Do(ctx context.Context, req policy.Request, fn func(context.Context) error) error
	// Check decides req without auditing it: for the host calls audited
	// only when denied, or rolled up.
	Check(req policy.Request) (decision, reason string)
	// RecordEnd audits what an allowed req did: a roll-up of network calls.
	RecordEnd(ctx context.Context, req policy.Request, result string, extra map[string]any) error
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
	// Placement places the instances of the protocol 2 plugins Reconcile
	// runs on the masters of a cluster, and Forwarder sends commands to
	// the master running their instance; nil runs every instance here.
	Placement Placement
	Forwarder Forwarder
	// Host is what the host functions beyond the network reach.
	Host HostDeps
}

// Manager runs the configured plugins, and those Reconcile adds.
type Manager struct {
	o       Options
	pol     Policy
	log     *slog.Logger
	secrets SecretOpener
	place   Placement
	fwd     Forwarder
	host    HostDeps

	// reconcile serializes Reconcile.
	reconcile sync.Mutex

	mu      sync.Mutex
	plugins []*plugin
	// dynamic are the plugins Reconcile added, by plugin.
	dynamic map[*plugin]bool
	// full are the manifests of the placed plugins Reconcile was given, by
	// name, with every instance: those run here or elsewhere.
	full map[string]Manifest
	// installed are the commands the plugins installed in the cluster
	// declare, by plugin, as SetInstalled last gave them: the classes of a
	// plugin that does not run here (yet).
	installed map[string][]CommandSpec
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
	m := &Manager{
		o: o, pol: cfg.Policy, log: log, secrets: cfg.Secrets, place: cfg.Placement, fwd: cfg.Forwarder, host: cfg.Host,
		dynamic: map[*plugin]bool{}, handles: map[*plugin]handle{}, full: map[string]Manifest{},
	}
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
			m: man, o: o, pol: cfg.Policy, log: log, secrets: cfg.Secrets, deps: cfg.Host, now: time.Now, state: StateStopped,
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
// error is returned by name. With a Placement, a protocol 2 plugin runs here
// with the instances this master owns only, and not at all when it owns none
// (see Placement): call Reconcile again when the masters change.
func (m *Manager) Reconcile(manifests []Manifest) map[string]error {
	m.reconcile.Lock()
	defer m.reconcile.Unlock()
	errs := map[string]error{}
	m.mu.Lock()
	want := map[string]Manifest{}
	full := map[string]Manifest{}
	named := map[string]bool{}
	for _, man := range manifests {
		switch {
		case man.Validate() != nil:
			errs[man.Name] = fmt.Errorf("plugin %s: %w", man.Name, man.Validate())
		case slices.ContainsFunc(m.plugins, func(p *plugin) bool { return !m.dynamic[p] && p.m.Name == man.Name }):
			errs[man.Name] = fmt.Errorf("plugin %s is configured twice", man.Name)
		case named[man.Name]:
			errs[man.Name] = fmt.Errorf("plugin %s named twice", man.Name)
		case m.placed(man):
			named[man.Name], full[man.Name] = true, man
			if local, here := m.local(man); here {
				want[man.Name] = local
			}
		default:
			named[man.Name] = true
			want[man.Name] = man
		}
	}
	m.full = full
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
		p := &plugin{m: want[n], o: m.o, pol: m.pol, log: m.log, secrets: m.secrets, deps: m.host, now: time.Now, state: StateStopped}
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
	// Instances say where each instance of a plugin placed on the masters
	// of a cluster runs; none for a plugin that runs on every master.
	Instances []InstanceStatus `json:"instances,omitempty"`
	// HostCalls count the allowed host calls beyond the network since the
	// plugin started, by function: kv.put, inventory.put, ...
	HostCalls map[string]int `json:"host_calls,omitempty"`
}

// Running are the manifests of the plugins Reconcile runs now, here or, a
// placed plugin, on another master: with every instance, as given.
func (m *Manager) Running() []Manifest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Manifest
	for _, p := range m.plugins {
		if m.dynamic[p] {
			if full, ok := m.full[p.m.Name]; ok {
				out = append(out, full)
				continue
			}
			out = append(out, p.m)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.full)) {
		if !slices.ContainsFunc(out, func(x Manifest) bool { return x.Name == name }) {
			out = append(out, m.full[name])
		}
	}
	return out
}

// Plugins returns the status of every plugin, in configuration order, then
// those that run on other masters only (StateElsewhere). A placed plugin's
// status says where each of its instances runs.
func (m *Manager) Plugins() []Status {
	out := m.LocalPlugins()
	m.mu.Lock()
	full := maps.Clone(m.full)
	m.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(full)) {
		if slices.ContainsFunc(out, func(s Status) bool { return s.Name == name }) {
			continue
		}
		man := full[name]
		s := (&plugin{m: man, state: StateElsewhere}).status()
		s.Instances = m.instanceStatus(man)
		out = append(out, s)
	}
	return out
}

// statusOf is p's status, with where its instances run if it is placed.
func (m *Manager) statusOf(p *plugin) Status {
	s := p.status()
	m.mu.Lock()
	full, ok := m.full[p.m.Name]
	dynamic := m.dynamic[p]
	m.mu.Unlock()
	if ok && dynamic {
		s.Instances = m.instanceStatus(full)
	}
	return s
}

func (p *plugin) status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := Status{
		Name: p.m.Name, Version: p.m.Version, State: p.state, Error: p.lastErr, Restarts: p.restarts,
		Capabilities: slices.Clone(p.m.Capabilities), Commands: slices.Clone(p.m.Commands),
		Devices: make([]Device, 0, len(p.devices)), Stderr: slices.Clone(p.stderr),
		HostCalls: p.hostCallCounts(),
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
// errors match policy.ErrDenied. Only the arguments the command's manifest
// lists under audit are audited, and shown on its approval: the others may
// hold secrets.
func (m *Manager) Command(ctx context.Context, actorKind, actorID, name string, req CommandRequest) (CommandResult, error) {
	return m.CommandReauth(ctx, actorKind, actorID, name, req, nil)
}

// CommandReauth runs a command as Command does. reauth, if not nil, is the
// Precheck of a dangerous command (the web UI's re-authentication), by the
// class of the manifest the command runs by: a refusal is a denial, audited,
// before policy can hold the command for approval.
func (m *Manager) CommandReauth(ctx context.Context, actorKind, actorID, name string, req CommandRequest,
	reauth func(context.Context) error,
) (CommandResult, error) {
	p, man, master, err := m.route(name, req)
	if err != nil {
		return CommandResult{}, err
	}
	action, declared := man.commandPolicy(req.Command)
	preq := policy.Request{
		ActorKind: actorKind, ActorID: actorID, Action: action,
		Target: name + "/" + req.Command,
		Detail: map[string]any{"plugin": name, "version": man.Version, "command": req.Command, "device": req.Device},
	}
	if master != "" {
		// Run on the master that runs the instance: decided here.
		preq.Detail["master"] = master
	}
	if req.Instance != "" {
		preq.Detail["instance"] = req.Instance
	}
	if req.DryRun {
		preq.Detail["dry_run"] = true
	}
	spec, _ := man.command(req.Command)
	// The args are decoded once and sent as encoded again: what is audited
	// and approved is what the plugin runs.
	canon, argsErr := canonicalArgs(req.Args, spec.Audit)
	if argsErr == nil {
		req.Args = canon
		if args := spec.auditArgs(req.Args); args != nil {
			// Only the arguments the manifest names for the audit, such as
			// the guest a stop is for: the approver sees them before it runs.
			preq.Detail["args"] = args
		}
	}
	switch {
	case !declared:
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s declares no command %q: %w", name, req.Command, policy.ErrDenied)
		}
	case !spec.AllowsActor(actorKind):
		// The manifest names who may run it: any other actor is denied
		// before policy runs, and audited.
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s command %s: actor %s may not run it: %w", name, req.Command, actorKind, policy.ErrDenied)
		}
	case argsErr != nil:
		// Args the audit and the plugin could read apart: denied, and
		// audited.
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s command %s: %w: %w", name, req.Command, argsErr, policy.ErrDenied)
		}
	case action == policy.PluginCommandDangerous && reauth != nil:
		preq.Precheck = reauth
	}
	var res CommandResult
	err = m.pol.Do(ctx, preq, func(ctx context.Context) error {
		var err error
		res, err = m.run(ctx, p, man, master, req)
		if err == nil {
			err = notDone(name, req.Command, res)
		}
		return err
	})
	if errors.Is(err, ErrOutcomeNotDone) && !errors.Is(err, policy.ErrOutcomeNotRecorded) {
		// Audited as not done; the caller shows the result and its outcome.
		return res, nil
	}
	return res, err
}

// notDone is the error a result answered unknown or partial is audited with,
// as the built-in integrations recorded an unfinished drain or a write never
// answered; nil for any other result.
func notDone(name, command string, res CommandResult) error {
	if res.Outcome != OutcomeUnknown && res.Outcome != OutcomePartial {
		return nil
	}
	return fmt.Errorf("%w: plugin %s command %s answered %s: %s", ErrOutcomeNotDone, name, command, res.Outcome, truncate(res.Output, 256))
}

// CommandPolicy returns the policy action of plugin name's command:
// plugin.command.<class>, of the class its manifest declares: that of the
// plugin as it runs, or, for one installed that does not run here yet, that
// of its installed release (SetInstalled). A plugin that is neither, or a
// command its manifest does not declare, is plugin.command.dangerous, and
// declared is false: such a command is denied. The caller never chooses
// the class. A nil Manager has no plugins.
func (m *Manager) CommandPolicy(name, command string) (action policy.Action, declared bool) {
	if m == nil {
		return policy.PluginCommandDangerous, false
	}
	m.mu.Lock()
	full, ok := m.full[name]
	specs, installed := m.installed[name]
	m.mu.Unlock()
	if ok {
		return full.commandPolicy(command)
	}
	if p := m.find(name); p != nil {
		return p.m.commandPolicy(command)
	}
	if installed {
		return Manifest{Commands: specs}.commandPolicy(command)
	}
	return policy.PluginCommandDangerous, false
}

// AuditArgs are the args of req, a command of plugin name, that its
// manifest names for the audit (its audit list), as Command records them:
// for a caller of RunGranted to put in the detail of its own decision. The
// manifest is the one RunGranted runs req by (route), so the audit names
// the args of the release that runs. Nil when the command names none, is
// not declared, cannot be routed, or its args are not canonical (RunGranted
// then refuses it). A nil Manager has none.
func (m *Manager) AuditArgs(name string, req CommandRequest) map[string]any {
	if m == nil {
		return nil
	}
	_, man, _, err := m.route(name, req)
	if err != nil && man.Name == "" {
		return nil
	}
	spec, declared := man.command(req.Command)
	if !declared {
		return nil
	}
	canon, err := canonicalArgs(req.Args, spec.Audit)
	if err != nil {
		return nil
	}
	return spec.auditArgs(canon)
}

// SetInstalled tells m the commands of the plugins installed in the cluster,
// by plugin, and forgets those it was told before: the classes CommandPolicy
// gives a plugin that does not run here yet. A revoked plugin must not be
// in it.
func (m *Manager) SetInstalled(commands map[string][]CommandSpec) {
	if m == nil {
		return
	}
	c := make(map[string][]CommandSpec, len(commands))
	for name, specs := range commands {
		c[name] = slices.Clone(specs)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installed = c
}

// notRunning is the error of a command for plugin name, which does not run
// here: ErrNotStarted for one installed, ErrNotFound otherwise.
func (m *Manager) notRunning(name string) error {
	m.mu.Lock()
	_, installed := m.installed[name]
	m.mu.Unlock()
	if installed {
		return fmt.Errorf("plugin %s is installed, not started on this hub: %w", name, ErrNotStarted)
	}
	return ErrNotFound
}

// RunGranted runs a command of plugin name as Command does, but neither
// decides nor audits it: it is for a caller that runs it inside a policy
// decision of its own, such as an automation's. It refuses unless ctx carries
// policy's grant of the action CommandPolicy returns for the command
// (policy.Granted), and it refuses a command the manifest does not declare.
func (m *Manager) RunGranted(ctx context.Context, name string, req CommandRequest) (CommandResult, error) {
	p, man, master, err := m.route(name, req)
	if err != nil {
		return CommandResult{}, err
	}
	action, declared := man.commandPolicy(req.Command)
	if !declared {
		return CommandResult{}, fmt.Errorf("plugin %s declares no command %q: %w", name, req.Command, policy.ErrDenied)
	}
	spec, _ := man.command(req.Command)
	if !spec.AllowsActor(policy.ActorAutomation) {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: an automation may not run it: %w", name, req.Command, policy.ErrDenied)
	}
	if !policy.Granted(ctx, action) {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: %s was not granted by policy: %w",
			name, req.Command, action, policy.ErrDenied)
	}
	// Sent as Command sends it: decoded once, encoded again.
	canon, err := canonicalArgs(req.Args, spec.Audit)
	if err != nil {
		return CommandResult{}, fmt.Errorf("plugin %s command %s: %w: %w", name, req.Command, err, policy.ErrDenied)
	}
	req.Args = canon
	return m.run(ctx, p, man, master, req)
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
	timeout := p.o.CommandTimeout
	if spec, ok := p.m.command(req.Command); ok && spec.timeout() > 0 {
		// A command that declares its own timeout, such as a drain, is
		// waited for that long; every other keeps the hub's.
		timeout = spec.timeout()
	}
	r, err := pr.request(ctx, message{
		Type: typeCommand, Command: req.Command, Device: req.Device, Args: req.Args, Instance: req.Instance, DryRun: req.DryRun,
	}, typeResult, timeout)
	if err != nil {
		if errors.Is(err, errNoReply) && p.m.IsWasm() {
			// A WASM plugin runs one thing at a time: one that does not
			// answer in time is spinning or stuck, and is stopped.
			pr.cancel(fmt.Errorf("command %s: no reply within %s", req.Command, timeout))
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
			return CommandResult{}, fmt.Errorf("%w: outcome %.32q", ErrCommandFailed, scrub.Scrub(r.Outcome))
		}
		if len(r.Data) > maxData {
			return CommandResult{}, fmt.Errorf("%w: data larger than %d bytes", ErrCommandFailed, maxData)
		}
		if len(r.Data) > 0 {
			res.Data = scrub.ScrubJSON(r.Data)
		}
	}
	return res, nil
}
