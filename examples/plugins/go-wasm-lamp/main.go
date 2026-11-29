// SPDX-License-Identifier: AGPL-3.0-only

// Command go-wasm-lamp is an example Hearth plugin written with the plugin
// SDK (pkg/sdk): lamps that can be turned on and off. Given a relay URL, it
// also calls it on each change, with ?turn=on or ?turn=off (as a Shelly
// relay takes), through the SDK's HTTP: in a WASM plugin, the hub's http
// host function, which the manifest must grant.
//
// Two manifests run the same source:
//
//   - plugin.yaml (protocol 1): one lamp; the relay URL is its argument.
//   - hearth-plugin.yaml (manifest 2): the lamps, the relay URL and its
//     password are an instance's settings, the password a secret, sent as
//     a bearer token and only to an https relay URL; its ui
//     gives it a page, a table of lamps with Turn on and Turn off on each
//     row, and a panel on each lamp's page, with no web code of its own.
//
// The same source builds as a WASM plugin, which the hub runs in a sandbox:
//
//	GOOS=wasip1 GOARCH=wasm go build -o lamp.wasm . # then a drop-in: see docs/plugins.md, Run a plugin
//
// and as an exec plugin: go build -o lamp . (with runtime and command set
// to match in the manifest).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

func main() {
	l := &lamps{byID: map[string]*lamp{"lamp": {id: "lamp", name: "Lamp"}}, order: []string{"lamp"}}
	if len(os.Args) > 1 {
		l.url = os.Args[1]
	}
	l.p = &sdk.Plugin{Name: "go-wasm-lamp", Version: "0.1.0", Discover: l.discover, Handle: l.handle, Configure: l.configure}
	if err := l.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type lamps struct {
	p *sdk.Plugin

	mu sync.Mutex
	// url is the relay; password its bearer token, if any, sent only to an https relay.
	url, password string
	byID          map[string]*lamp
	order         []string
}

type lamp struct {
	id, name string
	on       bool
	// changed is when it was last switched, empty before.
	changed string
}

// configure takes the instance's settings (manifest 2): the lamps by
// name, and the relay with its password.
func (l *lamps) configure(_ context.Context, in sdk.Instance) error {
	var set struct {
		Lamps []string `json:"lamps"`
		Relay string   `json:"relay"`
	}
	if err := json.Unmarshal(in.Settings, &set); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.url, l.password = set.Relay, in.Secrets["password"]
	l.byID, l.order = map[string]*lamp{}, nil
	for _, name := range set.Lamps {
		id := slug(name)
		if id == "" || l.byID[id] != nil {
			continue
		}
		l.byID[id] = &lamp{id: id, name: name}
		l.order = append(l.order, id)
	}
	return nil
}

// slug is a device id from a lamp's name: lower-case letters, digits and
// '-'.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	s := strings.TrimSuffix(b.String(), "-")
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func (l *lamps) discover(context.Context) ([]sdk.Device, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	devs := make([]sdk.Device, 0, len(l.order))
	for _, id := range l.order {
		d := l.byID[id]
		ents := []sdk.Entity{{ID: "on", Name: "State", Kind: "switch", State: d.on}}
		if d.changed != "" {
			ents = append(ents, sdk.Entity{ID: "changed", Name: "Switched", Kind: "time", State: d.changed})
		}
		devs = append(devs, sdk.Device{ID: d.id, Name: d.name, Kind: "light", Entities: ents})
	}
	return devs, nil
}

func (l *lamps) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	if c.Name == "status" {
		return l.status(), nil
	}
	var on bool
	switch c.Name {
	case "turn_on":
		on = true
	case "turn_off":
	default:
		return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
	}
	l.mu.Lock()
	d := l.byID[c.Device]
	if d == nil && c.Device == "" && len(l.order) == 1 {
		d = l.byID[l.order[0]]
	}
	url, password := l.url, l.password
	l.mu.Unlock()
	if d == nil {
		return sdk.Result{}, fmt.Errorf("no lamp %q", c.Device)
	}
	if url != "" {
		turn := map[bool]string{true: "on", false: "off"}[on]
		req := sdk.HTTPRequest{URL: url + "?turn=" + turn}
		// The password crosses the network only encrypted: over plain http it is never sent.
		if password != "" && strings.HasPrefix(url, "https://") {
			req.Header = map[string]string{"Authorization": "Bearer " + password}
		}
		resp, err := sdk.HTTP(ctx, req)
		if err != nil {
			return sdk.Result{}, err
		}
		if resp.Status != 200 {
			return sdk.Result{}, errors.New("the lamp answered " + fmt.Sprint(resp.Status))
		}
	}
	changed := time.Now().UTC().Format(time.RFC3339)
	l.mu.Lock()
	d.on, d.changed = on, changed
	name := strings.ToLower(d.name)
	l.mu.Unlock()
	// The devices again, not a state: the first switch adds an entity, and
	// the hub drops the state of one it was not told of.
	devs, _ := l.discover(ctx) // never fails
	if err := l.p.SetDevices(devs); err != nil {
		return sdk.Result{}, err
	}
	if on {
		return sdk.Result{Output: name + " is on"}, nil
	}
	return sdk.Result{Output: name + " is off"}, nil
}

// status answers the stats on the lamps' page: how many are on.
func (l *lamps) status() sdk.Result {
	l.mu.Lock()
	defer l.mu.Unlock()
	on := 0
	for _, d := range l.byID {
		if d.on {
			on++
		}
	}
	relay := "Simulated"
	if l.url != "" {
		relay = "Relay"
	}
	lit := map[string]any{"label": "On", "value": on, "format": "number"}
	if on > 0 {
		lit["status"] = "ok"
	}
	return sdk.Result{
		Output: fmt.Sprintf("%d of %d lamps on", on, len(l.byID)),
		Data: map[string]any{"stats": []map[string]any{
			lit,
			{"label": "Lamps", "value": len(l.byID), "format": "number"},
			{"label": "Switching", "value": relay},
		}},
	}
}
