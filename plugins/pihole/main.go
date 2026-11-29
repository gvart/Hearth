// SPDX-License-Identifier: AGPL-3.0-only

// Command pihole is the official Pi-hole plugin of Hearth (docs/pihole.md).
// Each instance is one Pi-hole v6, read over its REST API with an app
// password:
//
//   - as a discovery source, the hosts of its network table and its DHCP
//     leases feed network discovery (the hub's network.import);
//   - as an integration, one device per Pi-hole, with its blocking state and
//     today's queries as entities, read again at each discover;
//   - commands: status (read), enable_blocking (safe) and disable_blocking
//     (dangerous: it weakens filtering for the whole LAN).
//
// It reaches only the URL an admin typed into the instance's settings. It is
// built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm) and bundled into the
// hub. Like every official plugin, it imports only pkg/sdk and the standard
// library.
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
	ph := newPlugin(sdk.HTTP)
	if err := ph.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// pihole is the plugin: its instances, by ID.
type pihole struct {
	p    *sdk.Plugin
	do   doer
	pace *pacer

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured Pi-hole.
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

func newPlugin(do doer) *pihole {
	ph := &pihole{do: do, pace: &pacer{gap: callGap}, instances: map[string]*instance{}}
	ph.p = &sdk.Plugin{
		Name: "pihole", Version: version,
		Configure: ph.configure, Discover: ph.discover, Handle: ph.handle, HandleHosts: ph.hosts,
	}
	return ph
}

// configure takes an instance's settings: the Pi-hole's URL, and its app
// password, a secret.
func (ph *pihole) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		URL string `json:"url"`
	}
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID}
	c, err := newClient(set.URL, in.Secrets["password"], ph.do, ph.pace)
	if err != nil {
		inst.err = err
	} else {
		inst.c, inst.host, inst.hostname = c, c.base.Host, c.base.Hostname()
	}
	ph.mu.Lock()
	ph.instances[in.ID] = inst
	ph.mu.Unlock()
	return err
}

// sorted are the instances, by ID.
func (ph *pihole) sorted() []*instance {
	ph.mu.Lock()
	defer ph.mu.Unlock()
	out := make([]*instance, 0, len(ph.instances))
	for _, in := range ph.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command or request is for: the one it names, the
// one whose device it names, or the only one.
func (ph *pihole) find(id, device string) (*instance, error) {
	ph.mu.Lock()
	defer ph.mu.Unlock()
	if id == "" {
		id = device
	}
	if id == "" && len(ph.instances) == 1 {
		for k := range ph.instances {
			id = k
		}
	}
	in := ph.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the Pi-hole: this plugin has several")
		}
		return nil, fmt.Errorf("no Pi-hole %q", id)
	}
	return in, nil
}

// refresh reads in's stats again.
func (in *instance) refresh(ctx context.Context) (stats, error) {
	if in.c == nil {
		return stats{}, in.err
	}
	s, err := in.c.stats(ctx)
	in.mu.Lock()
	defer in.mu.Unlock()
	in.read = true
	in.err = err
	if err == nil {
		in.last = s
	}
	return s, err
}

// device is in as a device: its entities are what it read last, or only
// its status and why it is offline.
func (in *instance) device() sdk.Device {
	in.mu.Lock()
	defer in.mu.Unlock()
	name := "Pi-hole"
	if in.host != "" {
		name += " " + in.host
	}
	d := sdk.Device{ID: in.id, Instance: in.id, Name: name, Kind: "service", Links: links(in.hostname)}
	var (
		status   any = "online"
		errText  any
		blocking any = in.last.Blocking
		queries  any = in.last.Queries
		blocked  any = in.last.Blocked
		percent  any = in.last.PercentBlocked
		clients  any = in.last.Clients
		domains  any = in.last.Domains
	)
	switch {
	case in.err != nil:
		status, errText = "offline", in.err.Error()
		blocking, queries, blocked, percent, clients, domains = nil, nil, nil, nil, nil, nil
	case !in.read:
		status, blocking, queries, blocked, percent, clients, domains = nil, nil, nil, nil, nil, nil, nil
	}
	d.Entities = []sdk.Entity{
		{ID: "status", Name: "Status", Kind: "status", State: status},
		{ID: "blocking", Name: "Blocking", Kind: "switch", State: blocking},
		{ID: "queries", Name: "Queries today", Kind: "sensor", State: queries},
		{ID: "blocked", Name: "Blocked today", Kind: "sensor", State: blocked},
		{ID: "percent_blocked", Name: "Blocked", Kind: "sensor", Unit: "%", State: percent},
		{ID: "clients", Name: "Active clients", Kind: "sensor", State: clients},
		{ID: "domains", Name: "Domains on blocklists", Kind: "sensor", State: domains},
		{ID: "error", Name: "Error", Kind: "text", State: errText},
	}
	return d
}

