---
title: Proxmox VE
description: The official Proxmox VE plugin reads your servers and clusters through their API with a token, shows their nodes as devices with their VMs, LXC containers and storage, and starts, stops and reboots guests through policy.
---

The official **Proxmox VE** plugin reads the Proxmox VE servers and clusters you already run through
their API, with an API token, over https. Nothing is installed on the server. It reads each server's
nodes, VMs, LXC containers and storage, shows each node as a device, and writes only when an admin
starts, stops or reboots a guest, through policy.

> **Not yet tested on a real server.** The plugin has been tested against a fake server written from
> the official API documentation (the `PVEAPIToken` header, the `{"data": ...}` envelope, the fields of
> `GET /cluster/resources` and the task ID a power action returns). It has not been run against a real
> Proxmox VE server yet.

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)).

## Give Hearth a token of its own

Hearth authenticates with an API token only: it does not take a username and password. A token of
`root@pam` can do anything on the cluster, so give Hearth a role with the four privileges it needs,
and nothing else. As root on a node:

```sh
pveum role add HearthOperator --privs "Sys.Audit VM.Audit Datastore.Audit VM.PowerMgmt"
pveum user add hearth@pve
pveum user token add hearth@pve hub --privsep 1
pveum acl modify / --users hearth@pve --roles HearthOperator
pveum acl modify / --tokens 'hearth@pve!hub' --roles HearthOperator
```

| Privilege         | Path       | Used for                                          |
| ----------------- | ---------- | ------------------------------------------------- |
| `Sys.Audit`       | `/nodes`   | Reading the status and usage of nodes             |
| `VM.Audit`        | `/vms`     | Listing VMs and LXC containers                    |
| `Datastore.Audit` | `/storage` | Listing storage                                   |
| `VM.PowerMgmt`    | `/vms`     | Start, stop and reboot. Leave it out to only read |

`pveum user token add` prints the secret once. The token Hearth needs is `hearth@pve!hub=<secret>`. A
token with privilege separation (`--privsep 1`) holds only what both it and its user were granted,
which is why the role is assigned twice. To limit Hearth to some guests, grant the role on a narrower
path, such as `/vms/100` or a `/pool/<name>`: guests the token may not audit do not show at all.
Without `VM.PowerMgmt`, a start, stop or reboot is refused by the server itself, whatever Hearth's
policy says: the token's privileges are the ceiling.

## Turn it on

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **Proxmox** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Fill in its settings, then save:

   | Field                   | What to give                                                                          |
   | ----------------------- | ------------------------------------------------------------------------------------- |
   | Server URL              | `https://pve.lan:8006`: the address of a node, **with the port** (8006 unless proxied). |
   | API token               | `hearth@pve!hub=<secret>`.                                                            |
   | Certificate fingerprint | For the node's self-signed certificate: its SHA-256, `AA:BB:…`.                        |

   The form says **will reach pve.lan:8006**: that host and port are the only ones the plugin may
   reach. Saving is `plugin.instance.create`, with the password again.
3. Each server or cluster is one instance of the plugin: add another from the plugin's page for a
   second one. One instance reads a whole cluster through the node you name.

