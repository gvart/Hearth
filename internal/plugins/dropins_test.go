// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// writeDropIn makes drop-in name of the guest module in dataDir.
func writeDropIn(t *testing.T, dataDir, name string, module []byte) string {
	t.Helper()
	dir := filepath.Join(DropInsDir(dataDir), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{DropInsDir(dataDir), dir} {
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // a directory
			t.Fatal(err)
		}
	}
	man := "protocol: 1\nname: " + name + "\nversion: 1.0.0\nruntime: wasm\ncommand: ./guest.wasm\nmemory: 32\n" +
		"capabilities: [discover, state, command]\ncommands:\n  - {name: echo, class: read}\n"
	if err := os.WriteFile(filepath.Join(dir, DropInManifest), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "guest.wasm"), module, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestDropInChangedOnDiskStops: an enabled drop-in runs; once a file of its
// directory changes it stops and says so, until it is approved again.
func TestDropInChangedOnDiskStops(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	data := tempDir(t)
	dir := writeDropIn(t, data, "guest", module)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}
	mgr, audit := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(data), DataDir: data, Manager: mgr}

	found, err := ScanDropIns(data)
	if err != nil || len(found) != 1 || found[0].Err != nil || found[0].ProgramSHA256 != sum(module) {
		t.Fatalf("scan %+v %v", found, err)
	}
	// Found is not enabled: nothing runs.
	sync.Sync(ctx)
	if status(mgr, "guest").Name != "" {
		t.Fatal("a drop-in ran before it was enabled")
	}
	c, err := p.DropIn(ctx, "guest")
	if err != nil {
		t.Fatal(err)
	}
	if c.Tier != TierCustom || c.Kind != KindDropIn || c.Action != policy.PluginRegistryInstall || c.Source != dir ||
		c.Request().Detail["files_digest"] != found[0].Digest {
		t.Fatalf("change %+v", c)
	}
	if _, err := c.WithSettings(Settings{AddHosts: []string{"relay:80"}}); !errors.Is(err, ErrSettings) {
		t.Fatalf("settings on a drop-in: %v", err)
	}
	putChange(t, p.Installs, c)
	sync.Sync(ctx)
	waitFor(t, "drop-in running", func() bool { return status(mgr, "guest").State == StateRunning })
	starts := audit.find(string(policy.PluginStart), "allow")
	if len(starts) == 0 || !strings.Contains(string(starts[len(starts)-1].Detail), `"tier":"custom"`) {
		t.Fatalf("plugin.start %+v", starts)
	}
	if _, err := p.DropIn(ctx, "guest"); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("enabled twice: %v", err)
	}

	// Any file of it changes: it stops.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	sync.Sync(ctx)
	waitFor(t, "changed drop-in stopped", func() bool { return status(mgr, "guest").Name == "" })
	if got := sync.Errors()["guest"]; !strings.Contains(got, ErrChangedOnDisk.Error()) {
		t.Fatalf("error %q", got)
	}
	// Approved again, it is an update, and runs.
	u, err := p.DropIn(ctx, "guest")
	if err != nil || u.Action != policy.PluginRegistryUpdate || u.Previous == nil || u.Request().Detail["previous_files_digest"] != found[0].Digest {
		t.Fatalf("approve again %+v %v", u, err)
	}
	putChange(t, p.Installs, u)
	sync.Sync(ctx)
	waitFor(t, "approved drop-in running", func() bool { return status(mgr, "guest").State == StateRunning })

	// Its module swapped: stopped as well.
	if err := os.WriteFile(filepath.Join(dir, "guest.wasm"), append(module, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	sync.Sync(ctx)
	waitFor(t, "swapped module stopped", func() bool { return status(mgr, "guest").Name == "" })
}

func TestDropInsRefused(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	data := tempDir(t)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}
	// An official name.
	writeDropIn(t, data, "proxmox", module)
	if _, err := p.DropIn(ctx, "proxmox"); !errors.Is(err, ErrReservedName) {
		t.Fatalf("drop-in proxmox: %v", err)
	}
	// A manifest naming another plugin.
	dir := writeDropIn(t, data, "lamp", module)
	if err := os.Rename(dir, filepath.Join(DropInsDir(data), "other")); err != nil {
		t.Fatal(err)
	}
	if d := LoadDropIn(data, "other"); d.Err == nil || !strings.Contains(d.Err.Error(), "names plugin lamp") {
		t.Fatalf("misnamed: %v", d.Err)
	}
	// A symlink inside.
	dir = writeDropIn(t, data, "linked", module)
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "hosts")); err != nil {
		t.Fatal(err)
	}
	if d := LoadDropIn(data, "linked"); d.Err == nil || !strings.Contains(d.Err.Error(), "symlink") {
		t.Fatalf("symlink: %v", d.Err)
	}
	if _, err := p.DropIn(ctx, "missing"); err == nil {
		t.Fatal("a missing drop-in enabled")
	}
}

// TestDropInRunsOnlyOnItsHub: a drop-in's row reaches every master; only
// the hub whose plugins.d holds it runs it.
func TestDropInRunsOnlyOnItsHub(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	data := tempDir(t)
	writeDropIn(t, data, "guest", guestModule(t))
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}
	c, err := p.DropIn(ctx, "guest")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Installs.Put(ctx, c.Installed("admin/test", "hub-a", time.Now())); err != nil {
		t.Fatal(err)
	}
	mgrB, _ := startManager(t, policy.Config{})
	b := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(tempDir(t)), DataDir: tempDir(t), Manager: mgrB, Self: "hub-b"}
	b.Sync(ctx)
	if status(mgrB, "guest").Name != "" || len(b.Errors()) != 0 {
		t.Fatalf("hub-b ran hub-a's drop-in: %v", b.Errors())
	}
	mgrA, _ := startManager(t, policy.Config{})
	a := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(data), DataDir: data, Manager: mgrA, Self: "hub-a"}
	a.Sync(ctx)
	waitFor(t, "drop-in on its hub", func() bool { return status(mgrA, "guest").State == StateRunning })
}
