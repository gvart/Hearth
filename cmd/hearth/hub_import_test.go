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
	if err := os.WriteFile(leases, []byte("lease\n"), 0o644); err != nil {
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

func TestBeszelSource(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "beszel.pass")
	if err := os.WriteFile(secret, []byte("pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		opts    hubOptions
		want    bool
		wantErr string
	}{
		{"none", hubOptions{}, false, ""},
		{"env password", hubOptions{beszelURL: "http://beszel:8090", beszelEmail: "e@x", beszelPassword: "pw"}, true, ""},
		{"password file", hubOptions{beszelURL: "http://beszel:8090", beszelEmail: "e@x", beszelPasswordFile: secret}, true, ""},
		{"no email", hubOptions{beszelURL: "http://beszel:8090", beszelPassword: "pw"}, false, "needs --beszel-email"},
		{"no password", hubOptions{beszelURL: "http://beszel:8090", beszelEmail: "e@x"}, false, "set HEARTH_BESZEL_PASSWORD"},
		{"both passwords", hubOptions{beszelURL: "http://b", beszelEmail: "e@x", beszelPassword: "pw", beszelPasswordFile: secret}, false, "not both"},
		{"email without url", hubOptions{beszelEmail: "e@x"}, false, "need --beszel-url"},
		{"bad url", hubOptions{beszelURL: "beszel", beszelEmail: "e@x", beszelPassword: "pw"}, false, "--beszel-url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := beszelSource(tt.opts)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || (c != nil) != tt.want {
				t.Fatalf("beszelSource = %v, %v; want client %v", c, err, tt.want)
			}
			if beszelSnapshotter(nil) != nil {
				t.Error("beszelSnapshotter(nil) is not nil")
			}
		})
	}
}
