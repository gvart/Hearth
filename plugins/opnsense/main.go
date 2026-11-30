// SPDX-License-Identifier: AGPL-3.0-only

// Command opnsense is the official OPNsense plugin of Hearth
// (docs/opnsense.md). Each instance is one firewall, read through its REST
// API with an API key and secret as HTTP basic auth, over https only:
//
//   - as a discovery source, the firewall's clients (DHCP leases of ISC
//     dhcpd, Kea and dnsmasq, and its ARP table) feed network discovery
//     (the hub's network.import);
//   - as an integration, one device per firewall, with its version,
//     firmware status, uptime, load, memory and client count as entities,
//     read again at each discover;
//   - commands: status, clients, interfaces and firewall (read), and
//     restart_unbound (dangerous: name resolution stops for a moment).
//
// It reaches only the URL an admin typed into the instance's settings; a
// fingerprint typed next to it pins the firewall's certificate, checked by
// the hub. It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm).
// Like every official plugin, it imports only pkg/sdk and the standard
// library.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

// Firewall states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

const (
	// discoverStartBy is how long into a discover a firewall's read may
	// still start. A read stops making calls once it is over, so a discover
	// ends within it and one call (the hub's 10 s http timeout): about 20 s,
	// under the 30 s the hub waits, however many firewalls stall.
	discoverStartBy = 10 * time.Second
	// hostsFresh is how old the last read may be for a hosts answer to use
	// it; an older one is read again, within hostsBudget.
	hostsFresh  = 2 * time.Minute
	hostsBudget = 15 * time.Second
	// maxAnswerData bounds a hosts answer or a view's data, under the 256
	// KiB the hub takes as a request's result.
	maxAnswerData = 240 << 10
)

func main() {
	opn := newPlugin(sdk.HTTP)
	if err := opn.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// opnsense is the plugin: its instances, by ID.
type opnsense struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer
	// startBy is discoverStartBy; tests shorten it.
	startBy time.Duration
	now     func() time.Time

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured firewall.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c   *client
	err error
	// host is its URL's host:port, hostname the name or address alone.
	host, hostname string

	mu     sync.Mutex
	state  string
	reason string
	last   reading
	readAt time.Time
	// failedRead says the last read tried failed: it goes last.
	failedRead bool
}

func newPlugin(do doer) *opnsense {
	o := &opnsense{do: do, pace: &pacer{gap: callGap}, startBy: discoverStartBy, now: time.Now, instances: map[string]*instance{}}
	o.p = &sdk.Plugin{
		Name: "opnsense", Version: version,
		Configure: o.configure, Discover: o.discover, Handle: o.handle, HandleHosts: o.hosts,
	}
	return o
}

