// SPDX-License-Identifier: AGPL-3.0-only

// Command proxmox is the official Proxmox VE plugin of Hearth
// (docs/proxmox.md). Each instance is one server or cluster, read through
// its API with an API token, over https only:
//
//   - as an integration, one device per Proxmox VE node, with its status,
//     CPU, memory, disk, uptime and guest count as entities, read again at
//     each discover;
//   - commands: status, guests, storage and node (read), start (safe), and
//     stop and reboot (dangerous), the three guest actions for the web UI
//     only, as the built-in integration's were.
//
// Every read is a single GET /cluster/resources, which still answers when
// a node of the cluster is down. A guest action reads the guest again just
// before it is sent, and refuses a VMID that now names another guest.
//
// It reaches only the URL an admin typed into the instance's settings; a
// fingerprint typed next to it pins the server's certificate, checked by
// the hub. It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm).
// Like every official plugin, it imports only pkg/sdk and the standard
// library.
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

// Server states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

// Guest actions, as the API paths name them.
const (
	actionStart  = "start"
	actionStop   = "stop"
	actionReboot = "reboot"
)

const (
	// discoverStartBy is how long into a discover a server's read may still
	// start. A read stops making calls once it is over, so a discover ends
	// within it and one call (the hub's 10 s http timeout): about 20 s,
	// under the 30 s the hub waits, however many servers stall.
	discoverStartBy = 10 * time.Second
	// viewFresh is how old the last read may be for a view to show it; an
	// older one is read again first, so an open page is as fresh as the
	// built-in integration's 15 s reads.
	viewFresh = 15 * time.Second
	// maxAnswerData bounds a view's data, under the 256 KiB the hub takes as
	// a request's result.
	maxAnswerData = 240 << 10
	// maxDevices is the most devices the hub takes from a plugin.
	maxDevices = 256
)

// idRE is what the hub takes as a device ID.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func main() {
	pve := newPlugin(sdk.HTTP)
	if err := pve.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// proxmox is the plugin: its instances, by ID.
type proxmox struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer
	// startBy is discoverStartBy; tests shorten it.
	startBy time.Duration
	now     func() time.Time

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured server.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c   *client
	err error

	mu     sync.Mutex
	state  string
	reason string
	last   reading
	readAt time.Time
	// known are the nodes of the last read that worked: shown offline while
	// the server cannot be read.
	known []Node
	// failedRead says the last read tried failed: it goes last.
	failedRead bool
}

func newPlugin(do doer) *proxmox {
	x := &proxmox{do: do, pace: &pacer{gap: callGap}, startBy: discoverStartBy, now: time.Now, instances: map[string]*instance{}}
	x.p = &sdk.Plugin{
		Name: "proxmox", Version: version,
		Configure: x.configure, Discover: x.discover, Handle: x.handle,
	}
	return x
}

