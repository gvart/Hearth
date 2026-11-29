// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// TestDropInGroupWritableRefused: a drop-in with a file or directory others
// may write is refused at enable, and an enabled one stops once one is.
func TestDropInGroupWritableRefused(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	data := tempDir(t)
	p := Planner{Installs: Installs{Store: st}, Sources: &Sources{Store: st}, DataDir: data}

	for _, tt := range []struct{ name, file string }{
		{"module", "guest.wasm"},
		{"extra file", "lib/helper.py"},
		{"subdirectory", "lib"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			name := strings.ReplaceAll(tt.name, " ", "-")
			dir := writeDropIn(t, data, name, module)
			if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "lib", "helper.py"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(dir, tt.file), 0o770); err != nil { //nolint:gosec // the point of the test
				t.Fatal(err)
			}
			if _, err := p.DropIn(ctx, name); err == nil || !strings.Contains(err.Error(), "run chmod go-w") {
				t.Fatalf("group-writable %s enabled: %v", tt.file, err)
			}
		})
	}

	// Enabled, then made group-writable: it stops.
	dir := writeDropIn(t, data, "guest", module)
	mgr, _ := startManager(t, policy.Config{})
	sync := &RegistrySync{Installs: p.Installs, Cache: NewModuleCache(data), DataDir: data, Manager: mgr}
	c, err := p.DropIn(ctx, "guest")
	if err != nil {
		t.Fatal(err)
	}
	putChange(t, p.Installs, c)
	sync.Sync(ctx)
	waitFor(t, "drop-in running", func() bool { return status(mgr, "guest").State == StateRunning })
	if err := os.Chmod(dir, 0o770); err != nil { //nolint:gosec // the point of the test
		t.Fatal(err)
	}
	sync.Sync(ctx)
	waitFor(t, "group-writable drop-in stopped", func() bool { return status(mgr, "guest").Name == "" })
	if got := sync.Errors()["guest"]; !strings.Contains(got, "run chmod go-w") {
		t.Fatalf("error %q", got)
	}
}
