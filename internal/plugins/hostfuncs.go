// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gvart/hearth/internal/policy"
)

// The host functions beyond the network (docs/design/plugin-ecosystem.md,
// Host functions): each is granted by an atom of the plugin's manifest, and
// called by a WASM plugin through hearth.call or by an exec plugin with a
// call message. A function its manifest does not grant is denied and
// audited, however malformed the request.
const (
	hostKVGet           = "kv.get"
	hostKVPut           = "kv.put"
	hostKVDelete        = "kv.delete"
	hostKVList          = "kv.list"
	hostInventoryPut    = "inventory.put"
	hostMetricsPut      = "metrics.put"
	hostNotifySend      = "notify.send"
	hostDevicesList     = "devices.list"
	hostDevicesGet      = "devices.get"
	hostEventsSubscribe = "events.subscribe"
)

// Limits of the host functions.
const (
	// maxKVKey and maxKVValue bound a key and a value of the key/value store.
	maxKVKey   = 256
	maxKVValue = 64 << 10
	// maxKVList is the most keys kv.list answers.
	maxKVList = 1000
	// maxMetricsPerMinute is the most samples a plugin pushes in a minute.
	maxMetricsPerMinute = 1000
	// maxNotifyText bounds a notification's title and body.
	maxNotifyText = 4 << 10
)

// HostDeps are what the host functions reach. A nil one leaves its
// functions failing: the plugin's grant is still decided and audited.
type HostDeps struct {
	// KV holds the instances' key/value stores, in the cluster's store.
	KV KVStore
	// Devices lists Hearth's devices for devices.list and devices.get.
	Devices DeviceLister
	// Notifier sends notify.send's notifications.
	Notifier Notifier
	// Metrics records metrics.put's samples.
	Metrics MetricsSink
	// Events are the hub's device events, for events.subscribe.
	Events EventSource
}

// KVStore is the key/value stores of plugin instances (store.PluginKV).
type KVStore interface {
	Get(ctx context.Context, plugin, instance, key string) ([]byte, bool, error)
	Put(ctx context.Context, plugin, instance, key string, value []byte, quota int64) error
	Delete(ctx context.Context, plugin, instance, key string) error
	List(ctx context.Context, plugin, instance, prefix string) ([]string, error)
}

// HostDevice is what devices.list and devices.get give of a Hearth device:
// its name, kind, addresses, facts and online state, never its logs,
// labels, ceiling, tokens, secrets, audit or terminal data. Built field by
// field, never from the stored device as a whole.
type HostDevice struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind,omitempty"`
	Hostname  string   `json:"hostname,omitempty"`
	OS        string   `json:"os,omitempty"`
	Arch      string   `json:"arch,omitempty"`
	Online    bool     `json:"online"`
	Addresses []string `json:"addresses,omitempty"`
	MACs      []string `json:"macs,omitempty"`
}

// DeviceLister lists Hearth's devices as plugins may see them.
type DeviceLister interface {
	HostDevices(ctx context.Context) ([]HostDevice, error)
}

// Notifier sends a notification to a configured channel (notify.Notifier).
type Notifier interface {
	Send(ctx context.Context, channel, title, message string) error
}

// senderKey marks a context with the plugin a notification comes from.
type senderKey struct{}

// sender is the plugin a notification comes from: one that sent it with
// notify.send, or the notifier delivering it (Manager.Notify).
type sender struct {
	name     string
	notifier bool
}

// sentBy is ctx marked as a notification of plugin name. Manager.Notify
// refuses one a notifier sent, or that would go back to its sender: no
// notifier waits on itself, nor two on each other.
//
// The mark stays on this master: a request forwarded to the master running
// the instance (Forwarded) does not carry it. What keeps notifications from
// looping there is the kind rule, which every master enforces on its own
// plugins' calls: a notifier plugin never sends one (prepareNotify).
func sentBy(ctx context.Context, name string, notifier bool) context.Context {
	return context.WithValue(ctx, senderKey{}, sender{name: name, notifier: notifier})
}

