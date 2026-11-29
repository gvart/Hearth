// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
)

// TestPluginDropInCommands: reload lists a drop-in, enable runs it, and a
// change on disk shows until it is enabled again.
func TestPluginDropInCommands(t *testing.T) {
	dataDir, _ := initHub(t)
	dir := filepath.Join(plugins.DropInsDir(dataDir), "lamp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plugins.DropInsDir(dataDir), 0o700); err != nil { //nolint:gosec // a directory
		t.Fatal(err)
	}
	man := "protocol: 1\nname: lamp\nversion: 1.0.0\nruntime: wasm\ncommand: ./lamp.wasm\ncapabilities: [command]\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.DropInManifest), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lamp.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := execute(t, "plugin", "reload", "--data-dir", dataDir); err != nil || !strings.Contains(out, "not enabled") {
		t.Fatalf("reload = %v\n%s", err, out)
	}
	if out, err := execute(t, "plugin", "enable", "lamp", "--yes", "--data-dir", dataDir); err != nil || !strings.Contains(out, "Enable lamp 1.0.0") ||
		!strings.Contains(out, "Drop-in") {
		t.Fatalf("enable = %v\n%s", err, out)
	}
	if out, err := execute(t, "plugin", "reload", "--data-dir", dataDir); err != nil || !strings.Contains(out, "enabled") || strings.Contains(out, "not enabled") {
		t.Fatalf("reload = %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := execute(t, "plugin", "reload", "--data-dir", dataDir); err != nil || !strings.Contains(out, "changed on disk") {
		t.Fatalf("reload after a change = %v\n%s", err, out)
	}
	if out, err := execute(t, "plugin", "enable", "lamp", "--yes", "--data-dir", dataDir); err != nil || !strings.Contains(out, "Approve again") {
		t.Fatalf("enable again = %v\n%s", err, out)
	}
	if _, err := execute(t, "plugin", "enable", "lamp", "--yes", "--data-dir", dataDir); err == nil {
		t.Fatal("enabled an unchanged drop-in twice")
	}
}
