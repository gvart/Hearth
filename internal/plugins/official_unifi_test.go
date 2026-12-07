// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/unifi/unifimock"
)

// unifiRun is the official UniFi plugin, built for WASM and run by the
// manager as the hub runs it, against fake controllers over https with
// their self-signed certificates pinned: a self-hosted one (instance home,
// whose login sets two cookies) and a UniFi OS console (instance console),
// both with a password, and a third whose pin is wrong (instance attic).
type unifiRun struct {
	m       *Manager
	classic *unifimock.Server
	console *unifimock.Server
	audit   *memAudit
	logs    *syncBuffer
}

func runUniFi(t *testing.T, cfg policy.Config) *unifiRun {
	t.Helper()
	r := &unifiRun{classic: unifimock.New(unifimock.Classic), console: unifimock.New(unifimock.UniFiOS), audit: &memAudit{}, logs: &syncBuffer{}}
	pinned := func(h *unifimock.Server) (*httptest.Server, string) {
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		sum := sha256.Sum256(srv.Certificate().Raw)
		return srv, hex.EncodeToString(sum[:])
	}
	home, homePin := pinned(r.classic)
	console, consolePin := pinned(r.console)
	attic, _ := pinned(unifimock.New(unifimock.Classic))

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "unifi", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/unifi"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, rawURL, kind, fp string) RunInstance {
		u, _ := url.Parse(rawURL)
		settings, _ := json.Marshal(map[string]string{"url": rawURL, "kind": kind, "username": unifimock.Username, "fingerprint": fp})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"password"}, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{
		instance("home", home.URL, unifimock.Classic, homePin),
		instance("console", console.URL, unifimock.UniFiOS, consolePin),
		instance("attic", attic.URL, unifimock.Classic, strings.Repeat("ab", 32)),
	}

	r.m, err = New(Config{
		Policy: policy.NewWithConfig(r.audit, nil, cfg), Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(r.logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"password": unifimock.Password}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.m.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	if errs := r.m.Reconcile([]Manifest{man}); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, id := range []string{"home", "console"} {
		waitFor(t, id+" online", func() bool { return entityState(r.m, "unifi", id, "status") == `"online"` })
	}
	return r
}

// The plugin's devices and clients from the pinned controllers (the
// classic login's two cookies through the hub's http host function), the
// wrong pin refused by the hub, restart_ap as a dangerous command for the
// web UI only, and the password, session cookies and CSRF tokens shown
// nowhere.
func TestOfficialUniFiPlugin(t *testing.T) {
	r := runUniFi(t, policy.Config{})
	m := r.m
	waitFor(t, "the wrong pin offline", func() bool { return entityState(m, "unifi", "attic", "status") == `"offline"` })
	if got := entityState(m, "unifi", "attic", "error"); !strings.Contains(got, "not the one pinned") {
		t.Errorf("attic error = %s, want the pin mismatch", got)
	}
	for _, id := range []string{"home", "console"} {
		if got := entityState(m, "unifi", id, "clients"); got != "5" {
			t.Errorf("%s clients = %s", id, got)
		}
	}
	pinDenials := 0
	for _, e := range r.audit.find(string(policy.PluginHostCall), policy.Deny) {
		if strings.Contains(e.Result+string(e.Detail), "not the one pinned") {
			pinDenials++
		}
	}
	if pinDenials == 0 {
		t.Error("the pin mismatch was not audited as a refused call")
	}

	hosts, err := m.Hosts(t.Context(), "unifi", "home")
	if err != nil || len(hosts) != 4 {
		t.Fatalf("Hosts = %+v, %v; want the four clients with an address", hosts, err)
	}
	if _, err := m.Hosts(t.Context(), "unifi", "attic"); err == nil {
		t.Error("the controller with a wrong pin answered hosts")
	}

	// Restarting an access point is dangerous and for the web UI only:
	// neither an automation nor an MCP client may; an admin may.
	ap := json.RawMessage(`{"mac":"74:ac:b9:00:00:03"}`)
	for _, actor := range []string{policy.ActorAutomation, policy.ActorMCP} {
		if _, err := m.Command(t.Context(), actor, "a", "unifi", CommandRequest{Command: "restart_ap", Instance: "home", Args: ap}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s restart_ap: err = %v, want ErrDenied", actor, err)
		}
	}
	if len(r.classic.Restarts()) != 0 {
		t.Fatal("a denied restart reached the controller")
	}
	for _, id := range []string{"home", "console"} {
		res, err := m.Command(webSession(t.Context()), policy.ActorWeb, "x", "unifi", CommandRequest{Command: "restart_ap", Instance: id, Args: ap})
		if err != nil || !strings.HasPrefix(res.Output, "Living room AP is restarting") {
			t.Errorf("%s restart_ap = %+v, %v", id, res, err)
		}
	}
	if len(r.classic.Restarts()) != 1 || len(r.console.Restarts()) != 1 {
		t.Errorf("restarts = %v, %v; want one each (the console's with its CSRF token)", r.classic.Restarts(), r.console.Restarts())
	}
	if _, err := m.Command(t.Context(), policy.ActorWeb, "x", "unifi", CommandRequest{Command: "restart_ap", Instance: "home", Args: json.RawMessage(`{"mac":"74:ac:b9:00:00:01"}`)}); err == nil {
		t.Error("the gateway was restarted")
	}
	if s := status(m, "unifi"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}
	// The password, the sessions and the CSRF tokens show nowhere.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), r.logs.String()}
	r.audit.mu.Lock()
	for _, e := range r.audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	r.audit.mu.Unlock()
	secrets := append(append([]string{unifimock.Password}, r.classic.Secrets()...), r.console.Secrets()...)
	if len(secrets) < 5 {
		t.Fatalf("issued %v: want the sessions logged in", secrets)
	}
	for _, s := range shown {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Errorf("%.300q shows a credential", s)
			}
		}
	}
}

