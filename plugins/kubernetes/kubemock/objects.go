// SPDX-License-Identifier: AGPL-3.0-only

package kubemock

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Objects as the API server serves them.

// Meta is an object's metadata, with the managed fields the API server
// adds.
func Meta(ns, name string) map[string]any {
	return map[string]any{
		"namespace": ns, "name": name, "uid": "uid-" + ns + "-" + name,
		"creationTimestamp": "2026-11-18T10:00:00Z", "managedFields": []any{map[string]any{"manager": "kubectl"}},
	}
}

// Node is a node with an InternalIP and a hostname address.
func Node(name, ip string, ready bool) map[string]any {
	st := "False"
	if ready {
		st = "True"
	}
	m := Meta("", name)
	m["labels"] = map[string]any{"node-role.kubernetes.io/control-plane": "", "kubernetes.io/hostname": name}
	return map[string]any{"kind": "Node", "metadata": m, "spec": map[string]any{}, "status": map[string]any{
		"conditions": []any{map[string]any{"type": "Ready", "status": st}},
		"addresses":  []any{map[string]any{"type": "InternalIP", "address": ip}, map[string]any{"type": "Hostname", "address": name}},
		"capacity":   map[string]any{"cpu": "4", "memory": "8Gi"},
		"nodeInfo":   map[string]any{"kubeletVersion": "v1.34.1", "architecture": "arm64", "osImage": "Talos (v1.12.7)"},
	}}
}

// Namespace is an Active namespace.
func Namespace(name string) map[string]any {
	return map[string]any{"kind": "Namespace", "metadata": Meta("", name), "status": map[string]any{"phase": "Active"}}
}

// Pod is a pod on node with one container, running and ready or waiting.
func Pod(ns, name, node string, ready bool) map[string]any {
	state := map[string]any{"waiting": map[string]any{"reason": "ContainerCreating"}}
	phase := "Pending"
	if ready {
		state, phase = map[string]any{"running": map[string]any{"startedAt": "2026-11-18T10:00:01Z"}}, "Running"
	}
	return map[string]any{
		"kind":     "Pod",
		"metadata": Meta(ns, name),
		"spec":     map[string]any{"nodeName": node, "containers": []any{map[string]any{"name": "app"}}},
		"status": map[string]any{"phase": phase, "podIP": "10.244.0.10", "containerStatuses": []any{
			map[string]any{"name": "app", "ready": ready, "restartCount": 0, "state": state},
		}},
	}
}

