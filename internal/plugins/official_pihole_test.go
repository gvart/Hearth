// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
)

// fakePihole is a Pi-hole v6 API, enough for the official plugin: a
// password, two hosts and a lease, the summary and the blocking switch.
type fakePiholeAPI struct {
	mu       sync.Mutex
	open     int
	blocking string
	requests int
}

func (f *fakePiholeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	const sid = "fake-session-id-1234"
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/auth" {
		switch r.Method {
		case http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"pi-pass-0123"`) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"session":{"valid":false,"sid":null}}`)
				return
			}
			f.open++
			_, _ = io.WriteString(w, `{"session":{"valid":true,"sid":"`+sid+`"}}`)
		case http.MethodDelete:
			f.open--
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	if r.Header.Get("X-FTL-SID") != sid {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	seen := time.Now().Add(-time.Hour).Unix()
	switch r.URL.Path {
	case "/api/network/devices":
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{
			map[string]any{
				"hwaddr": "2c:cf:67:00:00:01", "lastQuery": seen, "macVendor": "Raspberry Pi",
				"ips": []any{map[string]any{"ip": "192.168.1.171", "name": "pi5", "lastSeen": seen}},
			},
		}})
	case "/api/dhcp/leases":
		_ = json.NewEncoder(w).Encode(map[string]any{"leases": []any{
			map[string]any{"expires": 0, "name": "tv", "hwaddr": "aa:bb:cc:00:00:03", "ip": "192.168.20.5"},
		}})
	case "/api/stats/summary":
		_, _ = io.WriteString(w, `{"queries":{"total":100,"blocked":25,"percent_blocked":25},"clients":{"active":3},"gravity":{"domains_being_blocked":5000}}`)
	case "/api/dns/blocking":
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			f.blocking = map[bool]string{true: "disabled", false: "enabled"}[strings.Contains(string(b), `"blocking":false`)]
		}
		if f.blocking == "" {
			f.blocking = "enabled"
		}
		_, _ = io.WriteString(w, `{"blocking":"`+f.blocking+`","timer":null}`)
	default:
		http.NotFound(w, r)
	}
}

// The official Pi-hole plugin, built for WASM and run by the manager as the
// hub runs it: its device and stats, the blocking switch, and the hosts the
// network import asks for, reaching only the host its settings grant, its
// password never shown.
func TestOfficialPiholePlugin(t *testing.T) {
	const password = "pi-pass-0123"
	fake := &fakePiholeAPI{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "pihole", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/pihole"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	settings, _ := json.Marshal(map[string]string{"url": srv.URL})
	man.Instances = []RunInstance{{ID: "lan", Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"password"}, SecretsDigest: "1"}}

	audit := &memAudit{}
	logs := &syncBuffer{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"password": password}, nil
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
	waitFor(t, "the Pi-hole online", func() bool { return entityState(m, "pihole", "lan", "status") == `"online"` })
	if got := entityState(m, "pihole", "lan", "blocking"); got != `"on"` {
		t.Errorf("blocking = %s", got)
	}

	cmd := func(name string, args json.RawMessage) CommandResult {
		t.Helper()
		res, err := m.Command(webSession(t.Context()), policy.ActorWeb, "x", "pihole", CommandRequest{Command: name, Instance: "lan", Args: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	if res := cmd("status", nil); !strings.Contains(string(res.Data), `"queries":100`) {
		t.Errorf("status = %+v", res)
	}
	if res := cmd("disable_blocking", json.RawMessage(`{"minutes":5}`)); res.Output != "Blocking is off for 5 min" {
		t.Errorf("disable_blocking = %+v", res)
	}
	waitFor(t, "the device off", func() bool { return entityState(m, "pihole", "lan", "blocking") == `"off"` })
	// Turning blocking off weakens filtering for the whole LAN: it is
	// dangerous, so an automation may not, under the default policy; turning
	// it back on is safe, so an automation may.
	if _, err := m.Command(t.Context(), policy.ActorAutomation, "a", "pihole", CommandRequest{Command: "disable_blocking", Instance: "lan"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("an automation's disable_blocking: err = %v, want ErrDenied", err)
	}
	if _, err := m.Command(t.Context(), policy.ActorAutomation, "a", "pihole", CommandRequest{Command: "enable_blocking", Instance: "lan"}); err != nil {
		t.Errorf("an automation's enable_blocking: %v", err)
	}

	hosts, err := m.Hosts(t.Context(), "pihole", "lan")
	if err != nil || len(hosts) != 2 {
		t.Fatalf("Hosts = %+v, %v", hosts, err)
	}
	for _, h := range hosts {
		switch h.MAC {
		case "2c:cf:67:00:00:01":
			if h.Name != "pi5" || h.Lease || h.Seen == 0 || h.Vendor != "Raspberry Pi" {
				t.Errorf("network table host = %+v", h)
			}
		case "aa:bb:cc:00:00:03":
			if h.Name != "tv" || !h.Lease || h.Seen != 0 {
				t.Errorf("lease = %+v", h)
			}
		}
	}
	fake.mu.Lock()
	open := fake.open
	fake.mu.Unlock()
	if open != 0 {
		t.Errorf("%d Pi-hole sessions left open", open)
	}
	if s := status(m, "pihole"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}
	// The password shows nowhere.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), logs.String()}
	audit.mu.Lock()
	for _, e := range audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	audit.mu.Unlock()
	for _, s := range shown {
		if strings.Contains(s, password) {
			t.Errorf("%.300q shows the password", s)
		}
	}
}