// configure takes an instance's settings: the firewall's URL, its API key
// and secret both secrets. The fingerprint is the hub's to check.
func (o *opnsense) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL string `json:"url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID, state: stateConnecting}
	c, err := newClient(set.URL, in.Secrets["key"], in.Secrets["secret"], o.do, o.pace)
	if err != nil {
		inst.err, inst.state, inst.reason = err, stateUnavailable, err.Error()
	} else {
		u, _ := url.Parse(c.base)
		inst.c, inst.host, inst.hostname = c, u.Host, u.Hostname()
	}
	o.mu.Lock()
	o.instances[in.ID] = inst
	o.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (o *opnsense) sorted() []*instance {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]*instance, 0, len(o.instances))
	for _, in := range o.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names (a firewall's device ID is its instance's), or
// the only one.
func (o *opnsense) find(id, device string) (*instance, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(o.instances) == 1 {
		for k := range o.instances {
			id = k
		}
	}
	in := o.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the firewall: this plugin has several")
		}
		return nil, fmt.Errorf("no firewall %q", id)
	}
	return in, nil
}

// refresh reads the firewall again. What was read before may no longer be
// true when a read fails: none of it is kept.
func (o *opnsense) refresh(ctx context.Context, in *instance) error {
	if in.c == nil {
		return in.err
	}
	if ctx.Err() != nil {
		// Not tried: others took the time. It is not known to fail.
		err := errors.New("not read in time: other firewalls did not answer")
		in.mu.Lock()
		in.state, in.reason, in.last = stateUnavailable, err.Error(), reading{}
		in.mu.Unlock()
		return err
	}
	r, err := in.c.read(ctx)
	if err != nil && ctx.Err() != nil {
		err = errors.New("no answer in time")
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.failedRead = err != nil
	if err != nil {
		in.state, in.reason, in.last = stateUnavailable, err.Error(), reading{}
		return err
	}
	in.state, in.reason, in.last, in.readAt = stateConnected, "", r, o.now()
	return nil
}

// failed reports whether in's last read failed: it is read last.
func (in *instance) failed() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.failedRead
}

// discover reads every firewall and reports one device each. A firewall
// that cannot be read is reported offline, never as an error: one would end
// the plugin.
//
// Reads start only in its first startBy, and those whose last read failed
// go last, so that a firewall that does not answer holds up no other once
// known; one not read in time says so until the next discover.
func (o *opnsense) discover(ctx context.Context) ([]sdk.Device, error) {
	start, cancel := context.WithTimeout(ctx, o.startBy)
	defer cancel()
	list := o.sorted()
	failed := map[*instance]bool{}
	for _, in := range list {
		failed[in] = in.failed()
	}
	slices.SortStableFunc(list, func(a, b *instance) int {
		return cmp.Compare(boolInt(failed[a]), boolInt(failed[b]))
	})
	for _, in := range list {
		_ = o.refresh(start, in) // its error is its device's
	}
	return o.devices(), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// devices are the firewalls as last read.
func (o *opnsense) devices() []sdk.Device {
	list := o.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		devs = append(devs, in.device())
	}
	return devs
}

// device is in as a device: its entities are what it read last, or only
// its status and why it is offline.
func (in *instance) device() sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	name := in.last.system.Hostname
	if name == "" {
		name = "OPNsense"
		if in.host != "" {
			name += " " + in.host
		}
	}
	d := sdk.Device{ID: in.id, Instance: in.id, Name: name, Kind: "firewall", Links: links(in.hostname)}
	var status, errText, ver, firmware, uptime, load, memory, clients, missing any
	switch in.state {
	case stateConnected:
		s := in.last.system
		status, ver, firmware = "online", productVersion(s), firmwareLine(in.last.firmware)
		uptime, load, memory, clients = nilIfEmpty(s.Uptime), load1(s.Load), memUsed(s), len(in.last.clients)
		if firmware == "" {
			firmware = nil
		}
		if len(in.last.missing) > 0 {
			missing = strings.Join(in.last.missing, "; ")
		}
	case stateUnavailable:
		status, errText = "offline", in.reason
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "version", Name: "Version", Kind: "text", State: ver},
		{ID: "firmware", Name: "Firmware", Kind: "text", State: firmware},
		{ID: "uptime", Name: "Uptime", Kind: "text", State: uptime},
		{ID: "load", Name: "Load (1 min)", Kind: "sensor", State: load},
		{ID: "memory", Name: "Memory used", Kind: "sensor", Unit: "%", State: memory},
		{ID: "clients", Name: "Clients", Kind: "sensor", State: clients},
		{ID: "missing", Name: "Not read", Kind: "text", State: missing},
		{ID: "error", Name: "Error", Kind: "text", State: errText},
	}
	return d
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// productVersion is the product version the dashboard shows first, such as
// "OPNsense 25.7.4-amd64"; nil if it said none.
func productVersion(s System) any {
	if len(s.Versions) == 0 || s.Versions[0] == "" {
		return nil
	}
	return s.Versions[0]
}

// load1 is the 1 minute load average of "0.24, 0.31, 0.29"; nil if it does
// not read.
func load1(load string) any {
	first, _, _ := strings.Cut(load, ",")
	f, err := strconv.ParseFloat(strings.TrimSpace(first), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	return f
}

// memUsed is the share of the firewall's memory in use, in percent,
// rounded to one decimal; nil if it said no total.
func memUsed(s System) any {
	if s.MemTotal <= 0 {
		return nil
	}
	used := float64(min(s.MemUsed, s.MemTotal)) / float64(s.MemTotal) * 100
	return math.Round(used*10) / 10
}

// firmwareLine is the firmware's version and what the firewall's last
// update check found: Hearth never starts one.
func firmwareLine(f Firmware) string {
	if f.Version == "" {
		return ""
	}
	v := cmp.Or(f.Product, "OPNsense") + " " + f.Version
	switch f.Status {
	case "update", "upgrade":
		if f.Latest != "" && f.Latest != f.Version {
			return v + " · " + f.Latest + " available"
		}
		return v + " · updates available"
	case "error":
		return v + " · update check failed"
	}
	return v
}

// updateValue is what the update tile shows: the version available, or
// that the check failed; "" when the firmware is current.
func updateValue(f Firmware) string {
	switch f.Status {
	case "update", "upgrade":
		if f.Latest != "" && f.Latest != f.Version {
			return f.Latest
		}
		return "available"
	case "error":
		return "check failed"
	}
	return ""
}

// uptimeSeconds reads the firewall's uptime, "12 days, 03:04:05",
// "1 day, 00:10:00" or "03:04:05", as seconds.
func uptimeSeconds(s string) (int64, bool) {
	var days int64
	clock := strings.TrimSpace(s)
	if before, after, ok := strings.Cut(clock, ","); ok {
		n, unit, _ := strings.Cut(strings.TrimSpace(before), " ")
		d, err := strconv.ParseInt(n, 10, 64)
		if err != nil || d < 0 || d > 1<<20 || (unit != "day" && unit != "days") {
			return 0, false
		}
		days, clock = d, strings.TrimSpace(after)
	}
	parts := strings.Split(clock, ":")
	if len(parts) != 3 {
		return 0, false
	}
	var secs int64
	for i, p := range parts {
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil || v < 0 || (i > 0 && v > 59) {
			return 0, false
		}
		secs = secs*60 + v
	}
	return days*86400 + secs, true
}

// links are the keys that link a firewall to the Hearth device it is: its
// URL's address, or its name.
func links(hostname string) map[string]string {
	if ip, err := netip.ParseAddr(hostname); err == nil {
		return map[string]string{"ip": ip.String()}
	}
	if hostname == "" {
		return nil
	}
	return map[string]string{"hostname": hostname}
}

// hosts answers the hub's network import: the firewall's clients that have
// an IPv4 address, from a read under hostsFresh old, or a new one. A
// lease's name is the one its client sent; a client in the ARP table was
// seen at the read. The NDP table's IPv6 addresses stay on the plugin's
// pages: discovery merges IPv4 only.
func (o *opnsense) hosts(ctx context.Context, id string) ([]sdk.NetworkHost, error) {
	in, err := o.find(id, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	in.mu.Lock()
	fresh := in.state == stateConnected && o.now().Sub(in.readAt) < hostsFresh
	in.mu.Unlock()
	if !fresh {
		rctx, cancel := context.WithTimeout(ctx, hostsBudget)
		err := o.refresh(rctx, in)
		cancel()
		if err != nil {
			return nil, err
		}
	}
	in.mu.Lock()
	clients, at := slices.Clone(in.last.clients), in.readAt
	in.mu.Unlock()
	out := []sdk.NetworkHost{}
	size := 0
	for _, c := range clients {
		if c.IP == "" {
			continue // a client known from the NDP table only has no IPv4 to merge
		}
		h := sdk.NetworkHost{MAC: c.MAC, IP: c.IP, Name: c.Hostname, Vendor: c.Vendor, Lease: c.Lease}
		if c.ARP {
			h.Seen = at.Unix()
		}
		b, _ := json.Marshal(h) // strings and numbers: it encodes
		if size += len(b) + 1; size > maxAnswerData {
			return nil, fmt.Errorf("the firewall's %d clients are more than one answer to the hub holds (%d KiB)", len(clients), maxAnswerData>>10)
		}
		out = append(out, h)
	}
	return out, nil
}

func (o *opnsense) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := o.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		err := o.refresh(ctx, in)
		_ = o.p.SetDevices(o.devices()) // before the hub greeted it: dropped
		return in.status(), err
	case "clients", "interfaces", "firewall":
		in.mu.Lock()
		read := in.state != stateConnecting
		in.mu.Unlock()
		if !read {
			if err := o.refresh(ctx, in); err != nil {
				return sdk.Result{}, err
			}
		}
		switch c.Name {
		case "clients":
			return in.clientRows(o.now()), nil
		case "interfaces":
			return in.interfaceRows(), nil
		}
		return in.card(), nil
	case "restart_unbound":
		in.mu.Lock()
		state, name := in.state, in.displayName()
		in.mu.Unlock()
		if state != stateConnected {
			return sdk.Result{}, fmt.Errorf("%s is unavailable: not restarting Unbound on it", name)
		}
		if err := in.c.restartUnbound(ctx); err != nil {
			var te *transportError
			if errors.As(err, &te) {
				// Whether the firewall restarted it is not known: it may
				// have, and not answered.
				return sdk.Result{Outcome: sdk.OutcomeUnknown}, fmt.Errorf("restart Unbound on %s: %w", name, err)
			}
			return sdk.Result{}, fmt.Errorf("restart Unbound on %s: %w", name, err)
		}
		_ = o.refresh(ctx, in) // its error is its device's
		_ = o.p.SetDevices(o.devices())
		return sdk.Result{Output: "Unbound restarted on " + name, Data: map[string]any{"firewall": name, "service": "unbound"}}, nil
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// displayName is the firewall's name: its hostname, or its URL's host. mu
// is held.
func (in *instance) displayName() string {
	if n := in.last.system.Hostname; n != "" {
		return n
	}
	return in.host
}

// status is the status command's answer: the firewall's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	stats := []map[string]any{{"label": "State", "value": in.state, "status": tone, "format": "status"}}
	data := map[string]any{"state": in.state, "firewall": in.displayName(), "missing": slices.Clone(in.last.missing)}
	out := in.displayName() + " is " + in.state
	if in.state == stateUnavailable {
		data["error"] = in.reason
		out = "cannot read " + in.host + ": " + in.reason
	}
	if in.state == stateConnected {
		s, fw := in.last.system, in.last.firmware
		stats = append(stats, map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"})
		// The tiles stay short: the version alone, and an update as a tile
		// of its own; the Firewalls table has the whole firmware line.
		if fw.Version != "" {
			stats = append(stats, map[string]any{"label": "Firmware", "value": fw.Version})
		}
		if update := updateValue(fw); update != "" {
			stats = append(stats, map[string]any{"label": "Update", "value": update, "status": "warn"})
		}
		uptime := map[string]any{"label": "Uptime", "value": s.Uptime}
		if secs, ok := uptimeSeconds(s.Uptime); ok {
			uptime["value"], uptime["format"] = secs, "duration"
		}
		stats = append(stats, uptime,
			map[string]any{"label": "Load (1 min)", "value": load1(s.Load), "format": "number"},
			map[string]any{"label": "Memory used", "value": memUsed(s), "format": "percent"},
		)
		if len(in.last.missing) > 0 {
			stats = append(stats, map[string]any{"label": "Not read", "value": len(in.last.missing), "format": "number", "status": "warn"})
		}
		data["system"] = s
		data["firmware"] = fw
		data["clients"] = len(in.last.clients)
		out = fmt.Sprintf("%s (%s): %d clients, up %s", in.displayName(), cmp.Or(firmwareLine(fw), strings.Join(s.Versions[:min(len(s.Versions), 1)], "")), len(in.last.clients), s.Uptime)
		if len(in.last.missing) > 0 {
			out += "; not read: " + strings.Join(in.last.missing, "; ")
		}
	}
	data["stats"] = stats
	return sdk.Result{Output: out, Data: data}
}

// rows returns rows cut to fit a view's data, and how many were left out.
func rows(all []map[string]any) ([]map[string]any, int) {
	size := 0
	for i, r := range all {
		b, _ := json.Marshal(r) // strings and numbers: it encodes
		if size += len(b) + 1; size > maxAnswerData-1024 {
			return all[:i], len(all) - i
		}
	}
	return all, 0
}

// clientRows is the clients command's answer: a row per client of the last
// read, its lease's time left counted at now.
func (in *instance) clientRows(now time.Time) sdk.Result {
	in.mu.Lock()
	clients := slices.Clone(in.last.clients)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(clients))
	for _, c := range clients {
		all = append(all, map[string]any{
			"id": c.MAC, "name": c.Hostname, "ip": c.IP, "ipv6": strings.Join(c.IPv6, ", "), "mac": c.MAC,
			"vendor": c.Vendor, "interface": c.Interface, "via": clientVia(c), "lease": leaseLeft(c, now.Unix()),
			"lease_source": c.LeaseSource, "lease_ends": c.LeaseEnds, "static": c.Static, "arp": c.ARP,
		})
	}
	shown, left := rows(all)
	out := fmt.Sprintf("%d clients", len(all))
	if left > 0 {
		out += fmt.Sprintf(" (%d not shown: more than a view holds)", left)
	}
	return sdk.Result{Output: out, Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

var leaseServer = map[string]string{leaseSourceISC: "ISC DHCP", leaseSourceKea: "Kea", leaseSourceDnsm: "Dnsmasq"}

// clientVia is how the firewall knows a client: from a DHCP lease, the ARP
// table, the NDP table, or several.
func clientVia(c Client) string {
	var via []string
	if c.Lease {
		via = append(via, cmp.Or(leaseServer[c.LeaseSource], "DHCP")+" lease")
	}
	if c.ARP {
		via = append(via, "ARP")
	}
	if len(c.IPv6) > 0 {
		via = append(via, "NDP")
	}
	return strings.Join(via, " · ")
}

// leaseLeft is what a client's lease has left at nowSec (Unix seconds).
func leaseLeft(c Client, nowSec int64) string {
	switch {
	case !c.Lease:
		return ""
	case c.Static:
		return "Static"
	case c.LeaseEnds <= 0:
		return "Active"
	}
	s := c.LeaseEnds - nowSec
	switch {
	case s <= 0:
		return "Ended"
	case s < 3600:
		return fmt.Sprintf("%d min", max(1, (s+30)/60))
	case s < 2*86400:
		return fmt.Sprintf("%d h", (s+1800)/3600)
	}
	return fmt.Sprintf("%d d", (s+43200)/86400)
}

// interfaceRows is the interfaces command's answer: a row per assigned
// interface of the last read.
func (in *instance) interfaceRows() sdk.Result {
	in.mu.Lock()
	ifs := slices.Clone(in.last.interfaces)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(ifs))
	for _, i := range ifs {
		all = append(all, map[string]any{
			"id": i.Name, "name": cmp.Or(i.Description, i.Name), "key": i.Name, "device": i.Device,
			"rx_bytes": i.RxBytes, "tx_bytes": i.TxBytes, "rx_packets": i.RxPackets, "tx_packets": i.TxPackets,
			"errors": i.RxErrors + i.TxErrors,
		})
	}
	shown, left := rows(all)
	return sdk.Result{Output: fmt.Sprintf("%d interfaces", len(all)), Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// card is the firewall command's answer: the firewall as a card's fields.
func (in *instance) card() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	s := in.last.system
	status := map[string]string{stateConnected: "online", stateUnavailable: "offline"}[in.state]
	fields := []map[string]any{{"label": "Status", "value": status, "format": "status"}}
	if in.state == stateUnavailable {
		fields = append(fields, map[string]any{"label": "Error", "value": in.reason})
	} else {
		fields = append(fields,
			map[string]any{"label": "Hostname", "value": s.Hostname},
			map[string]any{"label": "Version", "value": productVersion(s)},
			map[string]any{"label": "Firmware", "value": firmwareLine(in.last.firmware)},
			map[string]any{"label": "Uptime", "value": s.Uptime},
			map[string]any{"label": "Load", "value": s.Load},
			map[string]any{"label": "Memory used", "value": memUsed(s), "format": "percent"},
			map[string]any{"label": "Memory", "value": s.MemTotal, "format": "bytes"},
			map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"},
		)
		if len(in.last.missing) > 0 {
			fields = append(fields, map[string]any{"label": "Not read", "value": strings.Join(in.last.missing, "; ")})
		}
	}
	fields = append(fields, map[string]any{"label": "URL", "value": in.c.base})
	return sdk.Result{Output: in.displayName() + " is " + in.state, Data: map[string]any{"fields": fields}}
}