// senderOf is the plugin ctx's notification comes from, if a plugin's.
func senderOf(ctx context.Context) (sender, bool) {
	s, ok := ctx.Value(senderKey{}).(sender)
	return s, ok
}

// A plugin sends at most notifyBurst notifications at once, then one per
// notifyEvery (6 a minute); a refusal past it is audited once per
// notifyWindow, not each time.
const (
	notifyBurst  = 3
	notifyEvery  = 10 * time.Second
	notifyWindow = time.Minute
)

// notifyLimit is a plugin's notify.send rate: a token bucket.
type notifyLimit struct {
	mu      sync.Mutex
	tokens  float64
	last    time.Time
	audited time.Time // the last refusal audited
}

// take reports whether a notification may go out at now, and, when not,
// whether its refusal is the first of its window (audited).
func (l *notifyLimit) take(now time.Time) (ok, audit bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last.IsZero() {
		l.tokens = notifyBurst
	} else {
		l.tokens = min(notifyBurst, l.tokens+float64(now.Sub(l.last))/float64(notifyEvery))
	}
	l.last = now
	if l.tokens >= 1 {
		l.tokens--
		return true, false
	}
	if l.audited.IsZero() || now.Sub(l.audited) >= notifyWindow {
		l.audited = now
		return false, true
	}
	return false, false
}