// configure takes an instance's settings: the server's URL, and its API
// token, a secret. The fingerprint is the hub's to check.
func (x *proxmox) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL string `json:"url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID, state: stateConnecting}
	c, err := newClient(set.URL, in.Secrets["token"], x.do, x.pace)
	if err != nil {
		inst.err, inst.state, inst.reason = err, stateUnavailable, err.Error()
	} else {
		inst.c = c
	}
	x.mu.Lock()
	x.instances[in.ID] = inst
	x.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (x *proxmox) sorted() []*instance {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]*instance, 0, len(x.instances))
	for _, in := range x.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command is for: the one it names, or the only
// one.
func (x *proxmox) find(id string) (*instance, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if id == "" && len(x.instances) == 1 {
		for k := range x.instances {
			id = k
		}
	}
	in := x.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the server: this plugin has several")
		}
		return nil, fmt.Errorf("no server %q", id)
	}
	return in, nil
}

// refresh reads the server again. What was read before may no longer be
// true when a read fails: none of it is kept.
func (x *proxmox) refresh(ctx context.Context, in *instance) error {
	if in.c == nil {
		return in.err
	}
	if ctx.Err() != nil {
		// Not tried: others took the time. It is not known to fail.
		err := errors.New("not read in time: other servers did not answer")
		in.mu.Lock()
		in.state, in.reason, in.last = stateUnavailable, err.Error(), reading{}
		in.mu.Unlock()
		return err
	}
	res, err := in.c.resources(ctx)
	if err != nil && ctx.Err() != nil {
		err = errors.New("no answer in time")
	}
	var r reading
	if err == nil {
		r = convert(res)
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.failedRead = err != nil
	if err != nil {
		in.state, in.reason, in.last = stateUnavailable, err.Error(), reading{}
		return err
	}
	in.state, in.reason, in.last, in.readAt, in.known = stateConnected, "", r, x.now(), r.nodes
	return nil
}

// fresh reads the server again unless its last read is under viewFresh
// old.
func (x *proxmox) fresh(ctx context.Context, in *instance) error {
	in.mu.Lock()
	ok := in.state == stateConnected && x.now().Sub(in.readAt) < viewFresh
	in.mu.Unlock()
	if ok {
		return nil
	}
	return x.refresh(ctx, in)
}

// failed reports whether in's last read failed: it is read last.
func (in *instance) failed() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.failedRead
}

// discover reads every server and reports its nodes as devices. A server
// that cannot be read reports the nodes it last had offline, never an
// error: one would end the plugin.
//
// Reads start only in its first startBy, and those whose last read failed
// go last, so that a server that does not answer holds up no other once
// known; one not read in time says so until the next discover.
func (x *proxmox) discover(ctx context.Context) ([]sdk.Device, error) {
	start, cancel := context.WithTimeout(ctx, x.startBy)
	defer cancel()
	list := x.sorted()
	failed := map[*instance]bool{}
	for _, in := range list {
		failed[in] = in.failed()
	}
	slices.SortStableFunc(list, func(a, b *instance) int {
		return cmp.Compare(boolInt(failed[a]), boolInt(failed[b]))
	})
	for _, in := range list {
		_ = x.refresh(start, in) // its error is its devices'
	}
	return x.devices(), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// devices are the nodes of every server as last read, up to maxDevices.
func (x *proxmox) devices() []sdk.Device {
	devs := []sdk.Device{}
	for _, in := range x.sorted() {
		devs = append(devs, in.devices()...)
	}
	if len(devs) > maxDevices {
		devs = devs[:maxDevices]
	}
	return devs
}

// deviceID is the device ID of node on instance: instance.node, or a hash
// of the two when that is no device ID.
func deviceID(instance, node string) string {
	if id := instance + "." + node; idRE.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(instance + "/" + node))
	return "pve-" + hex.EncodeToString(sum[:12])
}

// devices are in's nodes as devices: as last read, or those it last had,
// offline, with why.
func (in *instance) devices() []sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	nodes := in.last.nodes
	online := in.state == stateConnected
	if !online {
		nodes = in.known
	}
	out := make([]sdk.Device, 0, len(nodes))
	for _, n := range nodes {
		d := sdk.Device{ID: deviceID(in.id, n.Name), Instance: in.id, Name: n.Name, Kind: "server"}
		if idRE.MatchString(n.Name) && !strings.Contains(n.Name, "_") {
			d.Links = map[string]string{"hostname": n.Name}
		}
		var status, cpu, mem, disk, uptime, guests, running, errText any
		if online {
			status = nodeStatus(n.Status)
			if n.Status == "online" {
				cpu, mem, disk = percent(n.CPU*100), share(n.Mem, n.MaxMem), share(n.Disk, n.MaxDisk)
				uptime = uptimeText(n.Uptime)
			}
			total, up := in.last.guestsOn(n.Name)
			guests, running = total, up
		} else {
			status, errText = "offline", in.reason
		}
		d.Entities = []sdk.Entity{
			{ID: "status", Name: "Status", Kind: "status", State: status},
			{ID: "cpu", Name: "CPU", Kind: "sensor", Unit: "%", State: cpu},
			{ID: "memory", Name: "Memory used", Kind: "sensor", Unit: "%", State: mem},
			{ID: "disk", Name: "Root disk used", Kind: "sensor", Unit: "%", State: disk},
			{ID: "uptime", Name: "Uptime", Kind: "text", State: uptime},
			{ID: "guests", Name: "Guests", Kind: "sensor", State: guests},
			{ID: "running", Name: "Guests running", Kind: "sensor", State: running},
			{ID: "error", Name: "Error", Kind: "text", State: errText},
		}
		out = append(out, d)
	}
	return out
}

// nodeStatus is a node's status as Hearth shows one: online, offline or
// unknown.
func nodeStatus(s string) string {
	if s == "online" || s == "offline" {
		return s
	}
	return "unknown"
}

// guestsOn counts the guests on node, and those running.
func (r reading) guestsOn(node string) (total, running int) {
	for _, g := range r.guests {
		if g.Node == node {
			total++
			if g.Status == "running" {
				running++
			}
		}
	}
	return total, running
}

// percent rounds a share in percent to one decimal; nil when it is none.
func percent(p float64) any {
	if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 {
		return nil
	}
	return math.Round(p*10) / 10
}

// share is used of total in percent, one decimal; nil with no total.
func share(used, total int64) any {
	if total <= 0 || used < 0 {
		return nil
	}
	return percent(float64(min(used, total)) / float64(total) * 100)
}

func (x *proxmox) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := x.find(c.Instance)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		err := x.refresh(ctx, in)
		_ = x.p.SetDevices(x.devices()) // before the hub greeted it: dropped
		return in.status(), err
	case "guests", "storage", "node":
		if err := x.fresh(ctx, in); err != nil {
			return sdk.Result{}, err
		}
		switch c.Name {
		case "guests":
			return in.guestRows(in.nodeOf(c.Device)), nil
		case "storage":
			return in.storageRows(in.nodeOf(c.Device)), nil
		}
		return in.nodeCard(c.Device)
	case actionStart, actionStop, actionReboot:
		res, err := x.act(ctx, in, c.Name, c.Args)
		if err == nil {
			_ = x.refresh(ctx, in) // its error is its devices'
			_ = x.p.SetDevices(x.devices())
		}
		return res, err
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// guestArgs are a guest action's arguments: the guest's VMID and, from the
// row the action was asked on, its kind and name, which the guest must
// still have when the action is sent.
type guestArgs struct {
	VMID int    `json:"vmid"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// act starts, stops or reboots a guest of in. Policy decided before the
