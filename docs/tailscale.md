---
title: Tailscale
description: Put the hub on your tailnet with --tailscale, to open the UI from a phone on cellular and to enroll agents over the tailnet, with no port forwarded.
---

`hearth hub --tailscale` puts the hub on your [Tailscale](https://tailscale.com) tailnet as a node
of its own. It uses [tsnet](https://tailscale.com/kb/1244/tsnet): the node runs inside the hub
process, with a userspace network stack. You don't need `tailscaled` on the host, and nothing
changes on its network: no TUN device, no routes, no DNS settings. Agents never start a node; only
the hub does.

You then get:

- **The UI from anywhere on the tailnet**, for example a phone on cellular, at
  `https://<name>.<tailnet>.ts.net/`. No port is forwarded and nothing is exposed to the internet.
- **Agents on the tailnet** can enroll and connect at `https://<name>.<tailnet>.ts.net:7443`, with
  the hub CA, the same as on the LAN.

The LAN listeners stay as they are. A hub on the tailnet still serves the LAN.

## Start the hub on the tailnet

1. In the Tailscale admin console, create an **auth key** (Settings → Keys → Generate auth key).
   It can be reusable or one-off. The hub's node is not ephemeral, so don't tick "Ephemeral". A
   **tagged** key (say `tag:hearth`) is best: a tagged node's key does not expire, and your ACLs can
   say who reaches the hub. Every node the ACLs let through can reach the hub's UI and agent ports.
   The login and mTLS still apply.
2. For a URL every browser trusts, turn on **MagicDNS** and **HTTPS certificates** (DNS page of the
   admin console). Without them it still works, on the hub CA's port (see below).
3. Start the hub with the key:

```sh
HEARTH_TS_AUTHKEY=tskey-auth-… hearth hub --tailscale
# or keep the key in a file only the hub's user can read
hearth hub --tailscale --tailscale-authkey-file /etc/hearth/ts.key
```

The node logs in once. Its state (the node key) goes in `<data-dir>/tailscale` (mode 0700). Later
starts need no auth key, so you can delete the key or let it expire. A new key is needed only if
you remove that directory, restore the hub from a [backup](backup.md) (backups leave the node state
out), remove the node from the tailnet, or its node key expires. Untagged nodes expire after 180
days by default: use a tagged key, or disable key expiry for the node in the admin console. A node
that needs a login again shows the error in the log and on the Tailscale card. The hub keeps running
on the LAN. Remove `<data-dir>/tailscale` and restart it with a new key.

The log line `tailscale: hub on the tailnet` gives the URL. So does **Settings → General →
Tailscale** in the UI, which shows the node's state, its MagicDNS name, its tailnet addresses, the
UI URL and the agent address. The card is read-only: flags on the hub set all of it.

| Flag | Env | Default | |
| --- | --- | --- | --- |
| `--tailscale` | `HEARTH_TAILSCALE` | off | Put the hub on the tailnet. |
| `--tailscale-hostname` | `HEARTH_TAILSCALE_HOSTNAME` | `hearth` | The node's name, the first part of its MagicDNS name. Lower-case letters, digits and `-`. |
| `--tailscale-authkey-file` | `HEARTH_TS_AUTHKEY_FILE` | | A file holding the auth key, mode 0600. |
| | `HEARTH_TS_AUTHKEY` | | The auth key itself. `--tailscale-authkey-file` wins if both are set. |
| `--cluster-tailscale` | `HEARTH_CLUSTER_TAILSCALE` | off | Cluster over the tailnet: advertise the [cluster](cluster.md) port at the node's tailnet address and listen on it there too. Needs `--tailscale`. See [Clusters across sites](#clusters-across-sites). |

Flags win over the environment, as everywhere in Hearth. If `--tailscale` is on, the hub has never
logged in to the tailnet and there is no key, the hub refuses to start and says which variable or
flag to set. The hub never logs the auth key and never shows it in the UI: Tailscale errors are
shown with the key removed.

## What the hub serves on the tailnet

| Address | What |
| --- | --- |
| `https://<name>.<tailnet>.ts.net/` | Web UI and API, with a Let's Encrypt certificate from Tailscale (needs HTTPS certificates on in the tailnet) |
| `https://<name>.<tailnet>.ts.net:7443/` | Web UI, API and agent services, with a hub CA certificate that names the tailnet name and addresses |
| `http://<name>.<tailnet>.ts.net:7080/` | Plain HTTP: UI, `install.sh`, `/download/` and `/ca.crt` (WireGuard encrypts it on the tailnet) |

| `<tailnet IP>:7444` | The [cluster](cluster.md) port, gossip and replication with mutual TLS, only with `--cluster-tailscale` |

The ports follow `--listen`, `--http-listen` and `--cluster-listen`. Nothing listens on the tailnet
for [MQTT](mqtt.md).

**Without tailnet HTTPS certificates** the hub logs a warning, and the UI's tailnet URL becomes
`https://<name>.<tailnet>.ts.net:7443/`. That address uses the hub CA: trust the CA once on the
phone as described in [HTTPS](https.md#3-trust-it-once-per-device). Turn on HTTPS certificates and
restart the hub to move to port 443. Tailscale gets the 443 certificate from Let's Encrypt. Its
name then appears in the public Certificate Transparency logs, which is true of every Tailscale
HTTPS certificate.

## Agents over the tailnet

Open **Add device** from the UI over the tailnet URL. The install command then names the tailnet:
`curl -fsSL http://<name>.<tailnet>.ts.net:7080/install.sh | sh -s -- …`. A device on the tailnet
runs it, enrolls at `<name>.<tailnet>.ts.net:7443` and keeps that address. The hub CA certificate
on the tailnet port names the MagicDNS name and the tailnet addresses, so the agent's mTLS check
passes as on the LAN. From the LAN, Add device gives the LAN address as before. The tailnet names
always come after the `--host` names, so they never become the preferred address.

The device needs Tailscale itself (`tailscaled` or the app), because the agent dials an ordinary
TCP address. Agents never run tsnet, so the agent's memory stays as it was.

## Clusters

Each hub of a [cluster](cluster.md) with `--tailscale` runs one tailnet node of its own, for as
long as it runs: a master serves the UI and agents on it, and every member dials other members'
tailnet addresses through it. Give each one its own `--tailscale-hostname` (`hearth-1`,
`hearth-2`, …). If two use the same name, Tailscale renames the second (`hearth-1`), and the UI
shows the name it got.

### Agent failover over the tailnet

A master on the tailnet records its agent address there, `https://<name>.<tailnet>.ts.net:7443`,
next to its LAN one. The list of masters an agent gets (when it enrolls, on every connect, and pushed
while it streams) has every master's LAN address first, then their tailnet addresses, in the same
order. The agent tries them in turn, so it uses the tailnet only when no master answers on the LAN:
a laptop that leaves home, or a Pi at a site whose LAN master went down, reaches a master over the
tailnet with no setting. This works for a single hub with `--tailscale` too. Agents of older
versions get the same list and do the same.

- **The device needs Tailscale with MagicDNS**, as for enrolling over the tailnet: the agent dials
  the MagicDNS name over the OS's network. A device without Tailscale fails the tailnet addresses at
  the name lookup and goes on to its backoff as before.
- **The tailnet is only a transport.** The agent checks a tailnet address exactly as a LAN one: the
  hub CA it trusts must have signed the master's certificate, and the master checks the agent's
  certificate. A node at a master's tailnet name with any other certificate is refused.
- **An agent off the LAN waits for each LAN address first.** An address that no longer answers can
  take up to the dial timeout (10 s) before the agent tries the next one.
- **An agent keeps the master it streams to.** One that failed over to a tailnet address tries that
  address first when it reconnects, as it does with a LAN one, so it stays on the tailnet while it
  answers.
- A hub restarted without `--tailscale`, or whose tailnet listeners fail, takes its tailnet
  address back from the list.

### Clusters across sites

Without a tailnet, members gossip and replicate on port 7444 over the LAN, or whatever
`--cluster-advertise` names. With `--cluster-tailscale` a hub advertises its cluster port at its
node's tailnet IPv4 address (`100.x.y.z:7444`) and listens on it on the tailnet as well as on the
LAN. Hubs at two sites then cluster with no port forwarded:

```sh
# site A: the first hub
HEARTH_TS_AUTHKEY=tskey-auth-… hearth hub --tailscale --tailscale-hostname hearth-a --cluster-tailscale
hearth cluster token create            # on hub A's host

# site B: a new hub joins through A's tailnet name
HEARTH_TS_AUTHKEY=tskey-auth-… HEARTH_JOIN_TOKEN=hearthj1.… hearth hub --tailscale \
  --tailscale-hostname hearth-b --cluster-tailscale --join https://hearth-a.<tailnet>.ts.net:7443
```

The join goes over the tailnet to A's port 7443, through B's own node. The join token pins the hub
CA, so B checks A's certificate as on the LAN. B then finds the other members at the tailnet
addresses they advertise.

**The tailnet is only a transport.** What a member accepts on the tailnet's cluster port is what it
accepts on the LAN's: the same mutual TLS with hub node certificates of the hub CA, the same
revocation checks, and the same CA key proof before a member takes global rows from a peer. A
device certificate, a certificate of another CA or a connection with no certificate is refused,
whoever it comes from on the tailnet. Tailnet ACLs and node identities are never used to decide
anything. A [hub CA rotation](cluster.md#rotating-the-hub-ca) works as on the LAN, because the
certificates are checked at every handshake.

- **One address per member.** A member advertises one cluster address. In a cluster that spans sites,
  start every member with `--cluster-tailscale`, so each reaches every other one. A member without it
  advertises its LAN address, which members at other sites cannot reach. Members on one LAN may stay
  on the LAN.
- **A first start waits for the tailnet.** A hub with `--cluster-tailscale` has no cluster address
  until its node has one, so its first start waits for the node to come up. It keeps the address in
  `<data-dir>/tailscale/cluster-address`, so later starts advertise it at once and take the
  tailnet's connections once the node is up. Until then the other members cannot reach it at that
  address, so it is out of the cluster; its UI on the LAN still serves.
- **`--cluster-advertise` still wins.** With it, the hub advertises that address and listens on the
  tailnet too.
- A host that runs Tailscale itself (`tailscaled`) reaches tailnet addresses without `--tailscale`,
  so a member there can reach members that use `--cluster-tailscale` (and with `--cluster-advertise`
  set to its host's tailnet address, be reached).

**Settings → General → Tailscale** shows the cluster address the hub advertises on the tailnet.

## Privacy

The tailnet node sends Tailscale no logs: the hub turns off tsnet's log upload. Release builds also
leave out Tailscale's log uploader and features the hub doesn't use (SSH, Taildrop, exit nodes and
others) with Tailscale's `ts_omit_*` build tags. Like any Tailscale node, the hub talks to
Tailscale's coordination server and DERP relays to join the tailnet.

## Builds

The release archives and the container image include Tailscale. A `go build` without the
`tailscale` build tag leaves it out and keeps the binary about 15 MB smaller. In such a build,
`--tailscale` fails with `this build has no Tailscale; use the full release build`. `task build`
builds with it, like the release.
