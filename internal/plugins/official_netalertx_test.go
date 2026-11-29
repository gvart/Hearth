// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gvart/hearth/internal/policy"
)

// fakeNetAlertXAPI is a NetAlertX API server, enough for the official
// plugin: its token, and a device list with a present host, an absent one
// it marks new, an archived one and its Internet node.
func fakeNetAlertXAPI(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"success":false,"message":"ERROR: Not authorized","error":"Forbidden"}`)
			return
		}
		if r.URL.Path != "/devices" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"success":true,"devices":[
		 {"devMac":"2C:CF:67:12:34:56","devName":"pi5","devLastIP":"192.168.20.171","devVendor":"Raspberry Pi Trading Ltd","devPresentLastScan":1,"devIsArchived":0,"devIsNew":0},
		 {"devMac":"3c:2e:f9:00:00:03","devName":"(unknown)","devLastIP":"192.168.20.70","devVendor":"Apple, Inc.","devPresentLastScan":0,"devIsArchived":0,"devIsNew":1},
		 {"devMac":"aa:bb:cc:00:00:09","devName":"old-printer","devLastIP":"192.168.20.9","devPresentLastScan":0,"devIsArchived":1},
		 {"devMac":"Internet","devName":"Internet","devPresentLastScan":1,"devIsArchived":0}]}`)
	})
}

// The official NetAlertX plugin, built for WASM and run by the manager as
// the hub runs it: its device and counts, and the hosts the network import
// asks for, reaching only the host its settings grant (a redirect is not
// followed), its token never shown.
func TestOfficialNetAlertXPlugin(t *testing.T) {
	const token = "nax-token-0123"
	srv := httptest.NewServer(fakeNetAlertXAPI(token))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	t.Cleanup(other.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.URL+"/devices")
		w.WriteHeader(http.StatusPermanentRedirect)
	}))
	t.Cleanup(redirect.Close)
	ru, _ := url.Parse(redirect.URL)
	// A device list larger than an http call's answer may be.
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"devices":[`+strings.Repeat(`{"devMac":"02:00:00:00:00:01","devComments":"`+strings.Repeat("x", 1000)+`"},`, 1100)+`{}]}`)
	}))
	t.Cleanup(huge.Close)
	hu, _ := url.Parse(huge.URL)

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "netalertx", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mv2.Commands {
		if c.Class != "read" {
			t.Errorf("command %s is %s: the plugin only reads", c.Name, c.Class)
		}
	}
	if err := os.Rename(buildWasm(t, "../../plugins/netalertx"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	lan, _ := json.Marshal(map[string]string{"url": srv.URL})
	moved, _ := json.Marshal(map[string]string{"url": redirect.URL})
	big, _ := json.Marshal(map[string]string{"url": huge.URL})
	man.Instances = []RunInstance{
		{ID: "lan", Settings: lan, Hosts: []string{u.Host}, Secrets: []string{"token"}, SecretsDigest: "1"},
		{ID: "moved", Settings: moved, Hosts: []string{ru.Host}, Secrets: []string{"token"}, SecretsDigest: "1"},
		{ID: "big", Settings: big, Hosts: []string{hu.Host}, Secrets: []string{"token"}, SecretsDigest: "1"},
	}

	audit := &memAudit{}
	logs := &syncBuffer{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": token}, nil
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
	waitFor(t, "the NetAlertX online", func() bool { return entityState(m, "netalertx", "lan", "status") == `"online"` })
	for entity, want := range map[string]string{"devices": "2", "online": "1", "offline": "1", "new": "1"} {
		if got := entityState(m, "netalertx", "lan", entity); got != want {
			t.Errorf("%s = %s, want %s", entity, got, want)
		}
	}
	waitFor(t, "the redirected one offline", func() bool { return entityState(m, "netalertx", "moved", "status") == `"offline"` })
	// One too large is offline and says why; the others carry on.
	waitFor(t, "the large one offline", func() bool { return entityState(m, "netalertx", "big", "status") == `"offline"` })
	if got := entityState(m, "netalertx", "big", "error"); !strings.Contains(got, "larger than the 1 MiB the hub reads") {
		t.Errorf("error of the large one = %s", got)
	}
	if _, err := m.Hosts(t.Context(), "netalertx", "big"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Hosts of the large one = %v; want the size named", err)
	}
	if got := entityState(m, "netalertx", "lan", "status"); got != `"online"` {
		t.Errorf("lan = %s after the large one failed", got)
	}

	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "netalertx", CommandRequest{Command: "status", Instance: "lan"})
	if err != nil || res.Output != "2 devices, 1 online, 1 new" || !strings.Contains(string(res.Data), `"stats"`) {
		t.Errorf("status = %+v, %v", res, err)
	}

	hosts, err := m.Hosts(t.Context(), "netalertx", "lan")
	if err != nil || len(hosts) != 2 {
		t.Fatalf("Hosts = %+v, %v; want 2 (no archived device, no Internet node)", hosts, err)
	}
	for _, h := range hosts {
		switch h.MAC {
		case "2c:cf:67:12:34:56":
			if h.Name != "pi5" || h.IP != "192.168.20.171" || h.Seen == 0 || h.Lease {
				t.Errorf("present host = %+v", h)
			}
		case "3c:2e:f9:00:00:03":
			if h.Name != "" || h.Seen != 0 || h.Vendor != "Apple, Inc." {
				t.Errorf("absent host with a placeholder name = %+v", h)
			}
		default:
			t.Errorf("host %+v", h)
		}
	}
	if _, err := m.Hosts(t.Context(), "netalertx", "moved"); err == nil || !strings.Contains(err.Error(), "308") {
		t.Errorf("Hosts of the redirected one = %v; want the 308", err)
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("the redirect's target got %d requests; want none", n)
	}
	if s := status(m, "netalertx"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}
	// The token shows nowhere.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), logs.String()}
	audit.mu.Lock()
	for _, e := range audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	audit.mu.Unlock()
	for _, s := range shown {
		if strings.Contains(s, token) {
			t.Errorf("%.300q shows the token", s)
		}
	}
}