// hub sent the command, maybe minutes ago for an approval: the guest is
// read from the server again right before the action, the node it is on
// now is used, and a VMID that now names another guest is refused with
// nothing sent.
func (x *proxmox) act(ctx context.Context, in *instance, action string, raw json.RawMessage) (sdk.Result, error) {
	var a guestArgs
	if len(raw) == 0 || json.Unmarshal(raw, &a) != nil || a.VMID < 1 {
		return sdk.Result{}, errors.New(`the arguments must be {"vmid": <the guest's VMID>}`)
	}
	if a.Kind != "" && a.Kind != kindVM && a.Kind != kindLXC {
		return sdk.Result{}, errors.New("kind must be qemu or lxc")
	}
	in.mu.Lock()
	cached, known := in.last.guest(a.VMID)
	in.mu.Unlock()
	want := Guest{VMID: a.VMID, Kind: a.Kind, Name: a.Name}
	if a.Kind == "" {
		if !known {
			return sdk.Result{}, fmt.Errorf("no guest %d on %s", a.VMID, in.id)
		}
		// Asked without the row: the guest as the last read saw it.
		want.Kind, want.Name = cached.Kind, cached.Name
	}
	target := fmt.Sprintf("%s/%s/%d", in.id, want.Kind, a.VMID)
	res, err := in.c.resources(ctx)
	if err != nil {
		return sdk.Result{}, fmt.Errorf("%s %s: cannot confirm the guest: %w", action, target, err)
	}
	now, ok := convert(res).guest(a.VMID)
	switch {
	case !ok:
		return sdk.Result{}, fmt.Errorf("%s %s: no guest %d on the server", action, target, a.VMID)
	case now.Kind != want.Kind || now.Name != want.Name:
		return sdk.Result{}, fmt.Errorf("%s %s: the guest changed since the action was asked: VMID %d is now %s %q",
			action, target, a.VMID, now.Kind, now.Name)
	case now.Node == "":
		return sdk.Result{}, fmt.Errorf("%s %s: the server names no node for it", action, target)
	}
	data := map[string]any{"server": in.id, "action": action, "vmid": now.VMID, "kind": now.Kind, "name": now.Name, "node": now.Node}
	if known && cached.Node != now.Node {
		// A migration: the result names the node actually used.
		data["moved_from"] = cached.Node
	}
	task, err := in.c.guestAction(ctx, now, action)
	if err != nil {
		var te *transportError
		if errors.As(err, &te) {
			// Whether the server queued it is not known: it may have, and
			// not answered.
			return sdk.Result{Outcome: sdk.OutcomeUnknown, Data: data}, fmt.Errorf("%s %s: %w", action, target, err)
		}
		return sdk.Result{}, fmt.Errorf("%s %s: %w", action, target, err)
	}
	data["task"] = task
	return sdk.Result{
		Output: fmt.Sprintf("Proxmox accepted the %s of %s (%s on %s)", action, target, cmp.Or(now.Name, "unnamed"), now.Node),
		Data:   data,
	}, nil
}

