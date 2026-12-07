// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
	"github.com/gvart/hearth/plugins/kubernetes/kubemock"
)

const token = "lab-secret-token"

// lab is a fake API server with a small cluster: two nodes, a namespace,
// a Deployment and its pods, a DaemonSet pod, a bare pod and an event.
type lab struct {
	api *kubemock.Server
	crt []byte
	key []byte
}

func newLab(t *testing.T, o kubemock.Options) *lab {
	t.Helper()
	if o.PKI == nil {
		p, err := kubemock.NewPKI()
		if err != nil {
			t.Fatal(err)
		}
		o.PKI = p
	}
	if o.PageSize == 0 {
		o.PageSize = 2 // every list pages
	}
	api, err := kubemock.New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	crt, key, err := o.PKI.Client("hearth", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	api.Put(kubemock.Nodes, kubemock.Node("pi-1", "10.0.0.11", true))
	api.Put(kubemock.Nodes, kubemock.Node("pi-2", "10.0.0.12", true))
	api.Put(kubemock.Namespaces, kubemock.Namespace("apps"))
	api.Put(kubemock.Deployments, kubemock.Deployment("apps", "web", 2, 2))
	api.Put(kubemock.DaemonSets, kubemock.DaemonSet("apps", "agent", 2, 2))
	for i, n := range []string{"web-a", "web-b"} {
		p := kubemock.Pod("apps", n, fmt.Sprintf("pi-%d", i+1), true)
		p["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{"kind": "ReplicaSet", "name": "web-7d9", "controller": true}}
		api.Put(kubemock.Pods, p)
	}
	ds := kubemock.Pod("apps", "agent-x", "pi-1", true)
	ds["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{"kind": "DaemonSet", "name": "agent", "controller": true}}
	api.Put(kubemock.Pods, ds)
	bare := kubemock.Pod("apps", "debug", "pi-1", true)
	bare["spec"].(map[string]any)["volumes"] = []any{map[string]any{"name": "scratch", "emptyDir": map[string]any{}}}
	api.Put(kubemock.Pods, bare)
	api.Put(kubemock.Events, kubemock.Event("apps", "ev-1", "Warning", "BackOff", "Back-off restarting failed container", "Pod", "web-a"))
	return &lab{api: api, crt: crt, key: key}
}

// dialer dials as the hub does for tls.dial: the CA the plugin names
// checks the server (or the system's roots), and the client certificate is
// crt and key when the plugin names them.
func dialer(crt, key []byte, dials *int) dialFunc {
	return func(ctx context.Context, addr string, cfg sdk.TLSConfig) (net.Conn, error) {
		if dials != nil {
			*dials++
		}
		tc := &tls.Config{ServerName: cfg.ServerName, NextProtos: cfg.ALPN, MinVersion: tls.VersionTLS12}
		if tc.ServerName == "" {
			tc.ServerName, _, _ = net.SplitHostPort(addr)
		}
		if cfg.CA != "" {
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM([]byte(cfg.CA)) {
				return nil, errors.New("no CA")
			}
			tc.RootCAs = pool
		}
		if cfg.ClientCert != "" {
			if cfg.ClientCert != fieldCert || cfg.ClientKey != fieldKey || cfg.Instance == "" {
				return nil, errors.New("the dial names the wrong client certificate")
			}
			pair, err := tls.X509KeyPair(crt, key)
			if err != nil {
				return nil, err
			}
			tc.Certificates = []tls.Certificate{pair}
		}
		return (&tls.Dialer{Config: tc}).DialContext(ctx, "tcp", addr)
	}
}

func (l *lab) settings() map[string]any {
	return map[string]any{"server": l.api.URL(), "ca": kubemock.Base64(l.api.PKI.CAPEM)}
}

// plugin is the plugin with instance lab of the fake, with the token, once
// it listed the cluster.
func (l *lab) plugin(t *testing.T) *kube {
	t.Helper()
	x := newPlugin(dialer(l.crt, l.key, nil))
	x.ctx = t.Context()
	x.pace.gap = time.Millisecond
	x.evictRetry, x.gonePoll = 20*time.Millisecond, 10*time.Millisecond
	if err := configureWith(t, x, "lab", l.settings(), map[string]string{fieldToken: token}); err != nil {
		t.Fatal(err)
	}
	waitState(t, x, "lab", stateConnected)
	return x
}

func configureWith(t *testing.T, x *kube, id string, set map[string]any, secrets map[string]string) error {
	t.Helper()
	b, _ := json.Marshal(set)
	return x.configure(t.Context(), sdk.Instance{ID: id, Settings: b, Secrets: secrets})
}

func kstatus(t *testing.T, x *kube, id string) map[string]any {
	t.Helper()
	res, err := x.handle(t.Context(), sdk.Command{Name: "status", Instance: id})
	if err != nil {
		t.Fatal(err)
	}
	return res.Data.(map[string]any)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitState(t *testing.T, x *kube, id, state string) map[string]any {
	t.Helper()
	var st map[string]any
	waitFor(t, "state "+state, func() bool {
		st = kstatus(t, x, id)
		return st["state"] == state
	})
	return st
}

func run(t *testing.T, x *kube, name string, args any, dry bool) (sdk.Result, error) {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	return x.handle(t.Context(), sdk.Command{Name: name, Instance: "lab", Args: raw, DryRun: dry})
}

func tableRows(t *testing.T, x *kube, name string, args any) []map[string]any {
	t.Helper()
	res, err := run(t, x, name, args, false)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := res.Data.(map[string]any)["rows"].([]map[string]any)
	return rows
}

func names(rows []map[string]any, field string) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprint(r[field]))
	}
	return out
}

func entity(d sdk.Device, id string) any {
	for _, e := range d.Entities {
		if e.ID == id {
			return e.State
		}
	}
	return "missing"
}

// The cluster is listed page by page, then watched: the devices are its
// nodes, linked by name, hostname and address, and every change reaches
// the cache the views read.
func TestWatchKeepsTheCache(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	st := kstatus(t, x, "lab")
	if st["nodes"] != 2 || st["pods"] != 4 || st["workloads"] != 2 || st["namespaces"] != 1 || st["protocol"] != "h2" {
		t.Errorf("status = %v", st)
	}
	devs, _ := x.discover(t.Context())
	if len(devs) != 2 || devs[0].ID != "lab.pi-1" || devs[0].Instance != "lab" || entity(devs[0], "ready") != true || entity(devs[0], "pods") != 3 {
		t.Fatalf("devices = %+v", devs)
	}
	if l := devs[0].Links; l["k8s_node"] != "pi-1" || l["hostname"] != "pi-1" || l["ip"] != "10.0.0.11" {
		t.Errorf("links = %v", l)
	}
	if got := names(tableRows(t, x, "pods", nil), "name"); !slices.Equal(got, []string{"agent-x", "debug", "web-a", "web-b"}) {
		t.Errorf("pods = %v", got)
	}
	// A pod that crashes comes first, so that a cut keeps it.
	crash := kubemock.Pod("apps", "zz-crash", "pi-2", false)
	crash["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
	l.api.Put(kubemock.Pods, crash)
	waitFor(t, "the new pod", func() bool { return len(tableRows(t, x, "pods", nil)) == 5 })
	rows := tableRows(t, x, "pods", nil)
	if rows[0]["name"] != "zz-crash" || rows[0]["status"] != "error" || rows[0]["state"] != "CrashLoopBackOff" {
		t.Errorf("first pod = %v", rows[0])
	}
	if got := names(tableRows(t, x, "pods", map[string]any{"node": "pi-2"}), "name"); !slices.Equal(got, []string{"zz-crash", "web-b"}) {
		t.Errorf("pods of pi-2 = %v", got)
	}
	// A device panel names the device: its node's pods.
	res, err := x.handle(t.Context(), sdk.Command{Name: "pods", Instance: "lab", Device: "lab.pi-2"})
	if err != nil || len(res.Data.(map[string]any)["rows"].([]map[string]any)) != 2 {
		t.Errorf("pods of device lab.pi-2 = %v, %v", res.Data, err)
	}
	l.api.Delete(kubemock.Pods, crash)
	waitFor(t, "the pod gone", func() bool { return len(tableRows(t, x, "pods", nil)) == 4 })
	// A node going NotReady reaches its device.
	l.api.Put(kubemock.Nodes, kubemock.Node("pi-2", "10.0.0.12", false))
	waitFor(t, "pi-2 not ready", func() bool {
		devs, _ := x.discover(t.Context())
		return entity(devs[1], "ready") == false
	})
	card, err := x.handle(t.Context(), sdk.Command{Name: "node", Instance: "lab", Device: "lab.pi-2"})
	if err != nil || !strings.Contains(card.Output, "NotReady") {
		t.Errorf("node card = %+v, %v", card, err)
	}
	if got := names(tableRows(t, x, "workloads", nil), "id"); !slices.Equal(got, []string{"DaemonSet/apps/agent", "Deployment/apps/web"}) {
		t.Errorf("workloads = %v", got)
	}
	if ev := tableRows(t, x, "events", nil); len(ev) != 1 || ev[0]["status"] != "warn" || ev[0]["object"] != "pod/web-a" {
		t.Errorf("events = %v", ev)
	}
	if ns := tableRows(t, x, "namespaces", nil); len(ns) != 1 || ns[0]["pods"] != 4 {
		t.Errorf("namespaces = %v", ns)
	}
}

// HTTP/1.1 only works the same, one connection a request in flight.
func TestHTTP1(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token, HTTP1Only: true})
	x := l.plugin(t)
	if st := kstatus(t, x, "lab"); st["protocol"] != "http/1.1" || st["pods"] != 4 {
		t.Errorf("status = %v", st)
	}
	l.api.Put(kubemock.Pods, kubemock.Pod("apps", "late", "pi-1", true))
	waitFor(t, "the new pod", func() bool { return len(tableRows(t, x, "pods", nil)) == 5 })
}

