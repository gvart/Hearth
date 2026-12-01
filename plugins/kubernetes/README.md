# Kubernetes

Your Kubernetes clusters in Hearth: their nodes as devices, linked to the machines Hearth already
knows, and their pods, workloads, namespaces and events, kept current by watching the API server.
From here you can restart or scale a workload, delete a pod, read a pod's recent logs, and cordon,
uncordon or drain a node. Any cluster works: k3s, Talos, kubeadm, a managed one. Nothing is
installed in the cluster.

## Set it up

1. Open the kubeconfig of the cluster (`kubectl config view --minify --raw` prints the current
   context's). It has a `cluster` (`server`, `certificate-authority-data`) and a `user`
   (`client-certificate-data` and `client-key-data`, or a `token`).
2. On this page's **Settings** tab, add an instance and fill it in from that kubeconfig:

   | Setting | From the kubeconfig |
   | --- | --- |
   | **Server** | `server`, as it is: `https://10.0.0.2:6443` |
   | **CA** | `certificate-authority-data`, as it is (base64), or the PEM; empty uses the system's roots |
   | **TLS server name** | optional: `tls-server-name`, when the certificate does not name the address |
   | **Client certificate** | `client-certificate-data`, as it is |
   | **Client key** | `client-key-data`, as it is |
   | **Token** | or `token`, such as a ServiceAccount's |

3. Save. The nodes show under **Devices → From plugins**, on the device of the same machine when
   Hearth knows it (by address, hostname or node name), and on the **Overview** tab; pods,
   workloads, events and namespaces on their tabs. Add one instance per cluster.

:::tip
Give Hearth a credential of its own. To look only, bind a ServiceAccount to the built-in `view`
ClusterRole, plus `get`, `list` and `watch` on `nodes`, and use its token: every tab works, and
every command that changes something is refused by the cluster. To act, give it `edit` plus `nodes` (get, list, watch, patch, delete) and
`pods/eviction` (create).
:::

The client certificate, key and token are sealed on the hub. The hub does the TLS handshake
itself: it checks the API server against the **CA**, and presents the client certificate only to
this instance's server. The token goes only to that server too, and shows in no answer, log or
audit entry.

## Commands

| Command | Class | Who | What it does |
| --- | --- | --- | --- |
| `status` | read | web, MCP | The cluster's state: nodes ready, pods running, workloads |
| `nodes`, `node` | read | web, MCP | The nodes, or one node for its device's panel |
| `pods` | read | web, MCP | The pods, those that need a look first; of a namespace or a node if named |
| `workloads`, `namespaces`, `events` | read | web, MCP | Deployments, StatefulSets and DaemonSets; namespaces; recent events |
| `pod_logs` | read | web, MCP | The last lines (up to 1,000) of a pod container's log, read now, audited with the pod |
| `node_check` | read | automations | A runbook check: fails unless a node is in the cluster and Ready |
| `restart_workload` | safe | web, automations, MCP | A rolling restart, as `kubectl rollout restart` does |
| `scale_workload` | safe | web, automations, MCP | Set a Deployment's or StatefulSet's replicas |
| `delete_pod` | safe | web, automations, MCP | Delete a pod; its controller, if any, recreates it |
| `cordon`, `uncordon` | safe | web, automations, MCP | Mark a node unschedulable, or schedulable again |
| `drain` | dangerous | web, automations, MCP | Cordon a node and evict its pods, honouring PodDisruptionBudgets |
| `delete_node` | dangerous | automations | Delete a Node object, such as one a reset machine left behind |

:command[Read the cluster now]{name=status}

Every command that changes something can be tried first: a dry run reads the objects involved and
says what it would do, warnings included (a pod no controller recreates, emptyDir data lost),
changing nothing.

:::warning
A drain waits 2 minutes for its pods to go (`timeout_seconds`, up to 600). If some are still there, such as one a
PodDisruptionBudget keeps or one still in its grace period, it answers **partial**, naming each pod
left and why, and the node stays cordoned: run it again to go on. A write the cluster received but never answered answers
**unknown**: look at the cluster before running it again.
:::

In a runbook, wait for a node to be Ready with `plugin_check`:

```yaml
- id: node-ready
  type: check
  check:
    type: plugin_check
    plugin: kubernetes
    instance: homelab
    command: node_check
    args: {node: k3s-agent-2}
  within: 10m
  every: 10s
```

## On a 32-bit hub

On a 64-bit hub (amd64, arm64) the plugin is compiled to native code: the first list of a cluster
of 1,000 pods takes under half a second, and a cluster changing 200 times a second is followed
within tens of milliseconds. On a 32-bit hub, such as a Raspberry Pi running a 32-bit (armv7)
system, the plugin runs in an interpreter, about ten times slower: the first list of 1,000 pods
takes about 5 seconds on an M2 Pro (slower on the Pi itself), and a cluster changing 20 times a
second is followed within a third of a second. Everything works otherwise; a homelab cluster of a
few hundred pods lists in a second or two.

Pods, most of a cluster's objects, are read by a small hand-written JSON reader
(`fastjson.go`) that keeps only the fields the plugin shows and skips the rest without
reflection: in the interpreter, encoding/json was most of what a first list cost. Other kinds
use encoding/json; tests compare the two readers on the same pods, and fuzz them.

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- settings, sealed credentials --> kube[kubernetes.wasm]
  kube -- tls.dial, checked against the CA --> api[(API server :6443)]
  api -- list, then watch: nodes, pods, workloads, events --> kube
  kube -- nodes as devices, views --> hub
```

The plugin reaches only the server you type in. It lists each kind of object once, then watches
it, so it follows the cluster without polling; a watch that ends is started again from where it
was. Logs are read when you ask, never streamed, and no command opens a shell in a pod. More:
[Kubernetes](https://github.com/gvart/hearth/blob/main/docs/kubernetes.md) in the Hearth docs.
