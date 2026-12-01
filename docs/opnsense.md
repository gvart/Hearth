---
title: OPNsense
description: The official OPNsense plugin reads your firewalls through their REST API, shows their DHCP leases, ARP table, interface traffic, system info and firmware status, feeds their clients to discovery, and restarts Unbound through policy.
---

The official **OPNsense** plugin reads the OPNsense firewalls you already run through their REST
API, with an API key, over https. Nothing is installed on the firewall. It reads each firewall's
system info and firmware status, its DHCP leases (ISC DHCP, Kea and Dnsmasq), its ARP and NDP
tables and its interfaces' traffic counters, and feeds the clients to
[network discovery](discovery.md). The one thing it changes is restarting Unbound, the DNS
resolver, and only when an admin asks, through policy.

> **Not yet tested on a real firewall.** The plugin has been tested against a fake firewall written
> from the sources of OPNsense core (the API controllers, their configd scripts and the ACLs) and of
> its os-isc-dhcp plugin. It has not been run against a real OPNsense yet. It is written for OPNsense
> 25.7 or later: the first release whose privileges match the API paths it uses (with an older
> release, a key with limited privileges may be refused).

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)). OpenWrt routers are covered in
[OpenWrt](openwrt.md); UniFi controllers in [UniFi](unifi.md).

## Give Hearth a user and key of its own

An API key carries the privileges of its user. A key of `root` can do anything on the firewall, so
prefer a user that can read only what Hearth shows. In the web GUI:

1. **System → Access → Users → Add**: a user such as `hearth`, with a long random password (it is never
   used to log in) and **Login shell** none.
