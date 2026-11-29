// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
)

// fireOnce runs automation a once on a runtime of kinds, granted the
// dangerous actions of granted.
func fireOnce(t *testing.T, a *Automation, kinds Kinds, granted ...string) (*recorder, *auditLog) {
	t.Helper()
	rec, audit := &recorder{}, &auditLog{}
	rt := New(Config{Kinds: kinds, Policy: policy.NewWithConfig(audit, nil, policy.Config{DangerousAutomations: granted}), Runs: rec})
	ctx, cancel := context.WithCancel(context.Background())
	rt.reconcile(ctx, []*Automation{a})
	t.Cleanup(func() {
		cancel()
		rt.reconcile(ctx, nil)
	})
	if err := rt.Fire(a.ID, "go"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run recorded", func() bool { return len(rec.all()) == 1 })
	return rec, audit
}

// An automation loaded while its plugin was not running yet, as at a hub's
// start, runs a safe command as safe once the plugin runs: the class is the
// manifest's now, not the one known when the file loaded.
func TestPluginCommandClassFollowsThePluginOnceItRuns(t *testing.T) {
	pl := &fakePlugins{}
	kinds := actionKinds(ActionDeps{Plugins: pl})
	a, err := Parse("test.yaml", []byte(pluginAutomation("turn_on")), kinds)
	if err != nil {
		t.Fatal(err)
	}
	pl.classes = lampPlugins().classes // the plugin started
	rec, audit := fireOnce(t, a, kinds)
	if run := rec.all()[0]; run.Status != StatusSucceeded {
		t.Fatalf("run = %+v, want succeeded", run)
	}
	if es := audit.all(); len(es) != 1 || es[0].Action != string(policy.PluginCommandSafe) || es[0].Decision != policy.Allow {
		t.Errorf("audit = %+v, want one allowed %s", es, policy.PluginCommandSafe)
	}
}

// On a hub that restarted, before an installed plugin runs: a safe command
// is decided as safe, allowed, and fails, not sent, as not started (the
// next run tries again); it is never denied as a dangerous one. A command
// the installed manifest does not declare, and a plugin not installed, are
// still denied; a dangerous command still needs the automation's grant.
func TestPluginCommandBeforeTheInstalledPluginStarts(t *testing.T) {
	mgr, err := plugins.New(plugins.Config{})
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetInstalled(map[string][]plugins.CommandSpec{"lamp": {
		{Name: "turn_on", Class: policy.Safe}, {Name: "reflash", Class: policy.Dangerous},
	}})
	run := func(t *testing.T, yaml string, granted ...string) (store.AutomationRun, []store.AuditEntry) {
		t.Helper()
		kinds := actionKinds(ActionDeps{Plugins: mgr})
		a, err := Parse("test.yaml", []byte(yaml), kinds)
		if err != nil {
			t.Fatal(err)
		}
		rec, audit := fireOnce(t, a, kinds, granted...)
		return rec.all()[0], audit.all()
	}

	r, es := run(t, pluginAutomation("turn_on"))
	if r.Status != StatusFailed || !strings.Contains(r.Error, "not started") {
		t.Errorf("safe command: run = %+v, want failed as not started", r)
	}
	if len(es) != 1 || es[0].Action != string(policy.PluginCommandSafe) || es[0].Decision != policy.Allow {
		t.Errorf("safe command: audit = %+v, want one allowed %s", es, policy.PluginCommandSafe)
	}

	for _, tt := range []struct {
		name, yaml string
		granted    []string
	}{
		{"undeclared, even when granted", pluginAutomation("self_destruct"), []string{"lamp-auto"}},
		{"not installed, even when granted", strings.Replace(pluginAutomation("turn_on"), "plugin: lamp", "plugin: nope", 1), []string{"lamp-auto"}},
		{"dangerous without a grant", pluginAutomation("reflash"), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, es := run(t, tt.yaml, tt.granted...)
			if r.Status != StatusDenied {
				t.Errorf("run = %+v, want denied", r)
			}
			if len(es) != 1 || es[0].Decision != policy.Deny || es[0].Action != string(policy.PluginCommandDangerous) {
				t.Errorf("audit = %+v, want one denied %s", es, policy.PluginCommandDangerous)
			}
		})
	}

	// Granted, the dangerous command is allowed, and fails as not started.
	r, es = run(t, pluginAutomation("reflash"), "lamp-auto")
	if r.Status != StatusFailed || len(es) != 1 || es[0].Decision != policy.Allow || es[0].Action != string(policy.PluginCommandDangerous) {
		t.Errorf("granted dangerous command: run = %+v, audit = %+v", r, es)
	}
}
