// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	// actionTimeout bounds a command that writes, planning and carrying it
	// out, and planning a drain: under the 30 s the hub waits for any
	// command, past which it stops a WASM plugin.
	actionTimeout = 25 * time.Second
	// defaultDrainSeconds and maxDrainSeconds are how long a drain waits
	// for its pods to go, as the built-in's: a drain that is not done by
	// then answers partial, and running it again goes on where it stopped.
	// The manifest gives drain 11 minutes, which a drain's wait and
	// actionTimeout fit in.
	defaultDrainSeconds = 120
	maxDrainSeconds     = 600
	// defaultEvictRetry is how long a drain waits before it retries an
	// eviction a PodDisruptionBudget refused, as kubectl drain does.
	defaultEvictRetry = 5 * time.Second
	// defaultGonePoll is how often a drain checks that an evicted pod is
	// gone.
	defaultGonePoll = time.Second
	// maxLogTail and maxLogBytes bound pod_logs.
	maxLogTail  = 1000
	maxLogBytes = 60 << 10

	restartedAtAnnotation = "kubectl.kubernetes.io/restartedAt"
	mirrorAnnotation      = "kubernetes.io/config.mirror"
	// defaultContainerAnnotation names the container kubectl logs reads
	// when none is named.
	defaultContainerAnnotation = "kubectl.kubernetes.io/default-container"
)

// dryRunCommands are the commands that answer a dry run: every write,
// which then reads the objects involved and says what it would do.
var dryRunCommands = map[string]bool{
	"restart_workload": true, "scale_workload": true, "delete_pod": true,
	"cordon": true, "uncordon": true, "drain": true, "delete_node": true,
}

// Errors of the commands.
var (
	errBadArgs = errors.New("invalid arguments")
	// errDrainIncomplete marks a drain that stopped after it cordoned the
	// node: some of its work is done and some is not.
	errDrainIncomplete = errors.New("the drain is incomplete")
)

func badArgs(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errBadArgs, fmt.Sprintf(format, args...))
}

// objectNameRE is a DNS-1123 subdomain: what a node, pod, workload or
// namespace name can be. It also keeps a name from changing a request's
// path.
var objectNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

func validObjectName(s string) bool { return len(s) <= 253 && objectNameRE.MatchString(s) }

// actionArgs are the arguments of the commands that write: each takes
// those it needs and refuses any other.
type actionArgs struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Node      string `json:"node"`
	Replicas  *int32 `json:"replicas"`
	// TimeoutSeconds bounds a drain's wait for its pods.
	TimeoutSeconds int `json:"timeout_seconds"`
}

// strictArgs decodes raw into v, refusing a field v does not have.
func strictArgs(raw json.RawMessage, v any, usage string) error {
	if len(raw) == 0 {
		return badArgs("%s", usage)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badArgs("%s", usage)
	}
	return nil
}

// plan is what a command will do, read from the cluster.
type plan struct {
	summary  string
	steps    []string
	warnings []string
	// apply carries the plan out and says what it did; nil when there is
	// nothing to do.
	apply func(ctx context.Context) (string, error)
}

// workloadResources are the workload kinds a command may name, by their
// API resource.
var workloadResources = map[string]string{
	"Deployment":  "deployments",
	"StatefulSet": "statefulsets",
	"DaemonSet":   "daemonsets",
}

