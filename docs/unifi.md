---
title: UniFi
description: The official UniFi plugin reads a UniFi Network controller (UniFi OS console or self-hosted), shows its gateways, switches, access points, clients and WAN health, feeds its clients to discovery, and restarts an access point through policy.
---

The official **UniFi** plugin reads the UniFi Network controller you already run: a UniFi OS console
(Dream Machine, Cloud Gateway, Cloud Key Gen2+, UniFi OS Server) or a self-hosted UniFi Network
application. It reads one site's devices (gateways, switches and access points), its clients (wired
and wireless) and its health (WAN, internet, LAN, Wi-Fi, VPN), and feeds the clients to
[network discovery](discovery.md). Nothing is installed on the controller. The one thing it changes
is restarting an access point, and only when an admin asks, through policy.

> **Not yet tested on a real controller.** The plugin has been tested against a fake controller
> written from the behaviour of maintained clients of the UniFi Network API. It has not been run
> against a real console or controller yet.

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)). OpenWrt routers are covered in
[OpenWrt](openwrt.md); OPNsense firewalls in [OPNsense](opnsense.md).

## Give Hearth an account of its own

Hearth signs in one of two ways:

- **An API key** (recent UniFi OS consoles): create one in the Network application, under
  **Integrations** in its settings (where exactly depends on the version). Hearth sends it as
  `X-API-KEY`.
- **A local username and password** (any controller): create a local admin, not a UI.com account, as
  two-factor sign-in cannot be automated. A **View Only** role is enough to read everything;
  restarting an access point needs a role that may manage devices. A role that cannot read something
  does not make the controller unavailable: the plugin lists what it could not read.

A self-hosted controller has no API keys: give it a local login. The account's role is the ceiling:
a view-only account's restart is refused by the controller itself, whatever Hearth's policy says.

## Turn it on

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **UniFi** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Fill in its settings, then save:

   | Field                   | What to give                                                                                   |
   | ----------------------- | ---------------------------------------------------------------------------------------------- |
   | Controller URL          | `https://192.168.1.1` for a console, `https://unifi.lan:8443` for a self-hosted controller.     |
   | Controller              | `unifi_os` (a UniFi OS console) or `classic` (a self-hosted Network application).              |
   | Site                    | The site's short name, as in the address bar: `/network/<name>/` on a console, `/manage/site/<name>/` self-hosted. `default` unless you have several. |
   | API key                 | On a console, an API key: then leave the username and password empty. A self-hosted controller with one is refused: clear it. |
   | Username, Password      | Otherwise, the local account's.                                                                |
   | Certificate fingerprint | For the controller's self-signed certificate: its SHA-256, `AA:BB:…`.                           |

   The form says **will reach 192.168.1.1:443**: that host and port are the only ones the plugin may
   reach. Saving is `plugin.instance.create`, with the password again.
3. Each site is one instance of the plugin: add another from the plugin's page for a second
   controller, or a second site of the same one.

From the CLI, `hearth plugin install unifi` turns it on; its settings are set in the UI or with
`POST /api/v1/plugins/unifi/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

UniFi serves its API over https only, and the plugin refuses an `http://` URL before it sends
anything: the login goes with the requests. The hub always verifies the certificate: against the
system's roots, or, with a fingerprint, against that one certificate only (see
[Certificate pins](plugins.md#certificate-pins)). A controller's certificate is self-signed unless you
replaced it, so pin it. Get the fingerprint with

```
openssl s_client -connect 192.168.1.1:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
```

(port 8443 for a self-hosted controller), from a machine you trust to reach the real controller. The
plugin cannot turn the check off: the hub makes the connection. Changing the fingerprint (the
controller got a new certificate) trusts another server, so the form asks for the API key or password
again: saved ones are cleared rather than sent to a server they were not typed for.

The API key and the password are secret fields: sealed in the hub's store with a key derived from the
hub CA key, never shown again (the form says **Set**, with **Replace**), never logged or audited, and
handed only to the plugin, which sends them only to the controller. The session cookie and CSRF token
of a login stay in the plugin's memory: never stored, logged or shown.

**Upgrading from the built-in controllers.** Hubs before the plugin had UniFi built in
(`/api/v1/unifi`, **Platforms → UniFi controller**). Those controllers are gone: the upgrade drops
them, with their sealed logins, and the hub logs a warning naming them once. Add each again as an
instance of the plugin, with the same URL, kind, site, login and fingerprint. The `unifi.*` policy
actions are gone too: the restart is now the plugin's dangerous command (below).

## What it shows

The plugin reads each controller once when it starts, then every minute, and when you ask
(**Read the controller now**, the `status` command):

- **Platforms → UniFi**: its **Overview** (the site's state, devices, access points, clients, WAN
  address and internet latency, its health by subsystem, and a table of the controllers), **Devices**
  and **Clients**.
- **Devices → From plugins**: each controller as a device of the plugin, with its status, devices,
  access points, devices not connected, clients, WAN status, address, ISP and internet latency as
  entities.
- **Devices**: gateways, then switches, then access points, with their model, address, firmware
  version, state (connected, disconnected, upgrading, …) and clients, and **Restart** beside each
  access point.
- **Clients**: one row per connected client, with its name (the alias set in UniFi, or the hostname it
  sent), IP, vendor, and where it is connected: the access point and SSID with its signal, or the
  switch and port.

All of it comes from the Network application's `/api/s/<site>/` endpoints (`stat/device`,
`stat/sta`, `stat/health`), under `/proxy/network` on a console. With a login, the plugin keeps the
session; when the controller no longer knows it (it restarted, or the session timed out) the plugin
logs in again once. An endpoint the account may not use (403) is listed under **Not read**; the
devices are required.

