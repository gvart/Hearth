// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestPluginInstalls(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	r := s.PluginInstalls()
	now := time.UnixMilli(1_700_000_000_000)
	p := PluginInstall{
		Name: "lamp", Tier: "community", Kind: "index", Source: "community", Repo: "github.com/o/lamp", RepoID: 42,
		Tag: "v1.0.0", Version: "1.0.0", SHA256: "aa", Entry: []byte(`{"name":"lamp"}`), ModuleURL: "https://x/l.wasm",
		Holder: "hub-a", InstalledAt: now, InstalledBy: "web/10.0.0.1",
	}
	if err := r.Set(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, ok, err := r.Get(ctx, "lamp")
	if err != nil || !ok || got.RepoID != 42 || got.Tier != "community" || string(got.Settings) != "{}" || !got.InstalledAt.Equal(now) {
		t.Fatalf("get = %+v %v %v", got, ok, err)
	}
	// A revocation names the module it revokes: another is untouched.
	if err := r.Revoke(ctx, "lamp", "bb", "bad"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.Get(ctx, "lamp"); got.Revoked != "" {
		t.Fatalf("revoked by another module's revocation: %q", got.Revoked)
	}
	if err := r.Revoke(ctx, "lamp", "aa", "known malicious"); err != nil {
		t.Fatal(err)
	}
	// Revoked again, for another reason: the first stays.
	if err := r.Revoke(ctx, "lamp", "aa", "other"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.Get(ctx, "lamp"); got.Revoked != "known malicious" {
		t.Fatalf("revoked = %q", got.Revoked)
	}
	// Writing the install again (a settings change) does not undo it.
	p.Settings = []byte(`{"args":["-v"]}`)
	if err := r.Set(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.Get(ctx, "lamp"); got.Revoked != "known malicious" {
		t.Fatalf("revoked after a write of the install = %q", got.Revoked)
	}
	if err := r.Remove(ctx, "lamp"); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(ctx, "lamp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove = %v", err)
	}
	if list, _ := r.List(ctx); len(list) != 0 {
		t.Fatalf("list = %+v", list)
	}
	// Removed and installed again, the module is still revoked.
	if err := r.Set(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.Get(ctx, "lamp"); got.Revoked != "known malicious" {
		t.Fatalf("revoked after a reinstall = %q", got.Revoked)
	}
	if reason, ok, err := r.Revocation(ctx, "aa"); err != nil || !ok || reason != "known malicious" {
		t.Fatalf("revocation = %q %v %v", reason, ok, err)
	}
	if _, ok, err := r.Revocation(ctx, "cc"); err != nil || ok {
		t.Fatalf("revocation of a module never revoked = %v %v", ok, err)
	}
	if err := r.Set(ctx, PluginInstall{Name: "x"}); err == nil {
		t.Fatal("an install without a tier was stored")
	}
}

// A revocation on one side of a partition, and a newer write of the same
// install on the other (a settings change), merged in either order: the
// module stays revoked on both. A new module is not.
func TestPluginRevocationSurvivesAPartition(t *testing.T) {
	ctx := t.Context()
	start := time.Unix(1_700_000_000, 0)
	a, b := openMember(t, "a", start), openMember(t, "b", start.Add(30*time.Second))
	set := SetPluginInstall{
		Name: "lamp", Tier: "community", Kind: "index", Source: "community", Version: "1.0.0", SHA256: "aa",
		Entry: `{"name":"lamp"}`, Settings: "{}", InstalledAt: 1,
	}
	installed := write(t, a, set)
	if err := b.Merge(ctx, installed); err != nil {
		t.Fatal(err)
	}
	// Partitioned: a revokes it; b, with a newer clock, reconfigures it.
	revoked := write(t, a, RevokePluginInstall{Name: "lamp", SHA256: "aa", Reason: "bad", At: 2})
	set.Settings = `{"args":["-v"]}`
	reconfigured := write(t, b, set)
	// Healed, in both orders.
	if err := a.Merge(ctx, reconfigured); err != nil {
		t.Fatal(err)
	}
	if err := b.Merge(ctx, revoked); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Store{"a": a, "b": b} {
		got, ok, err := s.PluginInstalls().Get(ctx, "lamp")
		if err != nil || !ok || got.Revoked != "bad" || string(got.Settings) != `{"args":["-v"]}` {
			t.Fatalf("%s: lamp after the heal = %+v %v %v; want the new settings, revoked", name, got, ok, err)
		}
	}
	// A replacement module installed after is not revoked.
	set.SHA256 = "bb"
	if err := a.Merge(ctx, write(t, b, set)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := a.PluginInstalls().Get(ctx, "lamp"); got.Revoked != "" {
		t.Fatalf("a new module is revoked: %q", got.Revoked)
	}
}

func TestPluginIndexesSerialOnlyRises(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	r := s.PluginIndexes()
	const url = "https://x/index.json"
	if err := r.Set(ctx, PluginIndex{URL: url, Tier: "custom", Keys: []string{"k"}, AddedBy: "web/a"}); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseSerial(ctx, url, "custom", 7, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseSerial(ctx, url, "custom", 3, nil); err != nil {
		t.Fatal(err)
	}
	// A Set with a lower serial keeps the higher one too.
	if err := r.Set(ctx, PluginIndex{URL: url, Tier: "custom", Keys: []string{"k"}, Serial: 1}); err != nil {
		t.Fatal(err)
	}
	ix, ok, err := r.Get(ctx, url)
	if err != nil || !ok || ix.Serial != 7 || len(ix.Keys) != 1 {
		t.Fatalf("get = %+v %v %v", ix, ok, err)
	}
	// A built-in index gets a row of its serial on first sight, with the
	// names it lists.
	if err := r.RaiseSerial(ctx, "https://official/index.json", "official", 5, []string{"proxmox", "relay"}); err != nil {
		t.Fatal(err)
	}
	if ix, ok, _ := r.Get(ctx, "https://official/index.json"); !ok || !slices.Equal(ix.Names, []string{"proxmox", "relay"}) {
		t.Fatalf("official row = %+v", ix)
	}
	if list, _ := r.List(ctx); len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	// Removed, the index keeps its serial: added again, it accepts no older
	// copy than the cluster read.
	if err := r.Remove(ctx, url); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.Get(ctx, url); ok {
		t.Fatal("a removed index is listed")
	}
	if held, err := r.HighestSerial(ctx, url); err != nil || held != 7 {
		t.Fatalf("serial of a removed index = %d %v; want 7", held, err)
	}
	if err := r.Set(ctx, PluginIndex{URL: url, Tier: "custom", Keys: []string{"k"}, Serial: 2}); err != nil {
		t.Fatal(err)
	}
	if ix, _, _ := r.Get(ctx, url); ix.Serial != 7 {
		t.Fatalf("serial of an index added again = %d; want 7", ix.Serial)
	}
}
