// SPDX-License-Identifier: AGPL-3.0-only

// Command talos is the official Talos plugin of Hearth (docs/talos.md).
// Each instance is one Talos cluster, read through the Talos API (apid)
// with the client certificate of a talosconfig context:
//
//   - as an integration, one device per node, with its Talos version, its
//     system services and their health, memory, load and uptime as
//     entities, read again at each discover;
//   - commands, all read and for the web UI and automations only, as the
//     built-in integration's talos.read was: status, services, node, and
//     node_check, which a runbook's plugin_check runs in place of the old
//     talos_node check.
//
// It speaks gRPC with connect-go over HTTP/2 on a connection the hub dials:
// the hub does the TLS handshake, checks the API against the CA of the
// instance's settings and presents the client certificate of its secrets.
// It decodes the few response fields it needs by hand (protowire), and can
// call only the read methods of readMethods: nothing in it can upgrade,
// reboot or otherwise change a node, even with an os:admin talosconfig.
// It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm).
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
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

// Instance states.
const (
	stateConnecting  = "connecting"
	stateConnected   = "connected"
	stateUnavailable = "unavailable"
)

const (
	// discoverBudget bounds a discover: its reads run side by side, each
	// through at most two endpoints of attemptTimeout, under the 30 s the
	// hub waits.
	discoverBudget = 25 * time.Second
	// viewFresh is how old the last read may be for a view to show it; an
	// older one is read again first.
	viewFresh = 30 * time.Second
	// maxAnswerData bounds a view's data, under the 256 KiB the hub takes
	// as a request's result.
	maxAnswerData = 240 << 10
	// maxDevices is the most devices the hub takes from a plugin.
	maxDevices = 256
)

// idRE is what the hub takes as a device ID.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func main() {
	x := newPlugin(nil)
	if err := x.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// talos is the plugin: its instances, by ID.
type talos struct {
	p    *sdk.Plugin
	dial dialFunc
	pace *pacer
	now  func() time.Time
	// budget is discoverBudget; tests shorten it.
	budget time.Duration

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured cluster.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c   *client
	err error

	mu     sync.Mutex
	state  string
	reason string
	nodes  []Node
	readAt time.Time
	// known are the nodes of the last read that worked: shown offline while
	// the cluster cannot be read.
	known []Node
}

// newPlugin returns the plugin, dialling with dial; nil is the hub's
// DialTLS.
func newPlugin(dial dialFunc) *talos {
	x := &talos{dial: dial, pace: &pacer{gap: dialGap}, now: time.Now, budget: discoverBudget, instances: map[string]*instance{}}
	x.p = &sdk.Plugin{
		Name: "talos", Version: version,
		Configure: x.configure, Discover: x.discover, Handle: x.handle,
	}
	if x.dial == nil {
		x.dial = x.p.DialTLS
	}
	return x
}

// settings are an instance's plain settings. The client certificate and
// its key are secrets the hub holds: the plugin only names them.
type settings struct {
	Endpoint  string   `json:"endpoint"`
	Endpoint2 string   `json:"endpoint_2"`
	Nodes     []string `json:"nodes"`
	CA        string   `json:"ca"`
}

// configure takes an instance's settings. It dials nothing: the first
// read does.
func (x *talos) configure(_ context.Context, in sdk.Instance) error {
	var set settings
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID, state: stateConnecting}
	c, err := newClient(in.ID, []string{set.Endpoint, set.Endpoint2}, set.Nodes, set.CA, x.dial, x.pace)
	if err == nil && (in.Secrets[fieldCrt] == "" || in.Secrets[fieldKey] == "") {
		err = errors.New("the client certificate and its key are required: the crt and key of the talosconfig context")
	}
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
func (x *talos) sorted() []*instance {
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
func (x *talos) find(id string) (*instance, error) {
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
			return nil, errors.New("name the cluster: this plugin has several")
		}
		return nil, fmt.Errorf("no cluster %q", id)
	}
	return in, nil
}

