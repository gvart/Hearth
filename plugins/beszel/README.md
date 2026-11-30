# Beszel

The systems a [Beszel](https://beszel.dev) hub monitors, with their status and CPU, memory and disk
use, each linked to your Hearth device of the same host.

## Set it up

1. In Beszel, create a user for Hearth. A read-only user is enough.
2. On this page's **Settings** tab, fill in the **Beszel URL** (such as `http://beszel.lan:8090`),
   that user's **Email** and **Password**, and save.
3. Each system shows on the **Systems** tab, and on its device's page.

:::tip
The password is sealed on the hub and sent only to Beszel. A read-only Beszel user keeps Hearth
from changing anything there.
:::

## Commands

All of them only read.

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | How the reads of Beszel go |
| `systems` | read | The systems of the last read |
| `system` | read | One system of the last read |

:command[Check the connection]{name=status}

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- email and password --> bz[beszel.wasm]
  bz -- REST API --> server[(Beszel hub)]
  bz -- systems and metrics --> hub
  hub -- links --> dev[Your devices]
```

More: [Beszel](https://github.com/gvart/hearth/blob/main/docs/beszel.md) in the Hearth docs.
