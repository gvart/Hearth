// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

func newTestPluginManager(t *testing.T) *plugins.Manager {
	t.Helper()
	m, err := plugins.New(plugins.Config{Policy: policy.NewWithConfig(newTestStore(t).Audit(), nil, policy.Config{})})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestPluginForwardRefusesNonMasters: a forwarded plugin command goes only
// to a live master, never itself; and the handler serves only what another
// master sent over the link.
func TestPluginForwardRefusesNonMasters(t *testing.T) {
	m := newTestPluginManager(t)
	h := pluginsMasterHandler(m, slog.New(slog.DiscardHandler), func(context.Context) string { return "" })
	dialled := false
	masters := &linkMasters{self: "b", live: []string{"b", "a"}, handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialled = true
		h.ServeHTTP(w, r)
	})}
	f := PluginForwarder{Masters: masters}
	fw := plugins.Forwarded{Plugin: "p", Request: plugins.CommandRequest{Command: "x"}, Class: policy.Read}
	for _, master := range []string{"storage-1", "b", ""} {
		if _, err := f.ForwardCommand(t.Context(), master, fw); !errors.Is(err, plugins.ErrUnavailable) || dialled {
			t.Errorf("forward to %q: %v (dialled %v), want refused without a dial", master, err, dialled)
		}
	}
	// A live master, but the request did not come over the link: refused.
	if _, err := f.ForwardCommand(t.Context(), "a", fw); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("forward without a master peer: %v, want denied", err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/status", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("status read without a master peer: %d", rec.Code)
	}
}

// TestPluginForwardCarriesErrors: an error on the master the command went to
// comes back matching its kind.
func TestPluginForwardCarriesErrors(t *testing.T) {
	m := newTestPluginManager(t)
	h := pluginsMasterHandler(m, slog.New(slog.DiscardHandler), func(context.Context) string { return "b" })
	f := PluginForwarder{Masters: &linkMasters{self: "b", live: []string{"a", "b"}, handler: h}}
	_, err := f.ForwardCommand(t.Context(), "a", plugins.Forwarded{Plugin: "p", Request: plugins.CommandRequest{Command: "x"}})
	if !errors.Is(err, plugins.ErrUnavailable) || !strings.Contains(err.Error(), "does not run on this hub") {
		t.Errorf("forward to a master without the plugin: %v", err)
	}
	if got := f.RemoteStatuses(t.Context(), []string{"a", "b", "gone"}); len(got) != 1 || got["a"] == nil {
		t.Errorf("RemoteStatuses = %v, want a's (empty) list only", got)
	}
}

// TestPluginForwardTakesACompletion: a completion of an llm plugin, up to
// plugins.MaxCompletion, crosses the master link (other forwarded bodies
// were 32 KiB); a larger body is refused as a bad request.
func TestPluginForwardTakesACompletion(t *testing.T) {
	m := newTestPluginManager(t)
	h := pluginsMasterHandler(m, slog.New(slog.DiscardHandler), func(context.Context) string { return "b" })
	f := PluginForwarder{Masters: &linkMasters{self: "b", live: []string{"a", "b"}, handler: h}}
	body := func(n int) []byte {
		b, _ := json.Marshal(plugins.Completion{Messages: []plugins.ChatMessage{{Role: "user", Content: strings.Repeat("x", n)}}, TimeoutSeconds: 60})
		return b
	}
	fw := plugins.Forwarded{Plugin: "openai", Request: plugins.CommandRequest{Instance: "lab"}, Kind: "complete", Body: body(600 << 10)}
	if _, err := f.ForwardCommand(t.Context(), "a", fw); !errors.Is(err, plugins.ErrUnavailable) || !strings.Contains(err.Error(), "does not run on this hub") {
		t.Errorf("a 600 KiB completion: %v, want it read, and refused as not running there", err)
	}
	fw.Body = body(maxForwardedBody)
	if _, err := f.ForwardCommand(t.Context(), "a", fw); !errors.Is(err, plugins.ErrBadRequest) {
		t.Errorf("a body over the cap: %v, want a bad request", err)
	}
}

// TestClusterPluginsEntityStateWithoutDevices: the plugin_state trigger's
// dep reads states without a device store to link them to.
func TestClusterPluginsEntityStateWithoutDevices(t *testing.T) {
	c := ClusterPlugins{Manager: newTestPluginManager(t), Forwarder: PluginForwarder{Masters: &linkMasters{self: "b", live: []string{"b"}}}}
	if state, ok := c.EntityState(t.Context(), "lamp", "desk", "on"); ok || state != nil {
		t.Errorf("EntityState of no plugin = %s, %v", state, ok)
	}
}

// The plugin_state triggers' reads within the TTL read the masters once.
func TestPluginStatesCache(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &PluginStatesCache{TTL: 5 * time.Second, now: func() time.Time { return now }}
	reads := 0
	read := func() []plugins.Status { reads++; return []plugins.Status{{Name: "p"}} }
	for range 3 {
		if got := c.getOr(read); len(got) != 1 {
			t.Fatalf("cached %v", got)
		}
	}
	if reads != 1 {
		t.Errorf("read %d times within the TTL, want 1", reads)
	}
	now = now.Add(5 * time.Second)
	c.getOr(read)
	if reads != 2 {
		t.Errorf("read %d times once the TTL passed, want 2", reads)
	}
	if (*PluginStatesCache)(nil).getOr(read); reads != 3 {
		t.Errorf("no cache read %d times, want 3", reads)
	}
}
