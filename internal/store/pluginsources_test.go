// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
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
	// A revocation names the release it revokes: another is untouched.
	if err := r.Revoke(ctx, "lamp", "bb", "bad"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke of another release = %v", err)
	}
	if err := r.Revoke(ctx, "lamp", "aa", "known malicious"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := r.Get(ctx, "lamp"); got.Revoked != "known malicious" {
		t.Fatalf("revoked = %q", got.Revoked)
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
	if err := r.Set(ctx, PluginInstall{Name: "x"}); err == nil {
		t.Fatal("an install without a tier was stored")
	}
}

func TestPluginIndexesSerialOnlyRises(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	r := s.PluginIndexes()
	if err := r.Set(ctx, PluginIndex{URL: "https://x/index.json", Tier: "custom", Keys: []string{"k"}, AddedBy: "web/a"}); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseSerial(ctx, "https://x/index.json", "custom", 7); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseSerial(ctx, "https://x/index.json", "custom", 3); err != nil {
		t.Fatal(err)
	}
	// A Set with a lower serial keeps the higher one too.
	if err := r.Set(ctx, PluginIndex{URL: "https://x/index.json", Tier: "custom", Keys: []string{"k"}, Serial: 1}); err != nil {
		t.Fatal(err)
	}
	ix, ok, err := r.Get(ctx, "https://x/index.json")
	if err != nil || !ok || ix.Serial != 7 || len(ix.Keys) != 1 {
		t.Fatalf("get = %+v %v %v", ix, ok, err)
	}
	// A built-in index gets a row of its serial on first sight.
	if err := r.RaiseSerial(ctx, "https://official/index.json", "official", 5); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.List(ctx); len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	if err := r.Remove(ctx, "https://x/index.json"); err != nil {
		t.Fatal(err)
	}
}