// MetricSample is one sample metrics.put records.
type MetricSample struct {
	Device string  `json:"device"`
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

// MetricsSink records plugins' samples, as of their plugin device (the
// metrics store, keyed plugin/<plugin>/<device>).
type MetricsSink interface {
	PutPluginSamples(ctx context.Context, plugin string, at time.Time, samples []MetricSample) error
}

// HostEvent is a hub event a plugin subscribed to.
type HostEvent struct {
	Name   string `json:"name"`
	Device string `json:"device"`
}

// EventSource is the hub's device events.
type EventSource interface {
	// SubscribeEvents delivers events until stop is called.
	SubscribeEvents() (events <-chan HostEvent, stop func())
}

// SubscribableEvents are the events a manifest may name.
var SubscribableEvents = []string{"device.online", "device.offline"}

// auditMode is when a host function's allowed calls are audited.
type auditMode int

const (
	// auditDenials audits only a denial: the plugin's own data, as agent
	// facts are. The zero value.
	auditDenials auditMode = iota
	// auditOnce audits the first allowed call of each start.
	auditOnce
	// auditEach audits every call.
	auditEach
)

// hostFunc is one host function: the atom that grants it, when it is
// audited, and how it runs.
type hostFunc struct {
	// granted says whether m grants it, and why not.
	granted func(m Manifest) (bool, string)
	audit   auditMode
	// prepare checks the request of instance and returns what runs it; a
	// reason denies it (audited), an error refuses it as malformed.
	prepare func(p *plugin, req hostRequest) (run func(context.Context) (any, error), reason string, err error)
}

func grantedBy(atom string, ok func(Permissions) bool) func(Manifest) (bool, string) {
	return func(m Manifest) (bool, string) {
		if m.Protocol < 2 || m.Permissions == nil || !ok(*m.Permissions) {
			return false, "its manifest does not grant " + atom
		}
		return true, ""
	}
}

var hostFuncs = map[string]hostFunc{
	hostKVGet:           {granted: grantedBy("kv", hasKV), audit: auditDenials, prepare: (*plugin).prepareKV},
	hostKVPut:           {granted: grantedBy("kv", hasKV), prepare: (*plugin).prepareKV},
	hostKVDelete:        {granted: grantedBy("kv", hasKV), prepare: (*plugin).prepareKV},
	hostKVList:          {granted: grantedBy("kv", hasKV), prepare: (*plugin).prepareKV},
	hostInventoryPut:    {granted: grantedBy("inventory: write", func(p Permissions) bool { return p.Inventory == "write" }), prepare: (*plugin).prepareInventory},
	hostMetricsPut:      {granted: grantedBy("metrics: write", func(p Permissions) bool { return p.Metrics == "write" }), prepare: (*plugin).prepareMetrics},
	hostNotifySend:      {granted: grantedBy("notify: send", func(p Permissions) bool { return p.Notify == "send" }), audit: auditEach, prepare: (*plugin).prepareNotify},
	hostDevicesList:     {granted: grantedBy("devices: read", func(p Permissions) bool { return p.Devices == "read" }), audit: auditOnce, prepare: (*plugin).prepareDevices},
	hostDevicesGet:      {granted: grantedBy("devices: read", func(p Permissions) bool { return p.Devices == "read" }), audit: auditOnce, prepare: (*plugin).prepareDevices},
	hostEventsSubscribe: {granted: grantedBy("events", func(p Permissions) bool { return len(p.Events) > 0 }), audit: auditOnce, prepare: (*plugin).prepareEvents},
}

func hasKV(p Permissions) bool { return p.KV != "" }

// isHostFunc reports whether name is a host function of hostFuncs.
func isHostFunc(name string) bool { _, ok := hostFuncs[name]; return ok }

// hostRequest is a host call's request: its instance, and the function's
// own fields.
type hostRequest struct {
	name     string
	instance string
	raw      json.RawMessage
}

// hostService runs host function name (one of hostFuncs) for the plugin,
// through policy as plugin.host.call, target <plugin>/<name>. The grant is
// checked before the request is read: a call without it is denied and
// audited, however malformed. The instance named must be one this plugin
// runs here; its namespace is the plugin's own, never one the request
// names.
func (p *plugin) hostService(ctx context.Context, name string, req []byte) (any, error) {
	f := hostFuncs[name]
	scrub := p.scrubber()
	preq := policy.Request{
		ActorKind: policy.ActorHub,
		ActorID:   actorID,
		Action:    policy.PluginHostCall,
		Target:    p.m.Name + "/" + name,
		Detail:    map[string]any{"plugin": p.m.Name, "version": p.m.Version, "function": name},
	}
	denied := func(reason string) error {
		reason = scrub.ScrubFold(reason)
		preq.Precheck = func(context.Context) error {
			return fmt.Errorf("plugin %s: %s: %w", p.m.Name, reason, policy.ErrDenied)
		}
		return p.pol.Do(ctx, preq, func(context.Context) error {
			return fmt.Errorf("host function %s: %w", name, policy.ErrDenied)
		})
	}
	if ok, reason := f.granted(p.m); !ok {
		return nil, denied(reason)
	}
	hr, err := p.parseHostRequest(name, req)
	if err != nil {
		return nil, err
	}
	preq.Detail["instance"] = scrub.ScrubFold(hr.instance)
	if !slices.Contains(p.instanceIDs(), hr.instance) {
		// An instance of this plugin another master runs, or none: never
		// another's store.
		return nil, denied(fmt.Sprintf("instance %q does not run here", hr.instance))
	}
	run, reason, err := f.prepare(p, hr)
	switch {
	case err != nil:
		return nil, err
	case reason != "":
		return nil, denied(reason)
	}
	p.countHostCall(name)
	var result any
	call := func(ctx context.Context) error {
		var err error
		if result, err = run(ctx); err != nil {
			err = scrubbedError{msg: scrub.ScrubFold(err.Error()), err: err}
		}
		return err
	}
	if f.audit == auditEach || (f.audit == auditOnce && p.firstHostCall(name)) {
		return result, p.pol.Do(ctx, preq, call)
	}
	// Not audited when allowed; a decision other than allow goes through Do,
	// which audits it.
	if decision, _ := p.pol.Check(preq); decision != policy.Allow {
		return result, p.pol.Do(ctx, preq, call)
	}
	return result, call(ctx)
}

// parseHostRequest reads a host call's request: an object with the
// instance, which may be left out when the plugin runs one here.
func (p *plugin) parseHostRequest(name string, req []byte) (hostRequest, error) {
	var head struct {
		Instance string `json:"instance"`
	}
	if len(bytes.TrimSpace(req)) == 0 {
		req = []byte("{}")
	}
	if err := json.Unmarshal(req, &head); err != nil {
		return hostRequest{}, fmt.Errorf("%w: %s: %w", errHostRequest, name, err)
	}
	if head.Instance == "" {
		if ids := p.instanceIDs(); len(ids) == 1 {
			head.Instance = ids[0]
		} else {
			return hostRequest{}, fmt.Errorf("%w: %s: name the instance", errHostRequest, name)
		}
	}
	return hostRequest{name: name, instance: head.Instance, raw: req}, nil
}

// instanceIDs are the instances this plugin runs here: those it was
// configured with, or default for a plugin that has none yet.
func (p *plugin) instanceIDs() []string {
	if len(p.m.Instances) == 0 {
		return []string{"default"}
	}
	ids := make([]string, 0, len(p.m.Instances))
	for _, in := range p.m.Instances {
		ids = append(ids, in.ID)
	}
	return ids
}

// decodeHostRequest decodes a host request's fields into v, refusing a field v
// does not have: a request cannot name another plugin's namespace.
func decodeHostRequest(name string, raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %s: %w", errHostRequest, name, err)
	}
	return nil
}