// links are the keys that link a Pi-hole to the Hearth device it runs on:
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

// discover reads every Pi-hole and reports one device each. A Pi-hole that
// cannot be read is reported offline, never as an error: one would end the
// plugin.
func (ph *pihole) discover(ctx context.Context) ([]sdk.Device, error) {
	list := ph.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		_, _ = in.refresh(ctx) // its error is its device's
		devs = append(devs, in.device())
	}
	return devs, nil
}

// devices are the devices as last read, for after a command.
func (ph *pihole) devices() []sdk.Device {
	list := ph.sorted()
	devs := make([]sdk.Device, 0, len(list))
	for _, in := range list {
		devs = append(devs, in.device())
	}
	return devs
}

// hosts answers the hub's network import: what the instance's Pi-hole knows.
func (ph *pihole) hosts(ctx context.Context, id string) ([]sdk.NetworkHost, error) {
	in, err := ph.find(id, "")
	if err != nil {
		return nil, err
	}
	if in.c == nil {
		return nil, in.err
	}
	return in.c.hosts(ctx)
}

func (ph *pihole) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := ph.find(c.Instance, c.Device)
	if err != nil {
		return sdk.Result{}, err
	}
	if in.c == nil {
		return sdk.Result{}, in.err
	}
	switch c.Name {
	case "status":
		s, err := in.refresh(ctx)
		_ = ph.p.SetDevices(ph.devices()) // before the hub greeted it: dropped
		if err != nil {
			return sdk.Result{}, err
		}
		return statusResult(s), nil
	case "enable_blocking", "disable_blocking":
		on := c.Name == "enable_blocking"
		minutes := 0
		if !on && len(c.Args) > 0 {
			var args struct {
				Minutes *float64 `json:"minutes"`
			}
			if err := json.Unmarshal(c.Args, &args); err != nil {
				return sdk.Result{}, fmt.Errorf("args: %w", err)
			}
			if args.Minutes != nil {
				if *args.Minutes < 0 || *args.Minutes > 1440 || *args.Minutes != float64(int(*args.Minutes)) {
					return sdk.Result{}, errors.New("minutes: a whole number from 0 to 1440")
				}
				minutes = int(*args.Minutes)
			}
		}
		word, err := in.c.setBlocking(ctx, on, minutes*60)
		if err != nil {
			// Whether Pi-hole acted is not known: it may have, and not
			// answered.
			return sdk.Result{Outcome: sdk.OutcomeUnknown}, err
		}
		_, _ = in.refresh(ctx) // its error is its device's
		_ = ph.p.SetDevices(ph.devices())
		out := "Blocking is " + word
		if !on && minutes > 0 && word == "off" {
			out += fmt.Sprintf(" for %d min", minutes)
		}
		return sdk.Result{Output: out, Data: map[string]any{"blocking": word}}, nil
	}
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}

// statusResult is the status command's answer: the stats on the plugin's
// page, and a line.
func statusResult(s stats) sdk.Result {
	tone := map[string]string{"on": "ok", "off": "off", "failed": "error"}[s.Blocking]
	if tone == "" {
		tone = "unknown"
	}
	blocking := map[string]any{"label": "Blocking", "value": s.Blocking, "status": tone, "format": "status"}
	return sdk.Result{
		Output: fmt.Sprintf("Blocking is %s; %.0f queries today, %.0f blocked (%.1f%%)", s.Blocking, s.Queries, s.Blocked, s.PercentBlocked),
		Data: map[string]any{
			"blocking": s.Blocking, "queries": s.Queries, "blocked": s.Blocked, "percent_blocked": s.PercentBlocked,
			"clients": s.Clients, "domains": s.Domains, "timer": s.Timer,
			"stats": []map[string]any{
				blocking,
				{"label": "Queries today", "value": s.Queries, "format": "number"},
				{"label": "Blocked today", "value": s.Blocked, "format": "number"},
				{"label": "Blocked", "value": s.PercentBlocked, "format": "percent"},
				{"label": "Active clients", "value": s.Clients, "format": "number"},
				{"label": "Domains on blocklists", "value": s.Domains, "format": "number"},
			},
		},
	}
}
