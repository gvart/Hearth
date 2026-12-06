// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	"github.com/gvart/hearth/plugins/opnsense/opnsensemock"
)

// opnsenseRun is the official OPNsense plugin, built for WASM and run by
// the manager as the hub runs it, against a fake firewall over https with
// its self-signed certificate pinned (instance edge), and a second one
// whose pin is wrong (instance lab).
type opnsenseRun struct {
	m     *Manager
	mock  *opnsensemock.Server
	audit *memAudit
	logs  *syncBuffer
}

func runOPNsense(t *testing.T, cfg policy.Config) *opnsenseRun {
	t.Helper()
	mock := opnsensemock.New(opnsensemock.Key, opnsensemock.Secret)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	other := httptest.NewTLSServer(opnsensemock.New(opnsensemock.Key, opnsensemock.Secret))
	t.Cleanup(other.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	pin := hex.EncodeToString(sum[:])

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "opnsense", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/opnsense"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, rawURL, fp string) RunInstance {
		u, _ := url.Parse(rawURL)
		settings, _ := json.Marshal(map[string]string{"url": rawURL, "fingerprint": fp})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"key", "secret"}, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{instance("edge", srv.URL, pin), instance("lab", other.URL, strings.Repeat("ab", 32))}

	r := &opnsenseRun{mock: mock, audit: &memAudit{}, logs: &syncBuffer{}}
	r.m, err = New(Config{
		Policy: policy.NewWithConfig(r.audit, nil, cfg), Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(r.logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"key": opnsensemock.Key, "secret": opnsensemock.Secret}, nil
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
	waitFor(t, "the firewall online", func() bool { return entityState(r.m, "opnsense", "edge", "status") == `"online"` })
	return r
}

// The plugin's device and clients from the pinned firewall, the wrong pin
// refused by the hub (the plugin unable to skip it), restart_unbound as a
// dangerous command for the web UI only, and the key and secret shown
// nowhere.
func TestOfficialOPNsensePlugin(t *testing.T) {
	r := runOPNsense(t, policy.Config{})
	m := r.m
	waitFor(t, "the wrong pin offline", func() bool { return entityState(m, "opnsense", "lab", "status") == `"offline"` })
	if got := entityState(m, "opnsense", "lab", "error"); !strings.Contains(got, "not the one pinned") {
		t.Errorf("lab error = %s, want the pin mismatch", got)
	}
	if got := entityState(m, "opnsense", "edge", "clients"); got != "6" {
		t.Errorf("clients = %s", got)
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

	hosts, err := m.Hosts(t.Context(), "opnsense", "edge")
	if err != nil || len(hosts) != 6 {
		t.Fatalf("Hosts = %+v, %v; want the six clients with an IPv4 address", hosts, err)
	}
	if _, err := m.Hosts(t.Context(), "opnsense", "lab"); err == nil {
		t.Error("the firewall with a wrong pin answered hosts")
	}

	res, err := m.Command(webSession(t.Context()), policy.ActorWeb, "x", "opnsense", CommandRequest{Command: "status", Instance: "edge"})
	if err != nil || !strings.Contains(res.Output, "edge.home.arpa") {
		t.Errorf("status = %+v, %v", res, err)
	}
	// Restarting Unbound is dangerous and for the web UI only: neither an
	// automation nor an MCP client may; an admin may.
	for _, actor := range []string{policy.ActorAutomation, policy.ActorMCP} {
		if _, err := m.Command(t.Context(), actor, "a", "opnsense", CommandRequest{Command: "restart_unbound", Instance: "edge"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s restart_unbound: err = %v, want ErrDenied", actor, err)
		}
	}
	if r.mock.Restarts() != 0 {
		t.Fatal("a denied restart reached the firewall")
	}
	res, err = m.Command(webSession(t.Context()), policy.ActorWeb, "x", "opnsense", CommandRequest{Command: "restart_unbound", Instance: "edge"})
	if err != nil || r.mock.Restarts() != 1 || res.Output != "Unbound restarted on edge.home.arpa" {
		t.Errorf("restart_unbound = %+v, %v; %d restarts", res, err, r.mock.Restarts())
	}
	if s := status(m, "opnsense"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}
	// The key and secret show nowhere, nor the header they make.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), r.logs.String()}
	r.audit.mu.Lock()
	for _, e := range r.audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	r.audit.mu.Unlock()
	header := base64.StdEncoding.EncodeToString([]byte(opnsensemock.Key + ":" + opnsensemock.Secret))
	for _, s := range shown {
		for _, secret := range []string{opnsensemock.Key, opnsensemock.Secret, header} {
			if strings.Contains(s, secret) {
				t.Errorf("%.300q shows a credential", s)
			}
		}
	}
}

// A policy that denies dangerous commands denies the restart, for the web
// UI too, and audits it; the firewall never sees it.
func TestOfficialOPNsenseRestartDeniedByPolicy(t *testing.T) {
	r := runOPNsense(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeDeny}})
	if _, err := r.m.Command(webSession(t.Context()), policy.ActorWeb, "x", "opnsense", CommandRequest{Command: "restart_unbound", Instance: "edge"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("restart_unbound = %v, want ErrDenied", err)
	}
	if r.mock.Restarts() != 0 {
		t.Error("a denied restart reached the firewall")
	}
	if len(r.audit.find(string(policy.PluginCommandDangerous), policy.Deny)) == 0 {
		t.Error("the denial was not audited")
	}
}
