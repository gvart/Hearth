// SPDX-License-Identifier: AGPL-3.0-only

package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/internal/policy"
	"github.com/gvart/hearth/internal/store"
	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

const kubeToken = "kube-lab-token-0123456789abcdef" //nolint:gosec // a made-up token for the fake API server

// kubeRun is the official Kubernetes plugin, built for WASM and run by the
// manager as the hub runs it, against fake API servers: instance lab with a
// ServiceAccount token, instance cert with a client certificate, instance
// foreign whose CA is not the server's, and instance expired whose client
// certificate has expired.
type kubeRun struct {
	m       *Manager
	api     *kubemock.Server
	audit   *memAudit
	logs    *syncBuffer
	pol     *policy.Engine
	st      *store.Store
	secrets []string
}

func runKubernetes(t *testing.T, cfg policy.Config, opts ...func(*Options)) *kubeRun {
	t.Helper()
	pki, err := kubemock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	other, err := kubemock.NewPKI()
	if err != nil {
		t.Fatal(err)
	}
	api, err := kubemock.New(kubemock.Options{PKI: pki, Token: kubeToken})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	api.Put(kubemock.Nodes, kubemock.Node("pi-1", "10.0.0.11", true))
	api.Put(kubemock.Nodes, kubemock.Node("pi-2", "10.0.0.12", false))
	api.Put(kubemock.Namespaces, kubemock.Namespace("apps"))
	api.Put(kubemock.Deployments, kubemock.Deployment("apps", "web", 2, 2))
	p := kubemock.Pod("apps", "web-a", "pi-1", true)
	p["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{"kind": "ReplicaSet", "name": "web-7d9", "controller": true}}
	api.Put(kubemock.Pods, p)
	api.SetLog("apps", "web-a", "app", "listening on :8080\n")

	crt, key, err := pki.Client("hearth", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ecrt, ekey, err := pki.Client("old", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	dir := tempDir(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "kubernetes", RepoManifestAsset))
	if err != nil {
		t.Fatal(err)
	}
	mv2, err := ParseManifestV2(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(buildWasm(t, "../../plugins/kubernetes"), filepath.Join(dir, mv2.Module)); err != nil {
		t.Fatal(err)
	}
	man := mv2.Entry().RuntimeManifest(dir, mv2.Module)
	instance := func(id string, ca []byte, secrets ...string) RunInstance {
		settings, _ := json.Marshal(map[string]any{"server": api.URL(), "ca": kubemock.Base64(ca)})
		return RunInstance{ID: id, Settings: settings, Hosts: []string{api.HostPort()}, Secrets: secrets, SecretsDigest: "1"}
	}
	man.Instances = []RunInstance{
		instance("lab", pki.CAPEM, "token"),
		instance("cert", pki.CAPEM, "client_cert", "client_key"),
		instance("foreign", other.CAPEM, "token"),
		instance("expired", pki.CAPEM, "client_cert", "client_key"),
	}
	// A kubeconfig's base64 for cert, PEM for expired: the hub takes both.
	secrets := map[string]map[string]string{
		"lab":     {"token": kubeToken},
		"cert":    {"client_cert": kubemock.Base64(crt), "client_key": kubemock.Base64(key)},
		"foreign": {"token": kubeToken},
		"expired": {"client_cert": string(ecrt), "client_key": string(ekey)},
	}

	st, err := store.Open(t.Context(), filepath.Join(tempDir(t), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &kubeRun{api: api, audit: &memAudit{}, logs: &syncBuffer{}, st: st}
	for _, s := range secrets {
		for _, v := range s {
			r.secrets = append(r.secrets, v, v[len(v)/2:len(v)/2+16])
		}
	}
	r.pol = policy.NewWithConfig(r.audit, st.Approvals(), cfg)
	o := v2Options()
	for _, f := range opts {
		f(&o)
	}
	r.m, err = New(Config{
		Policy: r.pol, Options: o,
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
	waitFor(t, "the nodes", func() bool { return entityState(r.m, "kubernetes", "lab.pi-1", "ready") == "true" })
	return r
}

func (r *kubeRun) command(t *testing.T, actor, instance, name string, args map[string]any) (CommandResult, error) {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	return r.m.Command(webSession(t.Context()), actor, "x", "kubernetes", CommandRequest{Command: name, Instance: instance, Args: raw})
}

// writes is the requests that changed something on the fake.
func (r *kubeRun) writes() []string {
	var out []string
	for _, a := range r.api.Actions() {
		if !strings.HasPrefix(a, "GET ") {
			out = append(out, a)
		}
	}
	return out
}

// The cluster's nodes become devices over the token and the client
// certificate; a CA that is not the server's and an expired certificate
// are refused, saying why; the commands keep the built-in kube.* actions'
// actors; and no credential shows anywhere.
func TestOfficialKubernetesPlugin(t *testing.T) {
	r := runKubernetes(t, policy.Config{})
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(r.logs.String())
		}
	})
	m := r.m
	if got := entityState(m, "kubernetes", "lab.pi-2", "ready"); got != "false" {
		t.Errorf("pi-2 ready = %s", got)
	}
	waitFor(t, "the certificate's nodes", func() bool { return entityState(m, "kubernetes", "cert.pi-1", "ready") == "true" })
	if r.api.Users()["hearth"] == 0 {
		t.Errorf("the client certificate was not used: %v", r.api.Users())
	}
	res, err := r.command(t, policy.ActorWeb, "lab", "status", nil)
	if err != nil || !strings.Contains(res.Output, "2 nodes") {
		t.Errorf("status = %+v, %v", res, err)
	}
	for _, tc := range []struct{ instance, want string }{
		{"foreign", "certificate signed by unknown authority"},
		{"expired", "certificate"},
	} {
		var out string
		waitFor(t, tc.instance+" in error", func() bool {
			res, err := r.command(t, policy.ActorWeb, tc.instance, "status", nil)
			b, _ := json.Marshal(res.Data)
			out = res.Output + string(b)
			if err != nil {
				out += err.Error()
			}
			return strings.Contains(out, tc.want)
		})

		if !strings.Contains(out, tc.want) {
			t.Errorf("%s status = %s, want %q", tc.instance, out, tc.want)
		}
	}
	if r.api.Users()["old"] != 0 {
		t.Error("the API took the expired certificate")
	}

	// Logs for the web UI and MCP, audited with the pod; never automations.
	res, err = r.command(t, policy.ActorMCP, "lab", "pod_logs", map[string]any{"namespace": "apps", "pod": "web-a"})
	if err != nil || !strings.Contains(res.Output, "listening on :8080") {
		t.Errorf("pod_logs = %+v, %v", res, err)
	}
	if _, err := r.command(t, policy.ActorAutomation, "lab", "pod_logs", map[string]any{"namespace": "apps", "pod": "web-a"}); !errors.Is(err, policy.ErrDenied) {
		t.Errorf("automation pod_logs = %v, want denied", err)
	}
	logged := 0
	for _, d := range auditDetails(r.audit.find(string(policy.PluginCommandRead), policy.Allow)) {
		if strings.Contains(d, `"args":{"namespace":"apps","pod":"web-a"}`) {
			logged++
		}
	}
	if logged == 0 {
		t.Error("no audit entry names the pod whose logs were read")
	}
	// node_check, as kube.node.ready, for automations only.
	if _, err := r.command(t, policy.ActorAutomation, "lab", "node_check", map[string]any{"node": "pi-2"}); err == nil || !strings.Contains(err.Error(), "not Ready") {
		t.Errorf("node_check pi-2 = %v", err)
	}
	for _, actor := range []string{policy.ActorWeb, policy.ActorMCP} {
		if _, err := r.command(t, actor, "lab", "node_check", map[string]any{"node": "pi-1"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s node_check = %v, want denied", actor, err)
		}
	}
	// delete_node, as kube.node.delete, for automations only: denied to the
	// web UI and MCP before anything is sent.
	for _, actor := range []string{policy.ActorWeb, policy.ActorMCP} {
		if _, err := r.command(t, actor, "lab", "delete_node", map[string]any{"node": "pi-2"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("%s delete_node = %v, want denied", actor, err)
		}
	}
	// A dry run of a drain: the plan, and nothing written. It is decided
	// as the command is (under confirm it waits for an approval too).
	raw, _ := json.Marshal(map[string]any{"node": "pi-1"})
	res, err = r.m.Command(webSession(t.Context()), policy.ActorWeb, "x", "kubernetes", CommandRequest{Command: "drain", Instance: "lab", Args: raw, DryRun: true})
	if err != nil || !strings.Contains(res.Output, "Drain node pi-1") || !strings.Contains(res.Output, "Evict apps/web-a") {
		t.Errorf("drain dry run = %+v, %v", res, err)
	}
	if got := r.writes(); len(got) != 0 {
		t.Fatalf("a dry run wrote: %v", got)
	}
	// A safe write from MCP, audited with its target.
	if _, err := r.command(t, policy.ActorMCP, "lab", "cordon", map[string]any{"node": "pi-1"}); err != nil {
		t.Fatal(err)
	}
	if got := r.writes(); len(got) != 1 || got[0] != "PATCH /api/v1/nodes/pi-1" {
		t.Errorf("writes = %v", got)
	}
	safe := auditDetails(r.audit.find(string(policy.PluginCommandSafe), policy.Allow))
	if len(safe) != 2 || !strings.Contains(safe[0], `"args":{"node":"pi-1"}`) || !strings.Contains(safe[1], "audit_outcome_of") { // the decision, then its outcome
		t.Errorf("safe audit = %v", safe)
	}
	// A case-duplicate key is refused before the plugin sees it.
	raw = json.RawMessage(`{"node":"pi-1","Node":"pi-2"}`)
	if _, err := r.m.Command(webSession(t.Context()), policy.ActorWeb, "x", "kubernetes", CommandRequest{Command: "uncordon", Instance: "lab", Args: raw}); err == nil {
		t.Error("uncordon with a case-duplicate key: no error")
	}
	if got := r.writes(); len(got) != 1 {
		t.Errorf("writes after the refusals = %v", got)
	}

	// The hub dials with the fields of the client certificate and the
	// instance, never a value.
	dials := 0
	for _, e := range r.audit.find(string(policy.PluginHostCall), policy.Allow) {
		var d map[string]any
		_ = json.Unmarshal(e.Detail, &d)
		if d["function"] != hostTLSDial {
			continue
		}
		dials++
		if (d["instance"] == "cert" || d["instance"] == "expired") && d["client_cert"] != "client_cert,client_key" {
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
			t.Error("the hub's log holds a secret")
		}
	}
	if s := status(m, "kubernetes"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("%s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
}

// With dangerous commands to confirm, a drain waits for an approval that
// names the node, and nothing reaches the cluster until it is approved.
func TestOfficialKubernetesDrainHeldForApproval(t *testing.T) {
	r := runKubernetes(t, policy.Config{Classes: map[policy.Class]policy.Mode{policy.Dangerous: policy.ModeConfirm}})
	done := make(chan error, 1)
	go func() {
		_, err := r.command(t, policy.ActorWeb, "lab", "drain", map[string]any{"node": "pi-1"})
		done <- err
	}()
	var a store.Approval
	waitFor(t, "the drain held", func() bool {
		list, err := r.st.Approvals().List(t.Context(), store.ApprovalPending, 10)
		if err != nil || len(list) == 0 {
			return false
		}
		a = list[0]
		return true
	})
	if a.Action != string(policy.PluginCommandDangerous) || a.Target != "kubernetes/drain" || !strings.Contains(string(a.Detail), `"args":{"node":"pi-1"}`) {
		t.Errorf("held = %+v %s", a, a.Detail)
	}
	if got := r.writes(); len(got) != 0 {
		t.Fatalf("a held drain reached the cluster: %v", got)
	}
	if err := r.pol.Decide(t.Context(), policy.ActorAdmin, "admin", a.ID, true, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the approved drain did not end")
	}
	got := r.writes()
	if len(got) != 2 || got[0] != "PATCH /api/v1/nodes/pi-1" || got[1] != "POST /api/v1/namespaces/apps/pods/web-a/eviction" {
		t.Errorf("writes = %v", got)
	}
}

// Past the hub's net.read and net.write budget a call is busy, and the SDK
// tries again a moment later: with 5 calls a second the cluster still
// lists and a command still answers, slower, and the plugin never restarts:
// not even for the dials of instances whose server refuses them, which the
// plugin paces with the closes the SDK makes of them.
func TestOfficialKubernetesRawCallsBusy(t *testing.T) {
	r := runKubernetes(t, policy.Config{}, func(o *Options) {
		o.rawCalls = 5
		o.CommandTimeout = 30 * time.Second
	})
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(r.logs.String())
		}
	})
	if _, err := r.command(t, policy.ActorAutomation, "lab", "node_check", map[string]any{"node": "pi-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.command(t, policy.ActorWeb, "lab", "cordon", map[string]any{"node": "pi-1"}); err != nil {
		t.Fatal(err)
	}
	if s := status(r.m, "kubernetes"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("%s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
}

// A drain a PodDisruptionBudget keeps refusing answers partial, and a write
// the cluster never answered unknown: the caller gets the result with its
// outcome, and the audit records neither as ok.
func TestOfficialKubernetesOutcomeAudited(t *testing.T) {
	r := runKubernetes(t, policy.Config{})
	r.api.Refuse("apps/web-a", 1000)
	res, err := r.command(t, policy.ActorWeb, "lab", "drain", map[string]any{"node": "pi-1", "timeout_seconds": 1})
	if err != nil || res.Outcome != OutcomePartial || !strings.Contains(res.Output, "apps/web-a") {
		t.Fatalf("drain = %+v, %v", res, err)
	}
	r.api.SetNoAnswer(true)
	res, err = r.command(t, policy.ActorMCP, "lab", "uncordon", map[string]any{"node": "pi-1"})
	if err != nil || res.Outcome != OutcomeUnknown {
		t.Fatalf("uncordon without an answer = %+v, %v", res, err)
	}
	for action, want := range map[policy.Action]string{
		policy.PluginCommandDangerous: "answered partial",
		policy.PluginCommandSafe:      "answered unknown",
	} {
		var outcome *store.AuditEntry
		for _, e := range r.audit.find(string(action), policy.Allow) {
			if strings.Contains(string(e.Detail), "audit_outcome_of") {
				outcome = &e
			}
		}
		if outcome == nil || !strings.HasPrefix(outcome.Result, "error: ") || !strings.Contains(outcome.Result, want) {
			t.Errorf("%s outcome audited as %+v", action, outcome)
		}
	}
}

// evictions counts the eviction requests the fake received.
func (r *kubeRun) evictions() int {
	n := 0
	for _, a := range r.writes() {
		if strings.HasSuffix(a, "/eviction") {
			n++
		}
	}
	return n
}

// A drain declares its own timeout: the hub waits for it past its command
// timeout (2 s here), and meanwhile the instance's status, its reads and
// another command answer at once, and the plugin is never restarted.
func TestOfficialKubernetesLongDrain(t *testing.T) {
	r := runKubernetes(t, policy.Config{})
	r.api.Refuse("apps/web-a", 1000)
	type answer struct {
		res CommandResult
		err error
	}
	done := make(chan answer, 1)
	start := time.Now()
	go func() {
		res, err := r.command(t, policy.ActorWeb, "lab", "drain", map[string]any{"node": "pi-1", "timeout_seconds": 4})
		done <- answer{res, err}
	}()
	waitFor(t, "the first eviction", func() bool { return r.evictions() > 0 })
	for _, c := range []struct {
		name string
		args map[string]any
	}{{"status", nil}, {"nodes", nil}, {"cordon", map[string]any{"node": "pi-2"}}} {
		t0 := time.Now()
		if _, err := r.command(t, policy.ActorWeb, "lab", c.name, c.args); err != nil {
			t.Fatalf("%s during the drain: %v", c.name, err)
		}
		if d := time.Since(t0); d > time.Second {
			t.Errorf("%s during the drain took %s", c.name, d)
		}
	}
	select {
	case a := <-done:
		if a.err != nil || a.res.Outcome != OutcomePartial {
			t.Fatalf("drain = %+v, %v", a.res, a.err)
		}
		if d := time.Since(start); d < 4*time.Second {
			t.Errorf("the drain answered after %s, before its 4 s", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the drain did not answer")
	}
	if s := status(r.m, "kubernetes"); s.Restarts != 0 || s.State != StateRunning {
		t.Errorf("%s, %d restarts (%s)", s.State, s.Restarts, s.Error)
	}
}

// A drain whose caller gives up is cancelled in the plugin too: it stops
// retrying its evictions.
func TestOfficialKubernetesDrainCancelled(t *testing.T) {
	r := runKubernetes(t, policy.Config{})
	r.api.Refuse("apps/web-a", 1000)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"node": "pi-1", "timeout_seconds": 60})
		_, err := r.m.Command(webSession(ctx), policy.ActorWeb, "x", "kubernetes", CommandRequest{Command: "drain", Instance: "lab", Args: raw})
		done <- err
	}()
	waitFor(t, "the first eviction", func() bool { return r.evictions() > 0 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled drain: %v", err)
	}
	n := r.evictions()
	time.Sleep(7 * time.Second) // past the 5 s a refused eviction is retried after
	if got := r.evictions(); got != n {
		t.Errorf("evictions went on after the cancel: %d, then %d", n, got)
	}
}

// A drain from the web is dangerous: without the admin password again it is
// denied and audited, its dry run too, and nothing reaches the cluster; a
// cordon (safe) never asks; with the password the drain runs.
func TestOfficialKubernetesDrainReauth(t *testing.T) {
	r := runKubernetes(t, policy.Config{})
	errNoPassword := fmt.Errorf("no password again: %w", policy.ErrDenied)
	asked := 0
	refuse := func(context.Context) error { asked++; return errNoPassword }
	pass := func(context.Context) error { asked++; return nil }
	run := func(command string, dryRun bool, reauth func(context.Context) error) (CommandResult, error) {
		raw, _ := json.Marshal(map[string]any{"node": "pi-1"})
		return r.m.Command(policy.WithReauth(t.Context(), reauth), policy.ActorWeb, "10.0.0.1", "kubernetes",
			CommandRequest{Command: command, Instance: "lab", Args: raw, DryRun: dryRun})
	}

	for _, dry := range []bool{false, true} {
		if _, err := run("drain", dry, refuse); !errors.Is(err, errNoPassword) {
			t.Fatalf("drain (dry run %v) without the password: %v", dry, err)
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d times, want 2", asked)
	}
	if w := r.writes(); len(w) != 0 {
		t.Fatalf("a refused drain reached the cluster: %v", w)
	}
	if d := r.audit.find(string(policy.PluginCommandDangerous), policy.Deny); len(d) != 2 || d[0].Target != "kubernetes/drain" {
		t.Fatalf("denied = %+v", d)
	}

	if _, err := run("cordon", false, refuse); err != nil || asked != 2 {
		t.Fatalf("cordon: %v (asked %d)", err, asked)
	}
	res, err := run("drain", false, pass)
	if err != nil || asked != 3 || res.Outcome == OutcomeUnknown || r.evictions() == 0 {
		t.Fatalf("drain with the password = %+v, %v (asked %d, %d evictions)", res, err, asked, r.evictions())
	}
}