// act runs a command that writes, or pod_logs or node_check, on in's
// cluster.
func (x *kube) act(ctx context.Context, in *instance, c sdk.Command) (sdk.Result, error) {
	switch c.Name {
	case "pod_logs":
		return podLogs(ctx, in.c, c.Args)
	case "node_check":
		return nodeCheck(ctx, in, c.Args)
	}
	if !dryRunCommands[c.Name] {
		return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
	}
	var a actionArgs
	target, timeout, planner, err := x.prepare(in.c, c.Name, c.Args, &a)
	if err != nil {
		return sdk.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p, err := planner(ctx)
	if err != nil {
		return sdk.Result{}, commandError(c.Name, target, err)
	}
	data := map[string]any{
		"command": c.Name, "target": target, "dry_run": c.DryRun, "summary": p.summary,
		"steps": nonNil(p.steps), "warnings": nonNil(p.warnings),
	}
	out := p.summary
	for _, w := range p.warnings {
		out += "\nWarning: " + w
	}
	if c.DryRun {
		for _, s := range p.steps {
			out += "\n- " + s
		}
		return sdk.Result{Output: out, Data: data}, nil
	}
	if p.apply == nil {
		data["result"] = "Nothing to do."
		return sdk.Result{Output: out, Data: data}, nil
	}
	res, err := p.apply(ctx)
	if err != nil {
		data["error"] = err.Error()
		err = commandError(c.Name, target, err)
		// An answer, not an error: the SDK sends an error without its
		// outcome, and the hub's runbooks stop at an unknown or partial one.
		switch {
		case errors.Is(err, errDrainIncomplete):
			return sdk.Result{Output: err.Error(), Outcome: sdk.OutcomePartial, Data: data}, nil
		case errors.Is(err, ErrWriteOutcomeUnknown):
			return sdk.Result{Output: err.Error(), Outcome: sdk.OutcomeUnknown, Data: data}, nil
		}
		return sdk.Result{}, err
	}
	data["result"] = res
	return sdk.Result{Output: res, Data: data}, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func commandError(command, target string, err error) error {
	if hasCode(err, http.StatusNotFound) {
		err = fmt.Errorf("no such object in the cluster: %w", err)
	}
	return fmt.Errorf("%s %s: %w", command, target, err)
}

// prepare checks command's args and returns its target, its timeout and
// what plans it.
func (x *kube) prepare(c *client, command string, raw json.RawMessage, a *actionArgs) (string, time.Duration, func(context.Context) (*plan, error), error) {
	switch command {
	case "restart_workload", "scale_workload":
		usage := `the arguments must be {"kind": "Deployment"|"StatefulSet"|"DaemonSet", "namespace": <namespace>, "name": <name>}`
		if command == "scale_workload" {
			usage = `the arguments must be {"kind": "Deployment"|"StatefulSet", "namespace": <namespace>, "name": <name>, "replicas": <0 or more>}`
		}
		if err := strictArgs(raw, a, usage); err != nil {
			return "", 0, nil, err
		}
		res, ok := workloadResources[a.Kind]
		switch {
		case !validObjectName(a.Namespace) || !validObjectName(a.Name) || a.Node != "" || a.TimeoutSeconds != 0:
			return "", 0, nil, badArgs("%s", usage)
		case !ok && command == "restart_workload":
			return "", 0, nil, badArgs("kind must be Deployment, StatefulSet or DaemonSet")
		case command == "scale_workload" && (!ok || a.Kind == "DaemonSet"):
			return "", 0, nil, badArgs("kind must be Deployment or StatefulSet")
		case command == "restart_workload" && a.Replicas != nil:
			return "", 0, nil, badArgs("%s", usage)
		}
		w := workloadRef{
			kind: a.Kind, path: "/apis/apps/v1/namespaces/" + a.Namespace + "/" + res + "/" + a.Name,
			name: a.Kind + " " + a.Namespace + "/" + a.Name,
		}
		target := a.Kind + "/" + a.Namespace + "/" + a.Name
		if command == "restart_workload" {
			return target, actionTimeout, func(ctx context.Context) (*plan, error) { return x.planRestart(ctx, c, w) }, nil
		}
		if a.Replicas == nil || *a.Replicas < 0 || *a.Replicas > 1000 {
			return "", 0, nil, badArgs("replicas must be 0 to 1000")
		}
		n := *a.Replicas
		return target, actionTimeout, func(ctx context.Context) (*plan, error) { return planScale(ctx, c, w, n) }, nil
	case "delete_pod":
		usage := `the arguments must be {"namespace": <namespace>, "name": <pod>}`
		if err := strictArgs(raw, a, usage); err != nil {
			return "", 0, nil, err
		}
		if !validObjectName(a.Namespace) || !validObjectName(a.Name) || a.Kind != "" || a.Node != "" || a.Replicas != nil || a.TimeoutSeconds != 0 {
			return "", 0, nil, badArgs("%s", usage)
		}
		return a.Namespace + "/" + a.Name, actionTimeout, func(ctx context.Context) (*plan, error) {
			return planDeletePod(ctx, c, a.Namespace, a.Name)
		}, nil
	case "cordon", "uncordon", "drain", "delete_node":
		usage := `the arguments must be {"node": <node>}`
		if command == "drain" {
			usage = fmt.Sprintf(`the arguments must be {"node": <node>, "timeout_seconds": <optional, 1 to %d>}`, maxDrainSeconds)
		}
		if err := strictArgs(raw, a, usage); err != nil {
			return "", 0, nil, err
		}
		if !validObjectName(a.Node) || a.Kind != "" || a.Namespace != "" || a.Name != "" || a.Replicas != nil ||
			(command != "drain" && a.TimeoutSeconds != 0) {
			return "", 0, nil, badArgs("%s", usage)
		}
		node := a.Node
		switch command {
		case "cordon", "uncordon":
			cordon := command == "cordon"
			return node, actionTimeout, func(ctx context.Context) (*plan, error) { return planCordon(ctx, c, node, cordon) }, nil
		case "delete_node":
			return node, actionTimeout, func(ctx context.Context) (*plan, error) { return planDeleteNode(ctx, c, node) }, nil
		}
		wait := defaultDrainSeconds * time.Second
		if a.TimeoutSeconds != 0 {
			if a.TimeoutSeconds < 1 || a.TimeoutSeconds > maxDrainSeconds {
				return "", 0, nil, badArgs("timeout_seconds must be 1 to %d: a drain that is not done by then answers partial, and running it again goes on", maxDrainSeconds)
			}
			wait = time.Duration(a.TimeoutSeconds) * time.Second
		}
		return node, wait + actionTimeout, func(ctx context.Context) (*plan, error) { return x.planDrain(ctx, c, node, wait) }, nil
	}
	return "", 0, nil, fmt.Errorf("unknown command %q", command)
}

// workloadRef is a workload a command names.
type workloadRef struct {
	kind, path string
	// name is "Kind namespace/name", for messages.
	name string
}

// workloadSpec is the part of a Deployment, StatefulSet or DaemonSet the
// commands read.
type workloadSpec struct {
	Spec struct {
		Replicas *int32 `json:"replicas"`
		// Strategy is a Deployment's, UpdateStrategy a StatefulSet's or
		// DaemonSet's.
		Strategy struct {
			Type string `json:"type"`
		} `json:"strategy"`
		UpdateStrategy struct {
			Type string `json:"type"`
		} `json:"updateStrategy"`
	} `json:"spec"`
	Status struct {
		DesiredNumberScheduled int32 `json:"desiredNumberScheduled"`
	} `json:"status"`
}

func (w *workloadSpec) replicas() int32 {
	if w.Spec.Replicas == nil {
		return 1
	}
	return *w.Spec.Replicas
}

func plural(n int, one string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func (x *kube) planRestart(ctx context.Context, c *client, w workloadRef) (*plan, error) {
	var spec workloadSpec
	if err := c.getObject(ctx, w.path, &spec); err != nil {
		return nil, err
	}
	pods := spec.replicas()
	if w.kind == "DaemonSet" {
		pods = spec.Status.DesiredNumberScheduled
	}
	p := &plan{
		summary: fmt.Sprintf("Restart %s: replace its %s with a rolling update, as kubectl rollout restart does.",
			w.name, plural(int(pods), "pod")),
		steps: []string{"Set the pod template annotation " + restartedAtAnnotation + " to the current time"},
	}
	switch {
	case pods == 0:
		p.warnings = append(p.warnings, "It has no pods: nothing restarts until it is scaled up.")
	case spec.Spec.Strategy.Type == "Recreate":
		p.warnings = append(p.warnings, "Its strategy is Recreate: every pod stops before the new ones start.")
	case spec.Spec.UpdateStrategy.Type == "OnDelete":
		p.warnings = append(p.warnings, "Its update strategy is OnDelete: a pod is only replaced when it is deleted.")
	}
	p.apply = func(ctx context.Context) (string, error) {
		patch := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
			"annotations": map[string]string{restartedAtAnnotation: x.now().UTC().Format(time.RFC3339)},
		}}}}
		if err := c.send(ctx, http.MethodPatch, w.path, strategicPatch, patch); err != nil {
			return "", err
		}
		return fmt.Sprintf("Restart of %s started.", w.name), nil
	}
	return p, nil
}

