# Prometheus

Device charts, metric triggers and PromQL from the [Prometheus](https://prometheus.io) you already
run. Each node-exporter target it scrapes becomes a device, linked to the Hearth device it is, and
that device's charts, automations and MCP `device_metrics` read Prometheus through it.

## Set it up

1. On this page's **Settings** tab, fill in the **Prometheus URL**, with its path prefix if it has
   one, such as `http://prometheus.lan:9090`.
2. If Prometheus sits behind auth, add a username and password, or a bearer token.
3. Save. The targets show on the **Targets** tab within a minute. Add one connection per Prometheus.

:::note
The plugin only reads. It runs queries against Prometheus and changes nothing there. It reaches only
the URL you type in.
:::

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | How the reads go, and how many node-exporter targets there are |
| `targets` | read | The node-exporter targets of the last read |

:command[Check Prometheus]{name=status}

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- queries --> prom[prometheus.wasm]
  prom -- HTTP API --> server[(Prometheus)]
  prom -- targets as devices --> hub
```

:::tip
A target links to your device when its address or name matches one Hearth already knows, so the
device's page gets its charts.
:::

More: [Prometheus](https://github.com/gvart/hearth/blob/main/docs/prometheus.md).