2. Under **Effective Privileges**, give it:

   | Privilege                                  | For                                     |
   | ------------------------------------------ | --------------------------------------- |
   | Lobby: Dashboard                           | system info, uptime, load and memory (required) |
   | Reporting: Traffic                         | the interfaces' traffic counters         |
   | Diagnostics: ARP Table                     | the ARP table                           |
   | Diagnostics: NDP Table                     | the NDP table (IPv6 neighbors)          |
   | Services: Dnsmasq DNS/DHCP: Settings       | Dnsmasq's DHCP leases                   |
   | Services: DHCP: Kea(v4)                    | Kea's DHCP leases                       |
   | Services: ISC DHCPv4: Leases               | ISC DHCP's leases (the os-isc-dhcp plugin) |
   | System: Firmware                           | the firmware status (optional)          |
   | Services: Unbound                          | restarting Unbound (optional)           |

   Give the lease privilege of only the DHCP server you run. Leave out **System: Firmware** and
   **Services: Unbound** for a firewall Hearth only reads: both privileges also allow changes (firmware
   updates, Unbound's settings), which Hearth never makes. Without the Unbound privilege,
   **Restart Unbound** is refused by the firewall itself, whatever Hearth's policy says: the key's
   privileges are the ceiling.
3. Save, then under **API keys** press **+**. The browser downloads a file with the `key` and `secret`.

A privilege the key lacks does not make the firewall unavailable: its page counts what it could not
read under **Not read**, and why. Each refused request is also logged by the firewall.

## Turn it on

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **OPNsense** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Fill in its settings, then save:

   | Field                   | What to give                                                                     |
   | ----------------------- | -------------------------------------------------------------------------------- |
   | Firewall URL            | `https://192.168.1.1`, with `:port` if the web GUI is not on 443.                |
   | API key                 | The `key` of the file.                                                           |
   | API secret              | Its `secret`.                                                                    |
   | Certificate fingerprint | For the web GUI's self-signed certificate: its SHA-256, `AA:BB:…`.                |

   The form says **will reach 192.168.1.1:443**: that host and port are the only ones the plugin may
   reach. Saving is `plugin.instance.create`, with the password again.
3. Each firewall is one instance of the plugin: add another from the plugin's page for a second
   firewall.

From the CLI, `hearth plugin install opnsense` turns it on; its settings are set in the UI or with
`POST /api/v1/plugins/opnsense/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

The URL must be https: every request carries the key and secret, so the plugin refuses an `http://`
URL and sends nothing. The hub always verifies the certificate: against the system's roots, or, with
a fingerprint, against that one certificate only (see [Certificate pins](plugins.md#certificate-pins)).
OPNsense's web GUI uses a self-signed certificate unless you gave it another, so pin it: get the
fingerprint from **System → Trust → Certificates** (the web GUI's certificate, **Info**), or from a
shell with `openssl s_client -connect 192.168.1.1:443 </dev/null | openssl x509 -noout -fingerprint -sha256`.
The plugin cannot turn the check off: the hub makes the connection. Changing the fingerprint (the
firewall got a new certificate) trusts another server, so the form asks for the key and secret
again: saved ones are cleared rather than sent to a server they were not typed for.

The key and secret are secret fields: sealed in the hub's store with a key derived from the hub CA
key, never shown again (the form says **Set**, with **Replace**), never logged or audited, and handed
only to the plugin, which sends them only to the firewall as HTTP basic auth.

**Upgrading from the built-in firewalls.** Hubs before the plugin had OPNsense built in
(`/api/v1/opnsense`, **Platforms → OPNsense firewall**). Those firewalls are gone: the upgrade drops
them, with their sealed keys, and the hub logs a warning naming them once. Add each again as an
instance of the plugin, with the same URL, key, secret and fingerprint. The `opnsense.*` policy
actions are gone too: the restart is now the plugin's dangerous command (below).

## What it shows

The plugin reads each firewall once when it starts, then every minute, and when you ask
(**Read the firewall now**, the `status` command):

- **Platforms → OPNsense**: its **Overview** (a firewall's state, clients, firmware, uptime, load,
  memory used and what it could not read, and a table of the firewalls with their version and
  firmware), **Clients** and **Interfaces**.
- **Devices → From plugins**: each firewall as a device of the plugin, with its status, version,
  firmware status (as of the firewall's last update check: Hearth never starts one), uptime, load,
  memory and clients as entities, and **Restart Unbound**.
- **Clients**: one row per MAC, merged from the DHCP leases (IP, hostname, the server, time left on
  the lease), the ARP table (whether the host is there now, its vendor) and the NDP table (its IPv6
  addresses). A host with a static address shows from the ARP table alone. The firewall's own
  interfaces are left out.
- **Interfaces**: each assigned interface, with its bytes received and sent and its errors since boot.

Hearth reads the leases of all three DHCP servers OPNsense has: Dnsmasq (the default of new
installs), Kea, and ISC DHCP (on current releases, the os-isc-dhcp plugin). As long as one of them is
read, a server whose privilege the key lacks or that is not installed is not listed as missing.

Each firewall is linked to the Hearth device it is, if one is enrolled, by its address or hostname
(see [Link keys](plugins.md#link-keys)). A read that fails (a wrong key, a firewall down, a wrong
fingerprint, a part that does not answer) shows the firewall offline and says why.

An answer larger than 1 MiB, a field that is not what OPNsense returns, a redirect, or a firewall
that takes more than 10 seconds is refused, not read. A list is capped: the clients a page and the
discovery answer hold (256 KiB each), 4096 rows of a table.

## Discovery

The clients with an IPv4 address feed network discovery like a Pi-hole does: under **On your network**
their hostnames come from the firewall's leases (the name the client sent), a host in the ARP table
counts as seen, and **OPNsense** is listed among where each host was learned. IPv6 addresses stay on the
plugin's pages. The import runs every discovery interval and is audited as `network.import`; it uses
the last read if it is under 2 minutes old, else reads the firewall again.

## Restart Unbound

**Restart Unbound** restarts the firewall's DNS resolver (`POST /api/unbound/service/restart`). For a
moment no device can resolve names, Unbound's cache is emptied, and a broken configuration keeps it
down, so it is a **dangerous** command, for the web UI only: automations and MCP clients cannot ask
for it. The web UI asks for the admin password again first, then policy decides (`plugin.command.dangerous`); the audit log keeps the decision. To hold it
for approval, set `dangerous: confirm` for `web` in [`policy.yaml`](guardrails.md).

If the firewall does not answer the restart in time, Hearth cannot tell whether it ran: it says so
instead of claiming it failed.

## Policy and audit

| Command            | Class     | Who                  |
| ------------------ | --------- | -------------------- |
| `status`           | read      | web, automation, MCP |
| `clients`          | read      | web, automation, MCP |
| `interfaces`       | read      | web, automation, MCP |
| `firewall`         | read      | web, automation, MCP |
| `restart_unbound`  | dangerous | web                  |

Each is `plugin.command.<class>` in the audit log, target `opnsense/<command>`. Its network calls are
the `plugin.host.call` decisions of its `http` host function, allowed only to the host and port of
its **Firewall URL**, and rolled up into one `plugin.host.net` audit entry per hour; a call to any
other host, or to the firewall with a certificate that is not the one pinned, is denied and audited
at once. Turning it on, its settings and removing it are audited as every plugin's (see
[plugins.md](plugins.md#commands-and-policy)).

The `status` and `firmware` entities of a firewall are states like any other plugin's, so an
automation can react to a firewall going offline:

```yaml
triggers:
  - type: plugin_state
    plugin: opnsense
    device: edge   # the instance's name
    entity: status
    to: offline
```

## In a cluster

Each instance runs on one master, which reads its firewall; the other masters show what it reports.
If that master goes down, another master runs it. The settings and the sealed key and secret
replicate with the cluster's store.