// BigPod is Pod with what a real pod carries besides, about 3.9 KB of
// JSON: labels, annotations, an owner, managed fields, env, mounts, probes
// and resources, as a Deployment's pod has.
func BigPod(ns, name, node string, i int) map[string]any {
	p := Pod(ns, name, node, true)
	m := p["metadata"].(map[string]any)
	m["labels"] = map[string]any{"app.kubernetes.io/name": "app", "app.kubernetes.io/instance": name, "pod-template-hash": "7d9f8c6b5", "tier": "backend"}
	m["annotations"] = map[string]any{
		"kubectl.kubernetes.io/restartedAt": "2026-11-18T10:00:00Z",
		"prometheus.io/scrape":              "true", "prometheus.io/port": "9090",
		"checksum/config": strings.Repeat("a1b2c3d4", 8),
	}
	m["generateName"] = "app-7d9f8c6b5-"
	m["ownerReferences"] = []any{map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "app-7d9f8c6b5", "uid": "uid-rs-" + ns, "controller": true, "blockOwnerDeletion": true}}
	m["managedFields"] = []any{
		map[string]any{
			"manager": "kube-controller-manager", "operation": "Update", "apiVersion": "v1", "time": "2026-11-18T10:00:00Z", "fieldsType": "FieldsV1",
			"fieldsV1": map[string]any{"f:metadata": map[string]any{"f:generateName": map[string]any{}, "f:labels": map[string]any{".": map[string]any{}, "f:app.kubernetes.io/name": map[string]any{}, "f:pod-template-hash": map[string]any{}}}, "f:spec": map[string]any{"f:containers": map[string]any{`k:{"name":"app"}`: map[string]any{".": map[string]any{}, "f:image": map[string]any{}, "f:env": map[string]any{}}}}},
		},
		map[string]any{
			"manager": "kubelet", "operation": "Update", "apiVersion": "v1", "time": "2026-11-18T10:00:05Z", "fieldsType": "FieldsV1", "subresource": "status",
			"fieldsV1": map[string]any{"f:status": map[string]any{"f:conditions": map[string]any{}, "f:containerStatuses": map[string]any{}, "f:podIP": map[string]any{}, "f:startTime": map[string]any{}}},
		},
	}
	env := []any{}
	for j := range 6 {
		env = append(env, map[string]any{"name": fmt.Sprintf("SETTING_%d", j), "value": fmt.Sprintf("value-%d-%d", i, j)})
	}
	p["spec"] = map[string]any{
		"nodeName": node, "restartPolicy": "Always", "dnsPolicy": "ClusterFirst", "serviceAccountName": "default",
		"terminationGracePeriodSeconds": 30, "schedulerName": "default-scheduler", "priority": 0,
		"containers": []any{map[string]any{
			"name": "app", "image": "ghcr.io/example/app:v1.2.3", "imagePullPolicy": "IfNotPresent",
			"ports": []any{map[string]any{"containerPort": 8080, "protocol": "TCP", "name": "http"}},
			"env":   env,
			"resources": map[string]any{
				"limits": map[string]any{"cpu": "500m", "memory": "256Mi"}, "requests": map[string]any{"cpu": "100m", "memory": "128Mi"},
			},
			"livenessProbe":  map[string]any{"httpGet": map[string]any{"path": "/healthz", "port": 8080, "scheme": "HTTP"}, "periodSeconds": 10, "timeoutSeconds": 1, "failureThreshold": 3},
			"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/ready", "port": 8080, "scheme": "HTTP"}, "periodSeconds": 5, "timeoutSeconds": 1, "failureThreshold": 3},
			"volumeMounts": []any{
				map[string]any{"name": "config", "mountPath": "/etc/app", "readOnly": true},
				map[string]any{"name": "kube-api-access-x7k2p", "mountPath": "/var/run/secrets/kubernetes.io/serviceaccount", "readOnly": true},
			},
			"terminationMessagePath": "/dev/termination-log", "terminationMessagePolicy": "File",
		}},
		"volumes": []any{
			map[string]any{"name": "config", "configMap": map[string]any{"name": "app-config", "defaultMode": 420}},
			map[string]any{"name": "kube-api-access-x7k2p", "projected": map[string]any{"defaultMode": 420, "sources": []any{
				map[string]any{"serviceAccountToken": map[string]any{"expirationSeconds": 3607, "path": "token"}},
				map[string]any{"configMap": map[string]any{"name": "kube-root-ca.crt", "items": []any{map[string]any{"key": "ca.crt", "path": "ca.crt"}}}},
			}}},
		},
		"tolerations": []any{
			map[string]any{"key": "node.kubernetes.io/not-ready", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 300},
			map[string]any{"key": "node.kubernetes.io/unreachable", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 300},
		},
	}
	st := p["status"].(map[string]any)
	st["podIP"] = fmt.Sprintf("10.244.%d.%d", i/250, i%250+2)
	st["hostIP"] = "10.0.0.11"
	st["startTime"] = "2026-11-18T10:00:00Z"
	st["qosClass"] = "Burstable"
	st["conditions"] = []any{
		map[string]any{"type": "Initialized", "status": "True", "lastTransitionTime": "2026-11-18T10:00:00Z"},
		map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": "2026-11-18T10:00:05Z"},
		map[string]any{"type": "ContainersReady", "status": "True", "lastTransitionTime": "2026-11-18T10:00:05Z"},
		map[string]any{"type": "PodScheduled", "status": "True", "lastTransitionTime": "2026-11-18T10:00:00Z"},
	}
	cs := st["containerStatuses"].([]any)[0].(map[string]any)
	cs["image"] = "ghcr.io/example/app:v1.2.3"
	cs["imageID"] = "ghcr.io/example/app@sha256:" + strings.Repeat("0f", 32)
	cs["containerID"] = "containerd://" + strings.Repeat("9e", 32)
	cs["started"] = true
	cs["lastState"] = map[string]any{}
	return p
}

