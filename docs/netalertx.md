---
title: NetAlertX
description: The devices your NetAlertX already tracks, merged into the hosts on your network.
---

If you run [NetAlertX](https://netalertx.com), it already keeps a list of every device on your
network, with names you may have given them. The hub can import that list and merge it with what
[network discovery](discovery.md) and [Pi-hole](pihole.md) find. Devices NetAlertX knows then
appear under **On your network**, with a **NetAlertX** source badge, even on VLANs the hub does
not scan. Hearth only reads: it changes nothing in NetAlertX.

![The On your network table with two hosts imported from NetAlertX](images/netalertx-hosts.png)

Import works with or without `--discover-subnet`.

NetAlertX is an **official plugin** that comes with the hub: you turn it on, you do not install
anything. Besides the import, each NetAlertX becomes a device under **Devices → From plugins**,
with how many devices it knows, how many are online and how many are new.

> **Moved from the hub's flags.** Before this release NetAlertX was built into the hub and set up
> with `--netalertx-url`, `HEARTH_NETALERTX_TOKEN` and `--netalertx-token-file`. Those are gone: a
> hub started with the flags fails with an unknown flag, and the `HEARTH_NETALERTX_*` variables are
> ignored. Turn the plugin on and add your NetAlertX once, as below. The hosts already imported
> stay.

## Set it up

1. In NetAlertX's settings, copy the API token (the `API_TOKEN` setting) and note the API port
   (`GRAPHQL_PORT`, 20212 by default).
2. In Hearth, open **Platforms → Connect platform** and pick **NetAlertX** (tier **Official**).
   Turning it on asks for your admin password again.
3. On its **Settings** tab, fill in the **NetAlertX API URL**, such as
   `http://netalertx.lan:20212`, and the **API token**, then save (the admin password again). The
   token is required: NetAlertX refuses API requests without one.

From the CLI: `hearth plugin install netalertx`, then add the instance in the UI or through
`POST /api/v1/plugins/netalertx/instances` (see [plugins.md](plugins.md#instances-and-secrets)).
Run more than one NetAlertX? Add one instance for each: each is its own device and its own import
source.

The API token is a secret field: it is sealed in the cluster's store with a key derived from the
hub CA key, never shown again (the form says **Set**), never logged or audited, and scrubbed from
anything the plugin writes. The plugin reaches only the host and port of the URL you typed, which
the save shows as **will reach**; nothing else.

## What it reads

Each read is one request, `GET /devices`, with the token in an `Authorization: Bearer` header
(never in the URL). See the [NetAlertX API docs](https://docs.netalertx.com/API/) and its
[devices endpoint](https://docs.netalertx.com/API_DEVICES/). From each device it takes:

- the MAC address (`devMac`) and last IP address (`devLastIP`, else `devPrimaryIPv4`);
- the name (`devName`), unless it is one of NetAlertX's placeholders such as `(unknown)` or
  `(name not found)`, so that a placeholder never replaces a name a scan found;
- the vendor (`devVendor`);
- whether NetAlertX saw it in its last scan (`devPresentLastScan`), and whether it marks it new
  (`devIsNew`).

Archived devices are skipped, and so is NetAlertX's `Internet` node, which is not a host. The
hub does not follow redirects, which could carry the token to another host.

**Limits.** The hub takes at most 1 MiB as the answer to one request of a plugin, which holds
about 1,000 of NetAlertX's device rows; a longer list fails the read, and the NetAlertX's device
goes offline with an `error` that names the 1 MiB,
as does one of more than 4096 devices, the most the hub imports from any one source. The hosts
the plugin hands to the import are capped at 240 KiB (about 2,000 hosts with names and vendors).

A device NetAlertX saw in its last scan counts as seen at the time of the import, so it updates a
known host's IP and *Last seen*. Hearth does not use NetAlertX's own timestamps, because their time
zone depends on NetAlertX's version and settings. A device that was absent from NetAlertX's last
scan adds the host and its name, but does not change a known host's IP or *Last seen*.

## Its device

Every minute the plugin reads the list again for its device, one per instance. Its entities are
`status` (`online`, or `offline` when NetAlertX cannot be read, with the reason in `error`),
`devices` (the devices it knows, not archived), `online` and `offline` (present in its last scan
or not) and `new` (those NetAlertX marks new). Its link keys are the address or name of its URL,
so it links to the Hearth device it runs on.

The plugin's page shows the same figures; its one command, `status` (class `read`), reads them
again, from the page, automations (`plugin_command`) or MCP.

An automation can react to them with a `plugin_state` trigger, such as `new` going up (a device
NetAlertX has not seen before) or `status` turning `offline`. Presence of each single host is not
reported as a device: use [new-device alerts](discovery.md#new-device-alerts) and the hosts' *Last
seen* for that.

## How hosts are merged

NetAlertX is one more import source next to Pi-hole and DHCP lease files, and follows the same
rules (see [How hosts are merged](pihole.md#how-hosts-are-merged)):

- Imports run once at start and then every `--discover-interval` (default 5 minutes), for every
  instance of a running discovery-source plugin.
- Hosts are matched by MAC address, so a device NetAlertX, Pi-hole and a scan all know is listed
  once, with every source as a badge. The API lists `netalertx` in the host's `sources`.
- A DHCP lease's name wins over a NetAlertX name, which wins over an mDNS or reverse DNS name.
- An import publishes no events. A host only NetAlertX knows never fires a
  [new-device alert](discovery.md#new-device-alerts); NetAlertX has its own alerts for that.
- A NetAlertX that is down or refuses the token is logged and skipped; the other sources are still
  imported.

## Policy and audit

An import is the hub action `network.import` (class `read`, actor `hub/discovery`), one audit
entry per import with `plugin:netalertx/<instance>` among its targets. A policy that denies the
`read` class stops imports. The plugin's `http` calls are audited as every plugin's are (one
`plugin.host.net` entry per host and hour; a refused one at once), and its `status` command as
`plugin.command.read`.

## In a cluster

The plugin runs on one master, which the cluster places; the import asks it there, and the result
is replicated to the cluster. When that master goes away, another one runs the plugin. Its settings
and token are in the replicated store: set them once.
