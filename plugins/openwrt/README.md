# OpenWrt

Your OpenWrt routers' clients (DHCP leases and Wi-Fi associations) in network discovery, with each
router's system info, uptime, load, memory, interface traffic, and a dnsmasq restart. It talks to
the router through ubus over HTTP: the `/ubus` endpoint LuCI already serves.

Clients now: :entity[clients]

## Set it up

1. On the router, make sure `/ubus` answers: LuCI brings `uhttpd-mod-ubus` and `rpcd`. For the
   Wi-Fi clients and leases, `rpcd-mod-iwinfo` and `rpcd-mod-luci` (LuCI brings them too).
2. Create a login for Hearth that can only read (below), or use `root` on a lab router.
3. On this page's **Settings** tab, fill in the **Router URL** (`https://192.168.1.1`), the
   **Username** and **Password**, and, for the router's own self-signed certificate, its
   **Certificate fingerprint**. Save.
4. Add one connection per router. Each shows under **Devices → From plugins**, and its clients
   under **Network**.

:::tip
Get the fingerprint on the router with
`openssl x509 -in /etc/uhttpd.crt -noout -fingerprint -sha256`. With it, Hearth checks the
router's own certificate and nothing else, so `https://` works without a CA and without turning
checks off. Over `http://` the password crosses your network in the clear.
:::

### A read-only login

On the router, add a login to `/etc/config/rpcd`, its password hash from
`uhttpd -m 'the password'`:

```
config login
	option username 'hearth'
	option password '$1$…'
	list read 'hearth'
	list write 'hearth'
```

and the ACL `/usr/share/rpcd/acl.d/hearth.json`, then `service rpcd restart`:

```json
{ "hearth": {
    "description": "Hearth: read the router, restart dnsmasq",
    "read":  { "ubus": { "system": ["board", "info"], "network.device": ["status"],
                         "luci-rpc": ["getDHCPLeases"], "iwinfo": ["devices", "assoclist"] } },
    "write": { "ubus": { "rc": ["init"] } } } }
```

Leave out the `write` part and the restart is refused by the router itself. What the login may
not read shows under **Not read**; the rest still works.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | The router's system info and how its reads go |
| `clients` | read | Its clients: DHCP leases and Wi-Fi associations |
| `interfaces` | read | Its network interfaces and their traffic |
| `router` | read | One router, as last read |
| `restart_dnsmasq` | dangerous, web UI only | Restarts dnsmasq, the router's DNS and DHCP server |

:command[Read the router now]{name=status}

:::warning
Restarting dnsmasq stops DNS and DHCP for your whole network for a moment. Hearth asks first, and
your policy may hold it for approval.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- login, pinned certificate --> owrt[openwrt.wasm]
  owrt -- ubus JSON-RPC --> router[(Your OpenWrt router)]
  owrt -- clients --> disc[Network discovery]
  owrt -- device and figures --> hub
```

The plugin reaches only the router URL you type in. More:
[OpenWrt](https://github.com/gvart/hearth/blob/main/docs/openwrt.md) in the Hearth docs.
