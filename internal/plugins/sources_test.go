// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestBuiltinIndexes: the community key is compiled in and parses, so a
// build reads the community index, unless BuiltinIndexesEnv is off.
func TestBuiltinIndexes(t *testing.T) {
	t.Setenv(BuiltinIndexesEnv, "")
	var community *Registry
	for _, r := range builtinIndexes() {
		if r.TierName() == TierCommunity {
			community = r
		}
	}
	if community == nil || community.Source != CommunityIndexURL || len(community.Keys) != 1 {
		t.Fatalf("no community index among the built-in ones: %+v", community)
	}
	t.Setenv(BuiltinIndexesEnv, "off")
	if got := builtinIndexes(); len(got) != 0 {
		t.Fatalf("%s=off: built-in indexes %d, want none", BuiltinIndexesEnv, len(got))
	}
}

// TestIndexNotPublished: a built-in index whose address answers 404 is not
// published yet, and Browse asks again only after BrowseCache; a custom
// index that answers 404, a built-in one whose signature is missing, or one
// the cluster read before, is an error.
func TestIndexNotPublished(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/signed/index.json" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	reg := func(tier, path string) *Registry {
		return &Registry{Name: tier, Tier: tier, Source: srv.URL + path, Keys: []ed25519.PublicKey{key}}
	}

	now := time.Unix(1e9, 0)
	src := &Sources{Builtin: []*Registry{reg(TierCommunity, "/index.json")}, BrowseCache: time.Minute, Now: func() time.Time { return now }}
	for range 2 {
		got, err := src.Browse(t.Context())
		if err != nil || len(got) != 1 || !errors.Is(got[0].Err, ErrIndexNotPublished) {
			t.Fatalf("Browse = %+v, %v; want not published", got, err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("Browse read the unpublished index %d times within BrowseCache, want 1", n)
	}
	now = now.Add(2 * time.Minute)
	if _, err := src.Browse(t.Context()); err != nil || hits.Load() != 2 {
		t.Fatalf("Browse after BrowseCache: %v, reads %d, want 2", err, hits.Load())
	}

	// An index the cluster read before and that is gone now is an error:
	// its revocations may be missing.
	st := testStore(t)
	gone := reg(TierCommunity, "/index.json")
	if err := st.PluginIndexes().RaiseSerial(t.Context(), gone.Source, TierCommunity, 7, nil); err != nil {
		t.Fatal(err)
	}
	read := &Sources{Store: st}
	for _, r := range []*Registry{
		{Source: srv.URL + "/index.json", Keys: []ed25519.PublicKey{key}}, // custom
		reg(TierCommunity, "/signed/index.json"),                          // no signature
		gone,
	} {
		_, _, err := read.Fetch(t.Context(), r)
		if err == nil || errors.Is(err, ErrIndexNotPublished) {
			t.Errorf("Fetch %s (%s) = %v, want an error other than not published", r.Source, r.TierName(), err)
		}
	}
}