// A watch the server ends is watched again from where it was, and one the
// server has compacted past (410 Gone) lists again: nothing is lost.
func TestWatchDropAndGone(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	watches := l.api.Watches(kubemock.Pods)
	l.api.DropWatches()
	l.api.Put(kubemock.Pods, kubemock.Pod("apps", "after-drop", "pi-1", true))
	waitFor(t, "the pod after the drop", func() bool { return len(tableRows(t, x, "pods", nil)) == 5 })
	if l.api.Watches(kubemock.Pods) <= watches || l.api.Lists(kubemock.Pods) != 2 { // 4 pods at 2 a page: a dropped watch lists nothing again
		t.Errorf("watches %d (was %d), lists %d", l.api.Watches(kubemock.Pods), watches, l.api.Lists(kubemock.Pods))
	}
	// The pod comes before the plugin lists again: a list between the two
	// would be of a version compacted already, its watch Gone, and the
	// plugin would list once more after a back-off.
	l.api.SetStalled(true)
	l.api.Compact(kubemock.Pods)
	l.api.Put(kubemock.Pods, kubemock.Pod("apps", "after-gone", "pi-1", true))
	l.api.SetStalled(false)
	waitFor(t, "the pod after the relist", func() bool { return len(tableRows(t, x, "pods", nil)) == 6 })
	if st := kstatus(t, x, "lab"); st["relists"] != 1 {
		t.Errorf("relists = %v", st["relists"])
	}
}

