// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// A drop-in with a manifest of format 2 runs, with the atoms and risk its
// permissions make, shown and audited when it is enabled.
func TestDropInManifestV2(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	data := tempDir(t)
	dir := writeDropIn(t, data, "guest", module)
	man := "manifest: 2\nname: guest\nversion: 1.0.0\nruntime: wasm\nmodule: guest.wasm\nmemory: 32\n" +
		"permissions:\n  inventory: write\n  devices: read\n  net:\n    - host: api.example.com:443\n" +
		"commands:\n  - {name: echo, class: read, actors: [web]}\n"
	if err := os.WriteFile(filepath.Join(dir, DropInManifest), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}
	mgr, _ := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(data), DataDir: data, Manager: mgr}
	c, err := p.DropIn(ctx, "guest")
	if err != nil {
		t.Fatal(err)
	}
	e := c.Effective()
	if !slices.Contains(AtomTexts(e.Atoms()), "devices:read") || e.Risk().Level != RiskHigh ||
		!slices.Equal(e.Capabilities, []string{CapDiscover, CapState, CapCommand}) {
		t.Fatalf("entry %+v, atoms %v, risk %+v", e, AtomTexts(e.Atoms()), e.Risk())
	}
	d := c.Request().Detail
	if d["risk"] != RiskHigh || !slices.Contains(d["permissions"].([]string), "net:api.example.com:443") { //nolint:forcetypeassert // the detail's own
		t.Fatalf("detail %v", d)
	}
	putChange(t, p.Installs, c)
	// Its row declares the manifest's classes before it runs, as at a hub's
	// start.
	if err := sync.Declare(ctx); err != nil {
		t.Fatal(err)
	}
	if action, declared := mgr.CommandPolicy("guest", "echo"); action != policy.PluginCommandRead || !declared {
		t.Fatalf("before it runs: CommandPolicy(guest, echo) = %s, %v", action, declared)
	}
	sync.Sync(ctx)
	waitFor(t, "v2 drop-in running", func() bool { return status(mgr, "guest").State == StateRunning })
	if s := status(mgr, "guest"); len(s.Commands) != 1 || !slices.Equal(s.Commands[0].Actors, []string{policy.ActorWeb}) {
		t.Fatalf("status %+v", s)
	}
	if _, err := mgr.Command(ctx, policy.ActorMCP, "c", "guest", CommandRequest{Command: "echo"}); err == nil ||
		!strings.Contains(err.Error(), "may not run it") {
		t.Fatalf("mcp command: %v", err)
	}
}