// refresh reads the cluster again and returns what it read. A failed read
// keeps the nodes it last knew, shown offline.
func (x *talos) refresh(ctx context.Context, in *instance) ([]Node, error) {
	if in.c == nil {
		return nil, in.err
	}
	nodes, err := in.c.read(ctx)
	in.mu.Lock()
	defer in.mu.Unlock()
	if err != nil {
		in.state, in.reason, in.nodes = stateUnavailable, err.Error(), nil
		return nil, err
	}
	in.state, in.reason, in.nodes, in.known, in.readAt = stateConnected, "", nodes, nodes, x.now()
	return slices.Clone(nodes), nil
}

// fresh is the last read, read again unless it is under viewFresh old.
func (x *talos) fresh(ctx context.Context, in *instance) ([]Node, error) {
	in.mu.Lock()
	ok, nodes := in.state == stateConnected && x.now().Sub(in.readAt) < viewFresh, slices.Clone(in.nodes)
	in.mu.Unlock()
	if ok {
		return nodes, nil
	}
	return x.refresh(ctx, in)
}

// discover reads every cluster, side by side, and reports their nodes as
// devices. A cluster that cannot be read reports the nodes it last had
// offline, never an error: one would end the plugin.
func (x *talos) discover(ctx context.Context) ([]sdk.Device, error) {
	ctx, cancel := context.WithTimeout(ctx, x.budget)
	defer cancel()
	var wg sync.WaitGroup
	for _, in := range x.sorted() {
		wg.Go(func() { _, _ = x.refresh(ctx, in) }) // its error is its devices'
	}
	wg.Wait()
	return x.devices(), nil
}

// devices are the nodes of every cluster as last read, up to maxDevices.
func (x *talos) devices() []sdk.Device {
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
// of the two when that is no device ID (an IPv6 address).
func deviceID(instance, node string) string {
	if id := instance + "." + node; idRE.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(instance + "/" + node))
	return "talos-" + hex.EncodeToString(sum[:12])
}

// links are the keys the hub links node n to a Hearth device by: the
// address it is read at, and its hostname, which is its Kubernetes node
// name too.
func links(n Node) map[string]string {
	l := map[string]string{}
	if ip, err := netip.ParseAddr(n.Address); err == nil {
		l["ip"] = ip.Unmap().String()
	} else if hostRE.MatchString(n.Address) {
		l["hostname"] = n.Address
	}
	if hostRE.MatchString(n.Hostname) {
		l["hostname"], l["k8s_node"] = n.Hostname, n.Hostname
	}
	if len(l) == 0 {
		return nil
	}
	return l
}