Each controller is linked to the Hearth device it is, if one is enrolled, by its address or hostname
(see [Link keys](plugins.md#link-keys)). A read that fails (a wrong login, a controller down, a wrong
fingerprint, a part that does not answer) shows the controller offline and says why.

An answer larger than 8 MiB (a site of a few thousand clients; the plugin's manifest raises the
hub's default 1 MiB), a field that is not what the
controller returns, a redirect, or a controller that takes more than 10 seconds is refused, not read.
A list is capped: the clients a page holds (256 KiB), 4096 rows of a table. The discovery answer
holds every client with an address, up to those 4096, in pages for the hub (a site of 2,000 clients
is about 300 KiB of hosts, two pages).

## Discovery

The connected clients with an address feed network discovery like a Pi-hole does: under **On your
network** they are listed with their name and vendor, and **UniFi** among where each host was learned.
They are connected clients, not leases, so each also updates the host's IP and *Last seen* (when the
controller last heard of it). The import runs every discovery interval and is audited as
`network.import`; it uses the last read if it is under 2 minutes old, else reads the controller
again.

## Restart an access point

**Restart** beside an access point restarts it (`cmd/devmgr restart`). Every Wi-Fi client of that
access point drops off for a minute or two, and one that does not come back leaves its area without
Wi-Fi, so it is a **dangerous** command, for the web UI only: automations and MCP clients cannot ask
for it. The web UI asks for the admin password again first, then policy decides (`plugin.command.dangerous`); the audit log keeps the decision with the
access point's MAC. To hold it for approval, set `dangerous: confirm` for `web` in
[`policy.yaml`](guardrails.md). Only an access point the last read listed can be restarted, never a
gateway or a switch.

If the controller does not answer the restart in time, Hearth cannot tell whether it ran: it says so
instead of claiming it failed.

## Policy and audit

| Command           | Class     | Who                  |
| ----------------- | --------- | -------------------- |
| `status`          | read      | web, automation, MCP |
| `network_devices` | read      | web, automation, MCP |
| `clients`         | read      | web, automation, MCP |
| `health`          | read      | web, automation, MCP |
| `controller`      | read      | web, automation, MCP |
| `restart_ap`      | dangerous | web                  |

Each is `plugin.command.<class>` in the audit log, target `unifi/<command>`; a restart's entry, and its
approval when one is asked for, name the access point's MAC. Its network calls are the
`plugin.host.call` decisions of its `http` host function, allowed only to the host and port of its
**Controller URL**, and rolled up into one `plugin.host.net` audit entry per hour; a call to any other
host, or to the controller with a certificate that is not the one pinned, is denied and audited at
once. Turning it on, its settings and removing it are audited as every plugin's (see
[plugins.md](plugins.md#commands-and-policy)).

The `status` and `wan` entities of a controller are states like any other plugin's, so an automation
can react to a controller going offline:

```yaml
triggers:
  - type: plugin_state
    plugin: unifi
    device: home   # the instance's name
    entity: status
    to: offline
```

## In a cluster

Each instance runs on one master, which reads its controller; the other masters show what it
reports. If that master goes down, another master runs it. The settings and the sealed API key or
password replicate with the cluster's store; the session does not, and the master that takes over
logs in again.
