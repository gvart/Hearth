// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/seal"
	"github.com/gvart/hearth/internal/store"
)

// A hub CA rotation re-seals the secrets of plugin instances with the new
// CA's key: the store lists them among its sealed secrets, and after the
// rotation they still open, bound to their row.
func TestResealPluginSecrets(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir()+"/hub.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	sealer, err := seal.New(oldKey, plugins.SecretSealInfo)
	if err != nil {
		t.Fatal(err)
	}
	id := store.PluginSecretID("pve", "a", "token")
	sealed, err := sealer.Seal(id, []byte("tok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PluginInstalls().Set(ctx, store.PluginInstall{
		Name: "pve", Tier: "custom", Kind: "repo", Version: "1.0.0", SHA256: "ab", Entry: []byte(`{}`), InstalledAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.PluginInstances().Set(ctx, store.PluginInstance{
		Plugin: "pve", Instance: "a", Settings: []byte(`{}`), UpdatedAt: time.Now(),
	}, true, []store.PluginSecret{{Field: "token", Sealed: sealed}}, nil); err != nil {
		t.Fatal(err)
	}
	all, err := st.CARotations().Sealed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mine []store.SealedSecret
	for _, s := range all {
		if s.Table == store.SealedPluginSecrets {
			mine = append(mine, s)
		}
	}
	if len(mine) != 1 || mine[0].ID != id {
		t.Fatalf("sealed plugin secrets = %+v", mine)
	}
	if err := sealer.SetSecrets(newKey, oldKey); err != nil {
		t.Fatal(err)
	}
	s := &hubSealers{plugin: sealer}
	out, err := s.reseal(ctx, mine)
	if err != nil || len(out) != 1 {
		t.Fatalf("reseal = %+v, %v", out, err)
	}
	if err := sealer.SetSecrets(newKey); err != nil {
		t.Fatal(err)
	}
	if got, err := sealer.Open(id, out[0].Resealed); err != nil || string(got) != "tok" {
		t.Fatalf("open after rotation = %q, %v", got, err)
	}
}