// An object with a field of the wrong type is left out and counted; one
// larger than maxObject fails the read, never the module; a body that is
// not JSON fails it too. Each shows in the status.
func TestMalformedAndOversize(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	l.api.PutRaw(kubemock.Pods, "apps/bad", []byte(`{"metadata":{"namespace":"apps","name":"bad","resourceVersion":"900"},"status":{"containerStatuses":[{"restartCount":"many"}]}}`))
	x := l.plugin(t)
	st := kstatus(t, x, "lab")
	if st["pods"] != 4 || st["malformed"] != 1 {
		t.Errorf("status = %v", st)
	}
	big := kubemock.Pod("apps", "big", "pi-1", true)
	big["metadata"].(map[string]any)["annotations"] = map[string]any{"blob": strings.Repeat("x", maxObject)}
	l.api.Put(kubemock.Pods, big)
	st = waitState(t, x, "lab", stateError)
	if !strings.Contains(fmt.Sprint(st["error"]), "larger than") {
		t.Errorf("error = %v", st["error"])
	}
	l.api.Delete(kubemock.Pods, big)
	l.api.Compact(kubemock.Pods) // the watch cannot start before the big pod: list again
	waitState(t, x, "lab", stateConnected)
}

// A token the server refuses leaves the instance in error, saying so, and
// the token is in no answer; a configure without a credential, with half a
// certificate, a plain http URL or a CA that is none is refused before any
// dial.
func TestCredentials(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := newPlugin(dialer(l.crt, l.key, nil))
	x.ctx = t.Context()
	wrong := "wrong-token-0123456789"
	if err := configureWith(t, x, "lab", l.settings(), map[string]string{fieldToken: wrong}); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, x, "lab", stateError)
	if !strings.Contains(fmt.Sprint(st["error"]), "Unauthorized") {
		t.Errorf("error = %v", st["error"])
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), wrong) {
		t.Error("the token is in the status")
	}
	if _, err := run(t, x, "node_check", map[string]any{"node": "pi-1"}, false); err == nil || strings.Contains(err.Error(), wrong) {
		t.Errorf("node_check = %v", err)
	}

	// The client certificate, named: the server sees its user.
	y := newPlugin(dialer(l.crt, l.key, nil))
	y.ctx = t.Context()
	if err := configureWith(t, y, "cert", l.settings(), map[string]string{fieldCert: "set", fieldKey: "set"}); err != nil {
		t.Fatal(err)
	}
	waitState(t, y, "cert", stateConnected)
	if l.api.Users()["hearth"] == 0 {
		t.Errorf("users = %v", l.api.Users())
	}

	dials := 0
	z := newPlugin(dialer(l.crt, l.key, &dials))
	for _, tc := range []struct {
		set     map[string]any
		secrets map[string]string
		want    string
	}{
		{map[string]any{"server": l.api.URL()}, nil, "set a credential"},
		{map[string]any{"server": l.api.URL()}, map[string]string{fieldCert: "x"}, "go together"},
		{map[string]any{"server": strings.Replace(l.api.URL(), "https", "http", 1)}, map[string]string{fieldToken: token}, "https://"},
		{map[string]any{"server": "https://user:pw@10.0.0.1:6443"}, map[string]string{fieldToken: token}, "https://"}, //nolint:gosec // a test URL
		{map[string]any{"server": l.api.URL(), "ca": "not a certificate"}, map[string]string{fieldToken: token}, "certificate-authority-data"},
		{map[string]any{"server": l.api.URL()}, map[string]string{fieldToken: "two\nlines"}, "one line"},
	} {
		err := configureWith(t, z, "bad", tc.set, tc.secrets)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("configure %v = %v, want %q", tc.set, err, tc.want)
		}
	}
	if dials != 0 {
		t.Errorf("%d dials for refused settings", dials)
	}
}

