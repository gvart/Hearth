// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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

func (failingPolicy) Check(policy.Request) (string, string) {
	return policy.Deny, "audit log unavailable"
}

func (failingPolicy) RecordEnd(context.Context, policy.Request, string, map[string]any) error {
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

// TestRevokedStopsWhenInstallsCannotBeRead: a sync that cannot read the
// installs keeps what runs running, but still stops a module revoked,
// whether this hub learned it or the cluster recorded it.
func TestRevokedStopsWhenInstallsCannotBeRead(t *testing.T) {
	for _, tt := range []struct {
		name   string
		revoke func(t *testing.T, s *testSource, revoked *RevokedSet, e IndexEntry)
	}{
		{"learned here, the store closed", func(t *testing.T, s *testSource, revoked *RevokedSet, e IndexEntry) {
			revoked.Add(e.SHA256, "bug")
			if err := s.plan.Installs.Store.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{"recorded by another master, the row unreadable", func(t *testing.T, s *testSource, _ *RevokedSet, e IndexEntry) {
			ctx := t.Context()
			st := s.plan.Installs.Store
			row, _, err := st.PluginInstalls().Get(ctx, "guest")
			if err != nil {
				t.Fatal(err)
			}
			row.Entry = []byte(`"not an entry"`)
			if err := st.PluginInstalls().Set(ctx, row); err != nil {
				t.Fatal(err)
			}
			if err := st.PluginInstalls().Revoke(ctx, "guest", e.SHA256, "bug"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			s := newTestSource(t, testStore(t), TierCommunity)
			mgr, _ := startManager(t, policy.Config{})
			revoked := &RevokedSet{}
			sync := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr, Revoked: revoked}
			e := s.add("guest", "1.0.0", guestModule(t))
			s.install(ctx, "guest", "1.0.0")
			sync.Sync(ctx)
			waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
			tt.revoke(t, s, revoked, e)
			sync.Sync(ctx)
			waitFor(t, "guest stopped", func() bool { return status(mgr, "guest").Name == "" })
			// The installs were not read: the plugin stopped on the
			// revocation alone.
			if errs := sync.Errors(); errs[""] == "" || !strings.Contains(errs["guest"], ErrRevoked.Error()) {
				t.Fatalf("errors %v", errs)
			}
		})
	}
}

// TestBrowseReusesARecentRead: Browse opened again within BrowseCacheFor
// reads no index; after it, or on an install, it reads it again.
func TestBrowseReusesARecentRead(t *testing.T) {
	ctx := t.Context()
	s := newTestSource(t, testStore(t), TierCommunity)
	now := time.Now()
	s.src.Now, s.src.BrowseCache = func() time.Time { return now }, BrowseCacheFor
	s.add("p", "1.0.0", []byte("m"))
	serial := func(browse bool) int64 {
		t.Helper()
		fetch := s.src.FetchAll
		if browse {
			fetch = s.src.Browse
		}
		got, err := fetch(ctx)
		if err != nil || len(got) != 1 || got[0].Err != nil {
			t.Fatalf("fetch = %+v %v", got, err)
		}
		return got[0].Index.Serial
	}
	first := serial(true)
	s.publish()
	if got := serial(true); got != first {
		t.Fatalf("serial %d within the cache window, want %d", got, first)
	}
	now = now.Add(BrowseCacheFor)
	if got := serial(true); got != first+1 {
		t.Fatalf("serial %d after the window, want %d", got, first+1)
	}
	s.publish()
	if got := serial(false); got != first+2 {
		t.Fatalf("serial %d uncached, want %d", got, first+2)
	}
}

// TestRevokedModuleRefusedFromEverySource: a module the cluster recorded
// revoked is refused from a release and as a drop-in too.
func TestRevokedModuleRefusedFromEverySource(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	module := []byte("\x00asm\x01\x00\x00\x00")
	ins := Installs{Store: st}
	if err := ins.Revoke(ctx, "lamp", sum(module), "malware"); err != nil {
		t.Fatal(err)
	}
	p := Planner{Installs: ins, Sources: &Sources{Store: st}, DataDir: tempDir(t)}
	writeDropIn(t, p.DataDir, "lamp", module)
	if _, err := p.DropIn(ctx, "lamp"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("drop-in of a revoked module: %v", err)
	}
	rel := RepoRelease{Repo: "github.com/o/lamp", RepoID: 1, Tag: "v1", Entry: testEntry("lamp", "1.0.0", "lamp.wasm", module), Module: module}
	if _, err := p.fromRepo(ctx, policy.PluginRegistryInstall, rel, nil); !errors.Is(err, ErrRevoked) {
		t.Fatalf("release of a revoked module: %v", err)
	}
}
