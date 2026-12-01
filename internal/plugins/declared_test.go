// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// installRow writes an installed plugin name declaring commands, as a hub
// restarted finds it in its store.
func installRow(t *testing.T, in Installs, name, sum string, commands ...CommandSpec) {
	t.Helper()
	err := in.Put(t.Context(), Installed{
		Entry: IndexEntry{Name: name, Version: "1.0.0", Runtime: RuntimeWasm, SHA256: sum, Commands: commands},
		Tier:  TierCustom, Kind: KindDropIn, Source: "plugins.d/" + name,
		InstalledAt: time.Unix(1, 0), InstalledBy: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
}

var lampCommands = []CommandSpec{
	{Name: "status", Class: policy.Read}, {Name: "turn_on", Class: policy.Safe}, {Name: "reflash", Class: policy.Dangerous},
}

// A hub that restarted knows the class of an installed plugin's command
// from its store before the plugin runs: a safe command stays safe. A
// command it does not declare, a plugin not installed and a revoked one stay
// dangerous and undeclared.
func TestInstalledCommandsKeepTheirClassBeforeTheyRun(t *testing.T) {
	st := testStore(t)
	installs := Installs{Store: st}
	installRow(t, installs, "lamp", strings.Repeat("a", 64), lampCommands...)
	installRow(t, installs, "bad", strings.Repeat("b", 64), lampCommands...)
	if err := installs.Revoke(t.Context(), "bad", strings.Repeat("b", 64), "malware"); err != nil {
		t.Fatal(err)
	}
	installRow(t, installs, "known-bad", strings.Repeat("c", 64), lampCommands...)
	revoked := &RevokedSet{}
	revoked.Add(strings.Repeat("c", 64), "malware")

	mgr, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	// Before Declare, as before this fix: nothing is known, all is dangerous.
	if got, declared := mgr.CommandPolicy("lamp", "turn_on"); got != policy.PluginCommandDangerous || declared {
		t.Fatalf("before Declare: %s, %v", got, declared)
	}
	sync := &RegistrySync{Installs: installs, Manager: mgr, Revoked: revoked}
	if err := sync.Declare(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		plugin, command string
		want            policy.Action
		declared        bool
	}{
		{"lamp", "status", policy.PluginCommandRead, true},
		{"lamp", "turn_on", policy.PluginCommandSafe, true},
		{"lamp", "reflash", policy.PluginCommandDangerous, true},
		{"lamp", "self_destruct", policy.PluginCommandDangerous, false},
		{"nope", "turn_on", policy.PluginCommandDangerous, false},
		{"bad", "turn_on", policy.PluginCommandDangerous, false},
		{"known-bad", "turn_on", policy.PluginCommandDangerous, false},
	} {
		if got, declared := mgr.CommandPolicy(tt.plugin, tt.command); got != tt.want || declared != tt.declared {
			t.Errorf("CommandPolicy(%s, %s) = %s, %v; want %s, %v", tt.plugin, tt.command, got, declared, tt.want, tt.declared)
		}
	}

	// Run under its grant, it is refused as not started, never sent; a
	// plugin not installed is not found.
	pol := policy.NewWithConfig(&memAudit{}, nil, policy.Config{})
	err = pol.Do(t.Context(), policy.Request{ActorKind: policy.ActorAutomation, ActorID: "a", Action: policy.PluginCommandSafe},
		func(ctx context.Context) error {
			_, err := mgr.RunGranted(ctx, "lamp", CommandRequest{Command: "turn_on"})
			return err
		})
	if !errors.Is(err, ErrNotStarted) || !errors.Is(err, ErrUnavailable) || errors.Is(err, policy.ErrDenied) {
		t.Errorf("installed, not started: err = %v, want ErrNotStarted", err)
	}
	if _, err := mgr.RunGranted(t.Context(), "nope", CommandRequest{Command: "turn_on"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("not installed: err = %v, want ErrNotFound", err)
	}

	// Uninstalled, it is forgotten at the next Declare.
	if err := installs.Remove(t.Context(), "lamp"); err != nil {
		t.Fatal(err)
	}
	if err := sync.Declare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, declared := mgr.CommandPolicy("lamp", "turn_on"); got != policy.PluginCommandDangerous || declared {
		t.Errorf("uninstalled: %s, %v", got, declared)
	}
}

// The manifest the plugin runs with wins over its installed row: a row that
// says safe never makes a command the running plugin declares dangerous
// safe, and RunGranted refuses it under a safe grant.
func TestRunningManifestWinsOverTheInstalledRow(t *testing.T) {
	m, err := New(Config{Manifests: []Manifest{helperManifest(t, "p", "good")}})
	if err != nil {
		t.Fatal(err)
	}
	m.SetInstalled(map[string][]CommandSpec{"p": {{Name: "wipe", Class: policy.Safe}, {Name: "format-disk", Class: policy.Safe}}})
	for cmd, want := range map[string]policy.Action{"wipe": policy.PluginCommandDangerous, "format-disk": policy.PluginCommandDangerous} {
		if got, _ := m.CommandPolicy("p", cmd); got != want {
			t.Errorf("CommandPolicy(p, %s) = %s, want %s", cmd, got, want)
		}
	}
	if _, declared := m.CommandPolicy("p", "format-disk"); declared {
		t.Error("a command the running manifest does not declare is declared by the row")
	}
	pol := policy.NewWithConfig(&memAudit{}, nil, policy.Config{})
	err = pol.Do(t.Context(), policy.Request{ActorKind: policy.ActorAutomation, ActorID: "a", Action: policy.PluginCommandSafe},
		func(ctx context.Context) error {
			_, err := m.RunGranted(ctx, "p", CommandRequest{Command: "wipe"})
			return err
		})
	if !errors.Is(err, policy.ErrDenied) {
		t.Errorf("wipe under a safe grant: err = %v, want ErrDenied", err)
	}
}

// AuditArgs reads the manifest RunGranted runs by, never the installed row:
// a release installed but not running here (a rolling update) audits
// nothing, as RunGranted runs nothing, rather than another release's args.
func TestAuditArgsFollowTheRun(t *testing.T) {
	m, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	m.SetInstalled(map[string][]CommandSpec{"p": {{Name: "check", Class: policy.Read, Audit: []string{"node"}}}})
	req := CommandRequest{Command: "check", Args: json.RawMessage(`{"node":"10.0.0.1"}`)}
	if got := m.AuditArgs("p", req); got != nil {
		t.Errorf("AuditArgs of a plugin not running here = %v, want none", got)
	}
	if _, err := m.RunGranted(t.Context(), "p", req); err == nil {
		t.Error("RunGranted ran a plugin that is not running here")
	}
	var nilM *Manager
	if got := nilM.AuditArgs("p", req); got != nil {
		t.Errorf("a nil Manager's AuditArgs = %v", got)
	}
}
