// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginCheckArchive: the hidden command an upgrading agent runs with the
// new binary refuses what this binary does not pin. The pin checks
// themselves are internal/plugins' TestCheckArchive.
func TestPluginCheckArchive(t *testing.T) {
	cmd := newPluginCmd()
	check, _, err := cmd.Find([]string{"check-archive"})
	if err != nil || check.Name() != "check-archive" || !check.Hidden {
		t.Fatalf("check-archive: %v, hidden %v", err, check.Hidden)
	}
	p := filepath.Join(t.TempDir(), "hearth-plugins_0.0.0.tar.gz")
	if err := os.WriteFile(p, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"check-archive", p}, {"check-archive", filepath.Join(t.TempDir(), "missing")}} {
		cmd := newPluginCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if err == nil {
			t.Fatalf("%v: accepted: %s", args, out.String())
		}
		// Without `task plugins:build` this binary pins no archive; with it,
		// neither file is one.
		if !strings.Contains(err.Error(), "pins no plugins archive") && !strings.Contains(err.Error(), "refused") &&
			!strings.Contains(err.Error(), "no such file") {
			t.Fatalf("%v: %v", args, err)
		}
	}
}
