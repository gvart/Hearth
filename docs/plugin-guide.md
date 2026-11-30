---
title: Build a plugin
description: From an empty directory to a published Hearth plugin, with a README page, in ten minutes.
---

A Hearth plugin is a WebAssembly module plus a manifest, `hearth-plugin.yaml`. The hub runs it in a
sandbox, draws its pages from the manifest, and decides every command it offers through policy.
This page is the short path; [Exec and WASM plugins](plugins.md) is the reference.

## 1. Start from an example

Copy [`plugins/hello`](https://github.com/gvart/hearth/tree/main/plugins/hello) (the smallest
official plugin) or
[`examples/plugins/go-wasm-lamp`](https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-lamp)
(a lamp with a page and buttons). Both use the Go SDK, [`pkg/sdk`](https://github.com/gvart/hearth/tree/main/pkg/sdk)
(Apache-2.0, so your plugin may use any license).

```go
p := &sdk.Plugin{Name: "lamp", Version: "0.1.0", Configure: configure, Discover: discover, Handle: handle}
p.Run(context.Background())
```

`Discover` returns your devices and their entities, `Handle` runs a command, `Configure` takes an
instance's settings.

## 2. The manifest

```yaml
manifest: 2
name: lamp
version: 0.1.0
runtime: wasm
module: lamp.wasm
description: A lamp over HTTP.
kinds: [integration]
instances: many                 # one connection per lamp server
permissions:
  net: [{setting: url}]         # it may reach only the URL an admin types in
  inventory: write
settings:
  type: object
  required: [url]
  properties:
    url:   {type: string, format: url, title: Lamp server}
    token: {type: string, secret: true, title: API token}   # sealed on the hub, never shown again
commands:
  - {name: status,   class: read,      description: Read the lamp}
  - {name: turn_on,  class: safe,      description: Turn it on}
  - {name: shutdown, class: dangerous, description: Power the server off}
ui:
  nav: {label: Lamp, icon: bulb}
  pages:
    - id: lamps
      title: Lamps
      sections:
        - {type: stats, view: status, poll: 30s}
        - {type: table, view: devices, columns: [{field: name, title: Name}], row_actions: [{command: turn_on, label: Turn on}]}
```

- **Commands and classes.** `read` changes nothing; `safe` changes something you can undo;
  `dangerous` is anything else. Policy decides each run at the class you declare (allow, hold for
  approval, or deny) and audits it. Declare honestly: a reviewer reads these first.
- **Settings and secrets.** The settings form is drawn from `settings`. A `secret: true` field is
  sealed at rest and sent only to your plugin.
- **Views.** `ui` pages are drawn by Hearth's own components from your data: no plugin code runs in
  the browser. See [Pages and panels](plugins.md#pages-and-panels).

## 3. A README page

Put a `README.md` next to the manifest, and its images under `docs/`. Hearth shows it on the
plugin's **About** tab: the first tab when the plugin has no pages of its own. It is GitHub-flavoured
Markdown with no HTML, plus Hearth blocks:

````md
:::tip[Before you start]
Create an API token first.
:::                                           (also :::note and :::warning)

Lamps on: :entity[on]{device=kitchen}          a live entity value; device is optional

:command[Turn on]{name=turn_on}                a button for a declared command
:command[Off for 5 min]{name=pause minutes=5}  other attributes are its args

```mermaid
flowchart LR
  hub[Hearth] --> lamp[lamp.wasm] --> srv[(Lamp server)]
```

![Wiring](docs/wiring.png)
````

- A button runs only a command your manifest declares, through the same path as any page button:
  its class is shown, a dangerous one asks first, policy decides and the hub audits. A button for
  anything else is drawn off, with the reason.
- Images load only from your package: PNG, JPEG, GIF or WebP, at most 1 MiB each. A remote image
  is never fetched (no tracking pixels): its alt text and URL show as a link. Links to the web open
  in a new tab, with their domain shown.
- Diagrams: flowchart, sequence, class, state and gantt only. Any other mermaid type shows as code.
- Caps: README at most 256 KiB, at most 16 files in all. Larger docs are refused with the reason.

## 4. Build, pack and test locally

```sh
GOOS=wasip1 GOARCH=wasm go build -o lamp.wasm .
hearth plugin pack lamp.wasm --dir .        # puts README.md and docs/ into the module
sudo -u hearth mkdir -p /var/lib/hearth/hub/plugins.d/lamp
sudo -u hearth cp lamp.wasm hearth-plugin.yaml README.md /var/lib/hearth/hub/plugins.d/lamp/
hearth plugin reload                        # lists the drop-ins
hearth plugin enable lamp                   # shows what it may do, and asks
```

`pack` writes the docs into the module as a custom section, so the module's SHA-256 covers them:
a README cannot change without the hash changing. A drop-in reads `README.md` and `docs/` from its
directory, which its digest covers; change a file and the plugin stops until you enable it again.

## 5. Publish

- **From a GitHub release.** Attach `hearth-plugin.yaml` and the packed module to a release. Anyone
  installs it with `hearth plugin install github.com/you/hearth-lamp@v0.1.0`, as tier Custom.
- **In the community index.** Open a pull request adding `plugins-index/plugins/lamp.yaml` to this
  repository (repo, tag, the module's SHA-256, maintainer). CI checks the release; once merged, the
  plugin shows in **Browse** as Community. See [Community index](plugins.md#community-index).
- **As an official plugin.** Open an issue first; see [Contributing](contributing.md).