// hostRE is a hostname a link may carry.
var hostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,126}[A-Za-z0-9])?$`)

// devices are in's nodes as devices: as last read, or those it last had,
// offline, with why.
func (in *instance) devices() []sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	nodes := in.nodes
	online := in.state == stateConnected
	if !online {
		nodes = in.known
	}
	out := make([]sdk.Device, 0, len(nodes))
	for _, n := range nodes {
		d := sdk.Device{ID: deviceID(in.id, n.Address), Instance: in.id, Name: cmp.Or(n.Hostname, n.Address), Kind: "server", Links: links(n)}
		var status, ver, health, svcs, mem, load, uptime, errText any = "online", nil, nil, nil, nil, nil, nil, nil
		switch {
		case !online:
			status, errText = "offline", in.reason
		case n.Error != "":
			status, errText = "offline", n.Error
		default:
			ver, health = n.Version, healthWord(n.Healthy)
			ok, total := servicesOK(n.Services)
			svcs = fmt.Sprintf("%d of %d", ok, total)
			mem, load, uptime = memUsed(n), round(n.Load1, 2), uptimeText(n.BootTime, time.Now())
		}
		d.Entities = []sdk.Entity{
			{ID: "status", Name: "Status", Kind: "status", State: status},
			{ID: "version", Name: "Talos", Kind: "text", State: ver},
			{ID: "health", Name: "Health", Kind: "status", State: health},
			{ID: "services", Name: "Services healthy", Kind: "text", State: svcs},
			{ID: "memory", Name: "Memory used", Kind: "sensor", Unit: "%", State: mem},
			{ID: "load", Name: "Load (1 min)", Kind: "sensor", State: load},
			{ID: "uptime", Name: "Uptime", Kind: "text", State: uptime},
			{ID: "error", Name: "Error", Kind: "text", State: errText},
		}
		out = append(out, d)
	}
	return out
}

func healthWord(ok bool) string {
	if ok {
		return healthHealthy
	}
	return healthUnhealthy
}

// servicesOK counts the services that run and do not fail a health check,
// and all of them.
func servicesOK(svcs []Service) (ok, total int) {
	for _, s := range svcs {
		if (s.State == "Running" || s.State == "Finished") && s.Health != healthUnhealthy {
			ok++
		}
	}
	return ok, len(svcs)
}

// memUsed is the share of n's memory not available, in percent; nil when
// it reports none.
func memUsed(n Node) any {
	if n.MemTotal == 0 || n.MemAvailable > n.MemTotal {
		return nil
	}
	return round(float64(n.MemTotal-n.MemAvailable)/float64(n.MemTotal)*100, 1)
}

func round(v float64, places int) any {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil
	}
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

// uptimeText is the time since boot as text, such as "7d 0h"; nil without
// a boot time.
func uptimeText(boot, now time.Time) any {
	if boot.IsZero() || boot.After(now) {
		return nil
	}
	s := int64(now.Sub(boot) / time.Second)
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

func (x *talos) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := x.find(c.Instance)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		_, err := x.refresh(ctx, in)
		_ = x.p.SetDevices(x.devices()) // before the hub greeted it: dropped
		return in.status(), err
	case "services":
		nodes, err := x.fresh(ctx, in)
		if err != nil {
			return sdk.Result{}, err
		}
		return serviceRows(nodes, in.addressOf(c.Device)), nil
	case "node":
		nodes, err := x.fresh(ctx, in)
		if err != nil {
			return sdk.Result{}, err
		}
		return in.nodeCard(nodes, c.Device)
	case "node_check":
		return x.nodeCheck(ctx, in, c.Args)
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// status is the status command's answer: the cluster's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	in.mu.Lock()
	defer in.mu.Unlock()
	tone := map[string]string{stateConnected: "ok", stateUnavailable: "error"}[in.state]
	if tone == "" {
		tone = "unknown"
	}
	stats := []map[string]any{{"label": "State", "value": in.state, "status": tone, "format": "status"}}
	data := map[string]any{"state": in.state, "cluster": in.id, "endpoint": in.c.target()}
	out := in.id + " is " + in.state
	if in.state == stateUnavailable {
		data["error"] = in.reason
		stats = append(stats, map[string]any{"label": "Error", "value": in.reason, "status": "error"})
		out = "cannot read " + in.c.target() + ": " + in.reason
	}
	if in.state == stateConnected {
		reached, healthyN := 0, 0
		var versions []string
		for _, n := range in.nodes {
			if n.Error != "" {
				continue
			}
			reached++
			if n.Healthy {
				healthyN++
			}
			if n.Version != "" && !slices.Contains(versions, n.Version) {
				versions = append(versions, n.Version)
			}
		}
		slices.Sort(versions)
		stats = append(stats,
			map[string]any{"label": "Nodes answering", "value": fmt.Sprintf("%d of %d", reached, len(in.nodes))},
			map[string]any{"label": "Healthy", "value": fmt.Sprintf("%d of %d", healthyN, len(in.nodes))},
			map[string]any{"label": "Talos", "value": strings.Join(versions, ", ")},
		)
		if reached < len(in.nodes) {
			stats[1]["status"] = "warn"
		}
		if healthyN < len(in.nodes) {
			stats[2]["status"] = "warn"
		}
		data["nodes"], data["reached"], data["healthy"], data["versions"] = len(in.nodes), reached, healthyN, versions
		out = fmt.Sprintf("%s: %d of %d nodes answer, %d healthy", in.id, reached, len(in.nodes), healthyN)
	}
	data["stats"] = stats
	return sdk.Result{Output: out, Data: data}
}

// addressOf is the address of device id of in; "" for none.
func (in *instance) addressOf(device string) string {
	if device == "" {
		return ""
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, n := range in.known {
		if deviceID(in.id, n.Address) == device {
			return n.Address
		}
	}
	// A device of no node: no rows rather than every node's.
	return "\x00"
}

// serviceRows is the services command's answer: a row per service of
// every node, or of node's if one is named.
func serviceRows(nodes []Node, node string) sdk.Result {
	var all []map[string]any
	for _, n := range nodes {
		if node != "" && n.Address != node {
			continue
		}
		name := cmp.Or(n.Hostname, n.Address)
		if n.Error != "" {
			all = append(all, map[string]any{"id": n.Address, "node": name, "service": "", "state": "unreachable", "health": "error", "message": n.Error})
			continue
		}
		for _, s := range n.Services {
			tone := map[string]string{healthHealthy: "ok", healthUnhealthy: "error"}[s.Health]
			all = append(all, map[string]any{
				"id": n.Address + "/" + s.ID, "node": name, "service": s.ID, "state": s.State,
				"health": cmp.Or(tone, "unknown"), "message": s.Message,
			})
		}
	}
	size, shown := 0, all
	for i, r := range all {
		b, _ := json.Marshal(r) // strings: it encodes
		if size += len(b) + 1; size > maxAnswerData-1024 {
			shown = all[:i]
			break
		}
	}
	if shown == nil {
		shown = []map[string]any{}
	}
	return sdk.Result{
		Output: fmt.Sprintf("%d services", len(all)),
		Data:   map[string]any{"rows": shown, "total": len(all), "not_shown": len(all) - len(shown)},
	}
}

// nodeCard is the node command's answer: node device as a card's fields.
func (in *instance) nodeCard(nodes []Node, device string) (sdk.Result, error) {
	i := slices.IndexFunc(nodes, func(n Node) bool { return deviceID(in.id, n.Address) == device })
	if i < 0 {
		return sdk.Result{}, fmt.Errorf("no node %q in %s", device, in.id)
	}
	n := nodes[i]
	if n.Error != "" {
		return sdk.Result{Output: n.Address + " cannot be read", Data: map[string]any{"fields": []map[string]any{
			{"label": "Status", "value": "offline", "format": "status"},
			{"label": "Cluster", "value": in.id},
			{"label": "Address", "value": n.Address},
			{"label": "Error", "value": n.Error},
		}}}, nil
	}
	ok, total := servicesOK(n.Services)
	var bad []string
	for _, s := range n.Services {
		if (s.State != "Running" && s.State != "Finished") || s.Health == healthUnhealthy {
			bad = append(bad, s.ID)
		}
	}
	fields := []map[string]any{
		{"label": "Health", "value": healthWord(n.Healthy), "format": "status"},
		{"label": "Cluster", "value": in.id},
		{"label": "Address", "value": n.Address},
		{"label": "Talos", "value": strings.TrimSpace(n.Version + " " + n.Arch)},
		{"label": "Platform", "value": n.Platform},
		{"label": "Services healthy", "value": fmt.Sprintf("%d of %d", ok, total)},
		{"label": "Memory used", "value": memUsed(n), "format": "percent"},
		{"label": "Memory", "value": n.MemTotal, "format": "bytes"},
		{"label": "Load", "value": fmt.Sprintf("%.2f %.2f %.2f", n.Load1, n.Load5, n.Load15)},
		{"label": "Booted", "value": n.BootTime.Format(time.RFC3339), "format": "time"},
	}
	if len(bad) > 0 {
		fields = append(fields, map[string]any{"label": "Not healthy", "value": strings.Join(bad, ", ")})
	}
	return sdk.Result{Output: cmp.Or(n.Hostname, n.Address) + " is " + healthWord(n.Healthy), Data: map[string]any{"fields": fields}}, nil
}