func planScale(ctx context.Context, c *client, w workloadRef, n int32) (*plan, error) {
	var spec workloadSpec
	if err := c.getObject(ctx, w.path, &spec); err != nil {
		return nil, err
	}
	cur := spec.replicas()
	if cur == n {
		return &plan{summary: fmt.Sprintf("%s already has %s: nothing changes.", w.name, plural(int(n), "replica"))}, nil
	}
	p := &plan{
		summary: fmt.Sprintf("Scale %s from %d to %s.", w.name, cur, plural(int(n), "replica")),
		steps:   []string{fmt.Sprintf("Set spec.replicas to %d through the scale subresource", n)},
	}
	if n == 0 {
		p.warnings = append(p.warnings, "Every pod of it stops.")
	}
	p.apply = func(ctx context.Context) (string, error) {
		patch := map[string]any{"spec": map[string]any{"replicas": n}}
		if err := c.send(ctx, http.MethodPatch, w.path+"/scale", mergePatch, patch); err != nil {
			return "", err
		}
		return fmt.Sprintf("Scaled %s to %s.", w.name, plural(int(n), "replica")), nil
	}
	return p, nil
}

func podPath(namespace, name string) string {
	return "/api/v1/namespaces/" + namespace + "/pods/" + name
}

func planDeletePod(ctx context.Context, c *client, namespace, name string) (*plan, error) {
	var p pod
	path := podPath(namespace, name)
	if err := c.getObject(ctx, path, &p); err != nil {
		return nil, err
	}
	v := podOf(&p)
	where := "unscheduled"
	if v.Node != "" {
		where = "on node " + v.Node
	}
	out := &plan{
		summary: fmt.Sprintf("Delete pod %s/%s (%s, %s).", namespace, name, v.Status, where),
		steps:   []string{"Delete the pod, with its grace period"},
	}
	if v.Owner != "" {
		out.steps = append(out.steps, "Its controller "+v.Owner+" creates a replacement")
	} else {
		out.warnings = append(out.warnings, "It has no controller: nothing recreates it.")
	}
	out.apply = func(ctx context.Context) (string, error) {
		if err := c.deleteObject(ctx, path); err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted pod %s/%s.", namespace, name), nil
	}
	return out, nil
}