// Deployment is a Deployment of replicas, ready of them ready.
func Deployment(ns, name string, replicas, ready int) map[string]any {
	return map[string]any{
		"kind": "Deployment", "metadata": Meta(ns, name),
		"spec":   map[string]any{"replicas": replicas, "template": map[string]any{"metadata": map[string]any{}}},
		"status": map[string]any{"readyReplicas": ready},
	}
}

// StatefulSet is a StatefulSet of replicas, ready of them ready.
func StatefulSet(ns, name string, replicas, ready int) map[string]any {
	o := Deployment(ns, name, replicas, ready)
	o["kind"] = "StatefulSet"
	return o
}

// DaemonSet is a DaemonSet scheduled on desired nodes, ready on ready.
func DaemonSet(ns, name string, desired, ready int) map[string]any {
	return map[string]any{
		"kind": "DaemonSet", "metadata": Meta(ns, name),
		"spec":   map[string]any{"template": map[string]any{"metadata": map[string]any{}}},
		"status": map[string]any{"desiredNumberScheduled": desired, "numberReady": ready},
	}
}

// Event is a core/v1 event about kind/name.
func Event(ns, name, typ, reason, msg, kind, object string) map[string]any {
	return map[string]any{
		"kind": "Event", "metadata": Meta(ns, name),
		"involvedObject": map[string]any{"kind": kind, "name": object},
		"type":           typ, "reason": reason, "message": msg, "count": 1, "lastTimestamp": "2026-11-18T10:00:00Z",
	}
}

// Populate fills the server as a cluster of pods pods (BigPod, over
// namespaces namespaces and three nodes), a Deployment, a StatefulSet and
// a DaemonSet per namespace, and an event per ten pods.
func (s *Server) Populate(pods, namespaces int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range 3 {
		s.putLocked(Nodes, Node(fmt.Sprintf("node-%d", i), fmt.Sprintf("10.0.0.%d", 11+i), true))
	}
	for n := range namespaces {
		ns := fmt.Sprintf("ns-%d", n)
		s.putLocked(Namespaces, Namespace(ns))
		s.putLocked(Deployments, Deployment(ns, "app", 3, 3))
		s.putLocked(StatefulSets, StatefulSet(ns, "db", 1, 1))
		s.putLocked(DaemonSets, DaemonSet(ns, "agent", 3, 3))
	}
	for i := range pods {
		ns := fmt.Sprintf("ns-%d", i%namespaces)
		s.putLocked(Pods, BigPod(ns, fmt.Sprintf("app-%05d", i), fmt.Sprintf("node-%d", i%3), i))
		if i%10 == 0 {
			s.putLocked(Events, Event(ns, fmt.Sprintf("ev-%05d", i), "Normal", "Pulled", "Container image already present on machine", "Pod", fmt.Sprintf("app-%05d", i)))
		}
	}
}

// Churn modifies the pods Populate made, round robin, at rate a second,
// n times or until ctx is done; it returns the time each change was made,
// by its resource version.
func (s *Server) Churn(ctx context.Context, pods, rate, n int) map[string]time.Time {
	sent := make(map[string]time.Time, n)
	t := time.NewTicker(time.Second / time.Duration(rate))
	defer t.Stop()
	for i := 0; i < n; i++ {
		select {
		case <-ctx.Done():
			return sent
		case <-t.C:
		}
		s.mu.Lock()
		idx := i % pods
		ns := fmt.Sprintf("ns-%d", idx%max(1, s.nsCount()))
		p := BigPod(ns, fmt.Sprintf("app-%05d", idx), fmt.Sprintf("node-%d", idx%3), idx)
		st := p["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)
		st["restartCount"] = i/pods + 1
		s.putLocked(Pods, p)
		sent[fmt.Sprint(s.rv)] = time.Now()
		s.mu.Unlock()
	}
	return sent
}

// nsCount is the number of namespaces; s.mu is held.
func (s *Server) nsCount() int { return len(s.objs[Namespaces]) }
