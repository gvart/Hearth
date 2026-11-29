// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// An instance's keys stay within its quota, are its own, and go with the
// instance and with the plugin: a new install of the name starts with none.
func TestPluginKV(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	kv := s.PluginKV()
	install := func() {
		t.Helper()
		if err := s.PluginInstalls().Set(ctx, PluginInstall{
			Name: "pve", Tier: "custom", Kind: "repo", Source: "github.com/acme/pve", Version: "1.0.0", SHA256: "ab",
			Entry: []byte(`{}`), InstalledAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := kv.Put(ctx, "pve", "a", "k", []byte("v"), 64); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a key of a plugin not installed: %v", err)
	}
	install()
	if err := s.PluginInstances().Set(ctx, PluginInstance{Plugin: "pve", Instance: "a", Settings: []byte(`{}`), UpdatedAt: time.Now()}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"node/1", "node/2", "other"} {
		if err := kv.Put(ctx, "pve", "a", k, []byte("0123456789"), 64); err != nil {
			t.Fatalf("put %s: %v", k, err)
		}
	}
	// 3 × (6 or 5 + 10) = 47 bytes: a replaced key counts once.
	if err := kv.Put(ctx, "pve", "a", "node/1", []byte("0123456789abcdef"), 64); err != nil {
		t.Fatalf("replace within the quota: %v", err)
	}
	if err := kv.Put(ctx, "pve", "a", "big", make([]byte, 20), 64); !errors.Is(err, ErrKVQuota) {
		t.Fatalf("put past the quota: %v", err)
	}
	if v, ok, err := kv.Get(ctx, "pve", "a", "node/1"); err != nil || !ok || string(v) != "0123456789abcdef" {
		t.Fatalf("get = %q %v %v", v, ok, err)
	}
	if _, ok, _ := kv.Get(ctx, "pve", "b", "node/1"); ok {
		t.Fatal("instance b reads instance a's key")
	}
	if l, _ := kv.List(ctx, "pve", "a", "node/"); !slices.Equal(l, []string{"node/1", "node/2"}) {
		t.Fatalf("list node/ = %v", l)
	}
	if err := kv.Delete(ctx, "pve", "a", "other"); err != nil {
		t.Fatal(err)
	}
	if err := kv.Delete(ctx, "pve", "a", "never"); err != nil {
		t.Fatalf("delete a key not there: %v", err)
	}
	// A deleted key no longer counts: 22 + 16 + 23 = 61 bytes.
	if err := kv.Put(ctx, "pve", "a", "big", make([]byte, 20), 64); err != nil {
		t.Fatalf("put once a key was deleted: %v", err)
	}
	// Keys count in bytes, not characters: "éé" is 4 bytes, 65 in all.
	if err := kv.Put(ctx, "pve", "a", "éé", []byte{}, 64); !errors.Is(err, ErrKVQuota) {
		t.Fatalf("a 4-byte key past the quota by its bytes: %v", err)
	}
	// A stored key counts in bytes too: with "éé" stored (65 bytes, 63
	// characters), one more byte is past 65.
	if err := kv.Put(ctx, "pve", "a", "éé", []byte{}, 100); err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, "pve", "a", "x", []byte{}, 65); !errors.Is(err, ErrKVQuota) {
		t.Fatalf("stored keys counted by characters: %v", err)
	}
	if err := kv.Delete(ctx, "pve", "a", "éé"); err != nil {
		t.Fatal(err)
	}
	if err := kv.Delete(ctx, "pve", "a", "big"); err != nil {
		t.Fatal(err)
	}
	if err := s.PluginInstances().Remove(ctx, "pve", "a"); err != nil {
		t.Fatal(err)
	}
	if l, _ := kv.List(ctx, "pve", "a", ""); len(l) != 0 {
		t.Fatalf("keys after the instance's removal: %v", l)
	}
	// A key of an instance with no row (instance default) goes with the plugin.
	if err := kv.Put(ctx, "pve", "default", "k", []byte("v"), 64); err != nil {
		t.Fatal(err)
	}
	if err := s.PluginInstalls().Remove(ctx, "pve"); err != nil {
		t.Fatal(err)
	}
	install()
	if l, _ := kv.List(ctx, "pve", "default", ""); len(l) != 0 {
		t.Fatalf("a new install of the name inherits keys: %v", l)
	}
}
