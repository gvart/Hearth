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
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
	"github.com/gvart/hearth/plugins/proxmox/pvemock"
)

// proxmoxRun is the official Proxmox VE plugin, built for WASM and run by
// the manager as the hub runs it, against a fake server over https with
// its self-signed certificate pinned (instance rack), and a second one
// whose pin is wrong (instance lab).
type proxmoxRun struct {
	m     *Manager
	mock  *pvemock.Server
	audit *memAudit
	logs  *syncBuffer
	pol   *policy.Engine
	st    *store.Store
}

func runProxmox(t *testing.T, cfg policy.Config) *proxmoxRun {
	t.Helper()
	mock := pvemock.New(pvemock.Token)
	srv := httptest.NewTLSServer(mock)
	t.Cleanup(srv.Close)
	other := httptest.NewTLSServer(pvemock.New(pvemock.Token))
	t.Cleanup(other.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	pin := hex.EncodeToString(sum[:])

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "proxmox", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/proxmox"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, rawURL, fp string) RunInstance {
		u, _ := url.Parse(rawURL)
		settings, _ := json.Marshal(map[string]string{"url": rawURL, "fingerprint": fp})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{u.Host}, Secrets: []string{"token"}, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{instance("rack", srv.URL, pin), instance("lab", other.URL, strings.Repeat("ab", 32))}

	st, err := store.Open(t.Context(), filepath.Join(tempDir(t), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &proxmoxRun{mock: mock, audit: &memAudit{}, logs: &syncBuffer{}, st: st}
	r.pol = policy.NewWithConfig(r.audit, st.Approvals(), cfg)
	r.m, err = New(Config{
		Policy: r.pol, Options: v2Options(),
		Log: slog.New(slog.NewTextHandler(r.logs, nil)),
		Secrets: func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"token": pvemock.Token}, nil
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
	waitFor(t, "the nodes online", func() bool { return entityState(r.m, "proxmox", "rack.pve1", "status") == `"online"` })
	return r
}

func (r *proxmoxRun) command(t *testing.T, actor, name string, args map[string]any) (CommandResult, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	return r.m.Command(webSession(t.Context()), actor, "x", "proxmox", CommandRequest{Command: name, Instance: "rack", Args: raw})
}

// The plugin's nodes from the pinned server, the wrong pin refused by the
// hub (the plugin unable to skip it), the guest actions for the web UI
// only, and the token shown nowhere.
func TestOfficialProxmoxPlugin(t *testing.T) {
	r := runProxmox(t, policy.Config{})
	m := r.m
	if got := entityState(m, "proxmox", "rack.pve1", "running"); got != "2" {
		t.Errorf("pve1 running = %s", got)
	}
	if got := entityState(m, "proxmox", "rack.pve3", "status"); got != `"offline"` {
		t.Errorf("pve3 status = %s", got)
	}
	// The wrong pin: no node is ever read, and the refusal is audited.
	res, err := m.Command(t.Context(), policy.ActorWeb, "x", "proxmox", CommandRequest{Command: "status", Instance: "lab"})
	if err == nil || !strings.Contains(err.Error()+res.Output, "not the one pinned") {
		t.Errorf("lab status = %+v, %v; want the pin mismatch", res, err)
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

	res, err = m.Command(t.Context(), policy.ActorWeb, "x", "proxmox", CommandRequest{Command: "status", Instance: "rack"})
	if err != nil || res.Output != "rack: 2 of 3 nodes online, 3 of 6 guests running" {
		t.Errorf("status = %+v, %v", res, err)
	}
	// The guest actions are for the web UI only, start too: neither an
	// automation nor an MCP client may, and nothing reaches the server.
	for _, actor := range []string{policy.ActorAutomation, policy.ActorMCP} {
		for _, c := range []string{"start", "stop", "reboot"} {
			if _, err := r.command(t, actor, c, map[string]any{"vmid": 100}); !errors.Is(err, policy.ErrDenied) {
				t.Errorf("%s %s: err = %v, want ErrDenied", actor, c, err)
			}
		}
	}
	if got := r.mock.Posts(); len(got) != 0 {
		t.Fatalf("a denied action reached the server: %v", got)
	}
	res, err = r.command(t, policy.ActorWeb, "start", map[string]any{"vmid": 101, "kind": "qemu", "name": "backup-vm", "note": "unlisted-arg"})
	if err != nil || r.mock.GuestStatus(101) != "running" || !strings.HasPrefix(res.Output, "Proxmox accepted the start of rack/qemu/101") {
		t.Errorf("start = %+v, %v", res, err)
	}
	starts := r.audit.find(string(policy.PluginCommandSafe), policy.Allow)
	if len(starts) == 0 {
		t.Fatal("the start was not audited as a safe command")
	}
	// The audit names the guest, from the args the manifest lists for it;
	// an arg it does not list stays out.
	if d := string(starts[len(starts)-1].Detail); !strings.Contains(d, `"args":{"kind":"qemu","name":"backup-vm","vmid":101}`) ||
		strings.Contains(d, "unlisted-arg") {
		t.Errorf("start audit detail = %s", d)
	}
	if s := status(m, "proxmox"); s.State != StateRunning {
		t.Errorf("state %s (%s): the plugin was stopped", s.State, s.Error)
	}
	// The token shows nowhere, nor its secret or the header it makes.
	api, _ := json.Marshal(m.Plugins())
	shown := []string{string(api), r.logs.String()}
	r.audit.mu.Lock()
	for _, e := range r.audit.entries {
		shown = append(shown, string(e.Detail), e.Target, e.Result)
	}
	r.audit.mu.Unlock()
	_, secret, _ := strings.Cut(pvemock.Token, "=")
	for _, s := range shown {
		for _, v := range []string{pvemock.Token, secret, "PVEAPIToken="} {
			if strings.Contains(s, v) {
				t.Errorf("%.300q shows the token", s)
			}
		}
	}
}

// A policy that denies dangerous commands denies a stop, for the web UI
// too, and audits it; the server never sees it.
func TestOfficialProxmoxStopDeniedByPolicy(t *testing.T) {
	r := runProxmox(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeDeny}})
	for _, c := range []string{"stop", "reboot"} {
		if _, err := r.command(t, policy.ActorWeb, c, map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s = %v, want ErrDenied", c, err)
		}
	}
	if got := r.mock.Posts(); len(got) != 0 {
		t.Errorf("a denied action reached the server: %v", got)
	}
	if len(r.audit.find(string(policy.PluginCommandDangerous), policy.Deny)) != 2 {
		t.Error("the denials were not audited")
	}
}

// Args the audit and the plugin could read apart, a key twice or in two
// cases, are denied and audited, and never reach the server: the guest
// audited is the guest stopped.
func TestOfficialProxmoxArgsReadOneWay(t *testing.T) {
	r := runProxmox(t, policy.Config{})
	for _, raw := range []string{
		`{"vmid":101,"kind":"qemu","name":"backup-vm","VMID":100,"Name":"home-assistant"}`,
		`{"vmid":101,"kind":"qemu","name":"backup-vm","vmid":100}`,
		`{"VMID":100,"kind":"qemu","name":"home-assistant"}`,
	} {
		_, err := r.m.Command(t.Context(), policy.ActorWeb, "x", "proxmox", CommandRequest{Command: "stop", Instance: "rack", Args: json.RawMessage(raw)})
		if !errors.Is(err, policy.ErrDenied) {
			t.Errorf("stop %s = %v, want ErrDenied", raw, err)
		}
	}
	if got := r.mock.Posts(); len(got) != 0 {
		t.Errorf("a refused stop reached the server: %v", got)
	}
	if n := len(r.audit.find(string(policy.PluginCommandDangerous), policy.Deny)); n != 3 {
		t.Errorf("%d denials audited, want 3", n)
	}
	// Args read one way run, as audited.
	if _, err := r.m.Command(t.Context(), policy.ActorWeb, "x", "proxmox", CommandRequest{
		Command: "start", Instance: "rack", Args: json.RawMessage(`{ "name": "backup-vm", "kind": "qemu", "vmid": 101 }`),
	}); err != nil {
		t.Fatalf("start = %v", err)
	}
	allowed := r.audit.find(string(policy.PluginCommandSafe), policy.Allow)
	if len(allowed) == 0 || !strings.Contains(string(allowed[len(allowed)-1].Detail), `"args":{"kind":"qemu","name":"backup-vm","vmid":101}`) {
		t.Errorf("the start's audit does not name the guest: %v", allowed)
	}
	// A VMID past 2^53 is audited as sent, not as the float64 nearest it
	// (the plugin finds no such guest).
	_, _ = r.m.Command(t.Context(), policy.ActorWeb, "x", "proxmox", CommandRequest{
		Command: "start", Instance: "rack", Args: json.RawMessage(`{"vmid":9007199254740993,"kind":"qemu","name":"x"}`),
	})
	allowed = r.audit.find(string(policy.PluginCommandSafe), policy.Allow)
	if d := string(allowed[len(allowed)-1].Detail); !strings.Contains(d, `"vmid":9007199254740993`) {
		t.Errorf("the start's audit %s does not hold the VMID sent", d)
	}
}

// With dangerous commands to confirm, a stop waits for an approval and is
// sent once approved; a guest replaced while it waits is not stopped.
func TestOfficialProxmoxStopHeldForApproval(t *testing.T) {
	r := runProxmox(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeConfirm}})
	stop := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := r.command(t, policy.ActorWeb, "stop", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"})
			done <- err
		}()
		return done
	}
	held := func() store.Approval {
		t.Helper()
		var a store.Approval
		waitFor(t, "the stop held", func() bool {
			list, err := r.st.Approvals().List(t.Context(), store.ApprovalPending, 10)
			if err != nil || len(list) == 0 {
				return false
			}
			a = list[0]
			return true
		})
		return a
	}
	result := func(done <-chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(15 * time.Second):
			t.Fatal("the held stop did not end")
			return nil
		}
	}

	// Approved: sent once, after the approval.
	done := stop()
	a := held()
	if a.Action != string(policy.PluginCommandDangerous) || a.Target != "proxmox/stop" {
		t.Errorf("held = %+v", a)
	}
	// The approver sees which guest it is for before it runs.
	if d := string(a.Detail); !strings.Contains(d, `"args":{"kind":"qemu","name":"home-assistant","vmid":100}`) {
		t.Errorf("held detail = %s, want the guest", d)
	}
	if got := r.mock.Posts(); len(got) != 0 {
		t.Fatalf("a held stop reached the server: %v", got)
	}
	if err := r.pol.Decide(t.Context(), policy.ActorAdmin, "admin", a.ID, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := result(done); err != nil {
		t.Fatal(err)
	}
	if got := r.mock.Posts(); len(got) != 1 || got[0] != "/api2/json/nodes/pve1/qemu/100/status/stop" {
		t.Errorf("posts = %v", got)
	}

	// Replaced while held: refused, nothing sent.
	if _, err := r.command(t, policy.ActorWeb, "start", map[string]any{"vmid": 100, "kind": "qemu", "name": "home-assistant"}); err != nil {
		t.Fatal(err)
	}
	done = stop()
	a = held()
	r.mock.ReplaceGuest(100, "qemu", "intruder", "pve1")
	if err := r.pol.Decide(t.Context(), policy.ActorAdmin, "admin", a.ID, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := result(done); err == nil || !strings.Contains(err.Error(), "the guest changed") {
		t.Errorf("stop of a replaced guest = %v", err)
	}
	if got := r.mock.Posts(); len(got) != 2 {
		t.Errorf("posts = %v, want the first stop and the start only", got)
	}
}
