// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/openwrt/openwrtmock"
)

// The official OpenWrt plugin, built for WASM and run by the manager as the
// hub runs it, against a fake router over https with its self-signed
// certificate pinned: its device, the clients the network import asks for,
// restart_dnsmasq as a dangerous command, and a second router whose pin is
// wrong refused by the hub, the plugin unable to skip it.
func TestOfficialOpenWrtPlugin(t *testing.T) {
	mock := openwrtmock.New(openwrtmock.Username, openwrtmock.Password)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	other := httptest.NewTLSServer(openwrtmock.New(openwrtmock.Username, openwrtmock.Password))
	t.Cleanup(other.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	pin := hex.EncodeToString(sum[:])

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "openwrt", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/openwrt"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, rawURL, fp string) RunInstance {
		u, _ := url.Parse(rawURL)
		settings, _ := json.Marshal(map[string]string{"url": rawURL, "username": openwrtmock.Username, "fingerprint": fp})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"password"}, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{instance("gw", srv.URL, pin), instance("attic", other.URL, strings.Repeat("ab", 32))}

	audit := &memAudit{}
	logs := &syncBuffer{}
	m, err := New(Config{
		Policy: policy.NewWithConfig(audit, nil, policy.Config{}), Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"password": openwrtmock.Password}, nil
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
	waitFor(t, "the router online", func() bool { return entityState(m, "openwrt", "gw", "status") == `"online"` })
	waitFor(t, "the wrong pin offline", func() bool { return entityState(m, "openwrt", "attic", "status") == `"offline"` })
	if got := entityState(m, "openwrt", "attic", "error"); !strings.Contains(got, "not the one pinned") {
		t.Errorf("attic error = %s, want the pin mismatch", got)
	}
	if got := entityState(m, "openwrt", "gw", "clients"); got != "5" {
		t.Errorf("clients = %s", got)
	}
	pinDenials := 0
	for _, e := range audit.find(string(policy.PluginHostCall), policy.Deny) {
		if strings.Contains(e.Result+string(e.Detail), "not the one pinned") {
			pinDenials++
		}
	}
	if pinDenials == 0 {
		t.Error("the pin mismatch was not audited as a refused call")
	}

	hosts, err := m.Hosts(t.Context(), "openwrt", "gw")
	if err != nil || len(hosts) != 4 {
		t.Fatalf("Hosts = %+v, %v; want the four clients with an address", hosts, err)
	}
	if _, err := m.Hosts(t.Context(), "openwrt", "attic"); err == nil {
		t.Error("the router with a wrong pin answered hosts")
	}

	res, err := m.Command(webSession(t.Context()), policy.ActorWeb, "x", "openwrt", CommandRequest{Command: "status", Instance: "gw"})
	if err != nil || !strings.Contains(res.Output, "gateway") {
		t.Errorf("status = %+v, %v", res, err)
	}
	// Restarting dnsmasq is dangerous and for the web UI only: neither an
	// automation nor an MCP client may; an admin may.
	for _, actor := range []string{policy.ActorAutomation, policy.ActorMCP} {
		if _, err := m.Command(t.Context(), actor, "a", "openwrt", CommandRequest{Command: "restart_dnsmasq", Instance: "gw"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s restart_dnsmasq: err = %v, want ErrDenied", actor, err)
		}
	}
	if mock.Restarts() != 0 {
		t.Fatal("a denied restart reached the router")
	}
	res, err = m.Command(webSession(t.Context()), policy.ActorWeb, "x", "openwrt", CommandRequest{Command: "restart_dnsmasq", Instance: "gw"})
	if err != nil || mock.Restarts() != 1 || res.Output != "dnsmasq restarted on gateway" {
		t.Errorf("restart_dnsmasq = %+v, %v; %d restarts", res, err, mock.Restarts())
	}
	if s := status(m, "openwrt"); s.State != StateRunning {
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
		if strings.Contains(s, openwrtmock.Password) {
			t.Errorf("%.300q shows the password", s)
		}
	}
}
