# Pi-hole

Your Pi-hole's hosts and names in network discovery, on every VLAN it serves, its stats, and ad
blocking on or off. Pi-hole v6 only: it reads Pi-hole's REST API (`/api`).

Blocked today: :entity[blocked]

## Set it up

1. In Pi-hole, open **Settings → Web interface / API → Advanced settings** and choose
   **Configure app password**. Copy it: Pi-hole shows it only once.
2. On this page's **Settings** tab, fill in the **Pi-hole URL** (`http://pi.hole`,
   `http://192.168.1.2:8080`) and the **App password**, then save.
3. Add one connection per Pi-hole. Each one shows under **Devices → From plugins**.

:::tip
An app password works even with two-factor authentication on. Leave it empty if your Pi-hole has
none.
:::

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | Blocking, and today's queries |
| `enable_blocking` | safe | Turns ad blocking on |
| `disable_blocking` | dangerous | Turns ad blocking off, for some minutes or until turned on |

:command[Turn blocking on]{name=enable_blocking} :command[Pause blocking for 5 minutes]{name=disable_blocking minutes=5}

:::warning
Turning blocking off is dangerous: every device on your network sees ads and trackers until it is
on again. Hearth asks first, and your policy may hold it for approval.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- app password --> pihole[pihole.wasm]
  pihole -- REST /api --> ph[(Your Pi-hole)]
  pihole -- hosts and leases --> disc[Network discovery]
  pihole -- device and stats --> hub
```

The plugin reaches only the Pi-hole URL you type in. More: [Pi-hole and DHCP leases](https://github.com/gvart/hearth/blob/main/docs/pihole.md).
