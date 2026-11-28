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

func args(a ...string) *[]string { return &a }

func TestCheckHost(t *testing.T) {
	for _, tt := range []struct {
		in, want string
	}{
		{"192.168.1.50:8080", "192.168.1.50:8080"},
		{"Relay.LAN:80", "relay.lan:80"},
		{" relay:443 ", "relay:443"},
		{"[2001:db8::1]:443", "[2001:db8::1]:443"},
		{"*:80", ""},
		{"*.lan:80", ""},
		{"relay.*:80", ""},
		{"relay", ""},
		{"relay:0", ""},
		{"relay:99999", ""},
		{"http://relay:80", ""},
		{"re lay:80", ""},
		{"-relay:80", ""},
		{"relay/x:80", ""},
		{"[fe80::1%eth0]:80", ""},
		{":80", ""},
	} {
		got, err := CheckHost(tt.in)
		if tt.want == "" {
			if err == nil || !errors.Is(err, ErrSettings) {
				t.Errorf("CheckHost(%q) = %q, %v; want ErrSettings", tt.in, got, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("CheckHost(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestSettingsNormalizeAndApply(t *testing.T) {
	e := testEntry("guest", "1.0.0", "g.wasm", []byte("m"))
	e.Args = []string{"--index"}
	e.Host = HostGrants{HTTP: &HTTPGrant{Allow: []string{"192.0.2.1:80", "Hub.example:443"}}}

	if (Settings{}).Apply(e).Digest() != e.Digest() {
		t.Fatal("no settings changes the digest")
	}
	n, err := Settings{
		Args:      args("--relay", "192.168.1.50"),
		AddHosts:  []string{"relay.lan:80", "RELAY.lan:80", "192.0.2.1:80", "10.0.0.2:8080"},
		DropHosts: []string{"hub.example:443", "not.granted:1"},
	}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(n.AddHosts, []string{"10.0.0.2:8080", "relay.lan:80"}) || !slices.Equal(n.DropHosts, []string{"hub.example:443"}) {
		t.Fatalf("normalized %+v", n)
	}
	eff := n.Apply(e)
	if got := HTTPAllow(eff.Host); !slices.Equal(got, []string{"192.0.2.1:80", "10.0.0.2:8080", "relay.lan:80"}) {
		t.Fatalf("effective hosts %v", got)
	}
	if !slices.Equal(eff.Args, []string{"--relay", "192.168.1.50"}) || eff.Digest() == e.Digest() {
		t.Fatalf("effective %+v", eff)
	}
	if err := eff.Validate(); err != nil {
		t.Fatal(err)
	}
	// Settings of the same effect are equal, digests too.
	m, err := Settings{Args: args("--relay", "192.168.1.50"), AddHosts: []string{"relay.lan:80", "10.0.0.2:8080"}, DropHosts: []string{"HUB.example:443"}}.Normalize(e)
	if err != nil || m.Apply(e).Digest() != eff.Digest() {
		t.Fatalf("same settings, another digest: %+v %v", m, err)
	}

	// Narrowed to nothing: no http grant at all, still valid.
	none, err := Settings{DropHosts: []string{"192.0.2.1:80", "hub.example:443"}, Args: args()}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if eff := none.Apply(e); eff.Host.HTTP != nil || eff.Args != nil || eff.Validate() != nil {
		t.Fatalf("narrowed %+v", eff)
	}
	// Extended where the index grants nothing.
	bare := e
	bare.Host = HostGrants{}
	ext, err := Settings{AddHosts: []string{"relay:80"}}.Normalize(bare)
	if err != nil || !slices.Equal(HTTPAllow(ext.Apply(bare).Host), []string{"relay:80"}) {
		t.Fatalf("extended %+v %v", ext, err)
	}

	many := make([]string, 0, maxHTTPAllow)
	for i := range maxHTTPAllow {
		many = append(many, "h"+strings.Repeat("x", i)+":80")
	}
	for name, s := range map[string]Settings{
		"wildcard":      {AddHosts: []string{"*.lan:80"}},
		"no port":       {AddHosts: []string{"relay"}},
		"bad drop":      {DropHosts: []string{"nope"}},
		"too many":      {AddHosts: many},
		"too many args": {Args: args(make([]string, maxSettingsArgs+1)...)},
		"long arg":      {Args: args(strings.Repeat("a", maxSettingsArg+1))},
		"nul arg":       {Args: args("a\x00b")},
	} {
		if _, err := s.Normalize(e); !errors.Is(err, ErrSettings) {
			t.Errorf("%s: %v, want ErrSettings", name, err)
		}
	}
}

func TestChangeWithSettings(t *testing.T) {
	st := NewInstalledStore(tempDir(t))
	e1 := testEntry("guest", "1.0.0", "g.wasm", []byte("m1"))
	e0 := testEntry("guest", "0.9.0", "g0.wasm", []byte("m0"))
	idx := &Index{Format: IndexFormat, Plugins: []IndexEntry{e1, e0}}
	c, err := PlanInstall(idx, "src", st, "guest", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.WithSettings(Settings{AddHosts: []string{"relay.lan:80"}, Args: args("-v")})
	if err != nil {
		t.Fatal(err)
	}
	// The index entry's digest alone does not confirm settings.
	if err := c.Confirmed(e1.Version, e1.SHA256, e1.Digest()); !errors.Is(err, ErrIndexChanged) {
		t.Fatalf("confirmed by the index digest: %v", err)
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

	if err := st.Put(c.Entry, c.Settings, []byte("m1"), "src", "admin/x", time.Now()); err != nil {
		t.Fatal(err)
	}
	in, _, _ := st.Get("guest")
	if !slices.Equal(HTTPAllow(in.Effective().Host), []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("installed %+v", in)
	}
	ms, errs := st.Manifests()
	if len(errs) != 0 || len(ms) != 1 || !slices.Equal(ms[0].Args, []string{"-v"}) || !slices.Equal(ms[0].Host.HTTP.Allow, []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("manifests %+v %v", ms, errs)
	}

	// A downgrade says so.
	d, err := PlanUpdate(idx, "src", st, "guest", "0.9.0", true)
	if err != nil || !d.Downgrade() || d.Request().Detail["downgrade"] != true {
		t.Fatalf("downgrade %+v %v", d, err)
	}

	// Settings of the installed plugin.
	if _, err := PlanSettings(st, "guest", Settings{AddHosts: []string{"RELAY.lan:80"}, Args: args("-v")}); !errors.Is(err, ErrSettingsUnchanged) {
		t.Fatalf("unchanged settings: %v", err)
	}
	if _, err := PlanSettings(st, "other", Settings{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("settings of nothing: %v", err)
	}
	s, err := PlanSettings(st, "guest", Settings{})
	if err != nil || s.Action != policy.PluginRegistrySettings || s.Digest() != e1.Digest() {
		t.Fatalf("reset settings %+v %v", s, err)
	}
	if got := s.Request().Detail["previous_http_allow"].([]string); !slices.Equal(got, []string{"192.0.2.1:80", "relay.lan:80"}) {
		t.Fatalf("previous_http_allow %v", got)
	}
}

// TestReconfigureRestartsWithNewHosts checks that a settings change is
// what the running plugin gets: a host added is reachable once the hub
// restarted it, a host dropped no longer is.
func TestReconfigureRestartsWithNewHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) }))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	module := guestModule(t)
	st := NewInstalledStore(tempDir(t))
	mgr, _ := startManager(t, policy.Config{}, helperManifest(t, "static", "ok"))
	sync := &RegistrySync{Store: st, Manager: mgr}

	e := testEntry("guest", "1.0.0", "g.wasm", module)
	if err := st.Put(e, Settings{}, module, "src", "admin/test", time.Now()); err != nil {
		t.Fatal(err)
	}
	sync.Sync(t.Context())
	waitFor(t, "guest running", func() bool { return status(mgr, "guest").State == StateRunning })
	if _, err := run(t, mgr, "guest", "http", map[string]string{"url": srv.URL}); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Fatalf("http to a host not granted: %v", err)
	}

	set, err := Settings{AddHosts: []string{host}}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Reconfigure("guest", set); err != nil {
		t.Fatal(err)
	}
	in, _, _ := st.Get("guest")
	if in.InstalledBy != "admin/test" || !slices.Equal(in.Settings.AddHosts, []string{host}) {
		t.Fatalf("reconfigured %+v", in)
	}
	sync.Sync(t.Context())
	waitFor(t, "guest reaches the added host", func() bool {
		r, err := run(t, mgr, "guest", "http", map[string]string{"url": srv.URL})
		return err == nil && strings.HasPrefix(r.Output, "200")
	})

	u, _ := url.Parse(srv.URL)
	set, err = Settings{DropHosts: []string{"192.0.2.1:80"}}.Normalize(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Reconfigure("guest", set); err != nil {
		t.Fatal(err)
	}
	sync.Sync(t.Context())
	waitFor(t, "the added host gone with the new settings", func() bool {
		_, err := run(t, mgr, "guest", "http", map[string]string{"url": "http://" + u.Host})
		return err != nil && strings.Contains(err.Error(), "grants no http host function")
	})
	ms, _ := st.Manifests()
	if len(ms) != 1 || ms[0].Host.HTTP != nil {
		t.Fatalf("manifest after narrowing to nothing: %+v", ms)
	}
	if err := st.Reconfigure("other", Settings{}); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("reconfigure of nothing: %v", err)
	}
}
