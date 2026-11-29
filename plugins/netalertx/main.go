// SPDX-License-Identifier: AGPL-3.0-only

// Command netalertx is the official NetAlertX plugin of Hearth
// (docs/netalertx.md). Each instance is one NetAlertX, read over its REST
// API with its API token:
//
//   - as a discovery source, the devices it has not archived feed network
//     discovery (the hub's network.import), with their names;
//   - as an integration, one device per NetAlertX, with how many devices it
//     knows, how many are online and how many are new as entities, read
//     again at each discover, so a plugin_state trigger can act on them;
//   - one command, status (read).
//
// It only reads, and reaches only the URL an admin typed into the
// instance's settings. It is built by `task plugins:build` (GOOS=wasip1
// GOARCH=wasm) and bundled into the hub. Like every official plugin, it
// imports only pkg/sdk and the standard library.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

func main() {
	nx := newPlugin(sdk.HTTP)
	if err := nx.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// netalertx is the plugin: its instances, by ID.
type netalertx struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured NetAlertX.
type instance struct {
	id string
	// c is nil when its settings are wrong; err says why.
	c *client
	// host is its URL's host:port, hostname the name or address alone.
	host, hostname string

	mu   sync.Mutex
	last stats
	// err is why it could not be read last.
	err error
	// read is whether it was read once.
	read bool
}

func newPlugin(do doer) *netalertx {
	nx := &netalertx{do: do, pace: &pacer{gap: callGap}, instances: map[string]*instance{}}
	nx.p = &sdk.Plugin{
		Name: "netalertx", Version: version,
		Configure: nx.configure, Discover: nx.discover, Handle: nx.handle, HandleHosts: nx.hosts,
	}
	return nx
}

// configure takes an instance's settings: the NetAlertX API server's URL,
// and its API token, a secret.
func (nx *netalertx) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL string `json:"url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID}
	c, err := newClient(set.URL, in.Secrets["token"], nx.do, nx.pace)
	if err != nil {
		inst.err = err
	} else {
		inst.c, inst.host, inst.hostname = c, c.base.Host, c.base.Hostname()
	}
	nx.mu.Lock()
	nx.instances[in.ID] = inst
	nx.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (nx *netalertx) sorted() []*instance {
	nx.mu.Lock()
	defer nx.mu.Unlock()
	out := make([]*instance, 0, len(nx.instances))
	for _, in := range nx.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names, or the only one.
func (nx *netalertx) find(id, device string) (*instance, error) {
	nx.mu.Lock()
	defer nx.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(nx.instances) == 1 {
		for k := range nx.instances {
			id = k
		}
	}
	in := nx.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the NetAlertX: this plugin has several")
		}
		return nil, fmt.Errorf("no NetAlertX %q", id)
	}
	return in, nil
}

// refresh reads in's device list again: its hosts, and its counts kept for
// its device.
func (in *instance) refresh(ctx context.Context) ([]host, stats, error) {
	if in.c == nil {
		return nil, stats{}, in.err
	}
	hosts, s, err := in.c.read(ctx)
	in.mu.Lock()
	defer in.mu.Unlock()
	in.read = true
	in.err = err
	if err == nil {
		in.last = s
	}
	return hosts, s, err
}

// device is in as a device: its entities are what it read last, or only
// its status and why it is offline.
func (in *instance) device() sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	name := "NetAlertX"
	if in.host != "" {
		name += " " + in.host
	}
	d := sdk.Device{ID: in.id, Instance: in.id, Name: name, Kind: "service", Links: links(in.hostname)}
	var (
		status  any = "online"
		errText any
		devices any = in.last.Devices
		online  any = in.last.Online
		offline any = in.last.Devices - in.last.Online
		fresh   any = in.last.New
	)
	switch {
	case in.err != nil:
		status, errText = "offline", in.err.Error()
		devices, online, offline, fresh = nil, nil, nil, nil
	case !in.read:
		status, devices, online, offline, fresh = nil, nil, nil, nil, nil
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "devices", Name: "Devices", Kind: "sensor", State: devices},
		{ID: "online", Name: "Online", Kind: "sensor", State: online},
		{ID: "offline", Name: "Offline", Kind: "sensor", State: offline},
		{ID: "new", Name: "New devices", Kind: "sensor", State: fresh},
		{ID: "error", Name: "Error", Kind: "text", State: errText},
	}
	return d
}

// links are the keys that link a NetAlertX to the Hearth device it runs
// on: its URL's address, or its name.
func links(hostname string) map[string]string {
	if ip, err := netip.ParseAddr(hostname); err == nil {
		return map[string]string{"ip": ip.String()}
	}
	if hostname == "" {
		return nil
	}
	return map[string]string{"hostname": hostname}
}

// discover reads every NetAlertX and reports one device each. One that
// cannot be read is reported offline, never as an error: one would end the
// plugin.
func (nx *netalertx) discover(ctx context.Context) ([]sdk.Device, error) {
	list := nx.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		_, _, _ = in.refresh(ctx) // its error is its device's
		devs = append(devs, in.device())
	}
	return devs, nil
}

// devices are the devices as last read, for after a command.
func (nx *netalertx) devices() []sdk.Device {
	list := nx.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		devs = append(devs, in.device())
	}
	return devs
}

// hosts answers the hub's network import: what the instance's NetAlertX
// knows. It fails rather than send an answer larger than the hub takes.
func (nx *netalertx) hosts(ctx context.Context, id string) ([]sdk.NetworkHost, error) {
	in, err := nx.find(id, "")
	if err != nil {
		return nil, err
	}
	hosts, _, err := in.refresh(ctx)
	_ = nx.p.SetDevices(nx.devices()) // before the hub greeted it: dropped
	if err != nil {
		return nil, err
	}
	if b, _ := json.Marshal(hosts); len(b) > maxHostsAnswer {
		return nil, fmt.Errorf("netalertx devices: %d hosts are more than one answer to the hub holds (%d KiB)", len(hosts), maxHostsAnswer>>10)
	}
	return hosts, nil
}

func (nx *netalertx) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := nx.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	if c.Name != "status" {
		return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
	}
	_, s, err := in.refresh(ctx)
	_ = nx.p.SetDevices(nx.devices()) // before the hub greeted it: dropped
	if err != nil {
		return sdk.Result{}, err
	}
	return statusResult(s), nil
}

// statusResult is the status command's answer: the stats on the plugin's
// page, and a line.
func statusResult(s stats) sdk.Result {
	return sdk.Result{
		Output: fmt.Sprintf("%d devices, %d online, %d new", s.Devices, s.Online, s.New),
		Data: map[string]any{
			"devices": s.Devices, "online": s.Online, "offline": s.Devices - s.Online, "new": s.New,
			"stats": []map[string]any{
				{"label": "Devices", "value": s.Devices, "format": "number"},
				{"label": "Online", "value": s.Online, "format": "number"},
				{"label": "Offline", "value": s.Devices - s.Online, "format": "number"},
				{"label": "New", "value": s.New, "format": "number", "status": map[bool]string{true: "warn", false: "ok"}[s.New > 0]},
			},
		},
	}
}