func nodePath(name string) string { return "/api/v1/nodes/" + name }

// setUnschedulable cordons or uncordons a node.
func setUnschedulable(ctx context.Context, c *client, name string, v bool) error {
	return c.send(ctx, http.MethodPatch, nodePath(name), mergePatch, map[string]any{"spec": map[string]any{"unschedulable": v}})
}

func planCordon(ctx context.Context, c *client, name string, cordon bool) (*plan, error) {
	var n node
	if err := c.getObject(ctx, nodePath(name), &n); err != nil {
		return nil, err
	}
	switch {
	case cordon && n.Spec.Unschedulable:
		return &plan{summary: fmt.Sprintf("Node %s is already cordoned: nothing changes.", name)}, nil
	case !cordon && !n.Spec.Unschedulable:
		return &plan{summary: fmt.Sprintf("Node %s is not cordoned: nothing changes.", name)}, nil
	}
	p := &plan{
		summary: fmt.Sprintf("Cordon node %s: no new pod is scheduled on it. The pods running there keep running.", name),
		steps:   []string{"Set spec.unschedulable to true"},
	}
	done := fmt.Sprintf("Cordoned node %s.", name)
	if !cordon {
		p.summary = fmt.Sprintf("Uncordon node %s: pods can be scheduled on it again.", name)
		p.steps = []string{"Set spec.unschedulable to false"}
		done = fmt.Sprintf("Uncordoned node %s.", name)
	}
	p.apply = func(ctx context.Context) (string, error) {
		return done, setUnschedulable(ctx, c, name, cordon)
	}
	return p, nil
}

// nodeReady reports whether n's Ready condition is True, and says what it
// is.
func nodeReady(n *node) (bool, string) {
	for _, c := range n.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True", "Ready is " + c.Status
		}
	}
	return false, "it reports no Ready condition yet"
}

