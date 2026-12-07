// SPDX-License-Identifier: AGPL-3.0-only

// Command kubernetes is the official Kubernetes plugin of Hearth
// (docs/kubernetes.md). Each instance is one cluster, read through its API
// server with a kubeconfig user's credential:
//
//   - as an integration, one device per node, with its readiness,
//     schedulability, kubelet version, roles and pods as entities, linked
//     to the Hearth device it runs on by its name and address;
//   - a cache of the cluster's nodes, namespaces, workloads, pods and
//     events, kept current by list and watch, which the plugin's pages and
//     read commands answer from;
//   - commands with the classes and actors of the built-in integration's
//     kube.* actions: restart and scale a workload, delete a pod, cordon
//     and uncordon a node (safe), drain a node (dangerous, with a dry run)
//     and delete one (dangerous, automations only), a pod's recent logs,
//     and node_check, which a runbook's plugin_check runs in place of the
//     old kube_node check.
//
// It speaks HTTP/2 (or HTTP/1.1) on a connection the hub dials: the hub
// does the TLS handshake, checks the API server against the instance's CA
// and presents the instance's client certificate, which stays sealed in
// the hub; a bearer token, if the user has one instead, the plugin sends
// itself. It is built by `task plugins:build` (GOOS=wasip1 GOARCH=wasm).
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const version = "0.1.0"

const (
	// maxAnswerData bounds a view's data, under the 256 KiB the hub takes
	// as a request's result.
	maxAnswerData = 240 << 10
	// maxDevices is the most devices the hub takes from a plugin.
	maxDevices = 256
	// pushGap spaces the pushes of the node devices after changes: a
	// cluster whose nodes flap sends at most one a second.
	pushGap = time.Second
)

// idRE is what the hub takes as a device ID.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func main() {
	x := newPlugin(nil)
	if err := x.p.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// kube is the plugin: its instances, by ID.
type kube struct {
	p    *sdk.Plugin
	dial dialFunc
	pace *pacer
	now  func() time.Time
	// ctx is the plugin's: the watchers run until it is done.
	ctx  context.Context
	push chan struct{}
	// evictRetry and gonePoll pace a drain; tests shorten them.
	evictRetry, gonePoll time.Duration
	// maxItems caps a list: maxListItems; tests lower it.
	maxItems int

	mu        sync.Mutex
	instances map[string]*instance
}

// instance is one configured cluster.
type instance struct {
	id string
	// c and w are nil when its settings are wrong; err says why.
	c   *client
	w   *watcher
	err error
}

// newPlugin returns the plugin, dialling with dial; nil is the hub's
// DialTLS.
func newPlugin(dial dialFunc) *kube {
	x := &kube{
		dial: dial, pace: &pacer{gap: dialGap}, now: time.Now, ctx: context.Background(),
		push: make(chan struct{}, 1), evictRetry: defaultEvictRetry, gonePoll: defaultGonePoll,
		maxItems:  maxListItems,
		instances: map[string]*instance{},
	}
	x.p = &sdk.Plugin{
		Name: "kubernetes", Version: version,
		Configure: x.configure, Discover: x.discover, Handle: x.handle,
	}
	if x.dial == nil {
		x.dial = x.p.DialTLS
	}
	go x.pusher() // owned by the module: it runs as long as the plugin
	return x
}

// configure takes an instance's settings and starts watching its cluster.
func (x *kube) configure(_ context.Context, in sdk.Instance) error {
	var set settings
	if len(in.Settings) > 0 {
		if err := json.Unmarshal(in.Settings, &set); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	inst := &instance{id: in.ID}
	c, err := newClient(in.ID, set, in.Secrets, x.dial, x.pace)
	if err != nil {
		inst.err = err
	} else {
		c.maxItems = x.maxItems
		inst.c = c
		inst.w = newWatcher(c, x.now, x.nodesChanged)
	}
	x.mu.Lock()
	old := x.instances[in.ID]
	x.instances[in.ID] = inst
	x.mu.Unlock()
	if old != nil && old.c != nil {
		old.c.close()
	}
	if inst.w != nil {
		go inst.w.run(x.ctx) // owned by the module, as long as the plugin runs
	}
	return err
}

// nodesChanged asks the pusher to send the node devices again.
func (x *kube) nodesChanged() {
	select {
	case x.push <- struct{}{}:
	default:
	}
}

// pusher sends the node devices after a change, at most once a pushGap.
func (x *kube) pusher() {
	for range x.push {
		devs := x.devices()
		_ = x.p.SetDevices(devs) // before the hub greeted the plugin: its discover takes them
		time.Sleep(pushGap)
	}
}

// sorted are the instances, by ID.
func (x *kube) sorted() []*instance {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]*instance, 0, len(x.instances))
	for _, in := range x.instances {
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b *instance) int { return strings.Compare(a.id, b.id) })
	return out
}

