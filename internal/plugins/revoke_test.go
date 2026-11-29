// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// TestRevokedModuleStopsWithinOneRefresh: an index that revokes the SHA-256
// of a running plugin stops it at the next refresh, marks it revoked for
// every master, audits plugin.revoke, and it never starts again; nor can it
// be installed again.
func TestRevokedModuleStopsWithinOneRefresh(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	mgr, audit := startManager(t, policy.Config{})
	revoked := &RevokedSet{}
	sync := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr, Revoked: revoked}
	ref := &Refresher{
		Sources: s.src, Installs: s.plan.Installs, Revoked: revoked, Changed: sync.Sync,
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}),
	}

	e := s.add("guest", "1.0.0", module)
	s.install(ctx, "guest", "1.0.0")
	sync.Sync(ctx)
	waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
	ref.Refresh(ctx) // nothing revoked yet
	if status(mgr, "guest").State != StateRunning {
		t.Fatal("a refresh with no revocation stopped the plugin")
	}

	s.idx.Revoked = []Revocation{{SHA256: e.SHA256, Reason: "exfiltrates the inventory"}}
	s.publish()
	ref.Refresh(ctx)
	waitFor(t, "guest stopped", func() bool { return status(mgr, "guest").Name == "" })
	if got := sync.Errors()["guest"]; !strings.Contains(got, ErrRevoked.Error()) || !strings.Contains(got, "exfiltrates") {
		t.Fatalf("error %q", got)
	}
	in, _, _ := s.plan.Installs.Get(ctx, "guest")
	if in.Revoked != "exfiltrates the inventory" {
		t.Fatalf("row not revoked: %+v", in)
	}
	entries := audit.find(string(policy.PluginRevoke), "allow")
	if len(entries) != 2 || entries[1].Result != "ok" || entries[0].ActorKind != policy.ActorHub || !strings.Contains(string(entries[0].Detail), e.SHA256) {
		t.Fatalf("plugin.revoke audit %+v", entries)
	}
	// Another master, which never saw the index, stops it by the row.
	mgr2, _ := startManager(t, policy.Config{})
	other := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr2}
	other.Sync(ctx)
	if status(mgr2, "guest").Name != "" || !strings.Contains(other.Errors()["guest"], ErrRevoked.Error()) {
		t.Fatalf("another master runs a revoked plugin: %v", other.Errors())
	}
	// A refresh again audits nothing more.
	ref.Refresh(ctx)
	if n := len(audit.find(string(policy.PluginRevoke), "allow")); n != 2 {
		t.Fatalf("%d revocations audited", n)
	}
	// The revoked release cannot be installed again.
	if err := s.plan.Installs.Remove(ctx, "guest"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.plan.Index(ctx, TierCommunity, "guest", "1.0.0"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("install of a revoked release: %v", err)
	}
}

// failingPolicy refuses every action: a revocation must stop the plugin
// all the same.
type failingPolicy struct{}

func (failingPolicy) Do(context.Context, policy.Request, func(context.Context) error) error {
	return errors.New("audit log unavailable")
}

func TestRevocationFailsClosed(t *testing.T) {
	ctx := t.Context()
	module := guestModule(t)
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	mgr, _ := startManager(t, policy.Config{})
	revoked := &RevokedSet{}
	sync := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr, Revoked: revoked}
	e := s.add("guest", "1.0.0", module)
	s.install(ctx, "guest", "1.0.0")
	sync.Sync(ctx)
	waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
	s.idx.Revoked = []Revocation{{Name: "guest", Versions: []string{"1.0.0"}, Reason: "bug"}}
	s.publish()
	(&Refresher{Sources: s.src, Installs: s.plan.Installs, Revoked: revoked, Changed: sync.Sync, Policy: failingPolicy{}}).Refresh(ctx)
	waitFor(t, "guest stopped though the row was not written", func() bool { return status(mgr, "guest").Name == "" })
	if r, ok := revoked.Reason(e.SHA256); !ok || r != "bug" {
		t.Fatalf("revoked set %q %v", r, ok)
	}
}

// TestWhoMayRevokeWhat: an index revokes by name its own plugins only; the
// official index revokes any tier's module by SHA-256, another index only
// its own.
func TestWhoMayRevokeWhat(t *testing.T) {
	mod := sum([]byte("m"))
	com := &Index{Tier: TierCommunity, Revoked: []Revocation{{Name: "p", Versions: []string{"1.0.0"}, Reason: "x"}, {SHA256: mod, Reason: "y"}}}
	off := &Index{Tier: TierOfficial, Revoked: []Revocation{{SHA256: mod, Reason: "malware"}, {Name: "p", Versions: []string{"1.0.0"}, Reason: "z"}}}
	for _, tt := range []struct {
		idx  *Index
		own  bool
		want bool
	}{
		{com, true, true},
		{com, false, false},
		{off, false, true}, // by SHA-256, whatever the tier
		{off, true, true},
	} {
		if _, ok := tt.idx.revokes("p", "1.0.0", mod, tt.own); ok != tt.want {
			t.Errorf("%s own=%v: revokes %v, want %v", tt.idx.Tier, tt.own, ok, tt.want)
		}
	}
	if _, ok := off.revokes("p", "1.0.0", "other", false); ok {
		t.Error("the official index revoked another's plugin by name")
	}
	if _, ok := com.revokes("p", "1.0.1", "other", true); ok {
		t.Error("a revocation of 1.0.0 revoked 1.0.1")
	}
}
