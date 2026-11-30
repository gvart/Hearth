// SPDX-License-Identifier: AGPL-3.0-only

// Command unifi is the official UniFi plugin of Hearth (docs/unifi.md).
// Each instance is one site of a UniFi Network controller, read through the
// Network application's API: a UniFi OS console (under /proxy/network, with
// an API key or a local login, its TOKEN cookie and CSRF token) or a
// self-hosted controller (a local login, its unifises cookie), over https
// only:
//
//   - as a discovery source, the site's connected clients feed network
//     discovery (the hub's network.import);
//   - as an integration, one device per controller, with its devices,
//     clients and WAN health as entities, read again at each discover;
//   - commands: status, network_devices, clients, health and controller
//     (read), and restart_ap (dangerous: the access point's Wi-Fi clients
//     drop off for a minute or two).
//
// It reaches only the URL an admin typed into the instance's settings; a
// fingerprint typed next to it pins the controller's certificate, checked
// by the hub. The session it logs in to stays in its memory. It is built by
// `task plugins:build` (GOOS=wasip1 GOARCH=wasm). Like every official
// plugin, it imports only pkg/sdk and the standard library.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// Controller states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

const (
	// discoverStartBy is how long into a discover a controller's read may
	// still start. A read stops making calls once it is over, so a discover
	// ends within it and one call (the hub's 10 s http timeout): about 20 s,
	// under the 30 s the hub waits, however many controllers stall.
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
	u := newPlugin(sdk.HTTP)
	if err := u.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// unifi is the plugin: its instances, by ID.
type unifi struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer
	// startBy is discoverStartBy; tests shorten it.
	startBy time.Duration
	now     func() time.Time

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured controller site.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c   *client
	err error
	// hostname is its URL's name or address alone.
	hostname string

	mu     sync.Mutex
	state  string
	reason string
	last   reading
	readAt time.Time
	// failedRead says the last read tried failed: it goes last.
	failedRead bool
}

func newPlugin(do doer) *unifi {
	u := &unifi{do: do, pace: &pacer{gap: callGap}, startBy: discoverStartBy, now: time.Now, instances: map[string]*instance{}}
	u.p = &sdk.Plugin{
		Name: "unifi", Version: version,
		Configure: u.configure, Discover: u.discover, Handle: u.handle, HandleHosts: u.hosts,
	}
	return u
}

