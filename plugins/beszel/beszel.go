// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

// interval is the time between reads. With 256 systems and three samples
// each, a read a minute stays within the hub's 1,000 samples a minute.
const interval = time.Minute

// States of the reads, as the status command reports them.
const (
	// stateConnecting is before the first read finishes.
	stateConnecting = "connecting"
	// stateOK is after a read that succeeded.
	stateOK = "ok"
	// stateUnavailable is after a read that failed: the devices are those
	// of the last read that succeeded, if any.
	stateUnavailable = "unavailable"
)

// beszel reads one Beszel hub, the plugin's one instance, and reports what
// it found.
type beszel struct {
	// report, metrics and logf are the plugin's: SetDevices, PutMetrics and
	// its stderr.
	report  func([]sdk.Device) error
	metrics func(context.Context, []sdk.Sample) error
	logf    func(format string, args ...any)
	// do is the HTTP of the client: nil, sdk.HTTP.
	do doFunc
	// every is the time between reads: interval unless a test sets it.
	every time.Duration
	// gap is the client's least time between requests: callGap if zero.
	gap time.Duration

	mu sync.Mutex
	// stop ends the reads of the settings before.
	stop func()
	// gen counts the configures, so a read of old settings reports nothing.
	gen     int
	state   string
	err     string
	readAt  time.Time
	url     string
	listing Listing
	devices []sdk.Device
}

func newBeszel() *beszel {
	return &beszel{every: interval, state: stateConnecting}
}

// fail records settings the reads cannot start with.
func (b *beszel) fail(err error) {
	b.mu.Lock()
	stop := b.stop
	b.stop = nil
	b.gen++
	b.state, b.err = stateUnavailable, err.Error()
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// start reads with c now and then every b.every, until the next configure.
func (b *beszel) start(c *Client) {
	if b.gap > 0 {
		c.gap = b.gap
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.mu.Lock()
	// The reads before stop outside the lock: a read under way takes it.
	stop := b.stop
	b.gen++
	gen := b.gen
	b.stop = func() { cancel(); <-done }
	b.state, b.err, b.url = stateConnecting, "", c.URL()
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
	go func() {
		defer close(done)
		t := time.NewTicker(b.every)
		defer t.Stop()
		for {
			b.read(ctx, gen, c)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// read reads the systems once and reports them; a failed read keeps the
// devices of the last one and says why.
func (b *beszel) read(ctx context.Context, gen int, c *Client) {
	start := time.Now()
	l, err := c.Systems(ctx)
	if ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	if gen != b.gen {
		b.mu.Unlock()
		return
	}
	if err != nil {
		b.state, b.err = stateUnavailable, err.Error()
		b.mu.Unlock()
		b.logf("beszel read failed: %v", err)
		return
	}
	devs := devicesOf(l.Systems)
	b.state, b.err, b.readAt, b.listing, b.devices = stateOK, "", time.Now().UTC(), l, devs
	b.mu.Unlock()
	if err := b.report(devs); err != nil {
		b.logf("beszel: report devices: %v", err)
	}
	if s := samplesOf(l.Systems); len(s) > 0 {
		if err := b.metrics(ctx, s); err != nil {
			b.logf("beszel: push metrics: %v", err)
		}
	}
	b.logf("beszel read: %d systems in %v", len(l.Systems), time.Since(start).Round(time.Millisecond))
}

// discover answers the hub's discover: the devices of the last read.
func (b *beszel) discover(context.Context) ([]sdk.Device, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]sdk.Device(nil), b.devices...), nil
}

// handle runs the plugin's one command, status: how the reads go. It is
// the stats on the plugin's page, and what a runbook's plugin_check reads.
func (b *beszel) handle(_ context.Context, c sdk.Command) (sdk.Result, error) {
	if c.Name != "status" {
		return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	up, down := 0, 0
	for _, s := range b.listing.Systems {
		switch s.Status {
		case StatusUp:
			up++
		case StatusDown:
			down++
		}
	}
	data := map[string]any{
		"state": b.state, "url": b.url, "systems": len(b.listing.Systems), "total": b.listing.Total,
		"up": up, "down": down,
	}
	if b.err != "" {
		data["error"] = b.err
	}
	if !b.readAt.IsZero() {
		data["read_at"] = b.readAt.Format(time.RFC3339)
	}
	reads := map[string]any{"label": "Reads", "value": b.state, "format": "status"}
	stats := []map[string]any{
		reads,
		{"label": "Systems", "value": len(b.listing.Systems), "format": "number"},
		{"label": "Up", "value": up, "format": "number"},
		{"label": "Down", "value": down, "format": "number", "status": map[bool]string{true: "error", false: "ok"}[down > 0]},
	}
	if !b.readAt.IsZero() {
		stats = append(stats, map[string]any{"label": "Last read", "value": b.readAt.Format(time.RFC3339), "format": "time"})
	}
	if n := b.listing.Total - len(b.listing.Systems); n > 0 {
		stats = append(stats, map[string]any{"label": "Not shown", "value": n, "format": "number", "status": "warn"})
	}
	data["stats"] = stats
	out := fmt.Sprintf("%d systems, %d up, %d down", len(b.listing.Systems), up, down)
	switch b.state {
	case stateConnecting:
		out = "reading Beszel for the first time"
	case stateUnavailable:
		out = "cannot read Beszel: " + b.err
	}
	return sdk.Result{Output: out, Data: data}, nil
}

// idRE is what a device id looks like to the hub.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// devicesOf is the systems as the plugin's devices: one each, its status,
// use, uptime and agent version as entities, with the keys the hub links
// it to a Hearth device by. A system whose id the hub would refuse is left
// out.
func devicesOf(systems []System) []sdk.Device {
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
		d := sdk.Device{ID: s.ID, Name: name, Kind: "server", Entities: ents}
		if links := linksOf(s); len(links) > 0 {
			d.Links = links
		}
		devs = append(devs, d)
	}
	return devs
}

// samplesOf is the CPU, memory and disk use of the systems that are up, as
// the hub's metrics of the same names (percent).
func samplesOf(systems []System) []sdk.Sample {
	var out []sdk.Sample
	for _, s := range systems {
		if s.Status != StatusUp || !idRE.MatchString(s.ID) {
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
