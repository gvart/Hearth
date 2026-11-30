---
title: Beszel
description: The systems your Beszel hub monitors, with their status and usage, next to your devices.
---

If you monitor your machines with [Beszel](https://beszel.dev), the official **Beszel** plugin reads
the systems it monitors and shows each as a device: its status, CPU, memory and root disk use,
uptime, host and agent version, linked to the Hearth device it is. It pushes the CPU, memory and
disk use of every system that is up to the hub's [metrics store](prometheus.md#built-in-metrics). It
only reads: it changes nothing in Beszel and installs nothing on your systems.

![The Beszel plugin's page: the reads, and a table of the systems with their use](images/beszel-systems.png)

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)).

## Turn it on

1. In Beszel, create a user for Hearth. A user with the **read-only** role is enough. It sees the
   systems shared with it, or every system if Beszel's `SHARE_ALL_SYSTEMS` is on.
2. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **Beszel** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
3. Fill in its settings: the **Beszel URL** (such as `http://beszel.lan:8090`), and the user's
   **Email** and **Password**, then save. The form says **will reach beszel.lan:8090**: that host and
   port are the only ones the plugin may reach. Saving is `plugin.instance.create`, with the password
   again.

Each Beszel hub is one instance of the plugin, with its own settings: add another from the plugin's
page to read a second Beszel hub.

From the CLI, `hearth plugin install beszel` turns it on; its settings are set in the UI or with
`POST /api/v1/plugins/beszel/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

The password is a secret field: sealed in the hub's store with a key derived from the hub CA key,
never shown again (the form says **Set**, with **Replace**), never logged or audited, and handed only
to the plugin.

**Upgrading from the `--beszel-*` flags.** Hubs before the plugin read Beszel with `--beszel-url`,
`--beszel-email` and `HEARTH_BESZEL_PASSWORD` or `--beszel-password-file`. Those flags are gone (a
hub started with one fails with an unknown flag) and the `HEARTH_BESZEL_*` variables are ignored:
remove them, and add the same URL, email and password once as the plugin's settings.

## What it reads

Beszel's API is the [PocketBase](https://pocketbase.io/docs/api-records/) API of its hub (see
[Beszel's REST API guide](https://beszel.dev/guide/rest-api)). The plugin reads once when it starts
and then every minute. Each read:

1. logs in with `POST /api/collections/users/auth-with-password`, and
2. lists the systems with `GET /api/collections/systems/records`, by name, a page of 200 at a time.

From each system it keeps the name, the host Beszel reaches its agent at, the status (`up`, `down`,
`paused`, `pending`), and from its latest stats the CPU, memory and root disk use in percent, the
uptime and the agent version. Neither the password nor the auth token is logged, and neither is in
an error. Redirects are not followed: they could carry the password to another host.

A hub takes at most 256 devices from a plugin, so the plugin keeps the first 256 systems by name
(of all its instances together) and counts the rest of a Beszel hub under **Not shown** on its page.
A system two instances read is one device.

A read that fails (a wrong password, Beszel down) keeps the systems of the last good read and says
why under **Reads** on the plugin's page. Beszel keeps the history and the graphs: open Beszel for
those.

## Where the systems show

- **Platforms → Beszel**: the reads (state, systems, up, down, last read) and a table of the systems,
  each opening its page.
- **Devices → From plugins**: each system as a device of the plugin, with its entities.
- **A system's page** (`#/devices/plugin/beszel/<id>`): its status and use.

Each system is linked to the Hearth device it is, with the plugin's
[link keys](plugins.md#link-keys): its host when that is an IP address a host can be reached at (not
loopback, link-local or unspecified), and its hostname: the host when that is a name, or else its
Beszel name. The hub links it to the one enrolled device with that address or hostname (the short
name and `.local` match too); a key that matches two devices links none. A system is never merged
into a device, and a machine that is not enrolled is not linked to its host on the network.

The samples go to the metrics store as the plugin's own devices
(`plugin/beszel/<id>`, metrics `cpu`, `memory` and `disk`), never as a Hearth device's.

## Automations and runbooks

Each system's `status` entity is a state like any other plugin's, so an automation can react to a
system going down:

```yaml
triggers:
  - type: plugin_state
    plugin: beszel
    device: a1b2c3d4e5f6g7h   # the system's Beszel id: its page's address shows it
    entity: status
    to: down
```

The read command `status` answers how an instance's reads go, `{"state": "ok", "systems": 3,
"up": 2, "down": 1, ...}`, so a runbook step can wait for Beszel to be read with a `plugin_check`
(with more than one instance, name it):

```yaml
check:
  type: plugin_check
  plugin: beszel
  instance: home   # its name, as set up
  command: status
  field: state
  equals: ok
```

## Policy and audit

The plugin declares three commands, all of class `read`: `status`, and `systems` and `system`, the
data of its page and of a system's page. Each view the UI draws is one `plugin.command.read` audit
entry. Its network calls are the
`plugin.host.call` decisions of its `http` host function, allowed only to the host and port of its
**Beszel URL**, and rolled up into one `plugin.host.net` audit entry per hour with their counts and
bytes; a call to any other host is denied and audited at once. Its devices and samples are its own
data and are not audited, as agent facts are not. Turning it on, its settings and removing it are
audited as every plugin's (see [plugins.md](plugins.md#commands-and-policy)).

## In a cluster

Each instance runs on one master, which reads its Beszel hub; the other masters show what it
reports. If that master goes down, another master runs it. The settings and the sealed password
replicate with the cluster's store.