// The writes do what kubectl would, each planned first: a dry run reads
// and changes nothing.
func TestActions(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)

	res, err := run(t, x, "drain", map[string]any{"node": "pi-1"}, true)
	if err != nil {
		t.Fatal(err)
	}
	d := res.Data.(map[string]any)
	steps := fmt.Sprint(d["steps"])
	if d["dry_run"] != true || !strings.Contains(steps, "Cordon the node") || !strings.Contains(steps, "Evict apps/web-a") ||
		!strings.Contains(steps, "Skip DaemonSet pods: apps/agent-x") || !strings.Contains(fmt.Sprint(d["warnings"]), "emptyDir") {
		t.Errorf("drain plan = %v", d)
	}
	for _, a := range l.api.Actions() {
		if !strings.HasPrefix(a, "GET ") {
			t.Errorf("a dry run wrote: %s", a)
		}
	}

	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"restart_workload", map[string]any{"kind": "Deployment", "namespace": "apps", "name": "web"}, "PATCH /apis/apps/v1/namespaces/apps/deployments/web"},
		{"scale_workload", map[string]any{"kind": "Deployment", "namespace": "apps", "name": "web", "replicas": 3}, "PATCH /apis/apps/v1/namespaces/apps/deployments/web/scale"},
		{"delete_pod", map[string]any{"namespace": "apps", "name": "web-b"}, "DELETE /api/v1/namespaces/apps/pods/web-b"},
		{"cordon", map[string]any{"node": "pi-2"}, "PATCH /api/v1/nodes/pi-2"},
		{"uncordon", map[string]any{"node": "pi-2"}, "PATCH /api/v1/nodes/pi-2"},
		{"delete_node", map[string]any{"node": "pi-2"}, "DELETE /api/v1/nodes/pi-2"},
	} {
		before := len(l.api.Actions())
		res, err := run(t, x, c.name, c.args, false)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Contains(l.api.Actions()[before:], c.want) || res.Output == "" {
			t.Errorf("%s: requests %v, output %q", c.name, l.api.Actions()[before:], res.Output)
		}
	}
	dep := l.api.Object(kubemock.Deployments, "apps/web")
	if dep["spec"].(map[string]any)["replicas"] != float64(3) ||
		dep["spec"].(map[string]any)["template"].(map[string]any)["metadata"].(map[string]any)["annotations"].(map[string]any)[restartedAtAnnotation] == nil {
		t.Errorf("deployment = %v", dep["spec"])
	}
	// Scaling to what it is changes nothing.
	before := len(l.api.Actions())
	if res, err := run(t, x, "scale_workload", map[string]any{"kind": "Deployment", "namespace": "apps", "name": "web", "replicas": 3}, false); err != nil || res.Data.(map[string]any)["result"] != "Nothing to do." {
		t.Errorf("scale again = %v, %v", res, err)
	}
	if slices.ContainsFunc(l.api.Actions()[before:], func(a string) bool { return !strings.HasPrefix(a, "GET ") }) {
		t.Errorf("scale again wrote: %v", l.api.Actions()[before:])
	}
	// The drain: a budget refuses one eviction, which is retried.
	l.api.Refuse("apps/web-a", 1)
	res, err = run(t, x, "drain", map[string]any{"node": "pi-1"}, false)
	if err != nil || !strings.Contains(res.Output, "Drained node pi-1: evicted 2 pods") {
		t.Fatalf("drain = %+v, %v", res, err)
	}
	if n := l.api.Object(kubemock.Nodes, "/pi-1"); n["spec"].(map[string]any)["unschedulable"] != true {
		t.Errorf("pi-1 not cordoned: %v", n["spec"])
	}
	if l.api.Object(kubemock.Pods, "apps/agent-x") == nil {
		t.Error("the DaemonSet pod was evicted")
	}
}

