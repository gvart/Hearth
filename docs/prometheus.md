---
title: Prometheus
description: Built-in device metrics, and device charts and metric triggers from an existing Prometheus, through its official plugin.
---

## Built-in metrics

With no setup, every agent sends its host metrics to the hub every 15 s: `cpu`, `memory` and `disk`
(root filesystem) in percent, `temperature` (hottest thermal zone, Linux only) in °C, and `net_rx`
and `net_tx` in bytes per second. The hub keeps raw samples for 24 hours and one-minute, ten-minute
and hourly averages for 7 days, in `<data-dir>/metrics.db`, and prunes older data every 10 minutes.
Device charts use them for a device no [Prometheus](#prometheus) target links to:

```
GET /api/v1/devices/{id}/metrics?range=168h&names=cpu,temperature&source=builtin
```

`range` is 5m to 168h (default 1h), `names` limits the series, and `source` (`builtin` or
`plugin`) overrides the default: the metrics-source plugin whose device links to it (Prometheus),
built-in otherwise.

The device list draws its sparklines from one request for all devices, always from the built-in
metrics, covering the last hour:

```
GET /api/v1/metrics/sparklines
```

`metrics.db` is local to each hub and not replicated: in a [cluster](cluster.md) each master records
the metrics of the agents streaming to it, so when an agent moves its charts continue on its new
master, and each hub's API shows what it recorded. A [metric trigger](automations.md#metric-threshold)
reads a device's newest value from the master its agent streams to. Deleting the file loses only history.
The same file keeps the short history of [Device Protocol devices](mqtt.md#history).

## Prometheus

If you already run Prometheus with node-exporter, Hearth can read from it: device charts (CPU,
memory, root disk use over 1 hour, 24 hours or 7 days) on the device's page, metric triggers and
MCP's `device_metrics` then use its data. Hearth only reads; it never writes to Prometheus or changes
its scrape config.

Prometheus is an **official plugin** that comes with the hub: you turn it on, you do not install
anything. Each node-exporter target it scrapes becomes a device under **Devices → From plugins**,
linked to the Hearth device it is.

> **Moved from the hub's flags.** Before this release Prometheus was built into the hub and set up
> with `--prometheus-url` (or `HEARTH_PROMETHEUS_URL`). Those are gone: a hub started with the flag
> fails with an unknown flag, and the variable is ignored. Turn the plugin on and add your
> Prometheus once, as below. Credentials in the URL (`http://user:pass@host`) are refused: they are
> settings of their own now. The API's `?source=prometheus` is now `?source=plugin`, and the
> answer's `instance` is `target`.

## Set it up

1. In Hearth, open **Platforms → Connect platform**, pick **Prometheus** (tier **Official**) and
   **Install** it. Turning it on asks for your admin password again.
2. Follow **Set up Prometheus**: give the connection a name and the **Prometheus URL**, such as
   `http://prometheus.lan:9090`, with a path prefix if it has one (`http://host/prometheus`), then
   **Set up** (the admin password again). Change it later on the plugin's **Settings** tab.
3. If your Prometheus wants a login, add a **Username** and **Password** (basic auth) or a **Bearer
   token**, not both.

From the CLI: `hearth plugin install prometheus`, then add the instance in the UI or through
`POST /api/v1/plugins/prometheus/instances` (see [plugins.md](plugins.md#instances-and-secrets)).

The password and token are secret fields: sealed in the cluster's store with a key derived from the
hub CA key, never shown again (the form says **Set**), never logged or audited, and scrubbed from
anything the plugin writes. Over `http://` they cross the network unencrypted: use `https://`, or a
network you trust. The plugin reaches only the host and port of the URL you typed, which the save
shows as **will reach**; nothing else. On a cluster, set it once: the settings are replicated, and
the master that runs the plugin answers for every master.

## How devices are matched

Every minute the plugin reads `node_uname_info` and reports each target as a device: its ID is the
`instance` label with `:` and other characters a device ID may not hold as `-` (`10.0.0.5:9100` is
`10.0.0.5-9100`), its name the `nodename` label. The hub links each to a Hearth device by its
[link keys](plugins.md#link-keys):

1. `ip`: the `instance` host (port stripped), when it is an address: the device with that address
   in its facts;
2. `hostname`: the `nodename` label, else the `instance` host when it is a name: the device with
   that hostname (case-insensitive, short name or FQDN).

A key that two Hearth devices share links neither. Loopback and link-local addresses, and
`localhost`, never link. When two targets link to one device, its charts read the first by device ID.
The hub takes at most 256 devices from a plugin; the plugin's **Not shown** stat counts the rest.

A device's charts and metric triggers then ask the plugin, which reads that target: one PromQL query
(the three series joined with `or`) for a chart, one instant query for a trigger. The plugin spaces
its requests 150 ms apart, under the hub's 10 host calls a second, and a Prometheus that did not
answer is not asked again for 15 seconds: the charts say it is unreachable meanwhile. A device no
target links to is charted from the built-in metrics.

Reads of targets start only in the first 10 seconds of each minute's discover, so Prometheus servers
that do not answer never hold the plugin up long enough for the hub to restart it. One that did not
answer is read last; one not read in time is **unavailable** until the next discover, and keeps the
targets of its last read. With several that do not answer, the others' targets can take a few
minutes to show after a hub start.

The plugin's page lists its targets; its commands `status`, `targets` and `target` (class `read`)
read them from the page, automations (`plugin_command`) or MCP. Each `http` call is audited as every
plugin's are (one `plugin.host.net` entry per host and hour), each command as `plugin.command.read`.

## When there is nothing to show

Charts never fail the UI. `GET /api/v1/devices/{id}/metrics` always answers 200 with a `source`
(`builtin`, or `plugin` with `plugin`, `plugin_instance`, `plugin_device` and `target`, the
`instance` label) and a `status`:

| status           | meaning                                                              |
|------------------|----------------------------------------------------------------------|
| `ok`             | charts follow                                                        |
| `not_configured` | the hub keeps no metrics, or `?source=plugin` and no target links    |
| `unreachable`    | the plugin or Prometheus did not answer, or answered with an error   |
| `no_data`        | built-in: the device sent no metrics in this range                   |
