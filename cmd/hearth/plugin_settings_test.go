// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// TestPluginRegistrySettingsCommands installs a plugin with settings,
// changes them, and updates it keeping them: every host added shown, each
// change audited with it, invalid hosts refused.
func TestPluginRegistrySettingsCommands(t *testing.T) {
	dataDir, _ := initHub(t)
	pub := t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "signing.key")
	out, err := execute(t, "plugin", "index", "keygen", "--key-file", keyFile)
	if err != nil {
		t.Fatal(err)
	}
	key := regexp.MustCompile(`index add --key\): (\S+)`).FindStringSubmatch(out)[1]
	index := writeTestIndex(t, pub, "1.0.0", "1.1.0")
	if out, err := execute(t, "plugin", "index", "sign", index, "--key-file", keyFile); err != nil {
		t.Fatalf("sign = %v\n%s", err, out)
	}
	if out, err := execute(t, "plugin", "index", "add", index, "--key", key, "--data-dir", dataDir); err != nil {
		t.Fatalf("index add = %v\n%s", err, out)
	}
	regFlags := []string{"--data-dir", dataDir}
	st := plugins.Installs{Store: openStore(t, dataDir)}

	for _, bad := range [][]string{{"--allow-host", "*.lan:80"}, {"--allow-host", "relay"}, {"--arg", "x", "--no-args"}} {
		if _, err := execute(t, append(append([]string{"plugin", "install", "lamp", "--yes"}, bad...), regFlags...)...); err == nil {
			t.Fatalf("install %v installed", bad)
		}
	}
	if l, _ := st.List(t.Context()); len(l) != 0 {
		t.Fatalf("installed %+v", l)
	}

	out, err = execute(t, append([]string{
		"plugin", "install", "lamp", "--yes", "--version", "1.0.0",
		"--allow-host", "Relay.lan:8080", "--drop-host", "192.0.2.9:80", "--arg", "--relay", "--arg", "192.168.1.50",
	}, regFlags...)...)
	if err != nil || !strings.Contains(out, "Added by you") || !strings.Contains(out, "relay.lan:8080 (the index does not grant it)") ||
		!strings.Contains(out, "Dropped by you") || !strings.Contains(out, `["--relay" "192.168.1.50"]`) {
		t.Fatalf("install with settings = %v\n%s", err, out)
	}
	in, _, _ := st.Get(t.Context(), "lamp")
	if got := plugins.HTTPAllow(in.Effective().Host); len(got) != 1 || got[0] != "relay.lan:8080" {
		t.Fatalf("installed hosts %v", got)
	}

	if out, err := execute(t, "plugin", "settings", "lamp", "--yes", "--data-dir", dataDir, "--allow-host", "relay.lan:8080"); err == nil {
		t.Fatalf("unchanged settings = %s", out)
	}
	if _, err := execute(t, "plugin", "settings", "lamp", "--yes", "--data-dir", dataDir, "--allow-host", "*:1"); err == nil {
		t.Fatal("settings with a wildcard host changed")
	}
	out, err = execute(t, "plugin", "settings", "lamp", "--yes", "--data-dir", dataDir, "--allow-host", "10.0.0.9:80", "--no-args")
	if err != nil || !strings.Contains(out, "10.0.0.9:80 (the index does not grant it)") {
		t.Fatalf("settings = %v\n%s", err, out)
	}
	in, _, _ = st.Get(t.Context(), "lamp")
	if len(in.Settings.AddHosts) != 2 || in.Settings.Args == nil || len(*in.Settings.Args) != 0 || in.Entry.Version != "1.0.0" {
		t.Fatalf("settings %+v", in.Settings)
	}

	// An update keeps the settings, shown again.
	out, err = execute(t, append([]string{"plugin", "update", "lamp", "--yes", "--drop-host", "10.0.0.9:80"}, regFlags...)...)
	if err != nil || !strings.Contains(out, "relay.lan:8080 (the index does not grant it)") || strings.Contains(out, "10.0.0.9:80") {
		t.Fatalf("update = %v\n%s", err, out)
	}
	in, _, _ = st.Get(t.Context(), "lamp")
	if in.Entry.Version != "1.1.0" || len(in.Settings.AddHosts) != 1 || len(in.Settings.DropHosts) != 1 {
		t.Fatalf("updated %+v", in)
	}
	out, err = execute(t, append([]string{"plugin", "update", "lamp", "--yes", "--version", "1.0.0", "--allow-downgrade", "--reset-settings"}, regFlags...)...)
	if err != nil || !strings.Contains(out, "DOWNGRADE 1.1.0 to lamp 1.0.0") || strings.Contains(out, "Added by you") {
		t.Fatalf("downgrade = %v\n%s", err, out)
	}
	if in, _, _ = st.Get(t.Context(), "lamp"); !in.Settings.IsZero() {
		t.Fatalf("reset settings %+v", in.Settings)
	}

	all, err := openStore(t, dataDir).Audit().List(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var settings, downgrade int
	for _, e := range all {
		if e.Action == string(policy.PluginRegistrySettings) && e.Decision == policy.Allow &&
			strings.Contains(string(e.Detail), `"added_hosts":["10.0.0.9:80","relay.lan:8080"]`) {
			settings++
		}
		if e.Action == string(policy.PluginRegistryUpdate) && strings.Contains(string(e.Detail), `"downgrade":true`) {
			downgrade++
		}
	}
	if settings != 1 || downgrade != 1 {
		t.Fatalf("audit: %d settings, %d downgrades", settings, downgrade)
	}
}
