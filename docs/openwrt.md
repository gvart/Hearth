---
title: OpenWrt
description: The official OpenWrt plugin reads your routers through ubus, shows their clients, interface traffic and system info, feeds their clients to discovery, and restarts dnsmasq through policy.
---

The official **OpenWrt** plugin reads the OpenWrt routers you already run through ubus, the API LuCI
itself uses, over the router's web server (`/ubus`). Nothing is installed on the router beyond what
LuCI brings. It reads each router's system info, its interfaces' traffic counters and its clients
(DHCP leases and Wi-Fi associations), and feeds the clients to [network discovery](discovery.md).
The one thing it changes is restarting dnsmasq, and only when an admin asks, through policy.

> **Not yet tested on a real router.** The plugin has been tested against a fake router written from
> the sources of uhttpd, rpcd, procd, netifd and LuCI's rpcd module. It has not been run against a
> real OpenWrt yet.

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)). OPNsense firewalls are covered in
[OPNsense](opnsense.md); UniFi controllers in [UniFi](unifi.md).

## What the router needs

A router with LuCI has everything. Without LuCI, install:

| Package            | For                                               |
| ------------------ | ------------------------------------------------- |
| `uhttpd-mod-ubus`  | `/ubus` on the web server                          |
| `rpcd`             | the session login, and system info                |
| `rpcd-mod-luci`    | the DHCP leases (`luci-rpc getDHCPLeases`)         |
| `rpcd-mod-iwinfo`  | the Wi-Fi clients (`iwinfo assoclist`)            |
| `rpcd-mod-rc`      | restarting dnsmasq (`rc init`)                     |

A missing package does not make the router unavailable: its page counts what it could not read
under **Not read**, and the rest still works.

## Give Hearth a login of its own

`root` works, but it can do anything on the router. Prefer a login that can read only what Hearth
shows. On the router, create the ACL `/usr/share/rpcd/acl.d/hearth.json`:

```json
{
  "hearth": {
    "description": "Hearth: read clients, interfaces and system info; restart dnsmasq",
    "read": {
      "ubus": {
        "system": ["board", "info"],
        "network.device": ["status"],
        "luci-rpc": ["getDHCPLeases"],
        "iwinfo": ["devices", "assoclist"]
      }
    },
    "write": {
      "ubus": { "rc": ["init"] }
    }
  }
}
```

Then the login, in `/etc/config/rpcd`, with a password hash from `uhttpd -m 'the password'`:

```
config login
	option username 'hearth'
	option password '$1$…'   # what uhttpd -m printed
	list read 'hearth'
	list write 'hearth'     # leave this out for a router Hearth only reads
```

and `service rpcd restart`. Without the `write` line, **Restart dnsmasq** is refused by the router
itself, whatever Hearth's policy says: the router's ACL is the ceiling.

## Turn it on

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **OpenWrt** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Fill in its settings, then save:

   | Field                   | What to give                                                                     |
   | ----------------------- | -------------------------------------------------------------------------------- |
   | Router URL              | `https://192.168.1.1` or `http://192.168.1.1`, with `:port` if not the default.  |
   | Username                | The rpcd login, such as `hearth` above.                                          |
   | Password                | Its password.                                                                    |
   | Certificate fingerprint | For https with the router's self-signed certificate: its SHA-256, `AA:BB:…`.     |

   The form says **will reach 192.168.1.1:443**: that host and port are the only ones the plugin may
   reach. Saving is `plugin.instance.create`, with the password again.
3. Each router is one instance of the plugin: add another from the plugin's page for a second
   router.

