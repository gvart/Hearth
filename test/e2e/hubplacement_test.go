// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// PlacedWithin bounds how long an instance of a protocol 2 hub plugin takes
// to run on a master: a sync (every 2 s, or at once on a change of the
// masters), the module fetched, a start.
const PlacedWithin = 30 * time.Second

// placedStatus is what a hub says of the stream plugin's instance: whether
// it runs it, and the state the cluster reports.
func placedStatus(ctx context.Context, c *apiClient, name string) (here bool, state, why string) {
	b, err := c.raw(ctx, "/api/v1/plugins")
	if err != nil {
		return false, "", err.Error()
	}
	var resp struct {
		Plugins []struct {
			Name, State, Error string
			Instances          []struct {
				ID, Master string
				Here       bool
			}
		} `json:"plugins"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return false, "", err.Error()
	}
	for _, p := range resp.Plugins {
		if p.Name != name {
			continue
		}
		for _, in := range p.Instances {
			if in.ID == "e2e" {
				return in.Here, p.State, fmt.Sprintf("%s %s, instance on %q", p.State, p.Error, in.Master)
			}
		}
		return false, p.State, "no instance e2e listed"
	}
	return false, "", "not listed"
}

// hubPluginPlaced installs the protocol 2 stream example on hub-a and adds
// one instance: it runs on exactly one master, a command for it from another
// master is forwarded there, and when that master is killed the instance
// moves to a survivor.
func (s *stack) hubPluginPlaced(ctx context.Context, t *testing.T, apis map[string]*apiClient) {
	t.Helper()
	const name = "go-wasm-stream"
	s.compose(ctx, "exec", "-T", "hub-a", "hearth", "plugin", "install", name, "--yes", "--data-dir", hubDataDir)
	if err := apis["hub-a"].post(ctx, "/api/v1/session/reauth", map[string]string{"password": adminPassword}, nil); err != nil {
		t.Fatal(err)
	}
	addAt := time.Now()
	// The install row reaches hub-a's store first; retry while it does.
	waitFor(ctx, t, addAt.Add(PlacedWithin), "the instance added", func() (bool, string) {
		err := apis["hub-a"].post(ctx, "/api/v1/plugins/"+name+"/instances",
			map[string]any{"instance": "e2e", "settings": map[string]any{"addr": "hub-a:9"}}, nil)
		if err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	owner := s.placedOwner(ctx, t, apis, name, clusterHubs, addAt.Add(PlacedWithin))
	t.Logf("TIMING add an instance → running on %s only in %v", owner, since(addAt))

	lines := func(from string) (bool, string) {
		var res struct{ Output string }
		err := apis[from].post(ctx, "/api/v1/plugins/"+name+"/commands", map[string]any{"command": "lines", "instance": "e2e"}, &res)
		if err != nil {
			return false, err.Error()
		}
		return strings.HasSuffix(res.Output, " lines"), res.Output
	}
	for _, h := range clusterHubs {
		if h == owner {
			continue
		}
		waitFor(ctx, t, time.Now().Add(10*time.Second), "a command from "+h+" forwarded to "+owner, func() (bool, string) { return lines(h) })
	}

	killAt := time.Now()
	s.compose(ctx, "kill", "--signal", "SIGKILL", owner)
	var survivors []string
	for _, h := range clusterHubs {
		if h != owner {
			survivors = append(survivors, h)
		}
	}
	moved := s.placedOwner(ctx, t, apis, name, survivors, killAt.Add(PlacedWithin))
	for _, h := range survivors {
		waitFor(ctx, t, time.Now().Add(10*time.Second), "a command from "+h+" after the failover", func() (bool, string) { return lines(h) })
	}
	t.Logf("TIMING kill %s → instance on %s and answering in %v", owner, moved, since(killAt))
	s.compose(ctx, "start", owner)
	s.waitMembers(ctx, clusterHubs, clusterHubs, time.Now().Add(FormationWithin))
	apis[owner] = s.loginTo(ctx, owner)
}

// placedOwner waits until exactly one of hubs runs the instance, and every
// one of them shows it running, and returns that hub.
func (s *stack) placedOwner(ctx context.Context, t *testing.T, apis map[string]*apiClient, name string, hubs []string, deadline time.Time) string {
	t.Helper()
	var owner string
	waitFor(ctx, t, deadline, name+" on exactly one master", func() (bool, string) {
		var runs []string
		var whys []string
		for _, h := range hubs {
			here, state, why := placedStatus(ctx, apis[h], name)
			whys = append(whys, h+": "+why)
			if state != "running" {
				return false, strings.Join(whys, "; ")
			}
			if here {
				runs = append(runs, h)
			}
		}
		if len(runs) != 1 {
			return false, fmt.Sprintf("run on %v; %s", runs, strings.Join(whys, "; "))
		}
		owner = runs[0]
		return true, ""
	})
	return owner
}
