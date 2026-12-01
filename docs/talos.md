---
title: Talos
description: Talos Linux nodes as Hearth devices, through the official Talos plugin and the Talos API, and an agent DaemonSet.
---

[Talos Linux](https://www.talos.dev) has no shell and no package manager, so the usual one-line agent
install cannot run on it. Hearth covers a Talos node in two ways, which work alone or together:

- **The Talos plugin.** The official Talos plugin reads each node through the Talos API with the
  client certificate of a talosconfig: its Talos version, its system services and their health,
  memory, load and uptime. Each node shows as a device under **From plugins** on the Devices page,
  and on the plugin's own pages. It only reads: it never upgrades, reboots, resets or reconfigures a
  node.
- **The agent DaemonSet.** A Hearth agent runs in a pod on every node and reports the node, not the
  pod, as a device: its host facts (Talos version, kernel, CPU, memory, disks, interfaces) and its
  metrics (CPU, memory, disk, temperature, network). The node is then a device like any other, with
  charts, automations and alerts.

With both, each node the plugin reads links to the node's device, by the address it is read at or its
hostname ([link keys](plugins.md#link-keys)), so a node is never added as a second device, and the
[Kubernetes](kubernetes.md) node links to the same device.

> **Not yet tested on a real cluster.** The plugin has been tested against a fake Talos API written
> from the Talos API's protobuf definitions (mTLS, HTTP/2 gRPC, the `Version`, `Hostname`,
> `ServiceList`, `Memory`, `LoadAvg` and `SystemStat` replies). It has not been run against a real
> Talos cluster yet.

## Read nodes with the Talos plugin

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)).

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **Talos** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Add an instance, one per cluster, filled in from a talosconfig context (`talosctl config info`
   names the current one):

   | Field | From the talosconfig context |
   | --- | --- |
   | Endpoint | One of `endpoints`, as it is: `10.0.0.2`. The port is 50000 unless it names another |
   | Second endpoint | Optional: another of `endpoints`, tried when the first does not answer |
   | Nodes | `nodes`, one per line. Empty reads the endpoint's own node |
   | CA | `ca`, as it is (the base64 of a PEM certificate), or the PEM |
   | Client certificate | `crt`, as it is |
   | Client key | `key`, as it is |

3. Save. The plugin reads the cluster at once, and then on the hub's schedule.

The plugin reads every node through the first endpoint that answers, as `talosctl -n` does. List every
node in **Nodes** when the context names only some, or names an old address.

A read-only talosconfig is enough, and is the one to give Hearth. On a machine with an admin
talosconfig, make one with the `os:reader` role, and copy its `ca`, `crt` and `key`:

```sh
talosctl config new --roles os:reader hearth-talosconfig
```

Hearth never needs more: the plugin calls only `Version`, `Hostname`, `ServiceList`, `Memory`,
`LoadAvg` and `SystemStat`, whatever the certificate allows.

### What it reads

For each node:

| Shown | From |
| --- | --- |
| Name | `Hostname` |
| Talos | `Version`: the Talos tag |
| Health, Services healthy | `ServiceList`: how many are running and pass their health check |
| Memory | `Memory`: the share of memory not available |
| Load | `LoadAvg`: the 1-minute load average |
| Uptime | `SystemStat`: the boot time |

A node is **healthy** when every service is running and none fails its health check (a service
without one, such as `dashboard`, counts as healthy). A node the endpoint cannot reach shows as
unreachable with the reason, and the other nodes still show. When no endpoint answers, the instance
says why. The **Services** page lists each node's system services and their health.

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | Reads the cluster now: how many nodes answer, how many are healthy |
| `services` | read | The system services of each node, and their health |
| `node` | read | One node, as last read |
| `node_check` | read | A runbook check: fails unless a node answers, runs a version and is healthy |

Every command is for the web UI and automations only: an MCP client cannot run them.

### TLS and secrets

