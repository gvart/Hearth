---
title: Pi-hole and DHCP leases
description: Names and hosts from your Pi-hole or DHCP server, on every VLAN, and your Pi-hole's blocking.
---

Your Pi-hole or DHCP server already knows the hosts on your network by name, on every VLAN it
serves. The hub can import that list and merge it with what [network discovery](discovery.md)
finds. Hosts on another VLAN, which the ARP sweep cannot reach, then appear under **On your
network** too, and the names you gave hosts in Pi-hole replace the ones mDNS found. The import only
reads: it changes nothing in Pi-hole or in the lease files.

Import works with or without `--discover-subnet`.

## Pi-hole

Pi-hole is an **official plugin** that comes with the hub: you turn it on, you do not install
anything. It supports Pi-hole v6 and reads its REST API (`/api`). Pi-hole v5 (`admin/api.php`) is
not supported: v5 is end of life, and its API cannot list DHCP leases.

Besides the import, each Pi-hole becomes a device under **Devices → From plugins**, with its
blocking state and today's queries, and you can turn its blocking on and off.

> **Moved from the hub's flags.** Before this release Pi-hole was built into the hub and set up with
> `--pihole-url`, `HEARTH_PIHOLE_PASSWORD` and `--pihole-password-file`. Those are gone: a hub
> started with the flags fails with an unknown flag, and the `HEARTH_PIHOLE_*` variables are
> ignored. Turn the plugin on and add your Pi-hole once, as
> below. The hosts already imported stay.

### Set it up

1. In the Pi-hole web interface, open **Settings → Web interface / API → Advanced settings** and
   choose **Configure app password**. Copy the password. Pi-hole shows it only once. An app
   password works even with two-factor authentication on.
2. In Hearth, open **Platforms → Connect platform** and pick **Pi-hole** (tier **Official**). Turning
   it on asks for your admin password again.
3. On its **Settings** tab, fill in the **Pi-hole URL**, such as `http://pi.hole` or
   `http://192.168.1.2:8080`, and the **App password**, then save (the admin password again). Leave
   the app password empty if your Pi-hole has none.

