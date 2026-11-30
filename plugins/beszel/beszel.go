// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// interval is the time between reads. With 256 systems in all and three
// samples each, a read a minute stays within the hub's 1,000 samples a
// minute.
const interval = time.Minute

// States of an instance's reads, as the status command reports them.
const (
	// stateConnecting is before the first read finishes.
	stateConnecting = "connecting"
	// stateOK is after a read that succeeded.
	stateOK = "ok"
	// stateUnavailable is after a read that failed: the devices are those
	// of the last read that succeeded, if any.
	stateUnavailable = "unavailable"
)

// beszel is the plugin: its instances, each one Beszel hub it reads, by ID.
type beszel struct {
	// report, metrics and logf are the plugin's: SetDevices, PutMetrics and
	// its stderr.
	report  func([]sdk.Device) error
	metrics func(ctx context.Context, instance string, s []sdk.Sample) error
	logf    func(format string, args ...any)
	// do is the HTTP of the clients: nil, sdk.HTTP.
	do doFunc
	// every is the time between reads: interval unless a test sets it.
	every time.Duration
	// pace spaces the requests of every instance.
	pace *pacer

	// pushMu orders the pushes of the instances' reads: each takes the
	// devices once it holds it, so a push never reports older devices than
	// the one before it.
	pushMu sync.Mutex

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured Beszel hub and what its reads found.
type instance struct {
	id string
	// stop ends its reads.
	stop    func()
	state   string
	err     string
	readAt  time.Time
	url     string
	listing Listing
}

func newBeszel() *beszel {
	return &beszel{every: interval, pace: &pacer{gap: callGap}, instances: map[string]*instance{}}
}

// configure takes an instance's settings and secret and starts reading with
// them, stopping the reads of its settings before. Settings the reads cannot
// start with are kept as the instance's error.
func (b *beszel) configure(_ context.Context, in sdk.Instance) error {
	var set settings
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	c, err := NewClient(set.URL, set.Email, in.Secrets["password"], b.do)
	inst := &instance{id: in.ID, state: stateConnecting}
	if err != nil {
		inst.state, inst.err = stateUnavailable, err.Error()
	} else {
		c.pace = b.pace
		inst.url = c.URL()
	}
	b.mu.Lock()
	old := b.instances[in.ID]
	b.instances[in.ID] = inst
	b.mu.Unlock()
	// The reads before stop outside the lock: a read under way takes it.
	if old != nil && old.stop != nil {
		old.stop()
	}
	if err != nil {
		return err
	}
	b.start(inst, c)
	return nil
}

// start reads with c now and then every b.every, until stopped.
func (b *beszel) start(inst *instance, c *Client) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.mu.Lock()
	inst.stop = func() { cancel(); <-done }
	b.mu.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(b.every)
		defer t.Stop()
		for {
			b.read(ctx, inst, c)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// stopAll ends the reads of every instance.
func (b *beszel) stopAll() {
	b.mu.Lock()
	var stops []func()
	for _, in := range b.instances {
		if in.stop != nil {
			stops = append(stops, in.stop)
		}
	}
	b.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

// read reads inst's systems once and reports every instance's; a failed
// read keeps the systems of the last one and says why.
func (b *beszel) read(ctx context.Context, inst *instance, c *Client) {
	start := time.Now()
	l, err := c.Systems(ctx)
	if ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	if b.instances[inst.id] != inst {
		b.mu.Unlock()
		return // configured again meanwhile
	}
	if err != nil {
		inst.state, inst.err = stateUnavailable, err.Error()
		b.mu.Unlock()
		b.logf("beszel %s: read failed: %v", inst.id, err)
		return
	}
	inst.state, inst.err, inst.readAt, inst.listing = stateOK, "", time.Now().UTC(), l
	b.mu.Unlock()
	b.pushMu.Lock()
	defer b.pushMu.Unlock()
	// Pushes are host calls too: paced with the requests, so that several
	// instances read together stay under the hub's rate.
	if b.pace.wait(ctx) != nil {
		return
	}
	b.mu.Lock()
	devs := b.devicesLocked()
	b.mu.Unlock()
	if err := b.report(devs); err != nil {
		b.logf("beszel: report devices: %v", err)
	}
	if s := samplesOf(reported(devs, inst.id), l.Systems); len(s) > 0 && b.pace.wait(ctx) == nil {
		if err := b.metrics(ctx, inst.id, s); err != nil {
			b.logf("beszel %s: push metrics: %v", inst.id, err)
		}
	}
	b.logf("beszel %s: read %d systems in %v", inst.id, len(l.Systems), time.Since(start).Round(time.Millisecond))
}

// devicesLocked are the systems of every instance as devices, by instance
// ID, at most maxSystems in all: the hub takes no more from a plugin. A
// system two instances read is reported once, by the first. b.mu is held.
func (b *beszel) devicesLocked() []sdk.Device {
	ids := make([]string, 0, len(b.instances))
	for id := range b.instances {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var devs []sdk.Device
	seen := map[string]bool{}
	for _, id := range ids {
		for _, d := range devicesOf(id, b.instances[id].listing.Systems) {
			if seen[d.ID] || len(devs) == maxSystems {
				continue
			}
			seen[d.ID] = true
			devs = append(devs, d)
		}
	}
	return devs
}

// reported are the IDs of the devices of instance id among devs, or of
// every device with id empty.
func reported(devs []sdk.Device, id string) map[string]bool {
	out := map[string]bool{}
	for _, d := range devs {
		if id == "" || d.Instance == id {
			out[d.ID] = true
		}
	}
	return out
}

// shownLocked are in's systems that are devices of the plugin: by in, or by
// another instance that reads the same system. b.mu is held.
func (b *beszel) shownLocked(in *instance) []System {
	devs := reported(b.devicesLocked(), "")
	var out []System
	for _, s := range in.listing.Systems {
		if devs[s.ID] {
			out = append(out, s)
		}
	}
	return out
}

// discover answers the hub's discover: the devices of the last reads.
func (b *beszel) discover(context.Context) ([]sdk.Device, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.devicesLocked(), nil
}

// find is the instance a command is for: the one it names, the one whose
// system it names, or the only one. b.mu is held.
func (b *beszel) findLocked(id, device string) (*instance, error) {
	if id == "" && device != "" {
		for _, d := range b.devicesLocked() {
			if d.ID == device {
				id = d.Instance
			}
		}
	}
	if id == "" && len(b.instances) == 1 {
		for k := range b.instances {
			id = k
		}
	}
	in := b.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the Beszel hub: this plugin has several")
		}
		return nil, fmt.Errorf("no Beszel hub %q", id)
	}
	return in, nil
}

// handle runs the plugin's commands, all of class read: status, how an
// instance's reads go (the stats on the plugin's page, and what a runbook's
// plugin_check reads); systems, the table on its page; and system, the card
// on a system's page.
func (b *beszel) handle(_ context.Context, c sdk.Command) (sdk.Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	in, err := b.findLocked(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	switch c.Name {
	case "status":
		return in.status(b.shownLocked(in)), nil
	case "systems":
		shown := b.shownLocked(in)
		rows := make([]map[string]any, 0, len(shown))
		for _, s := range shown {
			rows = append(rows, row(s))
		}
		return sdk.Result{Output: fmt.Sprintf("%d systems", len(rows)), Data: map[string]any{"rows": rows, "total": in.listing.Total}}, nil
	case "system":
		for _, s := range in.listing.Systems {
			if s.ID == c.Device {
				return sdk.Result{Output: s.Name + " is " + s.Status, Data: map[string]any{"fields": []map[string]any{
					{"label": "Status", "value": s.Status, "format": "status"},
					{"label": "CPU", "value": s.CPU, "format": "percent"},
					{"label": "Memory", "value": s.Memory, "format": "percent"},
					{"label": "Disk /", "value": s.Disk, "format": "percent"},
					{"label": "Uptime", "value": s.Uptime, "format": "duration"},
					{"label": "Host", "value": s.Host},
					{"label": "Agent version", "value": s.AgentVersion},
				}}}, nil
			}
		}
		return sdk.Result{}, fmt.Errorf("no system %q", c.Device)
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// row is a system as a row of the systems table.
func row(s System) map[string]any {
	return map[string]any{
		"id": s.ID, "name": s.Name, "status": s.Status, "host": s.Host,
		"cpu": s.CPU, "memory": s.Memory, "disk": s.Disk, "uptime": s.Uptime,
	}
}

// status is how in's reads go, with shown its systems that are devices; the
// plugin's lock is held.
func (in *instance) status(shown []System) sdk.Result {
	up, down := 0, 0
	for _, s := range shown {
		switch s.Status {
		case StatusUp:
			up++
		case StatusDown:
			down++
		}
	}
	data := map[string]any{
		"state": in.state, "url": in.url, "systems": len(shown), "total": in.listing.Total,
		"up": up, "down": down,
	}
	if in.err != "" {
		data["error"] = in.err
	}
	if !in.readAt.IsZero() {
		data["read_at"] = in.readAt.Format(time.RFC3339)
	}
	stats := []map[string]any{
		{"label": "Reads", "value": in.state, "format": "status"},
		{"label": "Systems", "value": len(shown), "format": "number"},
		{"label": "Up", "value": up, "format": "number"},
		{"label": "Down", "value": down, "format": "number", "status": map[bool]string{true: "error", false: "ok"}[down > 0]},
	}
	if !in.readAt.IsZero() {
		stats = append(stats, map[string]any{"label": "Last read", "value": in.readAt.Format(time.RFC3339), "format": "time"})
	}
	if n := in.listing.Total - len(shown); n > 0 {
		stats = append(stats, map[string]any{"label": "Not shown", "value": n, "format": "number", "status": "warn"})
	}
	data["stats"] = stats
	out := fmt.Sprintf("%d systems, %d up, %d down", len(shown), up, down)
	switch in.state {
	case stateConnecting:
		out = "reading Beszel for the first time"
	case stateUnavailable:
		out = "cannot read Beszel: " + in.err
	}
	return sdk.Result{Output: out, Data: data}
}

// idRE is what a device id looks like to the hub.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// devicesOf is the systems as the plugin's devices: one each, its status,
// use, uptime and agent version as entities, with the keys the hub links
// it to a Hearth device by, belonging to instance. A system whose id the
// hub would refuse is left out.
func devicesOf(instance string, systems []System) []sdk.Device {
	devs := make([]sdk.Device, 0, len(systems))
	seen := map[string]bool{}
	for _, s := range systems {
		if !idRE.MatchString(s.ID) || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		name := s.Name
		if name == "" {
			name = s.ID
		}
		ents := []sdk.Entity{
			{ID: "status", Name: "Status", Kind: "status", State: s.Status},
			{ID: "cpu", Name: "CPU", Kind: "sensor", Unit: "%", State: s.CPU},
			{ID: "memory", Name: "Memory", Kind: "sensor", Unit: "%", State: s.Memory},
			{ID: "disk", Name: "Disk /", Kind: "sensor", Unit: "%", State: s.Disk},
			{ID: "uptime", Name: "Uptime", Kind: "sensor", Unit: "s", State: s.Uptime},
			{ID: "host", Name: "Host", Kind: "text", State: s.Host},
			{ID: "agent_version", Name: "Agent version", Kind: "text", State: s.AgentVersion},
		}
		d := sdk.Device{ID: s.ID, Name: name, Kind: "server", Entities: ents, Instance: instance}
		if links := linksOf(s); len(links) > 0 {
			d.Links = links
		}
		devs = append(devs, d)
	}
	return devs
}

// samplesOf is the CPU, memory and disk use of the systems that are up and
// reported, as the hub's metrics of the same names (percent).
func samplesOf(reported map[string]bool, systems []System) []sdk.Sample {
	var out []sdk.Sample
	for _, s := range systems {
		if s.Status != StatusUp || !reported[s.ID] {
			continue
		}
		out = append(out,
			sdk.Sample{Device: s.ID, Metric: "cpu", Value: s.CPU},
			sdk.Sample{Device: s.ID, Metric: "memory", Value: s.Memory},
			sdk.Sample{Device: s.ID, Metric: "disk", Value: s.Disk})
	}
	return out
}

// linksOf is how the hub finds the Hearth device a system is: the address
// Beszel reaches it at when that is an IP address a host can be reached at
// (not loopback, link-local or unspecified), and its hostname: the host
// Beszel reaches it at when that is a name, else its Beszel name.
func linksOf(s System) map[string]string {
	links := map[string]string{}
	if ip, ok := addrKey(s.Host); ok {
		links["ip"] = ip
	} else if h := hostKey(s.Host); h != "" {
		links["hostname"] = h
	}
	if _, ok := links["hostname"]; !ok {
		if h := hostKey(s.Name); h != "" {
			links["hostname"] = h
		}
	}
	return links
}

// addrKey returns the address a (CIDR suffix ignored) as text if it is an IP
// address a host can be reached at: not loopback, link-local or unspecified.
func addrKey(a string) (string, bool) {
	a, _, _ = strings.Cut(strings.TrimSpace(a), "/")
	ip, err := netip.ParseAddr(a)
	if err != nil {
		return "", false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return "", false
	}
	return ip.String(), true
}

// hostKey is name as a hostname to link by, lower-case, without a trailing
// dot: "" for an empty name, localhost, an IP address or one with a space.
func hostKey(name string) string {
	n := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if n == "" || n == "localhost" || n == "localhost.localdomain" || strings.ContainsAny(n, " \t/") || len(n) > 128 {
		return ""
	}
	if _, err := netip.ParseAddr(n); err == nil {
		return ""
	}
	return n
}