// A drain a budget keeps refusing answers partial, naming the pod and why,
// and leaves the node cordoned; a write whose answer never comes answers
// unknown.
func TestDrainPartialAndUnknownOutcome(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	l.api.Refuse("apps/web-a", 1000)
	res, err := run(t, x, "drain", map[string]any{"node": "pi-1", "timeout_seconds": 1}, false)
	if err != nil || res.Outcome != sdk.OutcomePartial || !strings.Contains(res.Output, "apps/web-a (refused: Cannot evict pod") {
		t.Fatalf("drain = %+v, %v", res, err)
	}
	if n := l.api.Object(kubemock.Nodes, "/pi-1"); n["spec"].(map[string]any)["unschedulable"] != true {
		t.Error("pi-1 not cordoned")
	}
	l.api.SetNoAnswer(true)
	res, err = run(t, x, "uncordon", map[string]any{"node": "pi-1"}, false)
	if err != nil || res.Outcome != sdk.OutcomeUnknown || !strings.Contains(res.Output, "may have reached the cluster") {
		t.Fatalf("uncordon without an answer = %+v, %v", res, err)
	}
	if n := l.api.Object(kubemock.Nodes, "/pi-1"); n["spec"].(map[string]any)["unschedulable"] != false {
		t.Error("the write did not reach the server: the test proves nothing")
	}
}

