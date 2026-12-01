# Proxmox VE

Your Proxmox VE nodes as devices, with their VMs, LXC containers and storage, and starting,
stopping and rebooting guests. It talks to the server's API with an API token, over https: nothing
is installed on the server.

## Set it up

1. On a Proxmox VE node, make a token with only the privileges Hearth needs (below).
2. On this page's **Settings** tab, fill in the **Server URL** with its port
   (`https://pve.lan:8006`), the **API token** and, for the node's own self-signed certificate, its
   **Certificate fingerprint**. Save.
3. Add one connection per server or cluster. Its nodes show under **Devices → From plugins**, its
   guests on the **Guests** tab.

:::tip
Print the fingerprint on the node whose address you typed:
`openssl x509 -in /etc/pve/local/pve-ssl.pem -noout -fingerprint -sha256` (or `pveproxy-ssl.pem`
if the node serves a certificate of its own). With it, Hearth checks that certificate and nothing
else, so `https://` works without a CA and without turning checks off. It pins that certificate,
not a CA: when the node renews it, Hearth stops reading the server until you pin the new one.
Plain `http://` is refused: the token goes with every request.
:::

### A token with only what it needs

A token of `root@pam` can do anything on the cluster. As root on a node, make a role, a user and a
token for Hearth:

```sh
pveum role add HearthOperator --privs "Sys.Audit VM.Audit Datastore.Audit VM.PowerMgmt"
pveum user add hearth@pve
pveum user token add hearth@pve hub --privsep 1
pveum acl modify / --users hearth@pve --roles HearthOperator
pveum acl modify / --tokens 'hearth@pve!hub' --roles HearthOperator
```

The token is `hearth@pve!hub=<the secret it printed once>`.

| Privilege | For |
| --- | --- |
| Sys.Audit | the nodes' status and usage |
| VM.Audit | the VMs and LXC containers |
| Datastore.Audit | the storage |
| VM.PowerMgmt | start, stop and reboot (leave it out to only read) |

To limit Hearth to some guests, grant the role on a narrower path, such as `/vms/100` or
`/pool/<name>`: guests the token may not audit do not show at all.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | Reads the server now: its nodes and guests |
| `guests` | read | Its VMs and LXC containers |
| `storage` | read | Its storage, as each node sees it |
| `node` | read | One node, as last read |
| `start` | safe, web UI only | Starts a stopped guest |
| `stop` | dangerous, web UI only | Stops a guest at once, like pulling the plug |
| `reboot` | dangerous, web UI only | Shuts a guest down and starts it again |

:command[Read the server now]{name=status}

:::warning
A stop pulls the plug: unsaved data in the guest can be lost. Right before an action, Hearth reads
the guest from the server again: it uses the node the guest is on now, and refuses the action if
that VMID is now another guest. Automations and MCP clients cannot start, stop or reboot guests.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- token, pinned certificate --> pve[proxmox.wasm]
  pve -- GET /cluster/resources over https --> srv[(Your Proxmox VE)]
  pve -- start, stop, reboot --> srv
  pve -- nodes as devices --> hub
```

The plugin reaches only the server URL you type in. More:
[Proxmox VE](https://github.com/gvart/hearth/blob/main/docs/proxmox.md) in the Hearth docs.
