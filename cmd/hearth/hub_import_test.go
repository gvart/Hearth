// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLeaseSources(t *testing.T) {
	dir := t.TempDir()
	leases := filepath.Join(dir, "dnsmasq.leases")
	if err := os.WriteFile(leases, []byte("lease\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		opts    hubOptions
		sources int
		wantErr string
	}{
		{"none", hubOptions{}, 0, ""},
		{"lease files", hubOptions{dhcpLeases: []string{leases, leases}}, 2, ""},
		{"missing lease file", hubOptions{dhcpLeases: []string{filepath.Join(dir, "nope")}}, 0, "--dhcp-leases"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := leaseSources(tt.opts)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || len(got) != tt.sources {
				t.Fatalf("leaseSources = %d sources, %v; want %d", len(got), err, tt.sources)
			}
		})
	}
}

// The built-in Talos integration's environment is no longer read: the hub
// names what is set, for its one startup warning, and never a value.
func TestLegacyTalosEnv(t *testing.T) {
	env := map[string]string{"HEARTH_TALOSCONFIG": "/etc/hearth/talosconfig", "HEARTH_TALOS_NODES": "10.0.0.2"}
	got := legacyTalosEnv(func(k string) string { return env[k] })
	if !slices.Equal(got, []string{"HEARTH_TALOSCONFIG", "HEARTH_TALOS_NODES"}) {
		t.Errorf("legacyTalosEnv = %v", got)
	}
	if got := legacyTalosEnv(func(string) string { return "" }); len(got) != 0 {
		t.Errorf("legacyTalosEnv of nothing = %v", got)
	}
}