// Arguments are checked before anything is sent: a name that is no object
// name (a path), a field the command does not take, a kind it does not
// act on, a drain that would wait past the hub's command limit.
func TestInvalidArgs(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	before := len(l.api.Actions())
	for _, c := range []struct {
		name string
		args any
	}{
		{"delete_pod", map[string]any{"namespace": "apps", "name": "../../nodes/pi-1"}},
		{"delete_pod", map[string]any{"namespace": "apps", "name": "web-a", "node": "pi-1"}},
		{"delete_pod", map[string]any{"namespace": "apps", "name": "web-a", "grace": 0}},
		{"delete_pod", nil},
		{"cordon", map[string]any{"node": "PI-1"}},
		{"cordon", map[string]any{"node": "pi-1", "name": "x"}},
		{"scale_workload", map[string]any{"kind": "DaemonSet", "namespace": "apps", "name": "agent", "replicas": 1}},
		{"scale_workload", map[string]any{"kind": "Deployment", "namespace": "apps", "name": "web", "replicas": -1}},
		{"scale_workload", map[string]any{"kind": "Deployment", "namespace": "apps", "name": "web"}},
		{"restart_workload", map[string]any{"kind": "ReplicaSet", "namespace": "apps", "name": "web"}},
		{"drain", map[string]any{"node": "pi-1", "timeout_seconds": 601}},
		{"drain", map[string]any{"node": "pi-1", "timeout_seconds": 0.5}},
		{"pod_logs", map[string]any{"namespace": "apps", "pod": "web-a", "tail_lines": 100000}},
		{"node_check", map[string]any{"node": "pi-1", "ready": true}},
	} {
		if _, err := run(t, x, c.name, c.args, false); err == nil {
			t.Errorf("%s %v: no error", c.name, c.args)
		}
	}
	if got := l.api.Actions()[before:]; len(got) != 0 {
		t.Errorf("requests sent: %v", got)
	}
	if _, err := run(t, x, "status", nil, true); err == nil {
		t.Error("a dry run of a read: no error")
	}
}