// holdsSecret reports whether s holds a secret of the plugin's instances.
func (p *plugin) holdsSecret(s string) bool {
	scrub := p.scrubber()
	return scrub.MaxLen() > 0 && scrub.Scrub(s) != s
}

var errNoHostDep = errors.New("this hub does not offer it")

func (p *plugin) prepareKV(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string `json:"instance"`
		Key      string `json:"key"`
		Prefix   string `json:"prefix"`
		Value    []byte `json:"value"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	key := r.Key
	if hr.name == hostKVList {
		key = r.Prefix
	}
	switch {
	case hr.name != hostKVList && key == "":
		return nil, "", fmt.Errorf("%w: %s: a key is required", errHostRequest, hr.name)
	case len(key) > maxKVKey || !utf8.ValidString(key) || strings.ContainsRune(key, 0):
		return nil, "", fmt.Errorf("%w: %s: a key is UTF-8, up to %d bytes", errHostRequest, hr.name, maxKVKey)
	case len(r.Value) > maxKVValue:
		return nil, "", fmt.Errorf("%w: %s: a value is up to %d bytes", errHostRequest, hr.name, maxKVValue)
	case hr.name != hostKVPut && r.Value != nil:
		return nil, "", fmt.Errorf("%w: %s takes no value", errHostRequest, hr.name)
	}
	if hr.name == hostKVPut && (p.holdsSecret(key) || p.holdsSecret(string(r.Value))) {
		// Refused, not scrubbed: the store is read back, replicated and
		// backed up.
		return nil, "a key or value holds a secret of its instances", nil
	}
	kv := p.deps.KV
	quota, _ := ParseSize(p.m.Permissions.KV)
	name, inst := p.m.Name, hr.instance
	return func(ctx context.Context) (any, error) {
		if kv == nil {
			return nil, errNoHostDep
		}
		switch hr.name {
		case hostKVGet:
			v, ok, err := kv.Get(ctx, name, inst, key)
			if err != nil {
				return nil, err
			}
			return struct {
				Found bool   `json:"found"`
				Value []byte `json:"value,omitempty"`
			}{ok, v}, nil
		case hostKVPut:
			return struct{}{}, kv.Put(ctx, name, inst, key, r.Value, quota)
		case hostKVDelete:
			return struct{}{}, kv.Delete(ctx, name, inst, key)
		default:
			keys, err := kv.List(ctx, name, inst, key)
			if err != nil {
				return nil, err
			}
			more := len(keys) > maxKVList
			return struct {
				Keys []string `json:"keys"`
				More bool     `json:"more,omitempty"`
			}{keys[:min(len(keys), maxKVList)], more}, nil
		}
	}, "", nil
}

// prepareInventory takes the devices an instance reports, as a devices
// message does: they replace what the plugin reported before.
func (p *plugin) prepareInventory(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string   `json:"instance"`
		Devices  []Device `json:"devices"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	devs := scrubDevices(p.scrubber(), r.Devices)
	if err := validDevices(devs); err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", errHostRequest, hr.name, err)
	}
	// The instance's devices: they replace its own, and only those.
	for i := range devs {
		devs[i].Instance = hr.instance
	}
	return func(context.Context) (any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		all := slices.DeleteFunc(slices.Clone(p.devices), func(d Device) bool { return d.Instance == hr.instance })
		all = append(all, devs...)
		if err := validDevices(all); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errHostRequest, hr.name, err)
		}
		p.devices = all
		return struct{}{}, nil
	}, "", nil
}

