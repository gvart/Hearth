# NetAlertX

The devices your [NetAlertX](https://github.com/jokob-sk/NetAlertX) tracks, with the names you gave
them, in Hearth's network discovery, and how many are online or new.

Online now: :entity[online] of :entity[devices] · new: :entity[new]

## Set it up

1. In NetAlertX's settings, copy the API token (the `API_TOKEN` setting).
2. On this page's **Settings** tab, fill in the **NetAlertX API URL**: its API server, the
   `GRAPHQL_PORT` setting (20212 by default), such as `http://netalertx.lan:20212`.
3. Paste the token and save. Add one connection per NetAlertX.

:::note
The plugin only reads. It changes nothing in NetAlertX, and reaches only the URL you type in.
:::

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | How many devices NetAlertX knows, and how many are online and new |

:command[Check NetAlertX]{name=status}

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- API token --> nax[netalertx.wasm]
  nax -- REST API --> server[(NetAlertX)]
  nax -- hosts and names --> disc[Network discovery]
  nax -- counts --> hub
```

:::tip
Hosts NetAlertX finds on other VLANs show under **On your network** too, merged with what
Hearth's own scan finds.
:::