// configure takes an instance's settings: the controller's URL, kind and
// site, and the API key or the username and password (the key and the
// password are secrets). The fingerprint is the hub's to check.
func (u *unifi) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL      string `json:"url"`
		Kind     string `json:"kind"`
		Site     string `json:"site"`
		Username string `json:"username"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID, state: stateConnecting}
	cn, err := newConn(set.URL, set.Kind, set.Site, in.Secrets["api_key"], set.Username, in.Secrets["password"])
	if err != nil {
		inst.err, inst.state, inst.reason = err, stateUnavailable, err.Error()
	} else {
		inst.c = newClient(cn, u.do, u.pace)
		uu, _ := url.Parse(cn.root)
		inst.hostname = uu.Hostname()
	}
	u.mu.Lock()
	u.instances[in.ID] = inst
	u.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (u *unifi) sorted() []*instance {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]*instance, 0, len(u.instances))
	for _, in := range u.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names (a controller's device ID is its instance's),
// or the only one.
func (u *unifi) find(id, device string) (*instance, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(u.instances) == 1 {
		for k := range u.instances {
			id = k
		}
	}
	in := u.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the controller: this plugin has several")
		}
		return nil, fmt.Errorf("no controller %q", id)
	}
	return in, nil
}

// refresh reads the controller again. What was read before may no longer
// be true when a read fails: none of it is kept.
func (u *unifi) refresh(ctx context.Context, in *instance) error {
	if in.c == nil {
		return in.err
	}
	if ctx.Err() != nil {
		// Not tried: others took the time. It is not known to fail.
		err := errors.New("not read in time: other controllers did not answer")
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
	in.state, in.reason, in.last, in.readAt = stateConnected, "", r, u.now()
	return nil
}

// failed reports whether in's last read failed: it is read last.
func (in *instance) failed() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.failedRead
}

// discover reads every controller and reports one device each. A
// controller that cannot be read is reported offline, never as an error:
// one would end the plugin.
//
// Reads start only in its first startBy, and those whose last read failed
// go last, so that a controller that does not answer holds up no other
// once known; one not read in time says so until the next discover.
func (u *unifi) discover(ctx context.Context) ([]sdk.Device, error) {
	start, cancel := context.WithTimeout(ctx, u.startBy)
	defer cancel()
	list := u.sorted()
	failed := map[*instance]bool{}
	for _, in := range list {
		failed[in] = in.failed()
	}
	slices.SortStableFunc(list, func(a, b *instance) int {
		return cmp.Compare(boolInt(failed[a]), boolInt(failed[b]))
	})
	for _, in := range list {
		_ = u.refresh(start, in) // its error is its device's
	}
	return u.devices(), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// devices are the controllers as last read.
func (u *unifi) devices() []sdk.Device {
	list := u.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		devs = append(devs, in.device())
	}
	return devs
}

// displayName is the controller's name: UniFi and its URL's host, with the
// site when it is not the default one. mu is held or not needed.
func (in *instance) displayName() string {
	name := "UniFi"
	if in.hostname != "" {
		name += " " + in.hostname
	}
	if in.c != nil && in.c.site != defaultSite {
		name += " (" + in.c.site + ")"
	}
	return name
}

// health is the subsystem sub of the last read. mu is held.
func (in *instance) health(sub string) Health {
	for _, h := range in.last.health {
		if h.Subsystem == sub {
			return h
		}
	}
	return Health{}
}

// aps counts the access points of the last read, and its devices not
// connected. mu is held.
func (in *instance) aps() (aps, offline int) {
	for _, d := range in.last.devices {
		if d.Kind == deviceAccessPoint {
			aps++
		}
		if d.State != "connected" {
			offline++
		}
	}
	return aps, offline
}

// device is in as a device: its entities are what it read last, or only
// its status and why it is offline.
func (in *instance) device() sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	d := sdk.Device{ID: in.id, Instance: in.id, Name: in.displayName(), Kind: "controller", Links: links(in.hostname)}
	var status, errText, devices, aps, offline, clients, wan, wanIP, isp, latency, missing any
	switch in.state {
	case stateConnected:
		status, devices, clients = "online", len(in.last.devices), len(in.last.clients)
		a, o := in.aps()
		aps, offline = a, o
		w, www := in.health("wan"), in.health("www")
		wan, wanIP, isp = nilIfEmpty(w.Status), nilIfEmpty(w.WANIP), nilIfEmpty(w.ISP)
		if www.LatencyMS > 0 {
			latency = www.LatencyMS
		}
		if len(in.last.missing) > 0 {
			missing = strings.Join(in.last.missing, "; ")
		}
	case stateUnavailable:
		status, errText = "offline", in.reason
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "devices", Name: "Devices", Kind: "sensor", State: devices},
		{ID: "access_points", Name: "Access points", Kind: "sensor", State: aps},
		{ID: "devices_offline", Name: "Devices not connected", Kind: "sensor", State: offline},
		{ID: "clients", Name: "Clients", Kind: "sensor", State: clients},
		{ID: "wan", Name: "WAN", Kind: "text", State: wan},
		{ID: "wan_ip", Name: "WAN address", Kind: "text", State: wanIP},
		{ID: "isp", Name: "ISP", Kind: "text", State: isp},
		{ID: "latency", Name: "Internet latency", Kind: "sensor", Unit: "ms", State: latency},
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

// links are the keys that link a controller to the Hearth device it is:
// its URL's address, or its name.
func links(hostname string) map[string]string {
	if ip, err := netip.ParseAddr(hostname); err == nil {
		return map[string]string{"ip": ip.String()}
	}
	if hostname == "" {
		return nil
	}
	return map[string]string{"hostname": hostname}
}

// hosts answers the hub's network import: the site's connected clients
// that have an IPv4 address, from a read under hostsFresh old, or a new
// one. Each was seen when the controller last heard of it; its name is the
// alias set in UniFi or the one it sent.
func (u *unifi) hosts(ctx context.Context, id string) ([]sdk.NetworkHost, error) {
	in, err := u.find(id, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	in.mu.Lock()
	fresh := in.state == stateConnected && u.now().Sub(in.readAt) < hostsFresh
	in.mu.Unlock()
	if !fresh {
		rctx, cancel := context.WithTimeout(ctx, hostsBudget)
		err := u.refresh(rctx, in)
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
			continue // no address to merge
		}
		h := sdk.NetworkHost{MAC: c.MAC, IP: c.IP, Name: c.Hostname, Vendor: c.Vendor, Seen: c.LastSeen}
		if h.Seen == 0 {
			h.Seen = at.Unix()
		}
		b, _ := json.Marshal(h) // strings and numbers: it encodes
		if size += len(b) + 1; size > maxAnswerData {
			return nil, fmt.Errorf("the site's %d clients are more than one answer to the hub holds (%d KiB)", len(clients), maxAnswerData>>10)
		}
		out = append(out, h)
	}
	return out, nil
}

func (u *unifi) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := u.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		err := u.refresh(ctx, in)
		_ = u.p.SetDevices(u.devices()) // before the hub greeted it: dropped
		return in.status(), err
	case "network_devices", "clients", "health", "controller":
		in.mu.Lock()
		read := in.state != stateConnecting
		in.mu.Unlock()
		if !read {
			if err := u.refresh(ctx, in); err != nil {
				return sdk.Result{}, err
			}
		}
		switch c.Name {
		case "network_devices":
			return in.deviceRows(), nil
		case "clients":
			return in.clientRows(), nil
		case "health":
			return in.healthRows(), nil
		}
		return in.card(), nil
	case "restart_ap":
		return u.restartAP(ctx, in, c.Args)
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// restartAP restarts the access point the args name. Only an access point
// the last read of a controller that is read listed can be restarted,
// never a gateway or a switch.
func (u *unifi) restartAP(ctx context.Context, in *instance, args json.RawMessage) (sdk.Result, error) {
	var a struct {
		MAC string `json:"mac"`
	}
	if len(args) > 0 && json.Unmarshal(args, &a) != nil {
		return sdk.Result{}, errors.New("restart_ap takes {\"mac\": \"aa:bb:cc:dd:ee:ff\"}")
	}
	mac, ok := hostMAC(a.MAC)
	if !ok {
		return sdk.Result{}, errors.New("restart_ap takes the access point's MAC, as aa:bb:cc:dd:ee:ff")
	}
	in.mu.Lock()
	state, name := in.state, in.displayName()
	var ap *Device
	for i, d := range in.last.devices {
		if d.MAC == mac {
			ap = &in.last.devices[i]
		}
	}
	var dev Device
	if ap != nil {
		dev = *ap
	}
	in.mu.Unlock()
	switch {
	case state != stateConnected:
		return sdk.Result{}, fmt.Errorf("%s is unavailable: not restarting anything on it", name)
	case ap == nil:
		return sdk.Result{}, fmt.Errorf("no access point %s on %s", mac, name)
	case dev.Kind != deviceAccessPoint:
		return sdk.Result{}, fmt.Errorf("%s is a %s, not an access point: Hearth restarts access points only", dev.Name, strings.ReplaceAll(dev.Kind, "_", " "))
	}
	if err := in.c.restartAP(ctx, mac); err != nil {
		var te *transportError
		if errors.As(err, &te) {
			// Whether the controller sent the restart is not known: it may
			// have, and not answered.
			return sdk.Result{Outcome: sdk.OutcomeUnknown}, fmt.Errorf("restart %s: %w", dev.Name, err)
		}
		return sdk.Result{}, fmt.Errorf("restart %s: %w", dev.Name, err)
	}
	_ = u.refresh(ctx, in) // its error is its device's
	_ = u.p.SetDevices(u.devices())
	return sdk.Result{
		Output: dev.Name + " is restarting: its clients reconnect in a minute or two",
		Data:   map[string]any{"controller": name, "access_point": dev.Name, "mac": mac, "model": dev.Model},
	}, nil
}

// status is the status command's answer: the controller's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	stats := []map[string]any{{"label": "State", "value": in.state, "status": tone, "format": "status"}}
	data := map[string]any{"state": in.state, "controller": in.displayName(), "site": in.c.site, "missing": slices.Clone(in.last.missing)}
	out := in.displayName() + " is " + in.state
	if in.state == stateUnavailable {
		data["error"] = in.reason
		out = "cannot read " + in.c.host + ": " + in.reason
	}
	if in.state == stateConnected {
		aps, offline := in.aps()
		devStat := map[string]any{"label": "Devices", "value": len(in.last.devices), "format": "number"}
		if offline > 0 {
			devStat["status"] = "warn"
		}
		stats = append(stats, devStat,
			map[string]any{"label": "Access points", "value": aps, "format": "number"},
			map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"},
		)
		if w := in.health("wan"); w.Status != "" {
			stat := map[string]any{"label": "WAN", "value": cmp.Or(w.WANIP, w.Status), "status": healthTone(w.Status)}
			stats = append(stats, stat)
		}
		if www := in.health("www"); www.LatencyMS > 0 {
			stats = append(stats, map[string]any{"label": "Internet latency", "value": fmt.Sprintf("%d ms", www.LatencyMS)})
		}
		if len(in.last.missing) > 0 {
			stats = append(stats, map[string]any{"label": "Not read", "value": len(in.last.missing), "format": "number", "status": "warn"})
		}
		data["devices"] = len(in.last.devices)
		data["clients"] = len(in.last.clients)
		data["health"] = slices.Clone(in.last.health)
		out = fmt.Sprintf("%s: %d devices (%d not connected), %d clients", in.displayName(), len(in.last.devices), offline, len(in.last.clients))
		if len(in.last.missing) > 0 {
			out += "; not read: " + strings.Join(in.last.missing, "; ")
		}
	}
	data["stats"] = stats
	return sdk.Result{Output: out, Data: data}
}

// healthTone is how a subsystem's status shows.
func healthTone(status string) string {
	switch status {
	case "ok":
		return "ok"
	case "warning":
		return "warn"
	case "error":
		return "error"
	}
	return "unknown"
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

func view(what string, all []map[string]any) sdk.Result {
	shown, left := rows(all)
	out := fmt.Sprintf("%d %s", len(all), what)
	if left > 0 {
		out += fmt.Sprintf(" (%d not shown: more than a view holds)", left)
	}
	return sdk.Result{Output: out, Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// kindNames are the device kinds as a table shows them.
var kindNames = map[string]string{
	deviceGateway: "Gateway", deviceSwitch: "Switch", deviceAccessPoint: "Access point", deviceOther: "Other",
}

// deviceRows is the network_devices command's answer: a row per device of
// the site, gateways first.
func (in *instance) deviceRows() sdk.Result {
	in.mu.Lock()
	devs := slices.Clone(in.last.devices)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(devs))
	for _, d := range devs {
		status := "online"
		if d.State != "connected" {
			status = "offline"
		}
		all = append(all, map[string]any{
			"id": d.MAC, "name": d.Name, "kind": kindNames[d.Kind], "model": d.Model, "type": d.Type, "ip": d.IP, "mac": d.MAC,
			"version": d.Version, "state": d.State, "status": status, "clients": d.Clients, "uptime": d.Uptime,
			"restartable": d.Kind == deviceAccessPoint,
		})
	}
	return view("devices", all)
}

// clientRows is the clients command's answer: a row per client of the last
// read.
func (in *instance) clientRows() sdk.Result {
	in.mu.Lock()
	clients := slices.Clone(in.last.clients)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(clients))
	for _, c := range clients {
		row := map[string]any{
			"id": c.MAC, "name": c.Hostname, "ip": c.IP, "mac": c.MAC, "vendor": c.Vendor, "wired": c.Wired,
			"link": clientLink(c), "uplink": c.Uplink, "uplink_mac": c.UplinkMAC, "ssid": c.SSID, "port": c.Port,
			"signal": nil, "last_seen": c.LastSeen,
		}
		if !c.Wired && c.Signal != 0 {
			row["signal"] = fmt.Sprintf("%d dBm", c.Signal)
		}
		all = append(all, row)
	}
	return view("clients", all)
}

// clientLink is where a client is connected: the AP and SSID, or the
// switch and port.
func clientLink(c Client) string {
	var at []string
	if c.Uplink != "" {
		at = append(at, c.Uplink)
	}
	kind := "Wi-Fi"
	if c.Wired {
		kind = "Wired"
		if c.Port > 0 {
			at = append(at, fmt.Sprintf("port %d", c.Port))
		}
	} else if c.SSID != "" {
		at = append(at, c.SSID)
	}
	return strings.Join(append([]string{kind}, at...), " · ")
}

// healthRows is the health command's answer: a row per subsystem.
func (in *instance) healthRows() sdk.Result {
	in.mu.Lock()
	health := slices.Clone(in.last.health)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(health))
	for _, h := range health {
		all = append(all, map[string]any{
			"id": h.Subsystem, "name": subsystemNames[h.Subsystem], "subsystem": h.Subsystem, "status": h.Status,
			"detail": healthDetail(h), "wan_ip": h.WANIP, "isp": h.ISP, "latency_ms": h.LatencyMS,
			"rx_rate": h.RxRate, "tx_rate": h.TxRate, "users": h.Users,
		})
		if all[len(all)-1]["name"] == "" {
			all[len(all)-1]["name"] = h.Subsystem
		}
	}
	return view("subsystems", all)
}

var subsystemNames = map[string]string{"wan": "WAN", "www": "Internet", "lan": "LAN", "wlan": "Wi-Fi", "vpn": "VPN"}

// healthDetail is one line on a subsystem's health, past its status.
func healthDetail(h Health) string {
	var parts []string
	if h.WANIP != "" {
		parts = append(parts, h.WANIP)
	}
	if h.ISP != "" {
		parts = append(parts, h.ISP)
	}
	if h.RxRate > 0 || h.TxRate > 0 {
		parts = append(parts, "↓ "+bitRate(h.RxRate)+" ↑ "+bitRate(h.TxRate))
	}
	if h.LatencyMS > 0 {
		parts = append(parts, fmt.Sprintf("%d ms", h.LatencyMS))
	}
	if h.Users > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", h.Users, map[bool]string{true: "client", false: "clients"}[h.Users == 1]))
	}
	return strings.Join(parts, " · ")
}

// bitRate is a bytes-per-second rate as bits per second, the way links are
// sold.
func bitRate(bytesPerSecond int64) string {
	bits := float64(bytesPerSecond) * 8
	switch {
	case bits >= 1e9:
		return fmt.Sprintf("%.1f Gbit/s", bits/1e9)
	case bits >= 1e6:
		return fmt.Sprintf("%.1f Mbit/s", bits/1e6)
	case bits >= 1e3:
		return fmt.Sprintf("%.0f kbit/s", bits/1e3)
	}
	return fmt.Sprintf("%.0f bit/s", bits)
}

// card is the controller command's answer: the controller as a card's
// fields.
func (in *instance) card() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	status := map[string]string{stateConnected: "online", stateUnavailable: "offline"}[in.state]
	fields := []map[string]any{{"label": "Status", "value": status, "format": "status"}}
	if in.state == stateUnavailable {
		fields = append(fields, map[string]any{"label": "Error", "value": in.reason})
	} else {
		aps, offline := in.aps()
		fields = append(fields,
			map[string]any{"label": "Devices", "value": len(in.last.devices), "format": "number"},
			map[string]any{"label": "Access points", "value": aps, "format": "number"},
			map[string]any{"label": "Not connected", "value": offline, "format": "number"},
			map[string]any{"label": "Clients", "value": len(in.last.clients), "format": "number"},
		)
		if w := in.health("wan"); w.Status != "" {
			fields = append(fields, map[string]any{"label": "WAN", "value": cmp.Or(healthDetail(w), w.Status)})
		}
		if len(in.last.missing) > 0 {
			fields = append(fields, map[string]any{"label": "Not read", "value": strings.Join(in.last.missing, "; ")})
		}
	}
	kind := map[string]string{kindUniFiOS: "UniFi OS console", kindClassic: "Self-hosted controller"}[in.c.kind]
	fields = append(fields,
		map[string]any{"label": "Controller", "value": kind},
		map[string]any{"label": "Site", "value": in.c.site},
		map[string]any{"label": "URL", "value": in.c.root},
	)
	return sdk.Result{Output: in.displayName() + " is " + in.state, Data: map[string]any{"fields": fields}}
}
