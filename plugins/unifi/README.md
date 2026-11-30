# UniFi

Your UniFi site's connected clients in network discovery, with its gateways, switches and access
points, its WAN and internet health, and an access point restart. It reads the UniFi Network
controller you already run, a UniFi OS console (Dream Machine, Cloud Gateway, Cloud Key Gen2+,
UniFi OS Server) or a self-hosted Network application, through its own API. Nothing is installed
on the controller.

Clients now: :entity[clients]

## Set it up

1. Give Hearth an account of its own on the controller (below).
2. On this page's **Settings** tab, fill in the **Controller URL** (`https://192.168.1.1` for a
   console, `https://unifi.lan:8443` self-hosted), pick the **Controller** kind, and give the
   **Site** if it is not `default`.
3. Give an **API key** (a UniFi OS console only), or a **Username** and **Password**. For the
   controller's own self-signed certificate, add its **Certificate fingerprint**. Save.
4. Add one connection per controller or site. Each shows under **Devices → From plugins**, and its
   clients under **Network**.

:::tip
Get the fingerprint from a machine you trust to reach the real controller with
`openssl s_client -connect 192.168.1.1:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256`
(port 8443 for a self-hosted controller). With it, Hearth checks the controller's own certificate
and nothing else, so `https://` works without a CA and without turning checks off. Plain `http://`
is refused: the login would cross your network in the clear.
:::

### An account that can only read

- **An API key** (recent UniFi OS consoles): create one in the Network application, under
  **Integrations** in its settings. Hearth sends it as `X-API-KEY`.
- **A local username and password** (any controller): create a local admin, not a UI.com account,
  as two-factor sign-in cannot be automated. Give it a **View Only** role to read everything.

A view-only account cannot restart an access point: the controller itself refuses it. Give the
account a role that may manage devices only if you want the restart. What the account may not
read (its clients or health) shows under **Not read**; the rest still works.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | The site's figures and how its reads go |
| `network_devices` | read | Its gateways, switches and access points |
| `clients` | read | Its connected clients, wired and Wi-Fi |
| `health` | read | Its WAN, internet, LAN, Wi-Fi and VPN health |
| `controller` | read | One controller, as last read |
| `restart_ap` | dangerous, web UI only | Restarts one access point (`{"mac": "…"}`) |

:command[Read the controller now]{name=status}

:::warning
Restarting an access point drops every Wi-Fi client on it for a minute or two, and leaves its area
without Wi-Fi if it does not come back. Hearth asks first, and your policy may hold it for
approval. Only an access point the last read listed can be restarted, never a gateway or a switch.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- login or API key, pinned certificate --> ufi[unifi.wasm]
  ufi -- Network API /api/s/site --> ctl[(Your UniFi controller)]
  ufi -- clients --> disc[Network discovery]
  ufi -- device and figures --> hub
```

The plugin reaches only the controller URL you type in. Its session cookie and CSRF token stay in
its memory. Answers over 1 MiB (a site with many hundreds of clients) are refused for now. More:
[UniFi](https://github.com/gvart/hearth/blob/main/docs/unifi.md) in the Hearth docs.
