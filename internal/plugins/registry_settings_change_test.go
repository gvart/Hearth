// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

func TestChangeWithSettings(t *testing.T) {
	ctx := t.Context()
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	e1 := s.add("guest", "1.0.0", []byte("m1"))
	s.add("guest", "0.9.0", []byte("m0"))
	c, err := s.plan.Index(ctx, TierCommunity, "guest", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	bare := c.Digest()
	c, err = c.WithSettings(Settings{AddHosts: []string{"relay.lan:80"}, Args: args("-v")})
	if err != nil {
		t.Fatal(err)
	}
	// The digest without settings does not confirm settings.
	if err := c.Confirmed(e1.Version, e1.SHA256, bare); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("confirmed by the digest without settings: %v", err)
	}
	if err := c.Confirmed(e1.Version, e1.SHA256, c.Digest()); err != nil {
		t.Fatal(err)
	}
	req := c.Request()
	if got := req.Detail["http_allow"].([]string); !slices.Equal(got, []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("http_allow %v", got)
	}
	set := req.Detail["settings"].(map[string]any)
	if !slices.Equal(set["added_hosts"].([]string), []string{"relay.lan:80"}) || !slices.Equal(set["args"].([]string), []string{"-v"}) ||
		req.Detail["index_digest"] != e1.Digest() || req.Detail["digest"] != c.Digest() {
		t.Fatalf("detail %v", req.Detail)
	}
	if _, err := c.WithSettings(Settings{AddHosts: []string{"*:80"}}); !errors.Is(err, ErrSettings) {
		t.Fatalf("wildcard: %v", err)
	}
	putChange(t, s.plan.Installs, c)
	in, _, _ := s.plan.Installs.Get(ctx, "guest")
	if !slices.Equal(HTTPAllow(in.Effective().Host), []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("installed %+v", in)
	}

	// A downgrade says so.
	d, err := s.plan.Update(ctx, "guest", "0.9.0", true)
	if err != nil || !d.Downgrade() || d.Request().Detail["downgrade"] != true {
		t.Fatalf("downgrade %+v %v", d, err)
	}

	// Settings of the installed plugin.
	if _, err := s.plan.Settings(ctx, "guest", Settings{AddHosts: []string{"RELAY.lan:80"}, Args: args("-v")}); !errors.Is(err, ErrSettingsUnchanged) {
		t.Fatalf("unchanged settings: %v", err)
	}
	if _, err := s.plan.Settings(ctx, "other", Settings{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("settings of nothing: %v", err)
	}
	r, err := s.plan.Settings(ctx, "guest", Settings{})
	if err != nil || r.Action != policy.PluginRegistrySettings || r.Digest() != bare {
		t.Fatalf("reset settings %+v %v", r, err)
	}
	if got := r.Request().Detail["previous_http_allow"].([]string); !slices.Equal(got, []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("previous_http_allow %v", got)
	}
	if got := r.Installed("web/x", "hub-b", time.Now()); got.InstalledBy != "admin/test" {
		t.Fatalf("a settings change rewrote who installed it: %+v", got)
	}
}

// TestReconfigureRestartsWithNewHosts checks that a settings change is
// what the running plugin gets: a host added is reachable once the hub
// restarted it, a host dropped no longer is.
func TestReconfigureRestartsWithNewHosts(t *testing.T) {
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) }))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	module := guestModule(t)
	st := testStore(t)
	s := newTestSource(t, st, TierCommunity)
	mgr, _ := startManager(t, policy.Config{}, helperManifest(t, "static", "ok"))
	sync := &RegistrySync{Installs: s.plan.Installs, Cache: NewModuleCache(tempDir(t)), Manager: mgr}

	e := s.add("guest", "1.0.0", module)
	s.install(ctx, "guest", "1.0.0")
	sync.Sync(ctx)
	waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
	if _, err := run(t, mgr, "guest", "http", map[string]string{"url": srv.URL}); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Fatalf("http to a host not granted: %v", err)
	}

	set, err := Settings{AddHosts: []string{host}}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.plan.Installs.Reconfigure(ctx, "guest", set); err != nil {
		t.Fatal(err)
	}
	in, _, _ := s.plan.Installs.Get(ctx, "guest")
	if in.InstalledBy != "admin/test" || !slices.Equal(in.Settings.AddHosts, []string{host}) {
		t.Fatalf("reconfigured %+v", in)
	}
	sync.Sync(ctx)
	waitFor(t, "guest reaches the added host", func() bool {
		r, err := run(t, mgr, "guest", "http", map[string]string{"url": srv.URL})
		return err == nil && strings.HasPrefix(r.Output, "200")
	})

	u, _ := url.Parse(srv.URL)
	set, err = Settings{DropHosts: []string{"192.0.2.1:80"}}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.plan.Installs.Reconfigure(ctx, "guest", set); err != nil {
		t.Fatal(err)
	}
	sync.Sync(ctx)
	waitFor(t, "the added host gone with the new settings", func() bool {
		_, err := run(t, mgr, "guest", "http", map[string]string{"url": "http://" + u.Host})
		return err != nil && strings.Contains(err.Error(), "grants no http host function")
	})
	if err := s.plan.Installs.Reconfigure(ctx, "other", Settings{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("reconfigure of nothing: %v", err)
	}
}