From the CLI, `hearth plugin install openwrt` turns it on; its settings are set in the UI or with
`POST /api/v1/plugins/openwrt/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

Use https if the router serves it (`luci-ssl` installs it). Over plain http, the password and the
session cross your network in the clear. With https the hub always verifies the certificate: against
the system's roots, or, with a fingerprint, against that one certificate only (see
[Certificate pins](plugins.md#certificate-pins)). Get the fingerprint on the router with
`openssl x509 -in /etc/uhttpd.crt -noout -fingerprint -sha256`. The plugin cannot turn the check
off: the hub makes the connection, and refuses plain http to a pinned address. Changing the
fingerprint (the router got a new certificate) trusts another server, so the form asks for the
password again: a saved one is cleared rather than sent to a server it was not typed for. A router
that redirects http to https asks for the https URL.

The password is a secret field: sealed in the hub's store with a key derived from the hub CA key,
never shown again (the form says **Set**, with **Replace**), never logged or audited, and handed
only to the plugin. The session ID the router gives is kept in the plugin's memory only.

**Upgrading from the built-in routers.** Hubs before the plugin had OpenWrt built in
(`/api/v1/openwrt`, **Platforms → OpenWrt router**). Those routers are gone: the upgrade drops them,
with their sealed logins, and the hub logs a warning naming them once. Add each again as an instance
of the plugin, with the same URL, login and fingerprint. The `openwrt.*` policy actions are gone too:
the restart is now the plugin's dangerous command (below).

## What it shows

The plugin reads each router once when it starts, then every minute, and when you ask
(**Read the router now**, the `status` command):

- **Platforms → OpenWrt**: its **Overview** (a router's state, clients, Wi-Fi clients, uptime, load,
  memory used and what it could not read, and a table of the routers with their model and release),
  **Clients** and **Interfaces**.
- **Devices → From plugins**: each router as a device of the plugin, with its status, model,
  release, uptime, load, memory, clients and Wi-Fi clients as entities, and **Restart dnsmasq**.
- **Clients**: one row per MAC, merged from the DHCP leases (IP, hostname, time left on the lease)
  and the Wi-Fi associations (radio, signal). A client on Wi-Fi without a lease, such as one with a
  static IP, shows without an address.
- **Interfaces**: each network device but loopback, up or down, with its bytes received and sent and
  its errors since boot.

Each router is linked to the Hearth device it is, if one is enrolled, by its address or hostname
(see [Link keys](plugins.md#link-keys)).

The plugin logs in once and keeps the session: rpcd extends it on each call. When the router no
longer knows the session (it restarted, or the session timed out) it logs in again once; a call the
login's ACL does not allow is counted as not read instead of logging in over and over. A read that
fails (a wrong password, a router down, a wrong fingerprint) shows the router offline and says why.

An answer larger than 1 MiB, a field that is not what ubus returns, or a router that takes more than
10 seconds is refused, not read. A list is capped: 16 radios, and the clients a page and the
discovery answer hold (256 KiB each).

## Discovery

The clients with an address feed network discovery like a Pi-hole does: under **On your network**
their hostnames come from the router's leases (the name the client sent), and **OpenWrt** is listed
among where each host was learned. The import runs every discovery interval and is audited as
`network.import`; it uses the last read if it is under 2 minutes old, else reads the router again.

## Restart dnsmasq

**Restart dnsmasq** restarts the router's DNS and DHCP server (`rc init dnsmasq restart`). For a
moment no device can resolve names or renew a lease, and a broken configuration keeps dnsmasq down,
so it is a **dangerous** command, for the web UI only: automations and MCP clients cannot ask for
it. The web UI asks for the admin password again first, then policy decides (`plugin.command.dangerous`); the audit log keeps the decision. To hold it
for approval, set `dangerous: confirm` for `web` in [`policy.yaml`](guardrails.md).

If the router does not answer the restart in time, Hearth cannot tell whether it ran: it says so
instead of claiming it failed.

## Policy and audit

| Command            | Class     | Who                 |
| ------------------ | --------- | ------------------- |
| `status`           | read      | web, automation, MCP |
| `clients`          | read      | web, automation, MCP |
| `interfaces`       | read      | web, automation, MCP |
| `router`           | read      | web, automation, MCP |
| `restart_dnsmasq`  | dangerous | web                 |

Each is `plugin.command.<class>` in the audit log, target `openwrt/<command>`. Its network calls are
the `plugin.host.call` decisions of its `http` host function, allowed only to the host and port of
its **Router URL**, and rolled up into one `plugin.host.net` audit entry per hour; a call to any
other host, or to the router with a certificate that is not the one pinned, is denied and audited
at once. Turning it on, its settings and removing it are audited as every plugin's (see
[plugins.md](plugins.md#commands-and-policy)).

The `status` entity of a router is a state like any other plugin's, so an automation can react to a
router going offline:

```yaml
triggers:
  - type: plugin_state
    plugin: openwrt
    device: gateway   # the instance's name
    entity: status
    to: offline
```

## In a cluster

Each instance runs on one master, which reads its router; the other masters show what it reports.
If that master goes down, another master runs it. The settings and the sealed password replicate
with the cluster's store.