// planDeleteNode plans deleting the Node object name. A node that is not
// there leaves nothing to do: a rollback deletes a node that may never have
// registered.
func planDeleteNode(ctx context.Context, c *client, name string) (*plan, error) {
	var n node
	err := c.getObject(ctx, nodePath(name), &n)
	if hasCode(err, http.StatusNotFound) {
		return &plan{summary: fmt.Sprintf("Node %s is not in the cluster: nothing to delete.", name)}, nil
	}
	if err != nil {
		return nil, err
	}
	pods := 0
	if _, _, err := c.list(ctx, "/api/v1/pods", "spec.nodeName="+name, func(dec *json.Decoder) error {
		var skip json.RawMessage
		pods++
		return dec.Decode(&skip)
	}); err != nil {
		return nil, err
	}
	p := &plan{
		summary: fmt.Sprintf("Delete the Node object %s from the cluster, as kubectl delete node does.", name),
		steps:   []string{"Delete the Node object"},
	}
	if ready, _ := nodeReady(&n); ready {
		p.warnings = append(p.warnings, "It is Ready: its kubelet is running and registers it again, "+
			"unless the machine is reset or its Kubernetes uninstalled first.")
	}
	if pods > 0 {
		p.warnings = append(p.warnings, fmt.Sprintf("%s bound to it are deleted with it.", plural(pods, "pod")))
	}
	p.apply = func(ctx context.Context) (string, error) {
		err := c.deleteObject(ctx, nodePath(name))
		switch {
		case hasCode(err, http.StatusNotFound):
			return fmt.Sprintf("Node %s was already gone.", name), nil
		case err != nil:
			return "", err
		}
		return fmt.Sprintf("Deleted node %s.", name), nil
	}
	return p, nil
}

// drainPod is the part of a pod a drain reads.
type drainPod struct {
	pod
	Extra struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Volumes []struct {
				EmptyDir *struct{} `json:"emptyDir"`
			} `json:"volumes"`
		} `json:"spec"`
	} `json:"-"`
}

// controllerKind is the kind of a pod's controller, "" if it has none.
func controllerKind(p *pod) string {
	for _, o := range p.Metadata.OwnerReferences {
		if o.Controller != nil && *o.Controller {
			return o.Kind
		}
	}
	return ""
}

