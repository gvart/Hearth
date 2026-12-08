---
title: Kubernetes
description: "Kubernetes clusters in Hearth through the official Kubernetes plugin: watch nodes, pods and workloads, and take day-two actions."
---

Hearth adopts an existing Kubernetes cluster (k3s, Talos, kubeadm, kind, a managed one) through the
official **Kubernetes plugin**, with the server, CA and credential of a kubeconfig. Nothing is installed
in the cluster. The plugin watches nodes, namespaces, workloads (Deployments, StatefulSets, DaemonSets),
pods with their status, and events; it reads a pod's recent logs when you ask; and it writes only when
you take one of a few [actions](#actions): restart, scale, delete a pod, cordon, uncordon, drain.

Each node is a device under **From plugins** on the Devices page, linked to the machine's own device
when Hearth knows it ([link keys](plugins.md#link-keys): the node's name, hostname and addresses), so a
node is never added twice.

## Add a cluster

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)).

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **Kubernetes** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Add an instance, one per cluster, filled in from the kubeconfig's context
   (`kubectl config view --minify --raw` prints the current one):

   | Field | From the kubeconfig |
   | --- | --- |
   | Server | the cluster's `server`, as it is: `https://10.0.0.2:6443` |
   | CA | `certificate-authority-data`, as it is (base64), or the PEM. Empty uses the system's roots |
   | TLS server name | Optional: `tls-server-name`, when the server's certificate does not name the address |
   | Client certificate | the user's `client-certificate-data`, as it is |
   | Client key | the user's `client-key-data`, as it is |
   | Token | or the user's `token`, such as a ServiceAccount's |

3. Save. The plugin lists the cluster at once and then watches it.

| Distribution | Where the kubeconfig is |
| --- | --- |
| Talos | `talosctl kubeconfig -` (prints it) |
| k3s | `/etc/rancher/k3s/k3s.yaml`; replace `127.0.0.1` in `server` |
| kind | `kind get kubeconfig --name <cluster>` |

The plugin needs a client certificate or a token. `exec` and `auth-provider` credential plugins (cloud
CLIs, OIDC helpers), username and password, and files named by path have no field: make a
ServiceAccount token or a client certificate for Hearth instead. The Connect platform wizard does
not go on without one: a token, or a client certificate with its key. A cluster that allows
anonymous access is added from the plugin's own settings form (**Settings → Plugins → Kubernetes**),
which does not ask for a credential.

Give Hearth a credential of its own. The plugin can do what it allows, and no more:

- **To watch**, bind a ServiceAccount to the built-in `view` ClusterRole, plus `get`, `list` and
  `watch` on `nodes` (cluster-scoped, which `view` leaves out). Every tab works, and every action is
  refused by the API server with "forbidden", changing nothing.
- **To act**, add `patch` on the apps workloads, `deployments/scale`, `statefulsets/scale` and nodes,
  `delete` on pods (and nodes, for `delete_node`), and `create` on `pods/eviction`.

```sh
kubectl create serviceaccount hearth -n kube-system
kubectl create clusterrolebinding hearth-view --clusterrole=view --serviceaccount=kube-system:hearth
kubectl create clusterrole hearth-nodes --verb=get,list,watch --resource=nodes
kubectl create clusterrolebinding hearth-nodes --clusterrole=hearth-nodes --serviceaccount=kube-system:hearth
kubectl create token hearth -n kube-system --duration=8760h
```

## How it works

- **Sealed, and sent only to the server.** The certificate, key and token are secrets of the instance,
  sealed on the hub and never shown again. The hub does the TLS handshake itself: it checks the API
  server against the **CA** and presents the client certificate only to the instance's server. The
  plugin sends the token only to that server. No credential appears in the audit log, the hub log, an
  answer or an error.
- **Watch, not poll.** The plugin lists each kind of object once, page by page, then watches it. A
  watch the server ends is started again from where it was; one the server has compacted past (410
  Gone) lists again. Changes reach the plugin's pages within a fraction of a second.
- **Bounded.** An object larger than 1 MiB fails its read and shows on the instance, never the plugin;
  an object it cannot read (a field of the wrong type) is left out and counted on the **Overview**. A
  view sends at most 240 KiB to the UI, pods that need a look first.
- **Pod logs** are read on demand (the last 1 to 1,000 lines, at most 60 KiB), never streamed. A read
  is a policy decision, audited with the namespace, pod and container: logs may hold secrets.
- **In a hub cluster** each instance runs on one master, with its secrets, like any plugin's instance
  ([placement](plugins.md#in-a-cluster)); its nodes show on every master.

### On a 32-bit hub

On a 64-bit hub (amd64, arm64) the plugin is compiled to native code when it starts. Measured on an
M2 Pro: the first list of a cluster of 1,000 pods takes under half a second, and a cluster changing
200 times a second is followed within tens of milliseconds. On a 32-bit hub, such as a Raspberry Pi
with a 32-bit (armv7) system, it runs in an interpreter, about ten times slower: the first list of
1,000 pods takes about 5 seconds on the same machine (slower on the Pi itself), and a cluster
changing 20 times a second is followed within a third of a second. Everything works otherwise; a
homelab cluster of a few hundred pods lists in a second or two.

## Actions

Deploys stay with your GitOps tool (Argo CD, Flux); Hearth has the few day-two actions a homelab
needs. They are the plugin's commands: buttons on its pages, `plugin_command` in
[automations](automations.md) and `plugin_check` in [runbooks](runbooks.md#steps), and the
`plugin_command` tool for MCP clients.

| Command | Class | Who may run it | What it does |
| --- | --- | --- | --- |
| `restart_workload` | safe | web, automations, MCP | A rolling restart of a Deployment, StatefulSet or DaemonSet, as `kubectl rollout restart` (the `restartedAt` annotation) |
| `scale_workload` | safe | web, automations, MCP | Sets a Deployment's or StatefulSet's replicas through the `scale` subresource |
| `delete_pod` | safe | web, automations, MCP | Deletes a pod with its grace period; its controller, if any, recreates it |
| `cordon`, `uncordon` | safe | web, automations, MCP | Sets a node's `spec.unschedulable` |
| `drain` | dangerous | web, automations, MCP | Cordons a node and evicts its pods (below) |
| `delete_node` | dangerous | automations | Deletes a Node object, such as one a reset machine left behind |
| `node_check` | read | automations | A runbook check: reads the node now and fails unless it is there and Ready |
| `pod_logs` | read | web, MCP | The last lines of a pod container's log |

- **Dry run first.** Every action can be planned with a dry run: the plugin reads the objects involved
  and says what the action would do, with warnings (a pod no controller recreates, emptyDir data lost,
  a `Recreate` strategy, scaling to zero). A dry run changes nothing. It is decided like the command
  itself: where policy holds a drain for approval, its dry run waits for one too.
- **Decided, then audited.** Running a command is a policy decision (`plugin.command.read`, `.safe` or
  `.dangerous`) taken before the plugin sees it: a denied command sends nothing to the cluster. The
  decision is audited with the object (`args`: the node, the namespace and name, the replicas), and a
  dangerous one held for approval shows the approver which.
- **From the web UI** a drain, like every dangerous plugin command, asks for the admin password
  again first, its dry run too ([guardrails](guardrails.md#dangerous-plugin-commands-ask-for-the-password-again)); without it nothing is sent.
- **From automations** the safe commands run, and a drain is denied unless that automation is granted
  dangerous actions or an operator approves it.
- **Drain** works like `kubectl drain`: it cordons the node, then evicts every pod on it through the
  Eviction API, so **PodDisruptionBudgets are honoured**. An eviction a budget refuses (HTTP 429) is
  retried every 5 seconds. DaemonSet pods and static (mirror) pods are skipped. The drain waits
  2 minutes for the pods to go (`timeout_seconds`, 1 to 600, as the built-in's): the hub waits for a
  drain up to 11 minutes, longer than for other commands. When pods are left by then, it answers
  **partial**, naming each pod and why, and the node stays cordoned: run it again to go on, it skips
  the pods already gone. In a runbook or an automation, **partial** stops the run as unknown, for a
  person to look. A caller that gives up, such as an automation stopped, stops the drain too.
- **Unknown.** A write the cluster received but never answered (the connection dropped) answers
  **unknown**: look at the cluster before running it again.

A runbook waits for a node with `plugin_check`:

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

## From the built-in integration

Before the plugin, the hub watched Kubernetes clusters itself, added under **Platforms** from a pasted
kubeconfig. That integration is gone:

- **The clusters are not carried over.** The upgrade drops the stored clusters and their sealed
  kubeconfigs, and the hub logs one warning at start naming how many it dropped. Add each cluster
  again as an instance of the plugin (above), from the same kubeconfig.
- **Automations and runbooks that used it no longer load** until you move them: the hub leaves them
  out and says why.

To move:

1. Turn the Kubernetes plugin on and add an instance per cluster, from the same kubeconfig.
2. In each automation, replace each `kube_*` action with a `plugin_command` of that instance:

   | Before | After (`command`, `args`) |
   | --- | --- |
   | `kube_restart` | `restart_workload`, `{kind, namespace, name}` |
   | `kube_scale` | `scale_workload`, `{kind, namespace, name, replicas}` |
   | `kube_delete_pod` | `delete_pod`, `{namespace, name}` |
   | `kube_cordon`, `kube_uncordon` | `cordon`, `uncordon`, `{node}` |
   | `kube_drain` | `drain`, `{node, timeout_seconds}`: `timeout: 5m` becomes `timeout_seconds: 300` (at most 600) |
   | `kube_node_delete` | `delete_node`, `{node}` |

   ```yaml
   # before
   - type: kube_drain
     cluster: homelab
     node: k3s-agent-2
   # after
   - type: plugin_command
     plugin: kubernetes
     instance: homelab
     command: drain
     args: {node: k3s-agent-2}
   ```

3. In each runbook, replace each `kube_node` check with a `plugin_check` of `node_check`, with the
   same node:

   ```yaml
   # before
   check: {type: kube_node, cluster: homelab, node: k3s-agent-2}
   # after
   check:
     type: plugin_check
     plugin: kubernetes
     instance: homelab
     command: node_check
     args: {node: k3s-agent-2}
   ```

4. `/api/v1/kube/...`, the `kube_*` MCP tools and the `kube.*` policy actions are gone: MCP clients
   use the generic `list_plugins`, `plugin_state` and `plugin_command` tools, the API
   `GET /api/v1/plugins` and the plugin's commands, and the audit log `plugin.command.*` entries,
   whose `args` name the object as the `kube.*` entries' target did.

What changed on the way:

| Built-in | Plugin | Why |
| --- | --- | --- |
| Pod logs: 100 to 2,000 lines | 1 to 1,000 lines, at most 60 KiB | A command's answer is at most 256 KiB |
| Every master watched every cluster | Each instance runs on one master | Plugin instances are placed ([placement](plugins.md#in-a-cluster)) |
| `exec`, username and password, files by path | Client certificate or token | No program runs on the hub, and files stay on it |
| The cluster's own page, nodes linked by IP, then hostname | The plugin's pages; nodes linked by the hub's link keys | One way for every plugin |