// find is the instance a command is for: the one it names, or the only
// one.
func (x *kube) find(id string) (*instance, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if id == "" && len(x.instances) == 1 {
		for k := range x.instances {
			id = k
		}
	}
	in := x.instances[id]
	if in == nil {
		if id == "" {
			return nil, errors.New("name the cluster: this plugin has several")
		}
		return nil, fmt.Errorf("no cluster %q", id)
	}
	return in, nil
}

// ready is the instance's watcher, or why there is none.
func (in *instance) ready() (*watcher, error) {
	if in.w == nil {
		return nil, in.err
	}
	return in.w, nil
}

// deviceID is the ID of node of instance: "<instance>.<node>", or a hash
// of it when that is not a valid device ID.
func deviceID(instance, node string) string {
	id := instance + "." + node
	if idRE.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	prefix := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, id)
	if len(prefix) > 40 {
		prefix = prefix[:40]
	}
	return strings.Trim(prefix, "-._") + "-" + hex.EncodeToString(sum[:])[:16]
}

// devices are the node devices of every instance, from their caches: the
// nodes a cluster's watcher has listed.
func (x *kube) devices() []sdk.Device {
	var out []sdk.Device
	for _, in := range x.sorted() {
		if in.w == nil {
			continue
		}
		pods := map[string]int{}
		for _, p := range entitiesOf[Pod](in.w, KindPod) {
			pods[p.Node]++
		}
		nodes := entitiesOf[Node](in.w, KindNode)
		slices.SortFunc(nodes, func(a, b Node) int { return strings.Compare(a.Name, b.Name) })
		for _, n := range nodes {
			if len(out) == maxDevices {
				return out
			}
			out = append(out, nodeDevice(in.id, n, pods[n.Name]))
		}
	}
	return out
}

// nodeDevice is node n of instance as a device.
func nodeDevice(instance string, n Node, pods int) sdk.Device {
	links := map[string]string{"k8s_node": clip(n.Name, 128)}
	if n.Hostname != "" {
		links["hostname"] = clip(n.Hostname, 128)
	}
	if len(n.Addresses) > 0 {
		links["ip"] = n.Addresses[0]
	}
	roles := strings.Join(n.Roles, ", ")
	return sdk.Device{
		ID: deviceID(instance, n.Name), Name: clip(n.Name, 128), Kind: "kubernetes-node", Instance: instance, Links: links,
		Entities: []sdk.Entity{
			{ID: "ready", Name: "Ready", Kind: "binary_sensor", State: n.Ready},
			{ID: "schedulable", Name: "Schedulable", Kind: "binary_sensor", State: !n.Unschedulable},
			{ID: "kubelet", Name: "Kubelet", Kind: "sensor", State: clip(n.KubeletVersion, 64)},
			{ID: "roles", Name: "Roles", Kind: "sensor", State: clip(cmp.Or(roles, "worker"), 256)},
			{ID: "pods", Name: "Pods", Kind: "sensor", State: pods},
		},
	}
}

// discover answers the hub's discover with the node devices of the caches.
func (x *kube) discover(context.Context) ([]sdk.Device, error) {
	return x.devices(), nil
}

