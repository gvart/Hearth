# Talos

Your Talos Linux nodes as devices: their Talos version, system services and health, memory, load
and uptime, read through the Talos API (apid) with your talosconfig. Read-only: it calls read
methods only, and changes nothing on any node. Nothing is installed on the nodes.

## Set it up

1. Open your talosconfig (`~/.talos/config`, or `talosctl config info` to see which context is
   current). Each context has `endpoints`, `nodes`, `ca`, `crt` and `key`.
2. On this page's **Settings** tab, add an instance and fill it in from that context:

   | Setting | From the talosconfig |
   | --- | --- |
   | **Endpoint** | one of `endpoints`, as it is: `10.0.0.2` (port 50000 unless it names another) |
   | **Second endpoint** | optional: another of `endpoints`, tried when the first does not answer |
   | **Nodes** | `nodes`, one per line; empty reads the endpoint's own node |
   | **CA** | `ca`, as it is (base64), or the PEM |
   | **Client certificate** | `crt`, as it is |
   | **Client key** | `key`, as it is |

3. Save. The nodes show under **Devices → From plugins** and on the **Overview** tab, their
   services on the **Services** tab. Add one instance per cluster.

:::tip
Give Hearth a talosconfig of its own with the `os:reader` role: it can read everything this plugin
shows and nothing else. On a machine with an admin talosconfig:
`talosctl config new hearth-talosconfig --roles os:reader`, then copy `ca`, `crt` and `key` from
the file it writes.
:::

The certificate and key are sealed on the hub. The hub does the TLS handshake itself: it checks
the Talos API against the **CA**, and presents the client certificate only to this instance's own
endpoints.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | Reads the cluster now: how many nodes answer, how many are healthy |
| `services` | read | The system services of each node, and their health |
| `node` | read | One node, as last read |
| `node_check` | read | A runbook check: fails unless a node answers, runs a version and is healthy |

:command[Read the cluster now]{name=status}

In a runbook, check a node through it with `plugin_check`:

```yaml
- id: node-healthy
  type: check
  check:
    type: plugin_check
    plugin: talos
    instance: homelab
    command: node_check
    args: {node: 10.0.0.12, version: v1.12.8, healthy: true}
  within: 20m
  every: 15s
```

:::warning
Automations can run these commands; MCP clients cannot. A node named in `node_check` must be one
the instance reads (its **Nodes**), by address or hostname: any other is refused.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- settings, sealed certificate --> talos[talos.wasm]
  talos -- tls.dial, mTLS checked against the CA --> apid[(Talos API :50000)]
  apid -- version, services, memory, load --> talos
  talos -- nodes as devices --> hub
```

The plugin reaches only the endpoints you type in. More:
[Talos](https://github.com/gvart/hearth/blob/main/docs/talos.md) in the Hearth docs.