func (p *plugin) prepareMetrics(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string         `json:"instance"`
		Samples  []MetricSample `json:"samples"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	for _, s := range r.Samples {
		if !idRE().MatchString(s.Device) || !idRE().MatchString(s.Metric) {
			return nil, "", fmt.Errorf("%w: %s: a sample's device and metric are ids", errHostRequest, hr.name)
		}
	}
	if !p.takeMetrics(len(r.Samples)) {
		return nil, fmt.Sprintf("more than %d samples a minute", maxMetricsPerMinute), nil
	}
	sink, name, now := p.deps.Metrics, p.m.Name, p.now()
	return func(ctx context.Context) (any, error) {
		if sink == nil {
			return nil, errNoHostDep
		}
		return struct{}{}, sink.PutPluginSamples(ctx, name, now, r.Samples)
	}, "", nil
}

func (p *plugin) prepareNotify(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string `json:"instance"`
		Channel  string `json:"channel"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	switch {
	case !idRE().MatchString(r.Channel):
		return nil, "", fmt.Errorf("%w: %s: name a channel", errHostRequest, hr.name)
	case len(r.Title) > maxNotifyText || len(r.Body) > maxNotifyText || r.Body == "":
		return nil, "", fmt.Errorf("%w: %s: a body, title and body up to %d bytes", errHostRequest, hr.name, maxNotifyText)
	}
	n := p.deps.Notifier
	// Every channel sends through a notifier plugin: a notifier sending one
	// could wait on itself, or two on each other. Any other plugin may, by
	// the manifest it runs with.
	if slices.Contains(p.m.Kinds, PluginKindNotifier) {
		return nil, "a notifier plugin never sends notifications", nil
	}
	if ok, audit := p.notifyRate.take(p.now()); !ok {
		const why = "at most 6 notifications a minute"
		if audit {
			return nil, why, nil
		}
		return nil, "", fmt.Errorf("plugin %s: %s: %s: %w", p.m.Name, hr.name, why, policy.ErrDenied)
	}
	scrub := p.scrubber()
	// A secret of its instances never goes out in a notification, and the
	// title says the plugin sent it: it cannot pass for Hearth's own, an
	// approval or an alert.
	title := "[plugin " + p.m.Name + "]"
	if t := scrub.ScrubFold(r.Title); t != "" {
		title += " " + t
	}
	body := scrub.ScrubFold(r.Body)
	return func(ctx context.Context) (any, error) {
		if n == nil {
			return nil, errNoHostDep
		}
		if s, ok := senderOf(ctx); ok && s.notifier {
			return nil, fmt.Errorf("plugin %s: %w", p.m.Name, ErrNotifyFromPlugin)
		}
		return struct{}{}, n.Send(sentBy(ctx, p.m.Name, false), r.Channel, title, body)
	}, "", nil
}

