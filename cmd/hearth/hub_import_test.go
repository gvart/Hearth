// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"path/filepath"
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