The hub does the TLS handshake for the plugin (`tls.dial`, [plugins.md](plugins.md#connections)):
it checks the Talos API's certificate against the instance's **CA**, offers `h2`, and presents the
instance's client certificate, which it holds sealed. It presents it only to that instance's own
endpoints: a dial to any other host with it is refused and audited. The certificate and key never
appear in the audit log, the hub log, the plugin's output or the API.

Each connection is the audited host call `tls.dial`, with the instance and the names of the fields
it presented (`crt,key`), never their values. A command is decided as `plugin.command.read`.

### Check a node from a runbook

A runbook checks a node through the plugin with a `plugin_check` of `node_check`: it passes when the
node answers, runs `version` if set, and has every service healthy if `healthy: true` is set. See
[A Talos node runs a version](runbooks.md#a-talos-node-runs-a-version).

### In a cluster

Each instance runs on one master, with its secrets, like any plugin's instance
([placement](plugins.md#in-a-cluster)); its nodes show on every master. Before, every master read the
cluster on its own.

### From the built-in integration

Before the plugin, the hub read Talos itself, with `hearth hub --talosconfig`. Those flags are gone:

- **The flags stop the hub.** `--talosconfig`, `--talos-context` and `--talos-nodes` are unknown
  flags now, so `hearth hub` started with one of them exits at once with `unknown flag`. Remove them
  from your systemd or launchd unit (or your container's command) **before** you upgrade the binary.
- **The variables only warn.** `HEARTH_TALOSCONFIG`, `HEARTH_TALOS_CONTEXT` and `HEARTH_TALOS_NODES`
  are ignored: the hub starts and logs one warning that names them and points here. Remove them too.
- **A runbook with a `talos_node` check no longer loads.** The hub leaves it out of the runbooks until
  you switch the check to the plugin's `plugin_check` (step 2).

To move:

1. Turn the Talos plugin on and add an instance from the same talosconfig context (above). Your
   `--talos-nodes` go into **Nodes**.
2. In each stored runbook, replace each `talos_node` check with a `plugin_check` of the instance from
   step 1, with the same node, version and health:

   ```yaml
   # before
   check: {type: talos_node, node: 192.0.2.50, version: v1.12.8, healthy: true}
   # after
   check:
     type: plugin_check
     plugin: talos
     instance: homelab
     command: node_check
     args: {node: 192.0.2.50, version: v1.12.8, healthy: true}
   ```

3. `GET /api/v1/talos/nodes` and the audit action `talos.read` are gone: read the plugin's devices
   from `GET /api/v1/plugins`, and its reads from the `plugin.command.read` and `plugin.host.call`
   audit entries. A check's entry names the node and the version it was for (`args`), as
   `talos.read`'s target named the node.

## Run the agent as a DaemonSet

[`deploy/kubernetes/agent-daemonset.yaml`](https://github.com/gvart/hearth/blob/main/deploy/kubernetes/agent-daemonset.yaml)
runs one agent per node, control planes included. It works on any Kubernetes, not only Talos.

1. Edit the manifest: set `HEARTH_HUB_URL` to the hub's agent URL (`https://<hub>:7443`, a name or
   address in the hub's certificate) and the image tag to the hub's version. The image must be the
   first Hearth release that ships this manifest, or a later one: older images lack
   `hearth agent join --token-file`. The tag in the file is a placeholder.
2. Enrollment tokens are single-use, so create one per node and put them in a Secret keyed by node
   name. On the hub host:

   ```sh
   mkdir -m 700 tokens
   for n in $(kubectl get nodes -o name | cut -d/ -f2); do
     hearth token create --ttl 1h | sed -n 2p | tr -d ' ' > "tokens/$n"
   done
   kubectl apply -f agent-daemonset.yaml
   kubectl -n hearth create secret generic hearth-agent-tokens --from-file=tokens/
   rm -r tokens
   ```

3. Each pod enrolls its node within seconds: the nodes appear on the Devices page under their
   hostnames.
4. Once every node is there, delete the Secret. Every pod mounts every node's token, and an enrolled
   node never needs one again: the Secret volume is optional, so a restarted pod starts without it.

   ```sh
   kubectl -n hearth delete secret hearth-agent-tokens
   ```

How it works:

- **The node, not the pod.** The pod uses the node's network (`hostNetwork`), so the device has the
  node's hostname and addresses. The host's `/proc` and `/sys` are mounted read-only and named by
  `HOST_PROC` and `HOST_SYS`, and its `/etc/os-release` by `HOST_ETC`, so facts and metrics are the
  node's.
- **Enrollment.** An init container runs `hearth agent join --if-not-enrolled
  --token-file /etc/hearth-tokens/$(NODE_NAME)`, with the node name from the downward API. The
  identity is kept on the node in `/var/lib/hearth-agent` (writable on Talos), so a restarted or
  updated pod is the same device and needs no new token. A node added later needs its own token:
  create the Secret again with that node's token. Until then the join of that node fails, and its pod
  retries.
- **Only reads.** The agent runs with an empty capability ceiling: no `--allow-exec`,
  `--allow-restart`, `--allow-logs` or `--allow-shell`, and with `--local-ceiling`, so the
  Capabilities set on the hub cannot raise it and the hub can run nothing on the node through it. All Linux capabilities are dropped, the root filesystem is read-only, privilege escalation is
  off, and the pod gets no service account token. It runs as root only to write its identity to the
  root-owned host directory. It does not use the host's PID namespace.
- **Small.** Requests are 10m CPU and 16 MiB, limits 100m and 64 MiB. On a two-node Talos cluster each
  agent used about 4 MiB and 1m CPU.

Disks: the agent lists the node's mounts, but sizes them from inside the pod, where `/` is the
container's own filesystem. On Talos that is the `/var` partition, so the disk metric is the node's
`/var` use, which is the disk that fills on Talos, and the `/` fact shows the size of `/var` too.

## Upgrades

The Talos plugin only reads. To upgrade a node, use the
[upgrade recipe](runbook-recipes.md#upgrade-a-talos-node): a runbook that checks cluster health and
etcd quorum, asks for approval, runs `talosctl upgrade --preserve` from a device with an agent, checks
through the Talos plugin that the node runs the new version with every service healthy, waits for the
node to be Ready again, and rolls back with `talosctl rollback`. Never roll back a node that
did not reboot into the new version: `talosctl rollback` would boot the version before the current one. Its `talosctl` steps are
`exec` actions, which are dangerous, so they go through policy and approval like any other.

**The recipe has not been run on real hardware yet.** It is checked by unit tests only. Try it on a
spare node first.
