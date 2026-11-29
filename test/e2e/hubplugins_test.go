// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"testing"
	"time"
)

// PluginEverywhereWithin bounds how long after an install every master
// runs a hub plugin: a sync (every 2 s), the module fetched from the master
// that installed it, a start.
const PluginEverywhereWithin = 30 * time.Second

// hubPluginOnEveryMaster installs the example WASM lamp on hub-a, from an
// index in hub-a's /tmp, which no other hub can read: the others fetch the
// module from hub-a over the masters' link, and run it. Then hub-a is
// killed, and the others still run it; hub-a comes back.
func (s *stack) hubPluginOnEveryMaster(ctx context.Context, t *testing.T, apis map[string]*apiClient) {
	t.Helper()
	const name = "go-wasm-lamp"
	out := s.compose(ctx, "exec", "-T", "-e", "HEARTH_PLUGIN_INDEX_SIGNING_KEY=AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=", "hub-a",
		"sh", "-c", "cp -r /e2e-plugins /tmp/plugins && hearth plugin index sign /tmp/plugins/index.json")
	key := regexp.MustCompile(`with key (\S+):`).FindStringSubmatch(out)
	if key == nil {
		t.Fatalf("index sign printed no key:\n%s", out)
	}
	s.compose(ctx, "exec", "-T", "hub-a", "hearth", "plugin", "index", "add", "/tmp/plugins/index.json", "--key", key[1],
		"--data-dir", hubDataDir)
	installAt := time.Now()
	s.compose(ctx, "exec", "-T", "hub-a", "hearth", "plugin", "install", name, "--yes", "--data-dir", hubDataDir)
	running := func(h string) (bool, string) {
		b, err := apis[h].raw(ctx, "/api/v1/plugins")
		if err != nil {
			return false, err.Error()
		}
		var resp struct {
			Plugins []struct{ Name, State, Error string } `json:"plugins"`
		}
		if err := json.Unmarshal(b, &resp); err != nil {
			return false, err.Error()
		}
		for _, p := range resp.Plugins {
			if p.Name == name {
				return p.State == "running", fmt.Sprintf("%s %s", p.State, p.Error)
			}
		}
		return false, "not listed"
	}
	for _, h := range clusterHubs {
		waitFor(ctx, t, installAt.Add(PluginEverywhereWithin), name+" running on "+h, func() (bool, string) { return running(h) })
	}
	t.Logf("TIMING install a hub plugin on hub-a → running on every master in %v", since(installAt))

	killAt := time.Now()
	s.compose(ctx, "kill", "--signal", "SIGKILL", "hub-a")
	// Well past a few syncs: still running, and never restarted.
	time.Sleep(6 * time.Second)
	for _, h := range clusterHubs[1:] {
		if ok, why := running(h); !ok {
			t.Errorf("%s on %s after hub-a was killed: %s", name, h, why)
		}
	}
	t.Logf("TIMING kill hub-a → %s still running on hub-b and hub-c %v later", name, since(killAt))
	s.compose(ctx, "start", "hub-a")
	s.waitMembers(ctx, clusterHubs, clusterHubs, time.Now().Add(FormationWithin))
	apis["hub-a"] = s.loginTo(ctx, "hub-a")
}
