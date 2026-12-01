// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/plugins/talos/talosmock"
)

// talosRun is the official Talos plugin, built for WASM and run by the
// manager as the hub runs it, against two fake Talos APIs over mutual TLS:
// instance lab, whose client certificate the API takes, and instance
// foreign, whose certificate is of another cluster.
type talosRun struct {
	m       *Manager
	api     *talosmock.Server
	audit   *memAudit
	logs    *syncBuffer
	secrets []string
}

func runTalos(t *testing.T, cfg policy.Config, opts ...func(*Options)) *talosRun {
	t.Helper()
	pki, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	other, err := talosmock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	api, err := talosmock.New(talosmock.Options{PKI: pki})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	api.SetDown("10.0.0.3", true)
	foreignAPI, err := talosmock.New(talosmock.Options{PKI: pki})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(foreignAPI.Close)
	crt, key, err := pki.Client(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	fcrt, fkey, err := other.Client(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "talos", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/talos"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id, endpoint string, nodes ...string) RunInstance {
		settings, _ := json.Marshal(map[string]any{"endpoint": endpoint, "ca": talosmock.Base64(pki.CAPEM), "nodes": nodes})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{endpoint}, Secrets: []string{"crt", "key"}, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{instance("lab", api.Endpoint(), "10.0.0.1", "10.0.0.2", "10.0.0.3"), instance("foreign", foreignAPI.Endpoint(), "10.0.0.1")}
	// The talosconfig's base64 for lab, PEM for foreign: the hub takes both.
	secrets := map[string]map[string]string{
		"lab":     {"crt": talosmock.Base64(crt), "key": talosmock.Base64(key)},
		"foreign": {"crt": string(fcrt), "key": string(fkey)},
	}
	r := &talosRun{api: api, audit: &memAudit{}, logs: &syncBuffer{}}
	for _, s := range secrets {
		for _, v := range s {
			// The value, and a piece of it.
			r.secrets = append(r.secrets, v, v[len(v)/2:len(v)/2+24])
		}
	}
	pol := policy.NewWithConfig(r.audit, nil, cfg)
	o := v2Options()
	for _, f := range opts {
		f(&o)
	}
	r.m, err = New(Config{
		Policy: pol, Options: o,
		Log: slog.New(slog.NewTextHandler(r.logs, nil)),
		Secrets: func(_ context.Context, _, instance string) (map[string]string, error) {
			return secrets[instance], nil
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
	return r
}

func (r *talosRun) command(t *testing.T, actor, instance, name string, args map[string]any) (CommandResult, error) {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	return r.m.Command(t.Context(), actor, "x", "talos", CommandRequest{Command: name, Instance: instance, Args: raw})
}

// The plugin's nodes read over mutual TLS the hub does with the instance's
// client certificate (base64 or PEM), a certificate of another cluster
// refused by the API, a node down while the others read, the commands for
// the web UI and automations only, and the secrets shown nowhere.
func TestOfficialTalosPlugin(t *testing.T) {
	r := runTalos(t, policy.Config{})
	m := r.m
	waitFor(t, "the nodes read", func() bool { return entityState(m, "talos", "lab.10.0.0.1", "version") == `"v1.12.7"` })
	if got := entityState(m, "talos", "lab.10.0.0.2", "health"); got != `"unhealthy"` {
		t.Errorf("10.0.0.2 health = %s", got)
	}
	if got := entityState(m, "talos", "lab.10.0.0.3", "status"); got != `"offline"` {
		t.Errorf("10.0.0.3, down, status = %s", got)
	}
	res, err := r.command(t, policy.ActorWeb, "lab", "status", nil)
	if err != nil || res.Output != "lab: 2 of 3 nodes answer, 1 healthy" {
		t.Errorf("status = %+v, %v", res, err)
	}
	// A burst: 100 checks back to back, 600 gRPC calls on one HTTP/2
	// connection, about 1,250 net.write and net.read calls a second on an
	// M2 Pro, under the 2,000 the hub allows (maxRawCalls). Over it, a call
	// is busy and the SDK tries again a moment later: never a failure.
	for i := range 100 {
		if _, err := r.command(t, policy.ActorWeb, "lab", "node_check", map[string]any{"node": "10.0.0.1"}); err != nil {
			t.Fatalf("check %d: %v", i, err)
		}
	}
	if s := status(m, "talos"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("after the burst: %s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
	// A runbook's plugin_check runs node_check as an automation.
	res, err = r.command(t, policy.ActorAutomation, "lab", "node_check", map[string]any{"node": "10.0.0.1", "version": "v1.12.7", "healthy": true})
	if err != nil || !strings.Contains(res.Output, "runs v1.12.7 and is healthy") {
		t.Errorf("node_check = %+v, %v", res, err)
	}
	if _, err := r.command(t, policy.ActorAutomation, "lab", "node_check", map[string]any{"node": "10.0.0.2", "healthy": true}); err == nil ||
		!strings.Contains(err.Error(), "etcd Running unhealthy") {
		t.Errorf("node_check of an unhealthy node = %v", err)
	}
	// The node checked is audited, as talos.read's target was.
	checked := 0
	for _, d := range auditDetails(r.audit.find(string(policy.PluginCommandRead), policy.Allow)) {
		if strings.Contains(d, `"args":{"node":"10.0.0.2"}`) {
			checked++
		}
	}
	if checked == 0 {
		t.Error("no audit entry names the node checked")
	}
	// As the built-in talos.read: never an MCP client, and the API is not
	// asked.
	before, _ := r.api.Calls()
	for _, c := range []string{"status", "services", "node", "node_check"} {
		if _, err := r.command(t, policy.ActorMCP, "lab", c, map[string]any{"node": "10.0.0.1"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("mcp %s = %v, want denied", c, err)
		}
	}
	if after, _ := r.api.Calls(); len(after) != len(before) {
		t.Errorf("an MCP client's command reached the API: %v", after[len(before):])
	}

	// The foreign certificate: the API refuses the handshake, nothing is
	// read, and the instance says why.
	res, err = r.command(t, policy.ActorWeb, "foreign", "status", nil)
	if err == nil || !strings.Contains(err.Error()+res.Output, "certificate") {
		t.Errorf("foreign status = %+v, %v; want a certificate error", res, err)
	}

	// Every dial names the fields of its client certificate and its
	// instance, never a value.
	dials := 0
	for _, e := range r.audit.find(string(policy.PluginHostCall), policy.Allow) {
		var d map[string]any
		_ = json.Unmarshal(e.Detail, &d)
		if d["function"] != hostTLSDial {
			continue
		}
		dials++
		if d["client_cert"] != "crt,key" || d["tls"] != "ca" || (d["instance"] != "lab" && d["instance"] != "foreign") {
			t.Errorf("tls.dial detail = %v", d)
		}
	}
	if dials == 0 {
		t.Error("no tls.dial audited")
	}
	r.audit.mu.Lock()
	entries := toAuditEntries(r.audit)
	r.audit.mu.Unlock()
	for _, s := range r.secrets {
		for _, e := range entries {
			if strings.Contains(e, s) {
				t.Errorf("the audit holds a secret: %.200s", e)
			}
		}
		if strings.Contains(r.logs.String(), s) {
			t.Errorf("the hub's log holds a secret")
		}
	}
}

// toAuditEntries is every entry as text. a's lock is held.
func toAuditEntries(a *memAudit) []string {
	out := make([]string, 0, len(a.entries))
	for _, e := range a.entries {
		out = append(out, e.Action+" "+e.Target+" "+e.Result+" "+string(e.Detail))
	}
	return out
}

// Past the hub's net.read and net.write budget a call is busy: the SDK
// waits a moment and tries again, so a check only takes longer. With 5
// calls a second, a check of three nodes (18 gRPC calls) takes seconds, and
// passes; the plugin never restarts.
func TestOfficialTalosRawCallsBusy(t *testing.T) {
	r := runTalos(t, policy.Config{}, func(o *Options) {
		o.rawCalls = 5
		o.CommandTimeout = 30 * time.Second
	})
	waitFor(t, "the lab nodes", func() bool { return len(status(r.m, "talos").Devices) >= 3 })
	start := time.Now()
	if _, err := r.command(t, policy.ActorWeb, "lab", "node_check", map[string]any{"node": "10.0.0.1", "healthy": true}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("a check took %s: the budget did not hold it back", d)
	}
	if s := status(r.m, "talos"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("%s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
}