// node_check reads the node live: Ready passes, NotReady and missing fail
// saying why; pod_logs reads the last lines.
func TestNodeCheckAndLogs(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	res, err := run(t, x, "node_check", map[string]any{"node": "pi-1"}, false)
	if err != nil || res.Data.(map[string]any)["ready"] != true {
		t.Errorf("node_check pi-1 = %+v, %v", res, err)
	}
	l.api.Put(kubemock.Nodes, kubemock.Node("pi-2", "10.0.0.12", false))
	if _, err := run(t, x, "node_check", map[string]any{"node": "pi-2"}, false); err == nil || !strings.Contains(err.Error(), "not Ready: Ready is False") {
		t.Errorf("node_check pi-2 = %v", err)
	}
	if _, err := run(t, x, "node_check", map[string]any{"node": "pi-9"}, false); err == nil || !strings.Contains(err.Error(), "not in cluster lab") {
		t.Errorf("node_check pi-9 = %v", err)
	}
	l.api.SetLog("apps", "web-a", "app", "one\ntwo\nthree\n")
	res, err = run(t, x, "pod_logs", map[string]any{"namespace": "apps", "pod": "web-a", "container": "app", "tail_lines": 2}, false)
	if err != nil || res.Output != "two\nthree\n" || res.Data.(map[string]any)["lines"] != 2 {
		t.Errorf("pod_logs = %+v, %v", res, err)
	}
	// A pod with a sidecar: without a container, the first one's, or the
	// one its default-container annotation names.
	side := kubemock.Pod("apps", "two", "pi-1", true)
	side["spec"].(map[string]any)["containers"] = []any{map[string]any{"name": "main"}, map[string]any{"name": "proxy"}}
	l.api.Put(kubemock.Pods, side)
	l.api.SetLog("apps", "two", "main", "main line\n")
	l.api.SetLog("apps", "two", "proxy", "proxy line\n")
	res, err = run(t, x, "pod_logs", map[string]any{"namespace": "apps", "pod": "two"}, false)
	if err != nil || res.Output != "main line\n" || res.Data.(map[string]any)["container"] != "main" {
		t.Errorf("pod_logs of a pod with a sidecar = %+v, %v", res, err)
	}
	side["metadata"].(map[string]any)["annotations"] = map[string]any{defaultContainerAnnotation: "proxy"}
	l.api.Put(kubemock.Pods, side)
	if res, err = run(t, x, "pod_logs", map[string]any{"namespace": "apps", "pod": "two"}, false); err != nil || res.Output != "proxy line\n" {
		t.Errorf("pod_logs by the default-container annotation = %+v, %v", res, err)
	}
	if _, err := run(t, x, "pod_logs", map[string]any{"namespace": "apps", "pod": "nope"}, false); err == nil {
		t.Error("logs of no pod: no error")
	}
}

// A stalled API server holds a live read until its deadline, while the
// views keep answering from the cache.
func TestStalledAPI(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	l.api.SetStalled(true)
	defer l.api.SetStalled(false)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := x.handle(ctx, sdk.Command{Name: "node_check", Instance: "lab", Args: json.RawMessage(`{"node":"pi-1"}`)})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("node_check on a stalled API = %v after %s", err, time.Since(start))
	}
	if got := tableRows(t, x, "pods", nil); len(got) != 4 {
		t.Errorf("pods from the cache = %d", len(got))
	}
}

// Two instances keep apart, and a command names its instance unless there
// is only one.
func TestInstances(t *testing.T) {
	a, b := newLab(t, kubemock.Options{Token: token}), newLab(t, kubemock.Options{Token: token})
	b.api.Put(kubemock.Nodes, kubemock.Node("pi-3", "10.0.0.13", true))
	x := a.plugin(t)
	if err := configureWith(t, x, "b", b.settings(), map[string]string{fieldToken: token}); err != nil {
		t.Fatal(err)
	}
	waitState(t, x, "b", stateConnected)
	devs, _ := x.discover(t.Context())
	var ids []string
	for _, d := range devs {
		ids = append(ids, d.ID)
	}
	if !slices.Equal(ids, []string{"b.pi-1", "b.pi-2", "b.pi-3", "lab.pi-1", "lab.pi-2"}) {
		t.Errorf("devices = %v", ids)
	}
	if _, err := x.handle(t.Context(), sdk.Command{Name: "status"}); err == nil || !strings.Contains(err.Error(), "name the cluster") {
		t.Errorf("status of no instance = %v", err)
	}
}