// nodeOf is the node of device id of in; "" for none.
func (in *instance) nodeOf(device string) string {
	if device == "" {
		return ""
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, n := range in.last.nodes {
		if deviceID(in.id, n.Name) == device {
			return n.Name
		}
	}
	// A device of no node: no rows rather than every node's.
	return "\x00"
}

// status is the status command's answer: the server's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	stats := []map[string]any{{"label": "State", "value": in.state, "status": tone, "format": "status"}}
	data := map[string]any{"state": in.state, "server": in.id, "url": strings.TrimSuffix(in.c.base, "/api2/json")}
	out := in.id + " is " + in.state
	if in.state == stateUnavailable {
		data["error"] = in.reason
		stats = append(stats, map[string]any{"label": "Error", "value": in.reason, "status": "error"})
		out = "cannot read " + in.c.host + ": " + in.reason
	}
	if in.state == stateConnected {
		r := in.last
		online, running := 0, 0
		for _, n := range r.nodes {
			if n.Status == "online" {
				online++
			}
		}
		vms, lxcs := 0, 0
		for _, g := range r.guests {
			if g.Status == "running" {
				running++
			}
			if g.Kind == kindVM {
				vms++
			} else {
				lxcs++
			}
		}
		stats = append(stats,
			map[string]any{"label": "Nodes online", "value": fmt.Sprintf("%d of %d", online, len(r.nodes))},
			map[string]any{"label": "Guests running", "value": fmt.Sprintf("%d of %d", running, len(r.guests))},
			map[string]any{"label": "VMs", "value": vms, "format": "number"},
			map[string]any{"label": "Containers", "value": lxcs, "format": "number"},
		)
		if offline := len(r.nodes) - online; offline > 0 {
			stats[1]["status"] = "warn"
		}
		data["nodes"], data["guests"], data["running"], data["storage"] = len(r.nodes), len(r.guests), running, len(r.storage)
		out = fmt.Sprintf("%s: %d of %d nodes online, %d of %d guests running", in.id, online, len(r.nodes), running, len(r.guests))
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

var kindName = map[string]string{kindVM: "VM", kindLXC: "Container"}

// guestRows is the guests command's answer: a row per guest of the last
// read, or of node's if one is named.
func (in *instance) guestRows(node string) sdk.Result {
	in.mu.Lock()
	guests := slices.Clone(in.last.guests)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(guests))
	for _, g := range guests {
		if node != "" && g.Node != node {
			continue
		}
		r := map[string]any{
			"id": fmt.Sprintf("%s-%d", g.Kind, g.VMID), "vmid": g.VMID, "kind": g.Kind, "type": kindName[g.Kind],
			"name": g.Name, "node": g.Node, "status": g.Status, "max_mem": g.MaxMem, "max_cpu": g.MaxCPU,
			"uptime": nil, "cpu": nil, "memory": nil, "mem": nil,
		}
		if g.Status == "running" {
			r["uptime"], r["cpu"], r["memory"], r["mem"] = g.Uptime, percent(g.CPU*100), share(g.Mem, g.MaxMem), g.Mem
		}
		all = append(all, r)
	}
	shown, left := rows(all)
	return sdk.Result{Output: fmt.Sprintf("%d guests", len(all)), Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// storageRows is the storage command's answer: a row per storage and node
// of the last read, or of node's if one is named.
func (in *instance) storageRows(node string) sdk.Result {
	in.mu.Lock()
	storage := slices.Clone(in.last.storage)
	in.mu.Unlock()
	all := make([]map[string]any, 0, len(storage))
	for _, s := range storage {
		if node != "" && s.Node != node {
			continue
		}
		all = append(all, map[string]any{
			"id": s.Name + "@" + s.Node, "name": s.Name, "node": s.Node, "type": s.Type, "status": s.Status,
			"content": s.Content, "shared": s.Shared, "used": s.Used, "total": s.Total, "usage": share(s.Used, s.Total),
		})
	}
	shown, left := rows(all)
	return sdk.Result{Output: fmt.Sprintf("%d storage", len(all)), Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

// nodeCard is the node command's answer: node device as a card's fields.
func (in *instance) nodeCard(device string) (sdk.Result, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	i := slices.IndexFunc(in.last.nodes, func(n Node) bool { return deviceID(in.id, n.Name) == device })
	if i < 0 {
		return sdk.Result{}, fmt.Errorf("no node %q on %s", device, in.id)
	}
	n := in.last.nodes[i]
	total, running := in.last.guestsOn(n.Name)
	fields := []map[string]any{
		{"label": "Status", "value": nodeStatus(n.Status), "format": "status"},
		{"label": "Server", "value": in.id},
		{"label": "CPU", "value": percent(n.CPU * 100), "format": "percent"},
		{"label": "Cores", "value": n.MaxCPU, "format": "number"},
		{"label": "Memory used", "value": share(n.Mem, n.MaxMem), "format": "percent"},
		{"label": "Memory", "value": n.MaxMem, "format": "bytes"},
		{"label": "Root disk used", "value": share(n.Disk, n.MaxDisk), "format": "percent"},
		{"label": "Uptime", "value": n.Uptime, "format": "duration"},
		{"label": "Guests", "value": fmt.Sprintf("%d, %d running", total, running)},
	}
	return sdk.Result{Output: n.Name + " is " + nodeStatus(n.Status), Data: map[string]any{"fields": fields}}, nil
}

// uptimeText is an uptime as a node's table and page show it, such as "7d 0h": an
// inventory row holds an entity's value as text, so a number of seconds would show as such.
func uptimeText(secs int64) string {
	s := max(secs, 0)
	d, h, m := s/86400, s%86400/3600, s%3600/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm %ds", m, s%60)
	}
	return fmt.Sprintf("%ds", s)
}