func (x *kube) planDrain(ctx context.Context, c *client, name string, wait time.Duration) (*plan, error) {
	var n node
	if err := c.getObject(ctx, nodePath(name), &n); err != nil {
		return nil, err
	}
	var evict []pod
	var daemons, mirrors, unmanaged, emptyDir []string
	_, skipped, err := c.list(ctx, "/api/v1/pods", "spec.nodeName="+name, func(dec *json.Decoder) error {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		var p drainPod
		if err := json.Unmarshal(raw, &p.pod); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &p.Extra); err != nil {
			return err
		}
		key := nsName(&p.Metadata)
		switch kind := controllerKind(&p.pod); {
		case p.Extra.Metadata.Annotations[mirrorAnnotation] != "":
			mirrors = append(mirrors, key)
		case kind == "DaemonSet":
			daemons = append(daemons, key)
		default:
			evict = append(evict, p.pod)
			if kind == "" {
				unmanaged = append(unmanaged, key)
			}
			for _, v := range p.Extra.Spec.Volumes {
				if v.EmptyDir != nil {
					emptyDir = append(emptyDir, key)
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if skipped > 0 {
		// A pod the plan cannot read is a pod the drain would leave out.
		return nil, fmt.Errorf("%s on node %s could not be read: not drained", plural(skipped, "pod"), name)
	}
	slices.SortFunc(evict, func(a, b pod) int { return strings.Compare(nsName(&a.Metadata), nsName(&b.Metadata)) })

	p := &plan{summary: fmt.Sprintf("Drain node %s: cordon it, then evict its %s through the Eviction API, which "+
		"honours PodDisruptionBudgets. Waits up to %s for them to go; run it again to go on.", name, plural(len(evict), "pod"), wait)}
	if n.Spec.Unschedulable {
		p.steps = append(p.steps, "The node is already cordoned")
	} else {
		p.steps = append(p.steps, "Cordon the node")
	}
	for _, e := range evict {
		p.steps = append(p.steps, "Evict "+nsName(&e.Metadata))
	}
	if len(daemons) > 0 {
		p.steps = append(p.steps, "Skip DaemonSet pods: "+strings.Join(daemons, ", "))
	}
	if len(mirrors) > 0 {
		p.steps = append(p.steps, "Skip static (mirror) pods: "+strings.Join(mirrors, ", "))
	}
	if len(evict) > 0 {
		p.steps = append(p.steps, fmt.Sprintf("Retry an eviction a PodDisruptionBudget refuses every %s, until %s have passed", x.evictRetry, wait))
	}
	if len(unmanaged) > 0 {
		p.warnings = append(p.warnings, "No controller recreates these pods: "+strings.Join(unmanaged, ", "))
	}
	if len(emptyDir) > 0 {
		p.warnings = append(p.warnings, "These pods lose their emptyDir data: "+strings.Join(emptyDir, ", "))
	}
	cordoned := n.Spec.Unschedulable
	p.apply = func(ctx context.Context) (string, error) {
		return x.drain(ctx, c, name, cordoned, evict, wait)
	}
	return p, nil
}

// drain cordons node name unless it is, and evicts pods, all at once, each
// retrying while a PodDisruptionBudget refuses it, until they are gone or
// wait has passed. The node stays cordoned either way, as with kubectl
// drain.
func (x *kube) drain(ctx context.Context, c *client, name string, cordoned bool, pods []pod, wait time.Duration) (string, error) {
	if !cordoned {
		if err := setUnschedulable(ctx, c, name, true); err != nil {
			return "", fmt.Errorf("cordon: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var (
		mu      sync.Mutex
		pending = map[string]string{} // pod -> why it is still there
	)
	for _, p := range pods {
		pending[nsName(&p.Metadata)] = "not evicted yet"
	}
	note := func(key, why string) {
		mu.Lock()
		defer mu.Unlock()
		if why == "" {
			delete(pending, key)
		} else {
			pending[key] = why
		}
	}
	errs := make(chan error, len(pods))
	var wg sync.WaitGroup
	for _, p := range pods {
		wg.Go(func() { errs <- x.evict(ctx, c, p, note) })
	}
	wg.Wait()
	close(errs)
	var err error
	for e := range errs {
		if e != nil && err == nil {
			err = e
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if err == nil {
		return fmt.Sprintf("Drained node %s: evicted %s.", name, plural(len(pods), "pod")), nil
	}
	left := make([]string, 0, len(pending))
	for _, k := range slices.Sorted(maps.Keys(pending)) {
		left = append(left, k+" ("+pending[k]+")")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("not done after %s, run it again to go on: %w", wait, err)
	}
	return "", fmt.Errorf("node %s stays cordoned, %d of %d pods were not evicted: %s: %w: %w",
		name, len(pending), len(pods), strings.Join(left, ", "), errDrainIncomplete, err)
}

// evict evicts p and waits until it is gone, retrying every evictRetry
// while a PodDisruptionBudget refuses the eviction (HTTP 429).
func (x *kube) evict(ctx context.Context, c *client, p pod, note func(key, why string)) error {
	key := nsName(&p.Metadata)
	path := podPath(p.Metadata.Namespace, p.Metadata.Name)
	body := map[string]any{
		"apiVersion": "policy/v1", "kind": "Eviction",
		"metadata": map[string]string{"namespace": p.Metadata.Namespace, "name": p.Metadata.Name},
	}
	for {
		err := c.send(ctx, http.MethodPost, path+"/eviction", "", body)
		switch {
		case err == nil:
			note(key, "evicted, still terminating")
			if err := x.waitGone(ctx, c, path, p.Metadata.UID); err != nil {
				return err
			}
			note(key, "")
			return nil
		case hasCode(err, http.StatusNotFound):
			note(key, "")
			return nil
		case hasCode(err, http.StatusTooManyRequests):
			var ae *apiError
			errors.As(err, &ae)
			note(key, "refused: "+ae.Message)
			t := time.NewTimer(x.evictRetry)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		case ctx.Err() != nil:
			// Keep the last reason, such as a budget's refusal.
			return ctx.Err()
		default:
			note(key, err.Error())
			return fmt.Errorf("evict %s: %w", key, err)
		}
	}
}

// waitGone waits until the pod at path is deleted, or replaced by one with
// another UID (a StatefulSet's pod keeps its name).
func (x *kube) waitGone(ctx context.Context, c *client, path, uid string) error {
	t := time.NewTicker(x.gonePoll)
	defer t.Stop()
	for {
		var p struct {
			Metadata struct {
				UID string `json:"uid"`
			} `json:"metadata"`
		}
		err := c.getObject(ctx, path, &p)
		switch {
		case hasCode(err, http.StatusNotFound):
			return nil
		case err == nil && p.Metadata.UID != uid:
			return nil
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// podLogs is the pod_logs command: the last lines of a pod container's
// log, read now.
func podLogs(ctx context.Context, c *client, raw json.RawMessage) (sdk.Result, error) {
	var a struct {
		Namespace string `json:"namespace"`
		Pod       string `json:"pod"`
		Container string `json:"container"`
		TailLines int    `json:"tail_lines"`
	}
	usage := fmt.Sprintf(`the arguments must be {"namespace": <namespace>, "pod": <pod>, "container": <optional>, "tail_lines": <optional, 1 to %d>}`, maxLogTail)
	if err := strictArgs(raw, &a, usage); err != nil {
		return sdk.Result{}, err
	}
	if a.TailLines == 0 {
		a.TailLines = 200
	}
	if !validObjectName(a.Namespace) || !validObjectName(a.Pod) || a.TailLines < 1 || a.TailLines > maxLogTail ||
		(a.Container != "" && !validObjectName(a.Container)) {
		return sdk.Result{}, badArgs("%s", usage)
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	if a.Container == "" {
		// The API server wants the container of a pod of several named: the
		// one kubectl logs picks, the default-container annotation's, else
		// the first.
		var p struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Name string `json:"name"`
				} `json:"containers"`
			} `json:"spec"`
		}
		if err := c.getObject(ctx, podPath(a.Namespace, a.Pod), &p); err != nil {
			return sdk.Result{}, fmt.Errorf("logs of %s/%s: %w", a.Namespace, a.Pod, err)
		}
		switch d := p.Metadata.Annotations[defaultContainerAnnotation]; {
		case validObjectName(d):
			a.Container = d
		case len(p.Spec.Containers) > 0:
			a.Container = p.Spec.Containers[0].Name
		}
	}
	b, err := c.logs(ctx, a.Namespace, a.Pod, a.Container, a.TailLines, maxLogBytes)
	if err != nil {
		return sdk.Result{}, fmt.Errorf("logs of %s/%s: %w", a.Namespace, a.Pod, err)
	}
	text := strings.ToValidUTF8(string(b), "�")
	lines := strings.Count(strings.TrimRight(text, "\n"), "\n") + 1
	if text == "" {
		lines = 0
	}
	// The text is the output only: in the data too, a log of control
	// characters, escaped in JSON, could pass the hub's data limit.
	return sdk.Result{Output: text, Data: map[string]any{
		"namespace": a.Namespace, "pod": a.Pod, "container": a.Container, "lines": lines, "truncated": len(b) >= maxLogBytes,
	}}, nil
}

// nodeCheck is the node_check command, which a runbook's plugin_check runs
// until it passes: it reads the node now from the API server, never from
// the cache, and fails unless it is there and Ready. Its error says why,
// for the step.
func nodeCheck(ctx context.Context, in *instance, raw json.RawMessage) (sdk.Result, error) {
	var a struct {
		Node string `json:"node"`
	}
	if err := strictArgs(raw, &a, `the arguments must be {"node": <node>}`); err != nil {
		return sdk.Result{}, err
	}
	if !validObjectName(a.Node) {
		return sdk.Result{}, badArgs("node must be a Kubernetes node name")
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	var n node
	if err := in.c.getObject(ctx, nodePath(a.Node), &n); err != nil {
		if hasCode(err, http.StatusNotFound) {
			return sdk.Result{}, fmt.Errorf("node %s is not in cluster %s", a.Node, in.id)
		}
		return sdk.Result{}, fmt.Errorf("node %s: %w", a.Node, err)
	}
	ready, why := nodeReady(&n)
	data := map[string]any{"node": a.Node, "ready": ready, "schedulable": !n.Spec.Unschedulable, "kubelet": n.Status.NodeInfo.KubeletVersion}
	if !ready {
		return sdk.Result{Data: data}, fmt.Errorf("node %s is not Ready: %s", a.Node, why)
	}
	return sdk.Result{Output: fmt.Sprintf("node %s is Ready", a.Node), Data: data}, nil
}
