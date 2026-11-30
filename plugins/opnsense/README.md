# OPNsense

Your OPNsense firewalls' clients (DHCP leases of Dnsmasq, Kea and ISC DHCP, and the ARP table) in
network discovery, with each firewall's version, firmware status, uptime, load, memory, interface
traffic, IPv6 neighbors, and an Unbound restart. It talks to the firewall's REST API with an API
key, over https: nothing is installed on the firewall.

Clients now: :entity[clients]

## Set it up

1. On the firewall, make a user for Hearth with limited privileges (below) and press **+** under
   its **API keys**: the browser downloads a file with the `key` and `secret`.
2. On this page's **Settings** tab, fill in the **Firewall URL** (`https://192.168.1.1`), the
   **API key** and **API secret** and, for the web GUI's own self-signed certificate, its
   **Certificate fingerprint**. Save.
3. Add one connection per firewall. Each shows under **Devices → From plugins**, and its clients
   under **Network**.

:::tip
Get the fingerprint from **System → Trust → Certificates** (the web GUI's certificate, **Info**),
or with `openssl s_client -connect 192.168.1.1:443 </dev/null | openssl x509 -noout -fingerprint -sha256`.
With it, Hearth checks the firewall's own certificate and nothing else, so `https://` works without
a CA and without turning checks off. Plain `http://` is refused: the key goes with every request.
:::

### A user with limited privileges

A key of `root` can do anything on the firewall. In **System → Access → Users → Add**, make a user
such as `hearth` (a long random password, **Login shell** none) and give it:

| Privilege | For |
| --- | --- |
| Lobby: Dashboard | system info, uptime, load and memory (required) |
| Reporting: Traffic | the interfaces' traffic counters |
| Diagnostics: ARP Table | the ARP table |
| Diagnostics: NDP Table | the NDP table (IPv6 neighbors) |
| Services: Dnsmasq DNS/DHCP: Settings | Dnsmasq's leases |
| Services: DHCP: Kea(v4) | Kea's leases |
| Services: ISC DHCPv4: Leases | ISC DHCP's leases (the os-isc-dhcp plugin) |
| System: Firmware | the firmware status (optional) |
| Services: Unbound | restarting Unbound (optional) |

Give the lease privilege of only the DHCP server you run. Leave out **Services: Unbound** and the
restart is refused by the firewall itself. What the key may not read shows under **Not read**; the
rest still works.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | The firewall's system info, firmware status and how its reads go |
| `clients` | read | Its clients: DHCP leases, ARP and NDP tables |
| `interfaces` | read | Its interfaces and their traffic |
| `firewall` | read | One firewall, as last read |
| `restart_unbound` | dangerous, web UI only | Restarts Unbound, the firewall's DNS resolver |

:command[Read the firewall now]{name=status}

:::warning
Restarting Unbound stops name resolution for your whole network for a moment and empties its
cache. Hearth asks first, and your policy may hold it for approval.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- key, pinned certificate --> opn[opnsense.wasm]
  opn -- REST API over https --> fw[(Your OPNsense firewall)]
  opn -- clients --> disc[Network discovery]
  opn -- device and figures --> hub
```

The plugin reaches only the firewall URL you type in. More:
[OPNsense](https://github.com/gvart/hearth/blob/main/docs/opnsense.md) in the Hearth docs.
