// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"testing"
	"time"
)

// An instance belongs to its install: none is written for a plugin not
// installed, and every one goes with the plugin's removal. One a master
// wrote concurrently with the removal, which the cascade missed, does not
// pass to the next install of the name; nor does a secret an earlier
// instance of the same id left.
func TestPluginInstancesFollowTheirInstall(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	install := func() {
		t.Helper()
		if err := s.PluginInstalls().Set(ctx, PluginInstall{
			Name: "pve", Tier: "custom", Kind: "repo", Source: "github.com/acme/pve", Version: "1.0.0", SHA256: "ab",
			Entry: []byte(`{}`), InstalledAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	inst := PluginInstance{Plugin: "pve", Instance: "a", Settings: []byte(`{}`), UpdatedAt: time.Now()}
	secret := []PluginSecret{{Field: "token", Sealed: []byte{1}}}
	if err := s.PluginInstances().Set(ctx, inst, true, secret, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an instance of a plugin not installed: %v", err)
	}

	install()
	if err := s.PluginInstances().Set(ctx, inst, true, secret, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.PluginInstalls().Remove(ctx, "pve"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.PluginInstances().List(ctx, "pve"); len(l) != 0 {
		t.Fatalf("instances after the plugin's removal: %+v", l)
	}
	if l, _ := s.PluginInstances().Secrets(ctx, "pve", "a"); len(l) != 0 {
		t.Fatal("secrets after the plugin's removal")
	}
	if err := s.PluginInstances().Set(ctx, inst, false, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an update after the plugin's removal: %v", err)
	}

	// The race: an instance written on a master that had not yet seen the
	// removal, merged after it. Its rows outlive the install.
	install()
	if err := s.PluginInstances().Set(ctx, inst, true, secret, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE plugin_installs SET _deleted = 1 WHERE name = 'pve'`); err != nil {
		t.Fatal(err)
	}
	install() // by another publisher, say: it takes none of them
	if l, _ := s.PluginInstances().List(ctx, "pve"); len(l) != 0 {
		t.Fatalf("a new install inherited instances: %+v", l)
	}
	if l, _ := s.PluginInstances().Secrets(ctx, "pve", "a"); len(l) != 0 {
		t.Fatal("a new install inherited secrets")
	}

	// A secret left of an earlier instance of the id: a create drops it.
	if err := s.PluginInstances().Set(ctx, inst, true, secret, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE plugin_instances SET _deleted = 1 WHERE id = 'pve/a'`); err != nil {
		t.Fatal(err)
	}
	if err := s.PluginInstances().Set(ctx, inst, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.PluginInstances().Get(ctx, "pve", "a"); len(got.Secrets) != 0 {
		t.Fatalf("a new instance inherited secrets %v", got.Secrets)
	}
}