func TestDeviceID(t *testing.T) {
	if got := deviceID("lab", "pi-1"); got != "lab.pi-1" {
		t.Errorf("deviceID = %q", got)
	}
	long := deviceID("lab", strings.Repeat("n", 100))
	if !idRE.MatchString(long) || long == deviceID("lab", strings.Repeat("n", 101)) {
		t.Errorf("deviceID of a long name = %q", long)
	}
}

// A dial that takes long, such as one waiting its turn, holds no lock a
// status needs: in WASM a command that waits past the hub's limit stops the
// plugin.
func TestStatusDoesNotWaitForADial(t *testing.T) {
	release := make(chan struct{})
	x := newPlugin(func(ctx context.Context, _ string, _ sdk.TLSConfig) (net.Conn, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("refused")
	})
	x.ctx = t.Context()
	defer close(release)
	if err := configureWith(t, x, "lab", map[string]any{"server": "https://10.0.0.1:6443"}, map[string]string{fieldToken: token}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the watches dial
	done := make(chan struct{})
	go func() {
		defer close(done)
		kstatus(t, x, "lab")
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("status waited for the dial")
	}
}

// A server that answers every watch 410 Gone, with no event, is listed
// again with a back-off, not in a loop of list and watch.
func TestWatchGoneBacksOff(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	before := l.api.Lists(kubemock.Pods)
	l.api.Compact(kubemock.Pods) // and no change after: every watch is too old
	time.Sleep(3500 * time.Millisecond)
	// Lists at about 0, 1 and 3 s, two pages each.
	if n := l.api.Lists(kubemock.Pods) - before; n > 10 {
		t.Errorf("%d list requests in 3.5 s", n)
	}
	l.api.Put(kubemock.Pods, kubemock.Pod("apps", "after-gone", "pi-1", true))
	waitFor(t, "the pod after the relist", func() bool { return len(tableRows(t, x, "pods", nil)) == 5 })
}

// A list longer than maxListItems, across its pages, fails the read, never
// the module.
func TestListItemsCapped(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := newPlugin(dialer(l.crt, l.key, nil))
	x.ctx = t.Context()
	x.pace.gap = time.Millisecond
	x.maxItems = 3
	if err := configureWith(t, x, "lab", l.settings(), map[string]string{fieldToken: token}); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, x, "lab", stateError)
	if !strings.Contains(fmt.Sprint(st["error"]), "more than 3 items") {
		t.Errorf("error = %v", st["error"])
	}
}

// A server that answers every list page empty, with a continue token,
// fails the list after the pages its items could fill and a few more,
// rather than paging on forever.
func TestListPagesCapped(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	l.api.SetEndlessPages(true)
	x := newPlugin(dialer(l.crt, l.key, nil))
	x.ctx = t.Context()
	x.pace.gap = time.Millisecond
	x.maxItems = 3 * pageSize
	if err := configureWith(t, x, "lab", l.settings(), map[string]string{fieldToken: token}); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, x, "lab", stateError)
	want := fmt.Sprintf("more than %d pages", 3+maxExtraPages)
	if !strings.Contains(fmt.Sprint(st["error"]), want) {
		t.Errorf("error = %v, want %q", st["error"], want)
	}
	if n := l.api.Lists("/api/v1/nodes"); n > 3+maxExtraPages+1 {
		t.Errorf("%d pages of nodes listed", n)
	}
}

// A log of control characters stays within the hub's data limit: the text
// is the output, never the data too.
func TestPodLogsBinary(t *testing.T) {
	l := newLab(t, kubemock.Options{Token: token})
	x := l.plugin(t)
	l.api.SetLog("apps", "web-a", "app", strings.Repeat("\x01", 2*maxLogBytes))
	res, err := run(t, x, "pod_logs", map[string]any{"namespace": "apps", "pod": "web-a", "container": "app"}, false)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if len(res.Output) > maxLogBytes || len(b) > 1024 || res.Data.(map[string]any)["truncated"] != true {
		t.Errorf("output %d bytes, data %s", len(res.Output), b)
	}
}