func (p *plugin) prepareDevices(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string `json:"instance"`
		ID       string `json:"id"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	if hr.name == hostDevicesGet && r.ID == "" {
		return nil, "", fmt.Errorf("%w: %s: an id is required", errHostRequest, hr.name)
	}
	lister := p.deps.Devices
	return func(ctx context.Context) (any, error) {
		if lister == nil {
			return nil, errNoHostDep
		}
		devs, err := lister.HostDevices(ctx)
		if err != nil {
			return nil, err
		}
		if hr.name == hostDevicesList {
			return struct {
				Devices []HostDevice `json:"devices"`
			}{devs}, nil
		}
		for _, d := range devs {
			if d.ID == r.ID {
				return d, nil
			}
		}
		return nil, fmt.Errorf("no device %q", r.ID)
	}, "", nil
}

// prepareEvents subscribes the plugin to events its manifest names: they
// arrive as event messages on its stdin until it stops.
func (p *plugin) prepareEvents(hr hostRequest) (func(context.Context) (any, error), string, error) {
	var r struct {
		Instance string   `json:"instance"`
		Events   []string `json:"events"`
	}
	if err := decodeHostRequest(hr.name, hr.raw, &r); err != nil {
		return nil, "", err
	}
	if len(r.Events) == 0 {
		return nil, "", fmt.Errorf("%w: %s: name the events", errHostRequest, hr.name)
	}
	for _, e := range r.Events {
		if !slices.Contains(p.m.Permissions.Events, e) {
			return nil, fmt.Sprintf("its manifest does not grant the event %.64q", e), nil
		}
	}
	return func(context.Context) (any, error) {
		if p.deps.Events == nil {
			return nil, errNoHostDep
		}
		p.subscribe(r.Events)
		return struct{}{}, nil
	}, "", nil
}

// hostCalls counts a running plugin's allowed host calls, and paces its
// metrics; reset at each start.
type hostCalls struct {
	counts map[string]int
	once   map[string]bool
	// metricsStart and metrics count samples in the current minute.
	metricsStart time.Time
	metrics      int
	// events are the events subscribed to, and stopEvents ends their
	// delivery.
	events     []string
	stopEvents func()
}

func (p *plugin) countHostCall(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls.counts == nil {
		p.calls.counts = map[string]int{}
	}
	p.calls.counts[name]++
}

// firstHostCall reports whether this is the first call of name since the
// plugin started, and marks it.
func (p *plugin) firstHostCall(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls.once[name] {
		return false
	}
	if p.calls.once == nil {
		p.calls.once = map[string]bool{}
	}
	p.calls.once[name] = true
	return true
}

func (p *plugin) takeMetrics(n int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := p.now(); now.Sub(p.calls.metricsStart) >= time.Minute {
		p.calls.metricsStart, p.calls.metrics = now, 0
	}
	if p.calls.metrics+n > maxMetricsPerMinute {
		return false
	}
	p.calls.metrics += n
	return true
}

// hostCallCounts are the allowed host calls since the plugin started, by
// function, for its status.
func (p *plugin) hostCallCounts() map[string]int {
	if len(p.calls.counts) == 0 {
		return nil
	}
	return maps.Clone(p.calls.counts)
}

// subscribe adds events to what the running plugin receives.
func (p *plugin) subscribe(events []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range events {
		if !slices.Contains(p.calls.events, e) {
			p.calls.events = append(p.calls.events, e)
		}
	}
	p.deliverEventsLocked()
}

// deliverEventsLocked starts delivering the events subscribed to, once the
// plugin runs and has subscribed: a subscription made while it starts (a
// WASM module's configure) begins as it runs. p.mu is held.
func (p *plugin) deliverEventsLocked() {
	if p.calls.stopEvents != nil || p.proc == nil || len(p.calls.events) == 0 || p.deps.Events == nil {
		return
	}
	ch, stop := p.deps.Events.SubscribeEvents()
	pr := p.proc
	done := make(chan struct{})
	p.calls.stopEvents = func() { stop(); <-done }
	go func() {
		defer close(done)
		for {
			select {
			case <-pr.dead:
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				p.mu.Lock()
				want := slices.Contains(p.calls.events, ev.Name)
				p.mu.Unlock()
				if !want {
					continue
				}
				b, _ := json.Marshal(message{Type: typeEvent, Event: ev.Name, Device: ev.Device}) // plain values
				select {
				case pr.send <- append(b, '\n'):
				default: // a plugin that stopped reading is stopped by its pings
				}
			}
		}
	}()
}

// resetHostCalls forgets what the last process subscribed to and counted:
// at each start.
func (p *plugin) resetHostCalls() {
	p.mu.Lock()
	stop := p.calls.stopEvents
	p.calls = hostCalls{}
	p.mu.Unlock()
	if stop != nil {
		stop()
	}
}