// handle runs a command for an instance.
func (x *kube) handle(ctx context.Context, c sdk.Command) (sdk.Result, error) {
	in, err := x.find(c.Instance)
	if err != nil {
		return sdk.Result{}, err
	}
	if c.DryRun && !dryRunCommands[c.Name] {
		return sdk.Result{}, fmt.Errorf("%s has no dry run", c.Name)
	}
	if c.Name == "status" {
		return in.status(), nil
	}
	w, err := in.ready()
	if err != nil {
		return sdk.Result{}, err
	}
	switch c.Name {
	case "nodes":
		return in.nodeRows(w), nil
	case "node":
		return in.nodeCard(w, x.nodeOf(in, c.Device))
	case "pods":
		var a struct {
			Namespace string `json:"namespace"`
			Node      string `json:"node"`
		}
		if err := decodeArgs(c.Args, &a); err != nil {
			return sdk.Result{}, err
		}
		if n := x.nodeOf(in, c.Device); n != "" {
			a.Node = n
		}
		return podRows(w, a.Namespace, a.Node), nil
	case "workloads":
		return workloadRows(w), nil
	case "namespaces":
		return namespaceRows(w), nil
	case "events":
		return eventRows(w), nil
	}
	return x.act(ctx, in, c)
}

// decodeArgs decodes a command's arguments into v; none is no error.
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("args: %w", err)
	}
	return nil
}

// nodeOf is the node of device id of in; "" for no device.
func (x *kube) nodeOf(in *instance, device string) string {
	if device == "" || in.w == nil {
		return ""
	}
	for _, n := range entitiesOf[Node](in.w, KindNode) {
		if deviceID(in.id, n.Name) == device {
			return n.Name
		}
	}
	return "\x00" // a device of no node: no rows rather than every node's
}

// status is the status command's answer: the cluster's figures on the
// plugin's page, and a line.
func (in *instance) status() sdk.Result {
	if in.w == nil {
		reason := in.err.Error()
		return sdk.Result{Output: in.id + ": " + reason, Data: map[string]any{
			"state": stateError, "error": reason,
			"stats": []map[string]any{{"label": "State", "value": stateError, "status": "error", "format": "status"}, {"label": "Error", "value": reason, "status": "error"}},
		}}
	}
	w := in.w
	state, reason := w.state()
	tone := map[string]string{stateConnected: "ok", stateError: "error"}[state]
	stats := []map[string]any{{"label": "State", "value": state, "status": cmp.Or(tone, "unknown"), "format": "status"}}
	data := map[string]any{"state": state, "cluster": in.id, "server": in.c.addr}
	out := in.id + " is " + state
	if reason != "" {
		data["error"] = reason
		stats = append(stats, map[string]any{"label": "Error", "value": reason, "status": "error"})
		out = in.id + ": " + reason
	}
	// Counted in the cache, without a list of every pod: a page polls
	// status, and in wazero's interpreter that list cost about 20 ms of
	// CPU a call at 1,000 pods (#516).
	nodes, ready := 0, 0
	eachOf(w, KindNode, func(n Node) {
		nodes++
		if n.Ready {
			ready++
		}
	})
	pods, running, failing := 0, 0, 0
	eachOf(w, KindPod, func(p Pod) {
		pods++
		switch {
		case p.Status == "Running" || p.Status == "Completed":
			running++
		case podFailing(p):
			failing++
		}
	})
	nodeStat := map[string]any{"label": "Nodes ready", "value": fmt.Sprintf("%d of %d", ready, nodes)}
	if ready < nodes {
		nodeStat["status"] = "warn"
	}
	podStat := map[string]any{"label": "Pods running", "value": fmt.Sprintf("%d of %d", running, pods)}
	if failing > 0 {
		podStat["status"] = "warn"
	}
	stats = append(stats, nodeStat, podStat,
		map[string]any{"label": "Workloads", "value": w.count(KindWorkload), "format": "number"},
		map[string]any{"label": "Namespaces", "value": w.count(KindNamespace), "format": "number"},
	)
	data["nodes"], data["nodes_ready"], data["pods"], data["pods_running"], data["pods_failing"] =
		nodes, ready, pods, running, failing
	data["workloads"], data["namespaces"], data["events"] = w.count(KindWorkload), w.count(KindNamespace), w.count(KindEvent)
	data["protocol"] = in.c.protocol()
	rvs := map[string]string{}
	skipped := 0
	for _, r := range w.res {
		rvs[r.path] = w.resourceVersion(r.path)
	}
	for _, k := range []string{KindNode, KindNamespace, KindPod, KindEvent, KindWorkload} {
		skipped += w.skipped(k)
	}
	data["resource_versions"], data["relists"] = rvs, w.relistCount()
	w.mu.Lock()
	if w.isSynced {
		data["synced_in_ms"] = w.syncedIn.Milliseconds()
	}
	w.mu.Unlock()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	data["module_memory_mib"] = float64(ms.Sys) / (1 << 20)
	if skipped > 0 {
		data["malformed"] = skipped
		stats = append(stats, map[string]any{"label": "Objects not read", "value": skipped, "status": "warn", "format": "number"})
	}
	if state == stateConnected {
		out = fmt.Sprintf("%s: %d of %d nodes ready, %d of %d pods running", in.id, ready, nodes, running, pods)
	}
	data["stats"] = stats
	return sdk.Result{Output: out, Data: data}
}

