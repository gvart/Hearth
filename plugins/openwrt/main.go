// SPDX-License-Identifier: AGPL-3.0-only

// Command openwrt is the official OpenWrt plugin of Hearth (docs/openwrt.md).
// Each instance is one router, read through ubus over HTTP (uhttpd's /ubus
// JSON-RPC, with an rpcd session login):
//
//   - as a discovery source, the router's clients (DHCP leases and wireless
//     associations) feed network discovery (the hub's network.import);
//   - as an integration, one device per router, with its system info,
//     uptime, load, memory and client counts as entities, read again at
//     each discover;
//   - commands: status, clients, interfaces and router (read), and
//     restart_dnsmasq (dangerous: it stops the LAN's DNS and DHCP for a
//     moment).
//
// It reaches only the URL an admin typed into the instance's settings; a
// fingerprint typed next to it pins the router's certificate, checked by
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
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

// Router states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

const (
	// discoverStartBy is how long into a discover a router's read may
	// still start. A read stops making calls once it is over, so a
	// discover ends within it and one call (the hub's 10 s http timeout):
	// about 20 s, under the 30 s the hub waits, however many routers stall.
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
	ow := newPlugin(sdk.HTTP)
	if err := ow.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// openwrt is the plugin: its instances, by ID.
type openwrt struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer
	// startBy is discoverStartBy; tests shorten it.
	startBy time.Duration
	now     func() time.Time

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured router.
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

func newPlugin(do doer) *openwrt {
	ow := &openwrt{do: do, pace: &pacer{gap: callGap}, startBy: discoverStartBy, now: time.Now, instances: map[string]*instance{}}
	ow.p = &sdk.Plugin{
		Name: "openwrt", Version: version,
		Configure: ow.configure, Discover: ow.discover, Handle: ow.handle, HandleHosts: ow.hosts,
	}
	return ow
}

// configure takes an instance's settings: the router's URL and login, its
// password a secret. The fingerprint is the hub's to check.
func (ow *openwrt) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL      string `json:"url"`
		Username string `json:"username"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID, state: stateConnecting}
	c, err := newClient(set.URL, set.Username, in.Secrets["password"], ow.do, ow.pace)
	if err != nil {
		inst.err, inst.state, inst.reason = err, stateUnavailable, err.Error()
	} else {
		u, _ := url.Parse(c.base)
		inst.c, inst.host, inst.hostname = c, u.Host, u.Hostname()
	}
	ow.mu.Lock()
	ow.instances[in.ID] = inst
	ow.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (ow *openwrt) sorted() []*instance {
	ow.mu.Lock()
	defer ow.mu.Unlock()
	out := make([]*instance, 0, len(ow.instances))
	for _, in := range ow.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names (a router's device ID is its instance's), or
// the only one.
func (ow *openwrt) find(id, device string) (*instance, error) {
	ow.mu.Lock()
	defer ow.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(ow.instances) == 1 {
		for k := range ow.instances {
			id = k
		}
	}
	in := ow.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the router: this plugin has several")
		}
		return nil, fmt.Errorf("no router %q", id)
	}
	return in, nil
}

// refresh reads the router again. What was read before may no longer be
// true when a read fails: none of it is kept.
func (ow *openwrt) refresh(ctx context.Context, in *instance) error {
	if in.c == nil {
		return in.err
	}
	if ctx.Err() != nil {
		// Not tried: others took the time. It is not known to fail.
		err := errors.New("not read in time: other routers did not answer")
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
	in.state, in.reason, in.last, in.readAt = stateConnected, "", r, ow.now()
	return nil
}

// failed reports whether in's last read failed: it is read last.
func (in *instance) failed() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.failedRead
}

// discover reads every router and reports one device each. A router that
// cannot be read is reported offline, never as an error: one would end the
// plugin.
//
// Reads start only in its first startBy, and those whose last read failed
// go last, so that a router that does not answer holds up no other once
// known; one not read in time says so until the next discover.
func (ow *openwrt) discover(ctx context.Context) ([]sdk.Device, error) {
	start, cancel := context.WithTimeout(ctx, ow.startBy)
	defer cancel()
	list := ow.sorted()
	failed := map[*instance]bool{}
	for _, in := range list {
		failed[in] = in.failed()
	}
	slices.SortStableFunc(list, func(a, b *instance) int {
		return cmp.Compare(boolInt(failed[a]), boolInt(failed[b]))
	})
	for _, in := range list {
		_ = ow.refresh(start, in) // its error is its device's
	}
	return ow.devices(), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// devices are the routers as last read.
func (ow *openwrt) devices() []sdk.Device {
	list := ow.sorted()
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
		name = "OpenWrt"
		if in.host != "" {
			name += " " + in.host
		}
	}
	d := sdk.Device{ID: in.id, Instance: in.id, Name: name, Kind: "router", Links: links(in.hostname)}
	var status, errText, model, release, uptime, load, memory, clients, wireless, missing any
	switch in.state {
	case stateConnected:
		s := in.last.system
		status, model, release, uptime, load = "online", s.Model, s.Release, s.Uptime, s.Load[0]
		memory = memUsed(s)
		clients, wireless = len(in.last.clients), wirelessCount(in.last.clients)
		if len(in.last.missing) > 0 {
			missing = strings.Join(in.last.missing, "; ")
		}
	case stateUnavailable:
		status, errText = "offline", in.reason
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "model", Name: "Model", Kind: "text", State: model},
		{ID: "release", Name: "Release", Kind: "text", State: release},
		{ID: "uptime", Name: "Uptime", Kind: "sensor", Unit: "s", State: uptime},
		{ID: "load", Name: "Load (1 min)", Kind: "sensor", State: load},
		{ID: "memory", Name: "Memory used", Kind: "sensor", Unit: "%", State: memory},
		{ID: "clients", Name: "Clients", Kind: "sensor", State: clients},
		{ID: "wireless", Name: "Wi-Fi clients", Kind: "sensor", State: wireless},
		{ID: "missing", Name: "Not read", Kind: "text", State: missing},
		{ID: "error", Name: "Error", Kind: "text", State: errText},
	}
	return d
}

// memUsed is the share of the router's memory in use, in percent, rounded
// to one decimal; nil if it said no total.
func memUsed(s System) any {
	if s.MemTotal <= 0 {
		return nil
	}
	used := float64(s.MemTotal-min(s.MemAvailable, s.MemTotal)) / float64(s.MemTotal) * 100
	return math.Round(used*10) / 10
}

func wirelessCount(cs []Client) int {
	n := 0
	for _, c := range cs {
		if c.Wireless {
			n++
		}
	}
	return n
}

// links are the keys that link a router to the Hearth device it is: its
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

// hosts answers the hub's network import: the router's clients that have
// an address, from a read under hostsFresh old, or a new one. A lease's
// name is the one its client sent; a wireless client was seen when the
// radio last heard it.
func (ow *openwrt) hosts(ctx context.Context, id string) ([]sdk.NetworkHost, error) {
	in, err := ow.find(id, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	in.mu.Lock()
	fresh := in.state == stateConnected && ow.now().Sub(in.readAt) < hostsFresh
	in.mu.Unlock()
	if !fresh {
		rctx, cancel := context.WithTimeout(ctx, hostsBudget)
		err := ow.refresh(rctx, in)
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
			continue // a wireless client with no lease has no address to merge
		}
		h := sdk.NetworkHost{MAC: c.MAC, IP: c.IP, Name: c.Hostname, Lease: c.Lease}
		if c.Wireless {
			h.Seen = at.Add(-time.Duration(c.Inactive) * time.Millisecond).Unix()
		}
		b, _ := json.Marshal(h) // strings and numbers: it encodes
		if size += len(b) + 1; size > maxAnswerData {
			return nil, fmt.Errorf("the router's %d clients are more than one answer to the hub holds (%d KiB)", len(clients), maxAnswerData>>10)
		}
		out = append(out, h)
	}
	return out, nil
}

func (ow *openwrt) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := ow.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		err := ow.refresh(ctx, in)
		_ = ow.p.SetDevices(ow.devices()) // before the hub greeted it: dropped
		return in.status(), err
	case "clients", "interfaces", "router":
		in.mu.Lock()
		read := in.state != stateConnecting
		in.mu.Unlock()
		if !read {
			if err := ow.refresh(ctx, in); err != nil {
				return sdk.Result{}, err
			}
		}
		switch c.Name {
		case "clients":
			return in.clientRows(), nil
		case "interfaces":
			return in.interfaceRows(), nil
		}
		return in.card(), nil
	case "restart_dnsmasq":
		in.mu.Lock()
		state, name := in.state, in.displayName()
		in.mu.Unlock()
		if state != stateConnected {
			return sdk.Result{}, fmt.Errorf("%s is unavailable: not restarting dnsmasq on it", name)
		}
		if err := in.c.restartDNS(ctx); err != nil {
			if errors.Is(err, errDenied) || errors.Is(err, errMissing) || errors.Is(err, errBadLogin) {
				return sdk.Result{}, fmt.Errorf("restart dnsmasq on %s: %w", name, err)
			}
			// Whether the router restarted it is not known: it may have,
			// and not answered.
			return sdk.Result{Outcome: sdk.OutcomeUnknown}, fmt.Errorf("restart dnsmasq on %s: %w", name, err)
		}
		_ = ow.refresh(ctx, in) // its error is its device's
		_ = ow.p.SetDevices(ow.devices())
		return sdk.Result{Output: "dnsmasq restarted on " + name, Data: map[string]any{"router": name, "service": "dnsmasq"}}, nil
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// displayName is the router's name: its hostname, or its URL's host. mu
// is held.
func (in *instance) displayName() string {
	if n := in.last.system.Hostname; n != "" {
		return n
	}
	return in.host
}

// status is the status command's answer: the router's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	stats := []map[string]any{{"label": "State", "value": in.state, "status": tone, "format": "status"}}
	data := map[string]any{"state": in.state, "router": in.displayName(), "missing": slices.Clone(in.last.missing)}
	out := in.displayName() + " is " + in.state
	if in.state == stateUnavailable {
		data["error"] = in.reason
		out = "cannot read " + in.host + ": " + in.reason
	}
	if in.state == stateConnected {
		s := in.last.system
		stats = append(stats,
			map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"},
			map[string]any{"label": "Wi-Fi clients", "value": wirelessCount(in.last.clients), "format": "number"},
			map[string]any{"label": "Uptime", "value": s.Uptime, "format": "duration"},
			map[string]any{"label": "Load (1 min)", "value": s.Load[0], "format": "number"},
			map[string]any{"label": "Memory used", "value": memUsed(s), "format": "percent"},
		)
		if len(in.last.missing) > 0 {
			stats = append(stats, map[string]any{"label": "Not read", "value": len(in.last.missing), "format": "number", "status": "warn"})
		}
		data["system"] = s
		data["clients"] = len(in.last.clients)
		out = fmt.Sprintf("%s (%s): %d clients, up %s", in.displayName(), s.Release, len(in.last.clients), (time.Duration(s.Uptime) * time.Second).String())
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
// read.
func (in *instance) clientRows() sdk.Result {
	in.mu.Lock()
	clients := slices.Clone(in.last.clients)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(clients))
	for _, c := range clients {
		var signal any
		if c.Wireless && c.Signal != 0 {
			signal = c.Signal
		}
		all = append(all, map[string]any{
			"id": c.MAC, "name": c.Hostname, "ip": c.IP, "mac": c.MAC, "via": clientVia(c),
			"lease": leaseLeft(c), "lease_expires": c.LeaseExpires, "wireless": c.Wireless, "radio": c.Radio, "signal": signal,
		})
	}
	shown, left := rows(all)
	out := fmt.Sprintf("%d clients", len(all))
	if left > 0 {
		out += fmt.Sprintf(" (%d not shown: more than a view holds)", left)
	}
	return sdk.Result{Output: out, Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// clientVia is how the router knows a client: from a DHCP lease, a wireless
// association or both.
func clientVia(c Client) string {
	wifi := ""
	if c.Wireless {
		wifi = "Wi-Fi"
		if c.Radio != "" {
			wifi += " (" + c.Radio + ")"
		}
	}
	switch {
	case c.Lease && wifi != "":
		return "Lease · " + wifi
	case c.Lease:
		return "Lease"
	}
	return wifi
}

// leaseLeft is what a client's lease has left: Static for a static one.
func leaseLeft(c Client) string {
	switch {
	case !c.Lease:
		return ""
	case c.LeaseExpires <= 0:
		return "Static"
	case c.LeaseExpires < 3600:
		return fmt.Sprintf("%d min", max(1, (c.LeaseExpires+30)/60))
	}
	return fmt.Sprintf("%d h", (c.LeaseExpires+1800)/3600)
}

// interfaceRows is the interfaces command's answer: a row per network
// device of the last read, loopback left out.
func (in *instance) interfaceRows() sdk.Result {
	in.mu.Lock()
	ifs := slices.Clone(in.last.interfaces)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(ifs))
	for _, i := range ifs {
		up := "down"
		if i.Up {
			up = "up"
		}
		all = append(all, map[string]any{
			"id": i.Name, "name": i.Name, "type": i.Type, "up": up, "carrier": i.Carrier, "mac": i.MAC,
			"rx_bytes": i.RxBytes, "tx_bytes": i.TxBytes, "rx_packets": i.RxPackets, "tx_packets": i.TxPackets,
			"errors": i.RxErrors + i.TxErrors,
		})
	}
	shown, left := rows(all)
	return sdk.Result{Output: fmt.Sprintf("%d interfaces", len(all)), Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// card is the router command's answer: the router as a card's fields.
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
			map[string]any{"label": "Model", "value": s.Model},
			map[string]any{"label": "Release", "value": s.Release},
			map[string]any{"label": "Target", "value": s.Target},
			map[string]any{"label": "Kernel", "value": s.Kernel},
			map[string]any{"label": "Uptime", "value": s.Uptime, "format": "duration"},
			map[string]any{"label": "Load", "value": fmt.Sprintf("%.2f %.2f %.2f", s.Load[0], s.Load[1], s.Load[2])},
			map[string]any{"label": "Memory used", "value": memUsed(s), "format": "percent"},
			map[string]any{"label": "Memory", "value": s.MemTotal, "format": "bytes"},
			map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"},
			map[string]any{"label": "Wi-Fi clients", "value": wirelessCount(in.last.clients), "format": "number"},
		)
		if len(in.last.missing) > 0 {
			fields = append(fields, map[string]any{"label": "Not read", "value": strings.Join(in.last.missing, "; ")})
		}
	}
	fields = append(fields, map[string]any{"label": "URL", "value": in.c.base})
	return sdk.Result{Output: in.displayName() + " is " + in.state, Data: map[string]any{"fields": fields}}
}