From the CLI: `hearth plugin install pihole`, then add the instance in the UI or through
`POST /api/v1/plugins/pihole/instances` (see [plugins.md](plugins.md#instances-and-secrets)).

Have two Pi-holes, such as a primary and a standby? Add one instance for each: each is its own
device and its own import source.

Use `http://` on your LAN. Pi-hole v6 serves HTTPS with a self-signed certificate that the hub
cannot verify, and Hearth has no option to skip verification. With your own certificate on the
Pi-hole, `https://` works.

The app password is a secret field: it is sealed in the cluster's store with a key derived from
the hub CA key, never shown again (the form says **Set**), never logged or audited, and scrubbed
from anything the plugin writes. The plugin reaches only the host and port of the URL you typed,
which the save shows as **will reach**; nothing else.

### What it reads and does

Every operation logs in, makes its requests and logs out, so the plugin never holds one of
Pi-hole's limited API seats. The password and the session ID are never logged.

- **Hosts**, for each [network import](#how-hosts-are-merged):
  - `GET /api/network/devices`, Pi-hole's network table: every client that sent it DNS queries or
    sat in its ARP cache, with MAC, addresses and the names Pi-hole resolved. Entries Pi-hole has
    not seen for 30 days are skipped. Pi-hole keeps them for a year. At most 1,000 devices are read.
  - `GET /api/dhcp/leases`, its active DHCP leases, if Pi-hole is your DHCP server.
- **Its device**, every minute: `GET /api/stats/summary` and `GET /api/dns/blocking`. The device's
  entities are `status` (`online`, or `offline` when Pi-hole cannot be read, with the reason in
  `error`), `blocking` (`on`, `off`, `failed` or `unknown`), `queries`, `blocked` and
  `percent_blocked` (today), `clients` (active) and `domains` (on its blocklists). Its link keys
  are the address or name of its URL, so it links to the Hearth device it runs on.
- **Commands**, from its page, the device's panel, automations (`plugin_command`) or MCP:

  | Command | Class | What it does |
  | --- | --- | --- |
  | `status` | read | Reads the stats again; its page's figures. Its `data` holds `blocking`, `queries`, `blocked`, `percent_blocked`, `clients`, `domains` and `timer` |
  | `enable_blocking` | safe | Turns blocking on (`POST /api/dns/blocking`) |
  | `disable_blocking` | dangerous | Turns blocking off; `{"minutes": 5}` turns it back on after 5 minutes (up to 1440), none or 0 until turned on |

  A command that reached Pi-hole but got no answer has the outcome **unknown**: Pi-hole may have
  acted. An automation can react to the device's entities with a `plugin_state` trigger, such as
  `blocking` turning `off`, or `status` turning `offline`.

## DHCP lease files

If the hub runs on your DHCP server, or can read its lease file, point it at the file:

```sh
hearth hub --dhcp-leases /var/lib/misc/dnsmasq.leases
hearth hub --dhcp-leases /var/lib/dhcp/dhcpd.leases --dhcp-leases /srv/vlan20/dnsmasq.leases
# or
HEARTH_DHCP_LEASES=/var/lib/misc/dnsmasq.leases hearth hub
```

| Flag | Env | |
| --- | --- | --- |
| `--dhcp-leases` | `HEARTH_DHCP_LEASES` (comma-separated) | A lease file; repeatable |

The hub reads two formats and tells them apart by content:

- **dnsmasq**, which is what OpenWrt, Pi-hole v5 and many routers use (`/var/lib/misc/dnsmasq.leases`,
  `/tmp/dhcp.leases` on OpenWrt). IPv4 leases that have not expired are imported.
- **ISC dhcpd** (`dhcpd.leases`). The last entry for each address wins. Leases that are not
  `binding state active` or that have ended are skipped.

The file must exist when the hub starts. It is read again on every import.

## How hosts are merged

Imports run once at start and then every `--discover-interval` (default 5 minutes). Each import
reads every source (each lease file, and each Pi-hole instance set up) and records the result as
one write. A source that fails, for example a Pi-hole that is down or a wrong password, is logged
and skipped, and the other sources are still imported.

Hosts are matched by MAC address with the hosts discovery found:

- **Names.** A DHCP lease's name wins, because the client sent it or you pinned it on the server.
  Next comes a name from Pi-hole's network table, then the name a scan found through mDNS or
  reverse DNS. A later scan never replaces a name that Pi-hole or a lease gave. If an import finds
  no name, the stored one is kept.
- **New hosts.** A MAC no scan has seen, for example on another VLAN, becomes a network host with
  the lease's IP.
- **IP and last seen.** Pi-hole's network table and ISC leases say when they last saw a host, and
  the hub uses that time. dnsmasq leases and Pi-hole's lease list give only an expiry. A lease that
  has not expired says nothing about whether the device is on right now. So these leases add the
  host and its name, but they do not change a known host's IP or *Last seen*. A host known only from
  such a lease keeps the *Last seen* of its first import.
- **Source.** Each host lists where it was learned: `scan`, `pihole`, `dhcp`, `netalertx` (see [NetAlertX](netalertx.md)), `openwrt` (see [OpenWrt](openwrt.md)), `opnsense` (see [OPNsense](opnsense.md)), `unifi` (see [UniFi](unifi.md)). The **On your
  network** table shows these as badges.

Imports publish no events, and [new-device alerts](discovery.md#new-device-alerts) and the `network`
automation trigger follow scans only:

- A host an import added is still `network.device.new` to the first [scan](discovery.md#events) that
  finds it, and alerts then, under its Pi-hole name.
- A host only an import knows, for example on a VLAN the hub does not scan, never fires the event
  and never alerts.
- An import before the first scan does not end the baseline, so that scan reports nothing as new.
- A host counts as returned when no *scan* found it for an hour or more, even if Pi-hole saw it in
  the meantime.
- **Known** and **Ignore** work on imported hosts too, and an import never changes the mark.

## Policy and audit

An import is the hub action `network.import` (class `read`, actor `hub/discovery`). It is one audit
entry per import, with the sources as target (`plugin:pihole/<instance>`, `dhcp:/path`) and the host
count, the duration and any failed source in its detail. A policy that denies the `read` class
stops imports.

The Pi-hole plugin's own actions are those of every hub plugin (see [plugins.md](plugins.md)):
turning it on is `plugin.registry.install` and adding or changing a Pi-hole `plugin.instance.create`
or `.update` (dangerous, the password again), its commands `plugin.command.read`,
`plugin.command.safe` (`enable_blocking`) and `plugin.command.dangerous` (`disable_blocking`: it
weakens filtering for the whole LAN, so under the default policy an automation or MCP client may not
turn blocking off, while it may turn it back on, and the web UI asks for the admin password again) with target `pihole/<command>` (the instance in the detail), and its http
calls are rolled up into one `plugin.host.net` entry per host and hour.

## In a cluster

One master imports, and the result is replicated to the cluster. Give the lease files to every
master, so that another one takes the import over when that master goes away. A Pi-hole instance
is stored in the cluster, its app password sealed, and runs on one master; the import asks it there,
whichever master imports, and it moves to another master when that one goes away.

## API

`GET /api/v1/network/hosts` gives each host's `sources` and the `hostname_source` its name came
from:

```json
{"hosts": [{"mac": "2c:cf:67:12:34:56", "ip": "192.168.1.171", "hostname": "pi5",
  "vendor": "Raspberry Pi", "device_id": "", "first_seen": "...", "last_seen": "...",
  "sources": ["pihole", "scan"], "hostname_source": "pihole"}]}
```