From the CLI, `hearth plugin install proxmox` turns it on; its settings are set in the UI or with
`POST /api/v1/plugins/proxmox/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

The URL must be https: every request carries the token, so the plugin refuses an `http://` URL and
sends nothing. It must name its port too: the hub grants, and pins, the host and port as typed, and a
URL with no port means 443, where Proxmox VE does not serve its API. The hub always verifies the
certificate: against the system's roots, or, with a fingerprint, against that one certificate only
(see [Certificate pins](plugins.md#certificate-pins)). Proxmox VE uses a self-signed certificate unless
you gave it another, so pin it. On the node whose address you typed:

```sh
openssl x509 -in /etc/pve/local/pve-ssl.pem -noout -fingerprint -sha256
```

If the node serves a custom certificate, use `/etc/pve/local/pveproxy-ssl.pem` instead. In a cluster,
each node has its own certificate: pin the one whose address you typed. A certificate from a public
CA (such as one issued through ACME) needs no fingerprint. The fingerprint pins that one
certificate, not a CA: when the node's certificate is renewed (`pvecm updatecerts`, a new
`pveproxy-ssl.pem`, an ACME renewal of a pinned certificate), the reads fail closed, with the
server unavailable, until you pin the new fingerprint. Trusting a private CA, such as
`pve-root-ca.pem`, is tracked in [issue 504](https://github.com/gvart/hearth/issues/504). The plugin cannot turn the check off: the
hub makes the connection. Changing the fingerprint trusts another server, so the form asks for the
token again: a saved one is cleared rather than sent to a server it was not typed for.

The token is a secret field: sealed in the hub's store with a key derived from the hub CA key, never
shown again (the form says **Set**, with **Replace**), never logged or audited, and handed only to the
plugin, which sends it only to the server, in the `Authorization: PVEAPIToken=…` header.

**Upgrading from the built-in servers.** Hubs before the plugin had Proxmox VE built in
(`/api/v1/proxmox`, **Platforms → Proxmox server**). Those servers are gone: the upgrade drops them,
with their sealed tokens, and the hub logs a warning naming them once. Add each again as an instance
of the plugin, with the same URL (now with its port), token and fingerprint. A server trusted through
a CA certificate (`/etc/pve/pve-root-ca.pem`) is pinned by its fingerprint instead. The `proxmox.*`
policy actions are gone too: starting, stopping and rebooting are now the plugin's commands (below).

## What it shows

The plugin reads each server once when it starts, then every minute, when you ask (**Read the server
now**, the `status` command), right after an action, and while a page of it is open: a page reads
again when what it shows is more than 15 seconds old. Each read is a single
`GET /cluster/resources`, which still answers when a node of the cluster is down.

- **Platforms → Proxmox**: its **Overview** (the server's state, nodes online, guests running, VMs
  and containers, and a table of its nodes with their CPU, memory, disk and uptime), **Guests** (every
  VM and LXC container with its node, status, CPU, memory and uptime, and **Start**, **Stop** and
  **Reboot**) and **Storage** (every storage as each node sees it, with its type, content and usage).
  Templates are left out, because they cannot run.
- **Devices → From plugins**: each node as a device of the plugin, with its status, CPU, memory, root
  disk, uptime (as text, such as `7d 0h`) and guest counts as entities; its page shows the node and its guests.

Each node is linked to the Hearth device it is, if one is enrolled, by its hostname (see
[Link keys](plugins.md#link-keys)). A read that fails (a wrong token, a server down, a wrong
fingerprint) shows the server unavailable and says why, with its nodes offline; its guests are not
shown while it is unavailable, because what was read earlier may no longer be true.

An answer larger than 8 MiB or with more than 20,000 entries, an answer that is not what Proxmox VE
returns, a redirect, or a server that takes more than 10 seconds is refused, not read. A text field
longer than 255 bytes drops its entry. A table holds what fits in 240 KiB and says how many rows it
left out.

## Starting, stopping and rebooting guests

A running guest has **Stop** and **Reboot**, a stopped guest has **Start**. Each is a command of the
plugin, decided by policy and in the audit log. Stop and reboot open a dialog that asks to confirm
first; a start, which is safe, runs at once unless policy holds it.

| Command  | Class     | Proxmox VE API call                                  | What it does                                              |
| -------- | --------- | ---------------------------------------------------- | --------------------------------------------------------- |
| `start`  | safe      | `POST /nodes/{node}/{qemu,lxc}/{vmid}/status/start`  | Starts the guest                                          |
| `stop`   | dangerous | `POST /nodes/{node}/{qemu,lxc}/{vmid}/status/stop`   | Stops it at once, like pulling the plug. Data can be lost |
| `reboot` | dangerous | `POST /nodes/{node}/{qemu,lxc}/{vmid}/status/reboot` | Shuts it down and starts it again                         |

- **Web UI only.** Automations and MCP clients cannot start, stop or reboot guests, as before the
  plugin: the hub denies them before policy runs, and audits the denial.
- **The password again.** A stop or reboot asks for the admin password again first, unless you
  entered it in the last 5 minutes; without it nothing is sent, and the refusal is audited.
- **Policy decides first.** A denied action never reaches Proxmox VE. With `dangerous: confirm` for
  `web` in [`policy.yaml`](guardrails.md), a stop or reboot waits on the **Approvals** page and is sent
  only once approved.
- **The guest is read again first.** A command names the guest's VMID, and from the table its kind and
  name. Right before sending it, held or not, the plugin reads the guest from the server again and uses
  the node it is on now: a guest that migrated is still acted on, and the result names the node used.
  If that read shows a guest of another kind or name, shows no guest, or fails, the action is refused
  and nothing is sent. A replacement with the same VMID, kind and name looks like the original, so the
  action goes to the replacement.
- **Accepted, not finished.** Proxmox VE runs an action as a task. Hearth reports that the server
  accepted it, with the task's ID, and the guest's status changes on a later read. If the server does
  not answer the request in time, Hearth cannot tell whether it was queued: it says so instead of
  claiming it failed.

Nodes themselves cannot be rebooted or shut down from Hearth.

## Policy and audit

| Command   | Class     | Who                  |
| --------- | --------- | -------------------- |
| `status`  | read      | web, automation, MCP |
| `guests`  | read      | web, automation, MCP |
| `storage` | read      | web, automation, MCP |
| `node`    | read      | web, automation, MCP |
| `start`   | safe      | web                  |
| `stop`    | dangerous | web                  |
| `reboot`  | dangerous | web                  |

Each is `plugin.command.<class>` in the audit log, target `proxmox/<command>`. A start, stop or
reboot records the guest it is for (its VMID, kind and name, the `args` the manifest lists under
`audit`) in the audit entry, and a held stop or reboot shows them on its approval, so the approver
sees which guest it is before it runs; the node it ran on is in the result. Its network calls are the `plugin.host.call` decisions of its `http` host
function, allowed only to the host and port of its **Server URL**, and rolled up into one
`plugin.host.net` audit entry per hour; a call to any other host, or to the server with a certificate
that is not the one pinned, is denied and audited at once. Turning it on, its settings and removing it
are audited as every plugin's (see [plugins.md](plugins.md#commands-and-policy)).

A node's `status` entity is a state like any other plugin's, so an automation can react to a node
going offline:

```yaml
triggers:
  - type: plugin_state
    plugin: proxmox
    device: rack.pve1   # <instance>.<node>
    entity: status
    to: offline
```

## In a cluster

Each instance runs on one master, which reads its server; the other masters show what it reports. If
that master goes down, another master runs it. The settings and the sealed token replicate with the
cluster's store.