// podFailing reports whether p is in a state that needs a look.
func podFailing(p Pod) bool {
	switch p.Status {
	case "Running", "Completed", "Succeeded", "Pending", "ContainerCreating", "Terminating", "PodInitializing":
		return false
	}
	return !strings.HasPrefix(p.Status, "Init:") || strings.Contains(p.Status, "Err") || strings.Contains(p.Status, "BackOff")
}

// rows returns rows cut to fit a view's data, and how many were left out.
func rows(all []map[string]any) ([]map[string]any, int) {
	size := 0
	for i, r := range all {
		b, _ := json.Marshal(r) // strings and numbers: it encodes
		if size += len(b) + 1; size > maxAnswerData-1024 {
			return all[:i], len(all) - i
		}
	}
	return all, 0
}

func table(what string, all []map[string]any) sdk.Result {
	shown, left := rows(all)
	return sdk.Result{Output: fmt.Sprintf("%d %s", len(all), what), Data: map[string]any{"rows": shown, "total": len(all), "not_shown": left}}
}

func tone(ok bool) string {
	if ok {
		return "ok"
	}
	return "warn"
}

// nodeRows is the nodes command's answer.
func (in *instance) nodeRows(w *watcher) sdk.Result {
	nodes := entitiesOf[Node](w, KindNode)
	slices.SortFunc(nodes, func(a, b Node) int { return strings.Compare(a.Name, b.Name) })
	pods := map[string]int{}
	for _, p := range entitiesOf[Pod](w, KindPod) {
		pods[p.Node]++
	}
	all := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		all = append(all, nodeRow(in.id, n, pods[n.Name]))
	}
	return table("nodes", all)
}

func nodeRow(instance string, n Node, pods int) map[string]any {
	status := "Ready"
	if !n.Ready {
		status = "NotReady"
	}
	if n.Unschedulable {
		status += ", SchedulingDisabled"
	}
	return map[string]any{
		"id": deviceID(instance, n.Name), "name": n.Name, "status": tone(n.Ready && !n.Unschedulable), "state": status,
		"ready": n.Ready, "schedulable": !n.Unschedulable, "cordoned": n.Unschedulable,
		"roles": cmp.Or(strings.Join(n.Roles, ", "), "worker"), "version": n.KubeletVersion, "os": n.OSImage, "arch": n.Arch,
		"addresses": strings.Join(n.Addresses, ", "), "cpu": n.CPU, "memory": n.Memory, "pods": pods,
		"created": n.Created.Format(time.RFC3339),
	}
}

// nodeCard is the node command's answer: a node device as a card's
// fields.
func (in *instance) nodeCard(w *watcher, name string) (sdk.Result, error) {
	for _, n := range entitiesOf[Node](w, KindNode) {
		if n.Name != name {
			continue
		}
		pods := 0
		for _, p := range entitiesOf[Pod](w, KindPod) {
			if p.Node == n.Name {
				pods++
			}
		}
		r := nodeRow(in.id, n, pods)
		fields := []map[string]any{
			{"label": "Status", "value": r["status"], "format": "status"},
			{"label": "State", "value": r["state"]},
			{"label": "Cluster", "value": in.id},
			{"label": "Roles", "value": r["roles"]},
			{"label": "Kubelet", "value": n.KubeletVersion},
			{"label": "OS", "value": n.OSImage},
			{"label": "Architecture", "value": n.Arch},
			{"label": "Addresses", "value": r["addresses"]},
			{"label": "CPU", "value": n.CPU},
			{"label": "Memory", "value": n.Memory},
			{"label": "Pods", "value": pods, "format": "number"},
		}
		return sdk.Result{Output: fmt.Sprintf("node %s: %s", n.Name, r["state"]), Data: map[string]any{"fields": fields, "node": r}}, nil
	}
	return sdk.Result{}, errors.New("no such node: pick one of the cluster's node devices")
}