// A policy that denies dangerous commands denies the restart, for the web
// UI too, and audits it; the controller never sees it.
func TestOfficialUniFiRestartDeniedByPolicy(t *testing.T) {
	r := runUniFi(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeDeny}})
	if _, err := r.m.Command(t.Context(), policy.ActorWeb, "x", "unifi", CommandRequest{
		Command: "restart_ap", Instance: "home", Args: json.RawMessage(`{"mac":"74:ac:b9:00:00:03"}`),
	}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("restart_ap = %v, want ErrDenied", err)
	}
	if len(r.classic.Restarts()) != 0 {
		t.Error("a denied restart reached the controller")
	}
	denied := r.audit.find(string(policy.PluginCommandDangerous), policy.Deny)
	if len(denied) == 0 {
		t.Fatal("the denial was not audited")
	}
	// It names the access point it was for.
	if d := string(denied[len(denied)-1].Detail); !strings.Contains(d, `"args":{"mac":"74:ac:b9:00:00:03"}`) {
		t.Errorf("the denial's detail %s does not name the access point", d)
	}
}

// bigSite is a controller whose client list is n clients of about 4 KiB
// each, the rest of the site the fake's.
type bigSite struct {
	*unifimock.Server
	n int
}

func (b bigSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/stat/sta") || r.Header.Get("Cookie") == "" {
		b.Server.ServeHTTP(w, r)
		return
	}
	var sb strings.Builder
	sb.WriteString(`{"meta":{"rc":"ok"},"data":[`)
	for i := range b.n {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"mac":"02:00:00:%02x:%02x:%02x","ip":"10.1.%d.%d","hostname":"c%d","is_wired":true,"last_seen":1764200000,"note":"%s"}`,
			i>>16&0xff, i>>8&0xff, i&0xff, i>>8&0xff, i&0xff, i, strings.Repeat("x", 4000))
	}
	sb.WriteString(`]}`)
	_, _ = io.WriteString(w, sb.String())
}

// The plugin's manifest raises its http answer cap to 8 MiB: a site whose
// client list is about 5 MiB reads, through the WASM runtime and its memory;
// one past 8 MiB is refused, the cap named.
func TestOfficialUniFiLargeSite(t *testing.T) {
	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "unifi", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/unifi"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	// Compiled as a runtime without stop on cancel runs it: see opts below.
	if err := precompile(t.Context(), filepath.Join(dir, mv2.Module), "-nostop"); err != nil {
		t.Fatal(err)
	}
	if got := mv2.Entry().RuntimeManifest(dir, mv2.Module).httpResponseLimit(); got != 8<<20 {
		t.Fatalf("the plugin's answer cap = %d, want 8 MiB", got)
	}
	// run runs the plugin against one controller of n large clients.
	run := func(t *testing.T, n int) *Manager {
		srv := httptest.NewTLSServer(bigSite{unifimock.New(unifimock.Classic), n})
		t.Cleanup(srv.Close)
		sum := sha256.Sum256(srv.Certificate().Raw)
		u, _ := url.Parse(srv.URL)
		settings, _ := json.Marshal(map[string]string{
			"url": srv.URL, "kind": unifimock.Classic, "username": unifimock.Username, "fingerprint": hex.EncodeToString(sum[:]),
		})
		man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
		man.Instances = []RunInstance{{ID: "site", Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"password"}, SecretsDigest: "1"}}
		// The hub's own discover timeout: a large site takes longer than a
		// small one to read.
		opts := v2Options()
		opts.CommandTimeout = 30 * time.Second
		// Without stop on cancel, which this test does not exercise
		// (TestWasmLimitsStopThePlugin does): with it, every loop of the
		// module goes out to wazero's check of whether it was stopped,
		// which is instrumented Go under -race. That made this read ten
		// times as long, 31-33 s against 3.4 s on a busy M2, and past the
		// timeout under load (#515).
		opts.noStopOnCancel = true
		m, err := New(Config{
			Policy: policy.NewWithConfig(&memAudit{}, nil, policy.Config{}), Options: opts,
			Secrets: func(context.Context, string, string) (map[string]string, error) {
				return map[string]string{"password": unifimock.Password}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = m.Run(ctx)
		}()
		t.Cleanup(func() { cancel(); <-done })
		if errs := m.Reconcile([]Manifest{man}); len(errs) > 0 {
			t.Fatal(errs)
		}
		return m
	}
	t.Run("about 5 MiB", func(t *testing.T) {
		m := run(t, 1200)
		waitWithin(t, time.Minute, "online", func() bool { return entityState(m, "unifi", "site", "status") == `"online"` })
		if got := entityState(m, "unifi", "site", "clients"); got != "1200" {
			t.Errorf("clients = %s, want 1200", got)
		}
	})
	t.Run("past 8 MiB", func(t *testing.T) {
		m := run(t, 2200)
		waitWithin(t, time.Minute, "offline", func() bool { return entityState(m, "unifi", "site", "status") == `"offline"` })
		if got := entityState(m, "unifi", "site", "error"); !strings.Contains(got, "larger than the 8 MiB") {
			t.Errorf("error = %s, want the 8 MiB cap named", got)
		}
	})
}