// podRows is the pods command's answer: the pods of namespace and node, if
// named, those that need a look first, so that a cut keeps them.
func podRows(w *watcher, namespace, node string) sdk.Result {
	pods := entitiesOf[Pod](w, KindPod)
	pods = slices.DeleteFunc(pods, func(p Pod) bool {
		return namespace != "" && p.Namespace != namespace || node != "" && p.Node != node
	})
	slices.SortFunc(pods, func(a, b Pod) int {
		if fa, fb := podFailing(a), podFailing(b); fa != fb {
			if fa {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	all := make([]map[string]any, 0, len(pods))
	for _, p := range pods {
		st := "ok"
		switch {
		case podFailing(p):
			st = "error"
		case p.Status != "Running" && p.Status != "Completed":
			st = "warn"
		}
		all = append(all, map[string]any{
			"id": p.Namespace + "/" + p.Name, "namespace": p.Namespace, "name": p.Name, "status": st, "state": p.Status,
			"ready": p.Ready, "restarts": p.Restarts, "node": p.Node, "ip": p.IP, "owner": p.Owner,
			"container": firstOf(p.Containers), "created": p.Created.Format(time.RFC3339),
		})
	}
	return table("pods", all)
}

func firstOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// workloadRows is the workloads command's answer.
func workloadRows(w *watcher) sdk.Result {
	wls := entitiesOf[Workload](w, KindWorkload)
	slices.SortFunc(wls, func(a, b Workload) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name))
	})
	all := make([]map[string]any, 0, len(wls))
	for _, wl := range wls {
		all = append(all, map[string]any{
			"id": wl.Kind + "/" + wl.Namespace + "/" + wl.Name, "kind": wl.Kind, "namespace": wl.Namespace, "name": wl.Name,
			"status": tone(wl.Ready >= wl.Desired), "ready": fmt.Sprintf("%d/%d", wl.Ready, wl.Desired),
			"desired": wl.Desired, "scalable": wl.Kind != "DaemonSet", "created": wl.Created.Format(time.RFC3339),
		})
	}
	return table("workloads", all)
}

// namespaceRows is the namespaces command's answer.
func namespaceRows(w *watcher) sdk.Result {
	nss := entitiesOf[Namespace](w, KindNamespace)
	slices.SortFunc(nss, func(a, b Namespace) int { return strings.Compare(a.Name, b.Name) })
	pods := map[string]int{}
	for _, p := range entitiesOf[Pod](w, KindPod) {
		pods[p.Namespace]++
	}
	all := make([]map[string]any, 0, len(nss))
	for _, n := range nss {
		all = append(all, map[string]any{
			"id": n.Name, "name": n.Name, "phase": n.Phase, "status": tone(n.Phase == "Active"), "pods": pods[n.Name],
			"created": n.Created.Format(time.RFC3339),
		})
	}
	return table("namespaces", all)
}

// eventRows is the events command's answer: the newest first, warnings
// before the rest of the same time.
func eventRows(w *watcher) sdk.Result {
	evs := entitiesOf[Event](w, KindEvent)
	slices.SortFunc(evs, func(a, b Event) int { return b.Last.Compare(a.Last) })
	all := make([]map[string]any, 0, len(evs))
	for _, e := range evs {
		st := "ok"
		if e.Type == "Warning" {
			st = "warn"
		}
		all = append(all, map[string]any{
			"id": e.UID, "namespace": e.Namespace, "type": e.Type, "status": st, "reason": clip(e.Reason, 128),
			"object": clip(e.Object, 256), "message": clip(e.Message, 512), "count": e.Count, "last": e.Last.Format(time.RFC3339),
		})
	}
	return table("events", all)
}
