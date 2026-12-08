---
title: Exec and WASM plugins
description: Write a Hearth integration in any language, as a program, or a sandboxed WebAssembly module, that speaks JSON lines over stdin and stdout.
---

An exec plugin is a program, in any language, that the hub runs as a child process and talks to in
JSON lines over its stdin and stdout. It reports devices and their entities (sensors, switches),
pushes their state, and offers commands. Every command goes through Hearth's policy, with the class
its manifest declares, and lands in the audit log.

A [WASM plugin](#wasm-plugins) speaks the same protocol, but the hub runs it as a WebAssembly
module in a sandbox: no files, no network, no environment, capped memory, and only the host
functions its manifest grants, each one decided and audited by policy.

Plugins are off unless you turn them on: the hub runs a plugin only once you
[enable a drop-in](#run-a-plugin) of its data dir, or install one from a
[plugin index or a GitHub release](#hub-plugins-tiers-and-sources). A plugin can also run on a
device, through its agent, within the device's capability ceiling: see
[Plugins on devices](#plugins-on-devices).

New to plugins? [Build a plugin](plugin-guide.md) is the short path, from an example to a
published plugin with a README page.

Four examples live in the repository:

- [`examples/plugins/go-lamp`](https://github.com/gvart/hearth/tree/main/examples/plugins/go-lamp):
  a virtual lamp in Go, with `turn_on` and `turn_off` commands.
- [`examples/plugins/python-load`](https://github.com/gvart/hearth/tree/main/examples/plugins/python-load):
  the hub host's load average in Python, pushed every few seconds, with a `refresh` command.
- [`examples/plugins/go-wasm-lamp`](https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-lamp):
  a lamp written with the [Go SDK](#the-go-sdk), built as a WASM plugin (or as an exec plugin),
  that can drive a real relay over HTTP.
- [`examples/plugins/go-wasm-stream`](https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-stream):
  a plugin of [protocol 2](#protocol-version-2) whose instances each hold a TCP stream to the server
  their settings name.
- [`examples/plugins/rust-lamp`](https://github.com/gvart/hearth/tree/main/examples/plugins/rust-lamp):
  a virtual lamp in Rust, built for `wasm32-wasip1`.

## Run a plugin

A plugin of your own is a **drop-in**: a directory of `<data-dir>/plugins.d/` (by default
`/var/lib/hearth/hub/plugins.d/`) named after the plugin, holding its manifest as
`hearth-plugin.yaml` and its files. The hub runs it once you enable it, on a hub host, as the hub's
user:

```sh
sudo -u hearth mkdir -p /var/lib/hearth/hub/plugins.d/go-lamp
cd examples/plugins/go-lamp && go build -o lamp . && chmod g-w lamp
sudo -u hearth cp lamp /var/lib/hearth/hub/plugins.d/go-lamp/
sudo -u hearth cp plugin.yaml /var/lib/hearth/hub/plugins.d/go-lamp/hearth-plugin.yaml
hearth plugin reload                  # lists the drop-ins, and what the hub does with each
hearth plugin enable go-lamp          # shows what it may do and asks first; --yes to skip
```

Enabling it is the dangerous policy action `plugin.registry.install`, audited with a digest of every
file of its directory (and of its program, if that lives elsewhere). A drop-in is tier
[custom](#tiers). The hub checks every drop-in every two seconds: once any of its files changes, or
one becomes writable by others, it stops the plugin and says **changed on disk** until you enable
it again (`plugin.registry.update`). A symlink in the directory, or more than 1000 files or 512 MiB,
is refused. A drop-in's manifest may set `env`, kept on that hub only.

Only the hub whose data dir holds a drop-in runs it. A command runs on the hub that receives it.
`hearth plugin remove go-lamp` stops it; its files stay.

## The manifest

The manifest is a YAML file next to the plugin. You write it, or review the one the plugin's author
ships: it says what the hub runs and what the plugin may do. Nothing the plugin prints can change it.

```yaml
protocol: 1            # the protocol version the plugin speaks
name: go-lamp          # letters, digits, '.', '_' and '-'; up to 64
version: 0.1.0         # shown and audited
command: ./lamp        # relative to this file, absolute, or a bare name looked up in the hub's PATH
args: []               # passed as is: no shell ever runs
env:                   # the plugin's environment, on top of PATH and HEARTH_PLUGIN
  LAMP_ADDR: 192.168.1.40
capabilities: [discover, state, command]
commands:
  - name: turn_on
    class: safe        # read, safe or dangerous
    description: Turn the lamp on
```

| Field | |
| --- | --- |
| `capabilities` | What the plugin may do. `discover`: report devices. `state`: push entity states. `command`: run the commands below. A message the manifest's capabilities do not allow is a protocol violation. |
| `commands` | The only commands the hub sends the plugin, each with its [policy class](guardrails.md). Commands need the `command` capability. |
| `sha256` | Optional: the program's SHA-256, in lower-case hex. The hub refuses to start any other, checked before every start and restart. `sha256sum lamp` prints it. |
| `runtime` | `exec` (the default) or `wasm`: see [WASM plugins](#wasm-plugins). |

### Who may change a plugin

Whoever can change a plugin's manifest, its program, or a script its `args` name (such as
`plugin.py`) runs code as the hub's user. So on Linux and macOS the hub refuses each of them, and
every directory above them, unless it is owned by the hub's user or root and no one else can write
it. A root-owned sticky directory, such as `/tmp`, is allowed. The hub checks the manifest when it
starts, and the program and scripts again before every start and restart. The error names the fix,
such as `run chmod go-w /opt/plugins/lamp/lamp`.

- `go build` under umask 002 (the default for users with a group of their own, as on Ubuntu)
  writes a group-writable binary: `chmod g-w lamp` after building.
- Homebrew's Python lives in a group-writable Cellar and is refused. Name a trusted interpreter
  by its absolute path, such as `command: /usr/bin/python3`.
- The program's real path (after symlinks) and its SHA-256 go into every `plugin.start` audit
  entry, so the log shows exactly what ran.

`env` is for settings such as an API token. A manifest that sets `env` must be readable by its
owner only: `chmod 600 plugin.yaml`. The hub refuses one that group or others can read. 0600 is the
right mode for every manifest.

## Isolation

- The plugin runs as a child process of the hub, as the hub's user, in the manifest's directory.
  The hub starts it directly, without a shell.
- Its environment is clean: `PATH=/usr/local/bin:/usr/bin:/bin`, `HEARTH_PLUGIN` (the plugin's
  name) and the manifest's `env`. Nothing of the hub's own environment reaches it.
- Every start, and every restart, is the audited hub action `plugin.start` (class `dangerous`,
  actor `hub/plugins`), its detail with the plugin's tier, source and repo id. Enabling or
  installing the plugin is the grant. If the audit log cannot take the entry, the plugin does not
  start.
- A plugin that crashes, hangs (does not answer a ping or a discover in time), prints a line that is
  not JSON, prints a line longer than 1 MiB, prints more than 200 lines a second, or breaks the
  protocol in any other way is killed and started again, with a backoff that doubles from 1 second
  up to 5 minutes. It starts over from 1 second once the plugin has run for a minute. The hub and
  its other plugins carry on.
- The hub keeps the last 20 lines the plugin printed on stderr, each cut to 512 bytes, and returns
  them to signed-in admins with its status (`GET /api/v1/plugins`). It never writes the plugin's
  output to its own log. Do not print secrets to stderr.
- The hub stops a plugin by killing it. On Linux and macOS the plugin runs in a process group of its
  own and the hub kills the whole group, so a wrapper (`sh`, `npx`, `uv run`) leaves nothing behind.
  On Linux the kernel also kills the plugin should the hub die without stopping it.
- At most 32 commands are in flight per plugin. More get 503 at once; the plugin is not touched.

## Commands and policy

A command runs through policy as `plugin.command.read`, `plugin.command.safe` or
`plugin.command.dangerous`, after the class its manifest declares. The audit entry's target is
`<plugin>/<command>`. Its detail holds the plugin, its version, the command and the device. The
command's arguments may hold secrets, so they stay out, except those its manifest lists under
`audit` (manifest v2): those go in the detail as `args`, so the audit log and a held approval (the
**Approvals** page, the approval link and its notification) name what the command is for, such as
the guest a stop is for, before it runs. So does the decision an automation's `plugin_command` or
a runbook's `plugin_check` takes on the command, such as the node a Talos `node_check` is for. An audited argument must be one the command declares, a
string, number or integer, and not `secret: true`, `writeOnly: true`, `format: password` or named
like a credential (`password`, `token`, `key`, `secret`...): a manifest that lists another is
refused at install. An audited string is clipped to 128 bytes; a value that is not a string or a
number is left out; a number is audited as written. The hub decodes a command's arguments (an
automation's or a runbook's too) once and sends the plugin that same
object, its keys sorted, so the plugin runs what was audited and approved. Arguments with the same
key twice, or two keys equal ignoring case at any depth (a plugin decoding into a struct takes the
last of them), or a key that is an audited argument's name in another case, are denied and
audited.

| Action | Class | Actors |
| --- | --- | --- |
| `plugin.start` | dangerous | `hub` (fixed: enabling or installing the plugin is the grant) |
| `plugin.command.read` | read | `web`, `automation`, `mcp` |
| `plugin.command.safe` | safe | `web`, `automation`, `mcp` |
| `plugin.command.dangerous` | dangerous | `web`, `automation`, `mcp` |

A command the manifest does not declare is denied, and audited as a denied
`plugin.command.dangerous`. The plugin never sees it. An installed plugin's commands keep the
class of its installed manifest while it starts, as after a hub restart: a command sent before it
runs is decided at that class and fails as not started yet (503 in the API), and is not sent. With no `policy.yaml`, a signed-in admin may
run commands of every class, as they may stop a Proxmox guest, but a dangerous one from the web UI
asks for the admin password again first (see [Dangerous plugin commands ask for the password
again](guardrails.md#dangerous-plugin-commands-ask-for-the-password-again)). To hold the dangerous ones for
approval, or deny them, set the class's mode for `web` in [`policy.yaml`](guardrails.md):

```yaml
actors:
  web:
    dangerous: confirm
```

Every caller gets the class from the manifest; none can choose it:

- **Web UI.** The Devices page lists each plugin's devices and entities under *From plugins*, with
  a button for each command the plugin declares. A command policy would hold says so before it
  runs, and the dialog waits for the approval; one policy denies is shown disabled. A dangerous
  command, from any button (a plugin's page, its README, a device panel or the command dialog),
  asks for the admin password again before it is sent.
- **Automations and runbooks.** The `plugin_command` action, actor `automation/<id>` (see
  [automations.md](automations.md#plugin-commands)). A dangerous command needs the automation's
  grant, as `exec` does. The `plugin_state` trigger and the runbook check `plugin_check` read a
  plugin (below).
- **MCP.** The `list_plugins`, `plugin_command` (with `instance` and `dry_run`), `plugin_check` and
  `plugin_state` tools, actor `mcp/<token>`, capped by the token's scope (see [mcp.md](mcp.md)). A
  dangerous command is held for approval unless `policy.yaml` says otherwise, and approving it takes
  the admin password.

**How long a command may take.** The hub waits 30 seconds for a command's answer. A command that
waits on something slow, such as a Kubernetes drain waiting for its pods, may declare its own
`timeout` in the manifest: a Go duration from `1s` to `15m`, such as `timeout: 11m`. The hub waits
that long for that command only, whoever runs it (the web UI, MCP, an automation or a runbook, and
the master that forwards it to the one running the instance). The install review shows it (**runs
up to 11 min**). It is decided and audited as any command. A caller that gives up (an automation
stopped, a request cancelled) still ends the hub's wait, and the hub sends the plugin `cancel` for
it (see [Protocol, version 2](#protocol-version-2)). A WASM plugin that has not answered by then is
stopped, as at 30 seconds. While one command runs, the plugin's pings, its other commands and its
pages go on: with protocol 2 each command runs on its own goroutine. A long `timeout` is also how
long such a command may run, or spin in its sandbox, before the hub gives up on it, so an update
that raises one shows it in the review as a change (**Longer timeout**), as it shows new hosts.

### Read a plugin from automations and runbooks

The `plugin_state` trigger fires when an entity of a plugin's device changes state. It reads the
state every `every` (default 10s, at least 1s); the first state it reads fires nothing, and an entity
the plugin stops reporting changes nothing. With `to`, it fires only on a change to that JSON value.
It reads what the plugin reports, wherever in the cluster its instance runs.

```yaml
triggers:
  - type: plugin_state
    plugin: go-wasm-lamp
    device: lamp
    entity: "on"
    to: true          # optional: fire only on a change to true
```

Its data: `{{ .Plugin }}`, `{{ .Device }}`, `{{ .Entity }}`, `{{ .State }}` and `{{ .Previous }}`
(JSON text).

A runbook step's `check` of type `plugin_check` runs a **read** command the plugin declares, as
`plugin.command.read` with the runbook's actor, and passes when the command's outcome is `done`. With
`field`, a dot path into the command's JSON `data`, it passes only when that field equals `equals`
(default `true`). An outcome `unknown` or `partial`, a missing field or another value fail it, and it
is polled again until the step's timeout. A command of another class is refused: a check only reads.

```yaml
check:
  type: plugin_check
  plugin: proxmox
  instance: pve1
  command: guest_status
  args: {vmid: 101}
  field: status.running
  equals: true
```

The MCP tool `plugin_check` runs a read command the same way and answers its `outcome` and `data`;
`plugin_state` answers the last state of a plugin's entities, each with the Hearth device its plugin
device is linked to (`linked_device`), audited as `device.read` of `plugins/<name>`.

### Link keys

A plugin device may say which Hearth device it is: `links`, with any of `mac`, `ip`, `hostname`,
`serial` and `k8s_node`. The hub matches them, in that order, against its devices (a MAC or IP of a
network interface, the `serial` label, the hostname) and sets `linked_device` to the one device that
matches; a key that matches two devices links none. A plugin cannot set `linked_device` itself, and a
link key holding a secret of its instances is dropped.

The keys are the plugin's word: one that knows a Hearth device's MAC can link its own device to it.
`linked_device` is for display, and for one read: the device's metrics (below, the `metrics-source`
kind) come from the plugin whose device links to it. No policy decision, ceiling, automation or command goes by it,
and a command on a plugin device always goes to the plugin, never to the Hearth device it is
linked to.

```json
{"id": "vm101", "name": "web", "links": {"mac": "bc:24:11:0a:0b:0c", "hostname": "web"}, "entities": []}
```

In the SDK: `sdk.Device{ID: "vm101", Links: map[string]string{"mac": "bc:24:11:0a:0b:0c"}}`.

## API

| | |
| --- | --- |
| `GET /api/v1/plugins` | Every plugin's status: state (`starting`, `running`, `restarting`, `stopped`, or `elsewhere` for a protocol 2 plugin no instance of which runs on this master), the last error, restarts, its commands, devices (with `links`, `linked_device` and, for a plugin with instances, the `instance` each belongs to) and entities with their last state, `instances` (each with the `master` it runs on, `here`, and its `health`: `status` `ok` or `error`, the `error`, and the `command` and time `at` of the last read of that instance that was answered, absent until one was), and the tail of its stderr. In a cluster, a plugin that runs elsewhere is listed with the state and devices its master reports. `decisions` says, by class, what policy decides now for the caller's commands: `allow`, `confirm` or `deny`. Each command is decided again when it runs. |
| `POST /api/v1/plugins/{name}/commands` | Runs a command: `{"command": "turn_on", "device": "lamp", "instance": "pve1", "args": {}}`. Answers `{"output": "..."}`, 403 when policy denies it (`reauth_required` for a dangerous command when the session has not entered the admin password again in the last 5 minutes), 503 when the plugin is not running or already runs 32 commands, 502 when the plugin reports it failed, or `outcome_unknown` when it was forwarded to another master and the answer was lost. |

Both need the admin session. Plugins installed from a [plugin index](#hub-plugins-tiers-and-sources) are listed
and run commands here too.

## Protocol, version 1

Every line on the plugin's stdin and stdout is one JSON object with a `type`. Write each message on
one line and flush stdout after it. Ignore message types and fields you do not know: newer hubs may
send more.

### Hello

The hub speaks first. The plugin answers with its protocol version, the name in its manifest
(which the hub passes in `HEARTH_PLUGIN`) and its version, within 10 seconds. Until it does, the
hub sends nothing else.

```json
{"type":"hello","protocol":1}
{"type":"hello","protocol":1,"name":"go-lamp","version":"0.1.0"}
```

### Ping

Every 30 seconds. Answer within 10 seconds, with the same `id`, or the hub restarts the plugin.
While a command is in flight the hub sends no ping and no discover, and a ping or discover that the
plugin does not answer in time is forgiven: a plugin may handle one message at a time, and the
command has its own timeout.

```json
{"type":"ping","id":"7"}
{"type":"pong","id":"7"}
```

### Discover

With the `discover` capability: once the plugin said hello, and every minute after. Answer with
every device, with the same `id`, within 30 seconds. The list replaces the one before. A plugin may
also send `devices` on its own, without an `id`, whenever its devices change.

```json
{"type":"discover","id":"8"}
{"type":"devices","id":"8","devices":[{"id":"lamp","name":"Desk lamp","kind":"light","entities":[{"id":"on","name":"On","kind":"switch","state":false}]}]}
```

| Field | |
| --- | --- |
| `id` | Device and entity ids: letters, digits, `.`, `_` and `-`; up to 64. Unique within the plugin, and within the device. |
| `name`, `kind`, `unit` | Free text, up to 128 bytes. `unit` is an entity's, such as `W` or `°C`. |
| `state` | An entity's state: any JSON value, up to 4 KiB. |

Up to 256 devices of up to 64 entities each.

### State

With the `state` capability, whenever an entity's state changes. A state of a device or entity the
plugin has not reported is dropped.

```json
{"type":"state","device":"lamp","entity":"on","state":true}
```

### Command

With the `command` capability, only for the commands the manifest declares, and only once policy
allowed them. `device` and `args` (a JSON object) are there when the caller gave them. Answer with
the same `id` within 30 seconds, or the command's own [timeout](#commands-and-policy): `ok` and an `output` of up to 64 KiB, or an `error`.

```json
{"type":"command","id":"9","command":"turn_on","device":"lamp","args":{}}
{"type":"result","id":"9","ok":true,"output":"lamp is on"}
{"type":"result","id":"9","ok":false,"error":"the lamp does not answer"}
```

A plugin may handle commands one at a time or several at once: replies are matched by `id`.

## WASM plugins

A WASM plugin is a WebAssembly module for WASI preview 1 (`wasm32-wasip1`) that speaks the
protocol above on its stdin and stdout. The hub runs it in-process with
[wazero](https://wazero.io), a pure Go runtime: nothing to install, and nothing of it is set up
until a WASM plugin first starts. Everything said above of exec plugins holds (the manifest,
drop-ins, policy, restarts with backoff, the stderr tail, the API), except as below.

```sh
cd examples/plugins/go-wasm-lamp && GOOS=wasip1 GOARCH=wasm go build -o lamp.wasm .
# copy lamp.wasm and hearth-plugin.yaml (manifest 2, with its pages) to <data-dir>/plugins.d/go-wasm-lamp/;
# plugin.yaml, renamed hearth-plugin.yaml, runs it as protocol 1, shown below
hearth plugin enable go-wasm-lamp
```

```yaml
protocol: 1
name: go-wasm-lamp
version: 0.1.0
runtime: wasm
command: ./lamp.wasm     # the module: a path relative to this file, or absolute
sha256: 5f2c…            # optional: pins the module
memory: 32               # MiB, default 64, at most 1024
args: ["http://192.168.1.40/relay/0"]
host:                    # the host functions it may call; none if left out
  http:
    allow: ["192.168.1.40:80"]
capabilities: [discover, state, command]
commands:
  - name: turn_on
    class: safe
```

### The sandbox

- **No files, no network, no environment.** The module sees no directory at all, opens no socket,
  and its environment is `HEARTH_PLUGIN` alone; a manifest that sets `env` is refused. It gets its
  `args`, the clock (timers need it) and random numbers.
- **Memory** is capped by `memory`. A module that needs more dies, and is started again.
- **Time.** A module runs one thing at a time. One that does not answer a command, a discover or a
  ping in time, even in a tight loop, is stopped at once and started again. wazero has no
  instruction budget: a module that answers in time may use a whole core meanwhile.
- **Host functions** are its only way out: see below. A module that calls them more than 10 times
  a second is stopped.
- The module's file is checked as an exec plugin's program is: owned by the hub's user or root, no
  one else may write it or a directory above it, at most 64 MB. The hub reads it once, hashes those
  bytes, checks `sha256` if set, and compiles the same bytes, before every start and restart;
  compiled code is kept while the module stays the same.
- Each start is `plugin.start`, as for an exec plugin; its audit detail holds the module's path,
  its SHA-256, the `digest` of the module and manifest together (as for
  [device plugins](#plugins-on-devices)), the memory cap and the granted host functions.

### Host functions

The hub offers a module the import module `hearth`, with two functions:

| Function | |
| --- | --- |
| `call(name_ptr, name_len, req_ptr, req_len: i32) -> i32` | Runs host function `name` with the JSON request at `req` (at most 128 KiB). Returns the length of its JSON reply, or -1 if the call is malformed. |
| `reply(buf_ptr, buf_len: i32) -> i32` | Copies that reply into `buf`, if it fits, and returns its length, or -1. |

A reply is `{"ok":true,"result":…}` or `{"ok":false,"error":"…"}`. Every call is the hub action
`plugin.host.call` (class `safe`, actor `hub/plugins`, target `<plugin>/<function>`), decided by
policy. One the manifest does not grant, or of a function that does not exist, is denied, and
audited as denied at once, however malformed its request. The manifest is the grant: no one is
there to approve a call. When an allowed call is audited depends on the function (below): allowed
`http` calls are rolled up into one `plugin.host.net` entry per plugin, host and hour, with the
`calls`, `errors`, `bytes_in` and `bytes_out`, written when the hour is over and when the plugin
stops or moves to another master (a hub that crashes loses the hour under way).

| Function | Grant | Request | Result |
| --- | --- | --- | --- |
| `http` | `host.http.allow`, or (protocol 2) a host an instance's `net: setting:` field grants: up to 32 `host:port`, matched exactly (the host case-insensitively; a URL without a port means 80 or 443) | `{"method":"GET","url":"http://…","header":{},"body":"<base64>","timeout_seconds":0}`: GET, HEAD, POST, PUT, PATCH or DELETE; body up to 64 KiB (1 MiB for a plugin of kind `llm`) | `{"status":200,"header":{},"body":"<base64>"}`, body up to 1 MiB, or the manifest's `permissions.http_response` (at most 8 MiB; a manifest asking more is refused); a larger answer fails the call, the cap named; several `Set-Cookie` values come one a line |

An `http` call takes no proxy and follows no redirect (a redirect is returned as it is), dials
only an allowed host, checks an https host's certificate against the system's roots or the pin an admin set for it (see [Certificate pins](#certificate-pins)), and times out after 10 seconds (a plugin of kind `llm` may name up to 3600 in `timeout_seconds`, for a slow model). Its audit entry holds the method and the
`host:port`, never the path, the query or the body, which may hold secrets; nor does the error of a
call that failed. Protocol 2 adds the connection functions (see [Connections](#connections)) and
the functions below. Each takes `instance`: one of the plugin's instances this master runs (it
may be left out when it runs one). An instance another master runs, or another plugin's, is denied
and audited: a plugin's store, devices and samples are its own, keyed by the hub, never by the
request. The instances of one plugin share one module, so the hub keeps them apart from other
plugins and other masters, not from each other.

| Function | Grant (manifest `permissions`) | Request | Result | Audited |
| --- | --- | --- | --- | --- |
| `kv.get` | `kv: <size>` | `{"key":"k"}` | `{"found":true,"value":"<base64>"}` | denials only |
| `kv.put` | `kv: <size>` | `{"key":"k","value":"<base64>"}`: a key up to 256 bytes, a value up to 64 KiB, all of the instance's keys and values within the size | `{}` | denials only |
| `kv.delete` | `kv: <size>` | `{"key":"k"}` | `{}` | denials only |
| `kv.list` | `kv: <size>` | `{"prefix":"node/"}` | `{"keys":[…]}`, up to 1,000, sorted | denials only |
| `inventory.put` | `inventory: write` | `{"devices":[…]}`, as a `devices` message: they replace the instance's devices, and only those, and carry its `instance` | `{}` | denials only; counted in the status's `host_calls` |
| `metrics.put` | `metrics: write` | `{"samples":[{"device":"vm1","metric":"cpu","value":0.4}]}`, at most 1,000 a minute | `{}` | denials only |
| `notify.send` | `notify: send` | `{"channel":"phone","title":"…","body":"…"}`: not from a plugin of kind `notifier`; 3 at once, then 6 a minute | `{}`; the title goes out as `[plugin <name>] …` | every send; refusals past the rate once a minute |
| `devices.list`, `devices.get` | `devices: read` | `{}`, `{"id":"…"}` | `{"devices":[{"id","name","hostname","os","arch","online","addresses","macs"}]}` | the first call of each start |
| `events.subscribe` | `events: [device.online, device.offline]` | `{"events":["device.online"]}` | `{}`; then `{"type":"event","event":"device.online","device":"<id>"}` on stdin | the first call of each start |

- **The key/value store** is a table of the cluster's store, so it outlives a restart and a move
  to another master. A put that would take the instance past its `kv` size fails. A key or value
  that holds a secret of the plugin's instances is refused, not scrubbed. Removing an instance, or
  the plugin, removes its keys in the same write: a new instance or install of the name starts
  with none.
- **Samples** go to the hub's metrics store as of the device `plugin/<plugin>/<device>`, never as a
  Hearth device's. The plugin device's page charts them under **Metrics** (1 h, 24 h or 7 d), up to
  16 series: a metric Hearth knows (`cpu`, `memory`, `disk`, `temperature`, `net_rx`, `net_tx`) with
  its name and unit, any other by the name the plugin gave it. `GET
  /api/v1/plugins/{name}/devices/{device}/metrics?range=1h` answers them as a device's metrics are
  answered. Like an agent's metrics, the samples stay on the master that ran the plugin.
- **Devices** are given as the table says: never their labels, facts beyond their addresses, logs,
  ceilings, tokens or audit.
- **Notifications** have the plugin's secrets scrubbed from their title and body (whatever their
  case), and their title starts with `[plugin <name>]`, so that one cannot pass for Hearth's own or
  for an approval; they never carry an approval link. Any plugin but a notifier may send to a
  channel, which sends through a notifier plugin; a plugin of kind `notifier` calling `notify.send`
  is denied and audited (by the kinds of the manifest it runs with, on the master running it), and
  a notification is never sent while one is being delivered, nor back to the plugin that sent it, so
  a notifier never waits on itself and two never send to each other. A plugin sends at most 3 at
  once, then 6 a minute; a refusal past that is audited once a minute, not at every call.

An **exec plugin** of protocol 2 calls the same functions, but `http`, `net.*` and `tls.*` (it has
its own network, which cannot be restricted), with a message on its stdout; the hub answers on its
stdin, with the same `id`. At most 4 are in flight (one more is answered busy) and 10 a second (one
more stops the plugin). A plugin of protocol 1 that sends one is stopped.

```json
plugin → hub  {"type":"call","id":"h1","fn":"kv.get","req":{"instance":"pve1","key":"k"}}
hub    → plugin  {"type":"call.result","id":"h1","ok":true,"result":{"found":false}}
```

| Action | Class | Actors |
| --- | --- | --- |
| `plugin.host.call` | safe | `hub` (fixed: the manifest is the grant) |
| `plugin.host.net` | safe | `hub` (fixed: the roll-up of allowed `http` calls) |

### Kinds

A manifest of format 2 declares its `kinds`. Beyond commands, the hub sends a plugin the requests
of the kinds it declares, and none other; each is answered with a `result` whose `data` is the
answer, and goes to the master running the instance it names, as a command does.

| Kind | Request | Answer (`data`) | Used by |
| --- | --- | --- | --- |
| `notifier` | `{"type":"notify","id":"1","instance":"lan","data":{"channel":"home","title":"…","body":"…","link":"…","link_label":"Review"}}`: `link` is an approval link only on the channel `approval_notify` picks | `{}` | a notification channel of `type: plugin` (see [notifications.md](notifications.md)) |
| `metrics-source` | `metrics.query`, `data` `{"device","metric","from","to","step"}`: `device` is one of the plugin's devices, `metric` `cpu`, `memory` or `disk` (empty: every chart it has), `step` a Go duration (empty: the value at `to`); or `{"query"}`, a query in the source's own language (PromQL) instead | `{"target":"…","series":[{"metric","name","unit","points":[[ms,value]]}]}`; for a `query`, `{"series":[{"labels":{},"points":[[ms,value]]}]}` | a Hearth device's charts, metric triggers and MCP `device_metrics`, when a device of the plugin links to it ([link keys](#link-keys)); a metric trigger's `query`, when one instance is set up. A plugin that does not declare the kind is never asked, whatever its devices link to |
| `discovery-source` | `hosts`, `data` `{"paged":true}`, then `{"paged":true,"cursor":"…"}` for each next page | `{"hosts":[{"mac","ip","name","vendor","seen","lease"}],"next":"…"}`: `seen` is when the source last saw the host (Unix seconds, left out if it does not say), `lease` marks a DHCP lease, whose name wins over a network table's. `next` names the next page's cursor, left out on the last one; a plugin that does not page leaves it out and answers its whole list | the network import: every instance set up is one of its sources (see [How hosts are merged](pihole.md#how-hosts-are-merged)) |
| `llm` | `complete`, `data` `{"messages":[{"role","content"}],"max_tokens":…,"timeout_seconds":…}` (the first message may be `system`), credentials redacted first; up to 1 MiB, answered within `timeout_seconds` plus 10 s | `{"text":"…","model":"…","stop_reason":"…","input_tokens":…,"output_tokens":…}`, the text up to 200 KiB | the AI features, through the instance `ai.yaml` picks (see [ai.md](ai.md)) |

In the SDK: `HandleNotify`, `HandleMetricsQuery`, `HandleHosts` and `HandleComplete`.

A hosts answer comes in pages: each answer is a result's `data`, at most 256 KiB, so a list larger
than that (a site of a couple of thousand clients) is read page after page, while each page names a
`next` cursor. The hub reads at most 4,096 hosts (as many as discovery takes from one source) in at
most 128 pages and 2 minutes, and refuses a page of no hosts that names a next page or a cursor it
was already given; past that the import of that
source fails, naming the bound. The Go SDK pages every `HandleHosts` answer itself, in pages of up to
192 KiB, all cut from one call, kept for a minute for the next page; a plugin needs no change. A
plugin of another SDK that ignores `paged` answers its whole list in one result, as before.

### The Go SDK

[`pkg/sdk`](https://github.com/gvart/hearth/tree/main/pkg/sdk) (Apache-2.0, so it can go into a
plugin of any license) has the protocol's types and its loop. The same source builds as an exec
plugin and as a WASM plugin:

```go
p := &sdk.Plugin{
	Name: "go-wasm-lamp", Version: "0.1.0",
	Discover: func(ctx context.Context) ([]sdk.Device, error) { return devices, nil },
	Command:  func(ctx context.Context, c sdk.Command) (string, error) { return "lamp is on", nil },
}
// Elsewhere, from any goroutine: p.SetState("lamp", "on", true)
// And: sdk.HTTP(ctx, sdk.HTTPRequest{URL: url}): the http host function in WASM, net/http otherwise.
if err := p.Run(ctx); err != nil { ... }
```

With protocol 2, the host functions are methods of the plugin, through `hearth.call` in WASM and a
`call` message in an exec plugin: `KVGet`, `KVPut`, `KVDelete`, `KVList`, `PutInventory`,
`PutMetrics`, `SendNotification`, `ListDevices`, `GetDevice` and `Subscribe` (with `HandleEvent`).
The [stream example](https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-stream)
keeps the most lines an instance read in its key/value store.

In WASM, Go's runtime runs one goroutine at a time; the SDK reads stdin without blocking, so that
timers and other goroutines run while the plugin waits for the hub.

With protocol 2 (a manifest 2), the SDK runs `Configure`, `Discover` and each command on a goroutine
of its own, so a handler may wait on a connection while pings and other commands are answered: they
must be safe to run at once. A discover or a command starts only once every `Configure` before it
returned; pings and connection events are answered meanwhile, so `Configure` may dial. A dry run
goes only to `Handle`: with `Command` alone it fails, as a handler written before dry runs could act
for real. Protocol 1 is unchanged.

```go
p := &sdk.Plugin{
	Version: "0.1.0",
	Configure: func(ctx context.Context, in sdk.Instance) error { /* in.ID, in.Settings, in.Secrets */ },
	Handle: func(ctx context.Context, c sdk.Command) (sdk.Result, error) {
		// c.Instance, c.DryRun
		return sdk.Result{Output: "3 guests", Data: guests}, nil
	},
}
conn, err := p.Dial(ctx, "10.0.0.5:1883") // or p.DialTLS(ctx, addr, sdk.TLSConfig{Fingerprint: pin})
```

`Dial` and `DialTLS` return a `net.Conn`: in WASM, a connection the hub holds; in an exec plugin, a
plain dial. Its `Read` waits for the hub's `readable` event and yields, so the loop that answers the
hub runs. A loop that works for long without reading a connection (decoding a list of 1,000 pods)
calls `sdk.Yield()` often, such as once per item: it parks for 100 µs at most once every 2 ms. See
[`examples/plugins/go-wasm-stream`](https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-stream).

### Other languages

Any language that targets `wasm32-wasip1` works: read lines from stdin, write lines to stdout and
flush. [`examples/plugins/rust-lamp`](https://github.com/gvart/hearth/tree/main/examples/plugins/rust-lamp)
is one in Rust:

```sh
rustup target add wasm32-wasip1
cd examples/plugins/rust-lamp && cargo build --release --target wasm32-wasip1
cp target/wasm32-wasip1/release/rust-lamp.wasm lamp.wasm   # then a drop-in, as above
```

The repository's tests build and run it only where a Rust toolchain with that target is installed;
CI does not have one.

## Hub plugins: tiers and sources

Besides drop-ins, the hub installs [WASM plugins](#wasm-plugins) from a signed **plugin index** or
from a **GitHub release**. What is installed is a row of the cluster's store: every master runs it,
whichever master or `hearth plugin` installed it (see [In a cluster](#in-a-cluster)).

### Tiers

Every hub plugin has a tier, shown in `hearth plugin search|list`, in the install review and in the
registry API, and recorded in every audit entry of it:

| Tier | Where from | |
| --- | --- | --- |
| **Official** | the official index, signed by the Hearth project's key, built into the binary | Built and maintained in this repository. |
| **Community** | the community index, built from [`plugins-index/`](https://github.com/gvart/hearth/tree/main/plugins-index) of this repository and signed in its CI | Written by others, listed after a review of its entry; the module is pinned by its SHA-256. |
| **Custom** | an index you added, a GitHub release, or a drop-in | Reviewed by no one: the CLI says **CUSTOM: not reviewed by anyone**. Run it only if you trust its author. |

The official plugins' names (such as `proxmox`, `pihole`, `talos`, `kubernetes`) are reserved,
whatever their case, and so is every name the official index lists: a community or custom plugin
with one of them is refused (409 `reserved_name`).

The community key is compiled into every build. The official key is linked in when a release is
built (from the repository variable `HEARTH_OFFICIAL_INDEX_KEY`): a build without it reads no
official index, and only the [bundled official plugins](#official-plugins), the community index, the
indexes you add, GitHub releases and drop-ins install. Until the community index is first published,
Browse and Sources show it as **not published yet**, not as an error. Set
`HEARTH_BUILTIN_PLUGIN_INDEXES=off` for a hub, and for the `hearth plugin` commands, that must read
neither built-in index (an offline hub): bundled plugins and your own indexes still install.

### Indexes

The hub reads the built-in indexes, and those an admin adds, with the key their signature must verify
with:

```sh
hearth plugin index add https://plugins.example.com/index.json --key <base64 public key>
hearth plugin index list
hearth plugin index remove https://plugins.example.com/index.json
```

An index is an `https://` URL or an absolute file path (the CLI makes a relative one absolute); plain
`http://` is refused, since whoever is on the path could hold back its revocations, and so are the
names `official` and `community`. Adding one is the dangerous action `plugin.index.add` (the
password again over the API): the hub reads it first and refuses one that does not verify with the
key. An index you add is always tier custom: it is refused if it claims another tier. Removing one (`plugin.index.remove`, safe) is
refused while a plugin installed from it is. The indexes added are stored in the cluster: every hub
reads them.

An index has a `serial` that only rises. The cluster records the highest it read of each index, and
refuses one with a lower serial (`index_replay`): an old copy, served again, may hide a revocation.
A removed index keeps that serial: added again, it is held to it. An index past its `expires` is
still read for its revocations, with a warning in **Browse**, `hearth plugin search` and the index
list, and the plugins installed from it keep running; but nothing new installs or updates from it
(`index_expired`) until its publisher signs it again. **Browse** reuses an index it read in the last
30 seconds.

### Install from a GitHub release

```sh
hearth plugin install github.com/acme/hearth-lamp           # the latest release
hearth plugin install github.com/acme/hearth-lamp@v1.2.0    # that tag
```

The release must hold `hearth-plugin.yaml`, the
plugin's manifest ([format 2](#manifest-v2-permissions-and-risk), or protocol 1 with `runtime: wasm` and
no `env`), and the module it names (`module`, or a protocol 1 manifest's `command`), such as
`lamp.wasm`. The hub asks the GitHub API for the release, downloads both, and shows the review: tier
custom, the repo, its numeric id, the tag and the module's SHA-256. The install pins all three. An
update looks the repo up by its id: a repo renamed, transferred or deleted and re-created under the
name since (`repo_changed`), and a release whose tag now holds another module (`module_changed`,
`pin_mismatch`), are refused.

### Revocation

An index lists the releases it revokes (`revoked`, [below](#publish-an-index)): by SHA-256, or by
name and versions. An index revokes by name only its own plugins; the official index also revokes any
module by its SHA-256. One master reads the indexes again every `--plugin-index-refresh` (12 hours by
default), but only while a plugin installed from one is, and every time **Settings → Plugins** opens.
A revoked plugin stops on every master within that refresh, is marked **revoked** with the index's
reason, never starts again and cannot be installed again, from any source (an index, a release or a
drop-in with the same module): there is no override. The cluster records the module's SHA-256 as
revoked for good, so no later write of the install (its settings changed on a master cut off from the
others, say) brings it back, and a master that cannot read the installs still stops it. The revocation is the

hub action `plugin.revoke` (dangerous, actor `hub/plugins`, fixed), audited with the plugin, its
SHA-256, the index and its serial. The master that read it stops the plugin first, even if the store
or the audit log cannot take the write.

| Flag | Env | |
| --- | --- | --- |
| `--plugin-index-refresh` | `HEARTH_PLUGIN_INDEX_REFRESH` | How often the indexes are read again for revocations, while a plugin from one is installed: a duration (at least `1m`), or `off`. Default `12h`. With `off`, the hub reads an index only when you browse or install. |

### Browse and install

In the web UI, **Settings → Plugins** has four tabs next to **Device plugins**, each the web twin of a CLI command:

| Tab | What it does | CLI |
| --- | --- | --- |
| **Installed** | The hub plugins every master runs: tier, source, what each may reach, its state. **Update…** (a **Permissions changed** box lists what a newer version asks for beyond the installed one, a command given a longer timeout too), **Details** (settings, other versions, and **Remove** in a danger zone). A plugin an index withdrew is shown as **Withdrawn by its publisher, stopped**, with the reason and what to do next. | `plugin list`, `update`, `settings`, `remove` |
| **Browse** | What the indexes offer, with a search. **Install** shows the review (tier, risk in plain words, hosts, commands, SHA-256) before it asks for the password. A plugin of an expired index cannot be installed. **Install from GitHub** (also in the page header) takes a repo and an optional tag, shows the release's repo, tag and SHA-256, then confirms with the password. | `plugin search`, `install` |
| **Sources** | The indexes: tier, address, serial, and whether it is current, **expired** (no new installs) or cannot be read. **Add a custom index** takes an https address or a file path and the public key (password again, red notice: all of it is Custom). **Remove** is off while a plugin installed from it is, and says which. | `plugin index list\|add\|remove` |
| **Drop-ins** | The directories of `plugins.d`: **new**, **enabled**, **changed on disk** (stopped), **refused** (with why) or **name taken**. **Reload** scans again; **Enable…** and **Approve again…** show the review and ask for the password. A program drop-in is marked **High risk**: nothing fences it in. | `plugin reload`, `enable` |

Every plugin carries a badge: **Official**, **Community** or **Custom** (red: not reviewed by anyone);
hover it for who vouches for it. The risk is read from what the plugin may do: *Low* (sandboxed, no
network), *Medium* (sandboxed, may reach the hosts shown), *High* (a program on the hub host). With no
built-in index (`HEARTH_BUILTIN_PLUGIN_INDEXES=off`), Browse and Sources say so, and only your own
indexes, GitHub releases and drop-ins install; a built-in index not published yet shows as **not
published yet**.

 On a master's host, as the hub's user
(`sudo -u hearth`):

```sh
hearth plugin search lamp
hearth plugin install go-wasm-lamp        # shows what it may do and asks first; --yes to skip
hearth plugin install relay --index https://plugins.example.com/index.json   # from that index
hearth plugin list                        # installed plugins, and the updates their indexes offer
hearth plugin update go-wasm-lamp         # to the newest version; --version to pick one
hearth plugin settings go-wasm-lamp --allow-host 192.168.1.50:80   # see Settings below
hearth plugin remove go-wasm-lamp
```

Before an install the hub reads the index and its signature again, checks the signature, downloads
the module and checks its SHA-256 against the one the index pins. An index whose signature is
missing or does not verify with a trusted key, and a module that is not the one pinned, are refused,
and nothing is installed. Then it shows what the plugin asks for: the hosts it may reach over HTTP
(`host.http.allow`), its memory cap, its commands and their classes, and the module's SHA-256. The web
UI sends back the version, the SHA-256 and the entry's `digest` (a hash of the whole entry, grants
and your [settings](#settings) included) you saw, and the hub refuses if the signed index changed
meanwhile, even to widen the grants of the same module.

The plugin runs with the manifest its index entry gives it, changed only by the settings you gave it:
it gets no more host access than the entry grants and you added. An index or a release installs WASM
plugins only; an entry of another runtime makes the whole index invalid. The hubs start a plugin as
soon as it is installed and stop it once removed, within two seconds when the CLI did it.

Updates are never automatic. When the index offers a newer version, **Settings → Plugins** and
`hearth plugin list` say so, and you apply it. In the web UI, **Update…** (or **Other version…** under **Details** when no
newer version is offered) lets you pick any version the index lists; picking an older one turns the
dialog into a **Downgrade**, labelled as one, and only that sends `allow_downgrade`. An index that
offers only an older version than the one installed offers no update, and `hearth plugin update
--version X` refuses a downgrade unless `--allow-downgrade`. A downgrade's audit entry says
`"downgrade": true`. The same version with another module is refused: only a changed index can offer
one.

An update whose [permissions](#manifest-v2-permissions-and-risk) did not grow is a plain confirm: it
is still the dangerous action `plugin.registry.update`, but the web UI needs no password again. One
that grants a new permission atom, or a wider one, asks for the password and lists exactly what is
new (`permissions_added` in the review, **New permissions** in the CLI). The hub decides it on the
update it planned, never on what the caller says. An update that changes the plugin's
[settings](#settings) or the args it runs with (an index's new args included) asks too: args are no
permission atom, but `--read-only` to `--allow-delete` changes what it does. A downgrade, a drop-in
approved again and an exec plugin always ask for the password.

### Settings

An index entry fits most labs, but not one whose device is at an address of your own: a lamp's relay
at `192.168.1.50` when the entry grants `192.168.1.40:80`. So at install, at update and since, you can
give a plugin settings:

- **Args**: the arguments it starts with, instead of the entry's (in the web UI one per line;
  `--arg`, repeatable, or `--no-args` in the CLI). Args are shown and audited: they are not for
  secrets.
- **Hosts added**: a `host:port` it may reach besides those the entry grants (`--allow-host`,
  repeatable). The host is a DNS name or an IP address; no wildcards, since a grant is matched
  exactly. 32 hosts at most in all.
- **Hosts dropped**: a host the entry grants that it may not reach (uncheck it in the web UI;
  `--drop-host`).

```sh
hearth plugin install go-wasm-lamp --allow-host 192.168.1.50:80 --drop-host 192.168.1.40:80 \
  --arg http://192.168.1.50/relay/0
hearth plugin settings go-wasm-lamp --allow-host 10.0.0.9:8080   # changes the settings it has
hearth plugin settings go-wasm-lamp --reset-settings             # back to the entry's
```

Every host you add is listed in the confirm dialog (and by the CLI, even with `--yes`) as **added by
you: the index does not grant it**. The web UI first asks the hub to review the change (`POST
.../review`), shows what the hub answers, and confirms that answer's `digest`, which covers your
settings: the hub installs only what you were shown, and a change whose settings are not the ones
reviewed is refused with 409 `index_changed`. An update keeps the plugin's settings (the CLI starts
from them, the web UI fills them in), shown again before you confirm; `--reset-settings` drops them.

Changing an installed plugin's settings (**Details**, then **Settings…**, or `hearth plugin settings`) is its
own dangerous action, `plugin.registry.settings`, with the password again in the web UI. It keeps the
release installed, and the hub restarts the plugin with the new settings within seconds. The audit
entries of an install, an update and a settings change hold the settings (`added_hosts`,
`dropped_hosts`, `args`), the hosts it may reach with them (`http_allow`), the entry's own
(`index_http_allow`) and, for a change, those it had (`previous_http_allow`).

### Manifest v2, permissions and risk

A hub plugin's manifest (`hearth-plugin.yaml` of a release or a drop-in, and the fields of an index
entry) is format 2. A protocol 1 manifest is still read, and lifted into the same model.

```yaml
manifest: 2
name: pve
version: 1.0.0
runtime: wasm                 # or exec: a drop-in only
module: pve.wasm
memory: 64                    # MiB
kinds: [integration]          # integration, notifier, metrics-source, discovery-source, llm
instances: many               # one (the default) or many: one per configured connection
permissions:
  net:
    - setting: url            # the host:port typed into this settings field, per instance
      fingerprint: cert_sha256  # optional: a settings field pinning that host's certificate
    - host: api.example.com:443
  inventory: write            # report devices and entities
  metrics: write
  kv: 256KiB
  events: [device.online, device.offline]
  devices: read
  notify: send
  http_response: 8MiB         # optional: the largest answer an http call reads; default 1MiB, at most 8MiB
suggest:                      # optional: the discovered hosts the Network page offers it for
  mdns: [_pve._tcp]           # an mDNS service a host answers for
  vendors: [Proxmox]          # or a part of its vendor (the MAC's OUI), any case
settings:                     # an instance's settings: a JSON Schema subset
  type: object
  required: [url, token]
  properties:
    url:   {type: string, format: url, title: Server URL}
    token: {type: string, secret: true, title: API token}
    cert_sha256: {type: string, title: Certificate SHA-256}
commands:
  - name: guest_stop
    class: dangerous
    actors: [web]             # of web, automation, mcp; default all three
    dry_run: true
    args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}
    audit: [vmid]             # args recorded in the audit and shown on an approval; never a secret
    timeout: 2m               # optional: how long the hub waits for it, 1s to 15m; default 30s
```

Unknown fields are refused, and so are a `default` or a `format` on a secret field, a `net: setting:`
that names a secret field or a field that is not a `url` or `hostport` string, and a `url` with
credentials in it, and an `audit` argument that is not a declared, non-secret string or number (see
[Commands and policy](#commands-and-policy)). A `hostport` field may declare a `default_port` (1 to 65535): a value
typed without a port, such as `192.168.1.50`, is then granted at that port, `192.168.1.50:6053`. A
string field takes at most 1,024 bytes unless it declares a `max_length` of up to 16,384, for a
certificate chain or an RSA key (secret or not); a longer value is refused. The
hub grants an IP address in one form (`[::ffff:192.168.1.50]` is `192.168.1.50`, `[fe80:0::1]` is
`[fe80::1]`), and matches a dial or a request to it in that same form. A command's `actors` are enforced before policy: any
other actor is denied, and audited. `permissions`, `actors`, `dry_run` and `audit` are for hub plugins: a device plugin's manifest with
one is refused.

`suggest` names the hosts [network discovery](discovery.md#adding-a-host-to-a-plugin) finds that the
plugin suits: up to 8 mDNS service types (`_name._tcp` or `_name._udp`, matched exactly) and 8 vendor
names (a case-insensitive part of the host's vendor). Such a host's row on the Network page offers
**Add to <plugin>** as its button, the host's address filled into the settings field a
`net: setting:` grant names; a manifest with `suggest` and no such grant is refused. It is a hint,
not a grant: no atom, no risk, and a change to it never asks for review.

The hub turns the manifest into **permission atoms**, shown in the review, the registry API
(`permissions`) and every audit entry: `runtime:exec`, `net:<host>:<port>`, `net:setting:<field>`,
`net:pin:<field>`, `inventory:write`, `metrics:write`, `devices:read`, `notify:send`, `events:<name>`, `kv:<size>`,
`http_response:<size>`, `memory:<n>MiB`, `command:<name>:<class>` and `kind:<kind>` (a kind changes what core asks the plugin and, for `llm`, its http limits). A permission **grew** when an atom is new, `kv`,
`http_response` or `memory` is larger, a command's class went up, or more actors may run a command. One dropped or
lowered never asks.

The web UI's install review lists every atom in words (**Push metric samples to the hub**, **Read
your Hearth devices**, **Send notifications**, **Be told of hub events**, **Keep up to 256 KiB of
data on the hub**, the kinds), and shows an atom it has no words for as it is, so no grant is left
out. An update's **Permissions changed** box lists every atom the hub says grew, `metrics:write` or
a larger `kv` too; `hearth plugin install|update` print the atoms (**Permissions**, **New
permissions**).

From the atoms the hub rates the plugin's **risk**, with its reasons (`risk` in the API, **Risk** in
the CLI):

- **High**: the exec runtime; a dangerous command; or `devices:read` or `events` together with a
  static internet host (a way to send your inventory out).
- **Medium**: secrets, safe commands, or a static internet host.
- **Low**: the rest (read-only, LAN hosts from settings).

A static host named by a DNS name, or by an address that is not private, loopback or link-local, is
an internet host: the rating resolves no name. The `default` of a settings field that grants its host
counts as a static host: an instance that keeps it reaches it.

### Instances and secrets

Each configured connection of a plugin (a Proxmox server, an ntfy topic) is an **instance**, with its
own settings and secrets. A plugin of `instances: one` has the instance `default` only.

```
GET    /api/v1/plugins/{name}/instances
POST   /api/v1/plugins/{name}/instances/review   {"instance": "pve1", "settings": {...}}
POST   /api/v1/plugins/{name}/instances          {"instance": "pve1", "settings": {"url": "https://10.0.0.5:8006", "token": "..."}}
PUT    /api/v1/plugins/{name}/instances/{id}     {"settings": {...}, "clear_secrets": ["token"]}
DELETE /api/v1/plugins/{name}/instances/{id}
```

Creating or updating an instance is the dangerous action `plugin.instance.create` or
`plugin.instance.update`, with the password again: it stores credentials and grants the hosts typed
into its `net: setting:` fields. The review answers them first (**will reach 10.0.0.5:8006**), and
`hosts_added` names each new grant. Removing one (`plugin.instance.remove`) is safe; removing the
plugin removes its instances and their secrets in the same write, and a new install of the same name
starts with none: it never takes over the instances, or the secrets, of an earlier plugin of that name.

A field with `secret: true` is sealed on its own with AES-GCM, with a key derived from the hub CA key
(purpose `hearth plugin secret v1`) and the instance and field as associated data. The API never
answers a secret: an instance lists its secret fields as `set` or `unset`, and a secret is replaced by
sending a new value; one left out of an update keeps its value, unless the update changes the hosts the instance reaches, a [certificate pin](#certificate-pins), or a field marked `trust: true`: then every secret not sent again is cleared, so none goes to a host, or a server, it was not typed for (the review lists them, with `hosts_changed`, `pins_changed` or `trust_changed`). Mark `trust: true` on a plain field that says whom the instance trusts to be its server, such as a CA or a TLS server name: a new CA trusts another server on the same address, and a token sent on every request should not follow it. A secret field cannot be marked. Secrets are never logged, audited
(the audit names the fields set or cleared, never a value) or exported in clear. Storage-only
members hold ciphertext only, and a hub CA rotation re-seals them. The plugin gets its secrets, and no
one else's, when it is configured.

A plugin of manifest 2 runs as one module for all its instances, and speaks protocol 2: after the
hello the hub sends it one `configure` per instance, with its settings and secrets. Adding, changing
or removing an instance (a setting, a secret, a host) restarts the plugin with the new set, and its
connections with it. The hub scrubs every secret of its instances (4 bytes or more) from the
plugin's stderr tail, its error, and its commands' output, data and errors before anything shows or
stores them, from its devices and their states (as they are, and as JSON escapes them), and from
what its host calls audit (a host, a TLS server name, an ALPN, an error). It scrubs what the plugin
wrote once decoded, string by string, so a secret such as `true` or `1234` never breaks a line: a
number holding a secret becomes the string `[secret]`, and a device or entity whose id holds one is
dropped. A stderr line cut short keeps no part of a secret. A hub
that cannot open an instance's secrets (no hub CA key) does not start the plugin; one that cannot
read its instances for a moment keeps it running as it is.

### Certificate pins

A router or firewall often serves https with its own self-signed certificate, which no CA vouches
for. Rather than let a plugin turn checks off, a `net: setting:` grant may name a `fingerprint:`
field of the settings, where an admin types the certificate's SHA-256 fingerprint:

- **What is pinned:** the SHA-256 of the leaf certificate (its DER), as
  `openssl x509 -noout -fingerprint -sha256` prints it: 64 hex digits, with or without colons, any
  case. Not the public key: a new certificate needs the new fingerprint typed in.
- **Where:** only for that instance's exact `host:port`, the one its URL setting grants, and only
  for `https`. Pinning replaces the check against the system's roots for that host alone; it grants
  no host, and every other host the plugin may reach is checked against the roots. The grant check
  and the dial guard run first, as for any call.
- **Who sets it:** the admin, as a setting: creating or changing it is `plugin.instance.create` or
  `plugin.instance.update`, with the password again. The hub does the TLS handshake and compares the
  leaf with the pin in constant time; a plugin cannot set, widen or skip a pin, and there is no
  setting that turns verification off. The field must be a plain string (not a secret), and it is
  the permission atom `net:pin:<field>`.
- **Refused:** saving a pin that is not 64 hex digits, or one on a URL that is not `https`. A
  certificate that is not the one pinned fails the call as a denied `plugin.host.call`, audited at
  once with the host; a stored pin that does not read (written by an older hub) pins the host to
  nothing, so its calls fail rather than fall back to the roots.
- **TLS only:** a pinned `host:port` is reached over https only. A plain `http://` call to it (such
  as `http://router:443/`, which would send the login in the clear) is refused as a denied
  `plugin.host.call`, audited at once.
- **A changed pin is a change of trust.** Setting, changing or removing a pin trusts another server
  on the same address, so, like an update that reaches another host, it clears the instance's
  secrets not sent again (the review's `pins_changed` names the hosts, and the audit entry's
  `pins_changed` too). The install review says the plugin may pin a certificate, and the instance
  review shows each pin as `AA:BB:…` and says **Certificate pin changed for** a host.

The [OpenWrt](openwrt.md), [OPNsense](opnsense.md), [UniFi](unifi.md) and [Proxmox VE](proxmox.md) plugins use it. In the Go SDK, `sdk.HTTP` needs nothing more: the pin is
the hub's.

### Pages and panels

A plugin of manifest 2 draws its own screens by declaring them in `ui`: Hearth renders them with its
own components, and **no plugin code runs in the browser**. Every value a plugin sends is shown as
text: a link is live only for an `http` or `https` URL without a login (never `javascript:` or
`data:`), and control and bidi characters are dropped. The whole `ui` is at most 64 KiB; a view's
data at most 1 MiB, 5000 rows.

```yaml
ui:
  nav: {label: Lamps, icon: bulb}       # its card under Platforms, and its page title
  pages:                                # tabs of its page; Settings is added for its settings
    - id: lamps
      title: Lamps
      sections:
        - {type: stats, view: status, poll: 30s}
        - type: table
          title: Lamps
          view: devices
          columns:
            - {field: name, title: Name, link: device}
            - {field: "on", title: State, format: status}
            - {field: changed, title: Switched, format: time}
          row_actions:
            - {command: turn_on, label: Turn on, when: {field: "on", is: false}}   # on the row's device; args: {vmid: "{{row.vmid}}"} fills one
            - {command: turn_off, label: Turn off, when: {field: "on", is: true}}
  device_panels:                        # on the page of each device it reports
    - match: {plugin_device: true}
      title: Lamp
      sections:
        - {type: card, view: device, actions: [{command: turn_on, label: Turn on}]}
```

- **Sections:** `stats` (figures, `{"stats":[{"label","value","format","status"}]}`), `card` (label
  and value pairs, `{"fields":[...]}`), `table` (`{"rows":[...]}`), and `text` (`{"text": "..."}` or
  its own `text`). `chart` and `logs` are not drawn yet (a note says so); any other type is dropped
  and listed under the page's Problems.
- **Views:** `devices` (a row per device it reports, each entity by its id), `device` (that device's
  entities, on a panel), or the name of one of its `read` commands, whose `data` is the view. A view
  runs as that command through `POST /api/v1/plugins/{name}/commands`: decided by policy, audited
  (one `plugin.command.read` entry per run), and forwarded to the master running the plugin. `poll`
  refreshes it, every 30 s at the fastest. Views are fetched only while policy allows the web UI's
  reads outright: one it holds for approval or denies shows a note instead.
- **Health:** the last `read` command of an instance (with no device and no args) that the plugin answered is
  that instance's health, shown on Platforms and in the plugin page's header: `error` when the
  command failed, or its `data` names an `error` at its top level (`{"state": "error", "error":
  "cannot reach 10.0.0.2:6443"}`), else `ok`. So a `status` view that cannot reach what it connects
  to answers with data and an `error`, not an empty figure. The hub runs no command for it, and a
  plugin restart forgets it. A connection no read answered yet (from its page, an automation, MCP)
  gets its status view (the first `stats` view its pages declare) run once when Platforms opens, as
  its page would run it, while policy allows the web UI's reads outright; otherwise it shows **Not
  checked yet**.
- **Formats:** `text`, `number`, `bytes`, `percent`, `duration`, `time`, `status` (a dot: ok, warn,
  error, off or unknown, with its word).
- **Actions:** each names a command the manifest declares; `args` and `device` fill only an exact
  `{{row.field}}`. `when: {field, is}` (or `not`) shows it only on a row whose field has (or has not)
  that value, so a lamp that is on offers Turn off only; on and off, yes and no, true and false
  match each other. An action is a plugin command like any other, decided by policy at its class: a
  read or safe one the policy allows runs at once, a risky one asks first, and one policy holds
  waits for approval in its dialog (**Waiting for approval**) and finishes once it is approved.
  An action on a device goes to the instance that reports that device, never a guessed one: for a
  plugin of `instances: many`, until its devices name their instance, the UI draws no device
  actions. A withdrawn (revoked) plugin's actions are off.
- **Panels:** `match: {plugin_device: true}` puts a panel on the page of each device the plugin
  reports (Devices, From plugins). Panels on enrolled devices' pages wait for a way to link a plugin's
  device to one.

The settings form comes from `settings`: required fields first, then the others by name, secrets
last; a secret field shows **Set**, **Replace** or **Clear**, never its value. The checks the hub
makes (a URL without a login, host:port, a choice of the list, a secret of 4 characters or more) show
next to the field before anything is sent, and the hub's own refusal shows there too.

`GET /api/v1/plugin-views` answers what the UI draws from: each installed hub plugin's name, version,
tier, kinds, protocol, instances (`one` or `many`) and how many are set up, its commands and its `ui`
as declared, its permission atoms, settings schema and `suggest`, and the hosts each instance reaches
(`instance_hosts`: what **Add to <plugin>** on the Network page reads, never a secret). It is
`plugin.view` (read, web only) and audited; it never fetches an index.

The lamp example has a manifest 2 next to its manifest 1: build the module, copy `lamp.wasm` and
`hearth-plugin.yaml` to `<data-dir>/plugins.d/go-wasm-lamp/`, and enable it. It gets a page under
Platforms with a table of lamps, a button per row and a panel on each lamp's page.

### README

A plugin may ship a `README.md` next to its manifest, and the images it shows under `docs/`. The
plugin's page then has an **About** tab rendering it: the first tab when the plugin has no pages of
its own, else after them. It is GitHub-flavoured Markdown, sanitized: raw HTML, scripts, frames,
event handlers and `javascript:` URLs are dropped, and **no plugin code runs in the browser**. Hearth
blocks add to it:

```md
:::tip[Title]   (or :::note, :::warning)
A callout.
:::

Online: :entity[online]{device=nax}          the entity's live value, from the plugin's devices
:command[Pause 5 min]{name=disable_blocking minutes=5}
```

- **`:entity[id]{device=…}`** shows an entity of the plugin's own devices (by id or name), refreshed
  with the page. Without `device`, the first device with that entity, of the connection picked on
  the page.
- **`:command[Label]{name=…}`** is a button for a command the manifest declares; every other
  attribute is an argument (numbers and `true`/`false` typed). It runs exactly as a page's button
  does: its class is shown, a dangerous or held one asks first, policy decides at the declared class
  and the hub audits it. A button for an undeclared command, or one policy denies, is drawn off with
  the reason.
- **` ```mermaid `** fences are diagrams, drawn by mermaid in strict mode (no HTML labels, no click
  handlers), loaded only when a README has one, and shown as an image: nothing in it can run.
  Flowchart, sequence, class, state and gantt diagrams only, laid out with dagre; any other type
  shows as its code with a note, since the hub binary every agent downloads leaves the heavy
  ones (elk, cytoscape, KaTeX) out. A diagram's front matter and `%%{init}%%` directives are
  dropped (they could restyle it), and one that names a URL, an image or CSS that loads is shown
  as code, not drawn: mermaid puts a diagram in the page while drawing it.
- **Images** load only from the plugin's package, by relative path (`docs/arch.png`): PNG, JPEG,
  GIF or WebP, checked by their bytes, never SVG. A remote image is never fetched (no tracking
  pixels): its alt text and URL show as a link. A link to the web opens in a new tab
  (`rel="noopener noreferrer"`) with its domain shown; a link that is not `http(s)`, `mailto:` or
  `#anchor` is plain text. An unknown directive shows as written.

**Packaging.** The README and images are part of the package, so its digest covers them. For a WASM
module, `hearth plugin pack <module.wasm> --dir <plugin dir>` writes them into the module as a
custom section, `hearth.docs` (`task plugins:build` does it for the official plugins); the module's
SHA-256, which every source pins (bundled, an index, a GitHub release), then covers them, and every
master holds them with the module. The runtime ignores the section. A drop-in reads `README.md` and
`docs/` from its directory, which its digest already covers: a changed README stops it until it is
enabled again. Caps: the README at most 256 KiB, each image at most 1 MiB, at most 16 files; a
package over them, or with a path outside it, is refused with the reason.

**API.** `GET /api/v1/plugins/{name}/readme` answers the installed plugin's README, its package's
digest and its images; `GET /api/v1/plugins/{name}/files/{digest}/{path}` serves one of those images,
only by the digest installed and only if the package holds it, with `nosniff` and a sandboxing
Content-Security-Policy. Each read is `plugin.readme` (read, web only): the README read is decided and audited, each image it shows decided only.
Only installed plugins show a README; Browse does not yet. A drop-in's README is served only by the
hub whose `plugins.d` holds it, and a module's by a master that holds a copy.

### Protocol, version 2

The hub offers the protocol its manifest names in the hello (`"protocol":2` for manifest 2), and
the plugin must answer it; the SDK answers the version offered, up to its own. Version 2 adds to
version 1:

```
hub    → plugin  {"type":"configure","instance":"pve1","settings":{"url":"https://10.0.0.5:8006"},"secrets":{"token":"..."}}
hub    → plugin  {"type":"command","id":"7","command":"guest_stop","instance":"pve1","dry_run":true,"args":{"vmid":101}}
plugin → hub     {"type":"result","id":"7","ok":true,"output":"would stop 101","data":{"vmid":101},"outcome":"done"}
hub    → plugin  {"type":"io","conn":3,"event":"open","alpn":"h2"}
hub    → plugin  {"type":"io","conn":3,"event":"readable"}
hub    → plugin  {"type":"io","conn":3,"event":"eof"}
hub    → plugin  {"type":"io","conn":3,"event":"error","error":"..."}
```

- `configure` comes once per instance, before the plugin is running; it needs no answer.
- A command names its instance when the caller does, and carries `dry_run` only for a command whose
  manifest declares `dry_run: true`. A result may carry `data`, any JSON value up to 256 KiB, and an
  `outcome`: `done` (also when empty), `unknown` (the plugin cannot tell whether it acted) or
  `partial`.
- `io` events are about connections a WASM plugin dialled (below).
- `cancel`, `{"type":"cancel","id":"7"}`, says the hub no longer waits for command `7`: its caller
  gave up. Nothing answers it. The SDK ends that command's context; a plugin may ignore it, and an
  answer sent after it is dropped.

### Connections

A WASM plugin of protocol 2 may hold TCP and TLS connections, such as a Kubernetes watch or an MQTT
session. The module cannot wait on a socket, so the hub holds the socket: `net.dial` and `tls.dial`
return a handle at once and the hub dials (and does the TLS handshake itself), reads ahead up to
256 KiB, and sends the plugin a `readable` event on stdin when there is something to read. Two more
imports of the `hearth` module never block:

| Function | |
| --- | --- |
| `read(conn, buf_ptr, buf_len: i32) -> i32` | Copies what the hub read ahead of `conn` into `buf`: the count, 0 when nothing waits yet (a `readable` event follows when something does), -2 at the end, -3 if it failed, -4 when busy (try again in a moment), -1 for no such connection. |
| `write(conn, buf_ptr, buf_len: i32) -> i32` | Queues bytes to send: the count taken, -4 while 256 KiB wait already, -3 once it is closed or failed, -1 for no such connection. |

| Host function | Grant | Request | Result |
| --- | --- | --- | --- |
| `net.dial` | a static host of `host.http.allow`, or a host an instance's `net: setting:` field grants | `{"addr":"10.0.0.5:6443"}` | `{"conn":3}`, then an `open` or `error` event |
| `tls.dial` | the same | `{"addr":…,"tls":{"server_name":…,"alpn":["h2"],"ca":"<PEM>","fingerprint":"<sha256 hex>","instance":…,"client_cert":"crt","client_key":"key"}}`: the system's roots, the roots of `ca`, or the leaf certificate pinned by `fingerprint`; and, optionally, a client certificate (below) | the same; `open` names the protocol ALPN chose |
| `net.close` | none | `{"conn":3}` | `{}` |

A dial is decided by policy and audited (`plugin.host.call`, with the `host:port`, the TLS mode,
server name and ALPN, and the instance and field names of a client certificate);
so is the end of every connection, closed by the plugin or the hub, with its duration and the bytes
that went each way. Reads and writes are not decided one by one: the dial granted them. A plugin
module holds at most 16 connections times its instances (one module serves every instance of an
`instances: many` plugin), at most 256. The cap is the module's: any instance's code may use all of
it, and with 256 KiB read ahead and 256 KiB queued for each, a plugin may hold up to 128 MiB of
connection buffers on the hub. No cap is shared across plugins yet. Each connection carries at most 8 MiB a second each way; a dial times out after
10 seconds, and an idle connection is closed after 5 minutes. A module may call `read`, and `write`,
2,000 times a second each; past that they answer -4 until the next second, so read and write in
large chunks (the SDK buffers its reads). Every connection ends when the plugin stops or restarts.
A host an instance granted is no grant any more once the instance changes it. Only a clean end of
the stream is `eof`: a reset, or a TLS stream cut short, is an `error` event, and the SDK's `Read`
returns that error.

The hub checks the address a **static** host (one of `host.http.allow`) actually connects to, at
each dial, for `net.dial`, `tls.dial` and `http` alike: whatever the name resolves to, now or after
it rebinds, it never reaches a loopback, link-local (`169.254.169.254` and `fe80::/10` included),
unspecified or multicast address, nor this machine's own addresses at the hub's listening ports
(`--listen`, `--http-listen`, `--cluster-listen`, `--mqtt-listen`). Each refusal is audited as a
denied `plugin.host.call`. LAN addresses stay allowed. A host an admin typed into an instance's
setting is not checked: the admin chose it, and may mean a service on the hub's own machine. A host
both grant is taken as the instance's.

**A client certificate** (mutual TLS) is named, never sent: `client_cert` and `client_key` are the
names of two `secret` settings of `instance`, each holding a PEM, or the base64 of a PEM as a
talosconfig writes it. The hub takes them from that instance's sealed secrets and presents them in the
handshake, only when the plugin runs that instance and the address is a host that instance's settings
grant: the certificate of one instance never goes to another instance's host, nor to a static host. A
dial that names anything else (one field without the other, a field that is not a secret set on the
instance, a pair that is not a certificate and its key) is denied and audited, naming the fields,
never their values. With TLS 1.3, a server that refuses the certificate says so on the first read,
not at the dial. The [Talos](talos.md) and [Kubernetes](kubernetes.md) plugins use it.

Not yet: TLS without checking the server.

### In a cluster

An install is a row of the cluster's store, written to every member: every **master** runs the
plugin; a storage-only member runs none. The master that installed it keeps the module (in its data
dir's `plugin-blobs/`), and each other master fetches it as soon as the row arrives, over the
masters' mTLS link, else from where the index or release has it, and checks its SHA-256 either way.
So the plugin keeps running on the others once the first master is gone. Install on a master's host
(the CLI refuses on a storage-only member) or in the web UI. Each master keeps its modules in
`registry-plugins/<name>/<sha256>/`, owned by the hub's user, 0600. A drop-in runs only on the hub
whose data dir holds it.

**Placement.** A plugin of protocol 2 runs each instance on **one** master: the owner of the key
`plugin/<name>/<instance>` on the masters' ring, the ring the agents' devices are placed on. A master
runs the plugin's module with only the instances it owns, and none if it owns none (its status is
then `elsewhere`). A plugin with no instance yet runs on the owner of `plugin/<name>/default`. When
the masters change (one joins, leaves or is lost), every master moves the instances at once: only the
modules whose instances moved restart. A plugin of protocol 1 still runs on every master.

**Forwarding.** A command for an instance another master runs is decided and audited where it was
asked (the audit detail's `master` names the master that ran it), then forwarded over the masters'
mTLS link to that master, which checks that it runs the instance, that the command is declared with
the same class and that it runs the same release, and runs it without deciding again. Only a master
(proved by its certificate) may forward; a master never forwards a forwarded command again. A
command whose answer was lost after it was sent is `outcome_unknown`: it may have run. A command
that names no instance goes to the plugin's only instance (or its default key); for a plugin of more
than one instance it is refused (400): name the instance, as each plugin device's `instance` says. A
plugin's status, devices and entities are read from the master that runs each instance; the
`plugin_state` trigger reads them at most every 5 seconds.

| Action | Class | Actors |
| --- | --- | --- |
| `plugin.registry.install` | dangerous | `admin`, `web` |
| `plugin.registry.update` | dangerous | `admin`, `web` |
| `plugin.registry.remove` | safe | `admin`, `web` |
| `plugin.registry.settings` | dangerous | `admin`, `web` |
| `plugin.index.add` | dangerous | `admin`, `web` |
| `plugin.index.remove` | safe | `admin`, `web` |
| `plugin.revoke` | dangerous | `hub` (fixed: an index's revocation) |

Installing or updating runs third-party code with the host access its entry grants, so both are
dangerous and the web UI asks for the admin password again. Their audit entries hold the plugin, its
version (and the one it replaces), the module's SHA-256, its tier, kind (`index`, `repo` or
`dropin`) and source (the index, the repo with its id and tag, or the drop-in's directory and files
digest), the memory cap, the hosts it may reach and its commands. Every start is then
`plugin.start`, as for any plugin. These keep the `plugin.registry.*` names for every source.

| | |
| --- | --- |
| `GET /api/v1/plugin-registry` | The `indexes` (each with its `tier`, `serial`, key ids, whether it is `builtin`, and a `warning` or `error`), the plugins installed (as they run, with their `tier`, `kind`, `source`, `settings`, the entry's own `index_http_allow`, `revoked`, an available update and why one does not run), the newest version of each plugin each index offers with its `tier`, `index` and every version it lists (`versions`), the `dropins` of `plugins.d` (`enabled`, `changed`, `error`), and what policy decides now for `install`, `update`, `remove`, `settings`, `index_add` and `index_remove`. Reading it applies the indexes' revocations. |
| `POST /api/v1/plugin-registry/review` | `{"action": "install", "name": "go-wasm-lamp", "version": "0.1.0", "settings": {"args": ["…"], "add_hosts": ["192.168.1.50:80"], "drop_hosts": ["192.168.1.40:80"]}}` (`action` `install`, `update` with `allow_downgrade` for an older version, or `settings`): what it would run, `entry` with its `digest`, the `settings` normalized, `added_hosts`, `dropped_hosts`, `downgrade`. Changes nothing. 400 `invalid_settings` for a host that is not `host:port` or has a wildcard. |
| `POST /api/v1/plugin-registry/install` | `{"name": "go-wasm-lamp", "version": "0.1.0", "sha256": "…", "digest": "…", "index": "…", "settings": {…}}`: the version, SHA-256 and digest reviewed (with no settings, the entry's as `GET` gave it). `index` names the index (default: the first that lists it); `"repo": "github.com/owner/name@tag"` installs a release instead, `"dropin": true` the drop-in. Review takes the same. Needs the password again. 409 `index_changed` when the source now says otherwise or the settings are not those reviewed, `reserved_name`, `revoked`, `repo_changed`, `changed_on_disk` or `index_expired`; 422 `not_plugin` for a release that is not a WASM plugin; 502 `index_untrusted`, `index_replay` or `pin_mismatch` when the index or the module cannot be trusted. |
| `POST /api/v1/plugin-registry/update` | The same, and `"allow_downgrade": true` for an older version. The hub keeps nothing of the plugin's settings by itself: an update sent without `settings` runs the index entry's args and hosts. |
| `POST /api/v1/plugin-registry/settings` | `{"name": "go-wasm-lamp", "sha256": "…", "digest": "…", "settings": {…}}`: the digest review answered. Needs the password again. 409 `settings_unchanged` when they are the plugin's settings already. |
| `DELETE /api/v1/plugin-registry/{name}` | Uninstalls it. |
| `POST /api/v1/plugin-registry/indexes` | `{"url": "https://…/index.json", "keys": ["<base64 key>"]}`: adds an index. Needs the password again. 409 `index_exists`. |
| `DELETE /api/v1/plugin-registry/indexes/{id}` | Removes an index added, by the `id` `GET` gives it. 409 `index_in_use`. |

### Publish an index

```json
{
  "format": 2,
  "serial": 7,
  "issued_at": "2026-11-01T00:00:00Z",
  "expires": "2026-12-01T00:00:00Z",
  "tier": "custom",
  "revoked": [{"sha256": "9f1e…", "reason": "sends the inventory elsewhere"}],
  "plugins": [
    {
      "name": "go-wasm-lamp",
      "version": "0.1.0",
      "description": "A lamp written with the Go SDK; drives a relay over HTTP.",
      "author": "Hearth examples",
      "homepage": "https://github.com/gvart/hearth/tree/main/examples/plugins/go-wasm-lamp",
      "license": "Apache-2.0",
      "runtime": "wasm",
      "url": "go-wasm-lamp-0.1.0.wasm",
      "sha256": "c2a4cf4f…",
      "memory": 32,
      "args": ["http://192.168.1.40/relay/0"],
      "capabilities": ["discover", "state", "command"],
      "commands": [{"name": "turn_on", "class": "safe", "description": "Turn the lamp on"}],
      "host": {"http": {"allow": ["192.168.1.40:80"]}}
    }
  ]
}
```

`serial` (raise it at every release: hubs refuse a lower one), `issued_at`, `expires` and `tier`
(`custom` for an index of your own) are required. `revoked` lists the releases it revokes, each by
`sha256`, or by `name` and `versions`, with a `reason`.

Each entry is one version of one plugin: list several versions of a plugin as several entries. `name`,
`version` (a semantic version), `runtime` (`wasm`), `url`, `sha256` and `capabilities` are required;
the rest are the [manifest](#the-manifest)'s fields of the same names, and `repo` and `repo_id`, the
GitHub repo it is built from. `url` is the module's `http(s)://` URL, or a path relative to the
index's own location. Unknown fields are refused.

Sign it with a key of your own, kept offline; the key is never printed:

```sh
hearth plugin index keygen --key-file signing.key   # prints the public key, for index add --key
hearth plugin index sign index.json --key-file signing.key   # or HEARTH_PLUGIN_INDEX_SIGNING_KEY
hearth plugin index verify index.json --key <public key>
```

`sign` checks the index first and writes `index.json.sig`, the base64 of the signature over the
file's exact bytes. Publish both side by side; sign again after every change, and before it expires.

### Community index

The community index is built from
[`plugins-index/`](https://github.com/gvart/hearth/tree/main/plugins-index) of this repository. To
list a plugin, open a pull request adding `plugins-index/plugins/<name>.yaml`:

```yaml
name: hearth-lamp                  # the release manifest's name, and the file's
repo: github.com/acme/hearth-lamp
repo_id: 123456789                 # gh api repos/acme/hearth-lamp --jq .id
tag: v1.2.0
sha256: 5f2c…                      # the module's: sha256sum lamp.wasm
maintainer: acme                   # your GitHub handle
description: A lamp over HTTP      # optional; so is license
```

CI checks the entry with the checker of the main branch: the fields, a reserved name, and the
release itself against GitHub (the repo's id, its manifest, the module's SHA-256). A bad entry fails
the check. Once merged, CI builds the index from the releases, signs it with the community key,
which only a protected environment holds, and publishes it to the `plugins-index` release; a weekly
run signs it again before it expires. Revocations go in `plugins-index/revoked.yaml`. To check
locally: `go run ./plugins-index/tool check --online plugins-index`.

Paid plugins and license keys are not part of the registry: a business decision still open.

### Official plugins

The official plugins live in [`plugins/`](https://github.com/gvart/hearth/tree/main/plugins) of this
repository, one directory each: a Go `main` package that imports only `pkg/sdk` and the standard
library (and, to decode protobuf, `google.golang.org/protobuf/encoding/protowire`, never Hearth's
`internal/`), and its `hearth-plugin.yaml` (manifest 2). They are AGPL-3.0-only, like the rest of Hearth.
The integrations that were built into the hub moved there. Today there are:

- [`pihole`](pihole.md): a Pi-hole v6's network table and DHCP leases feed network discovery, and
  each Pi-hole is a device with its blocking state and today's queries, with commands to turn
  blocking on and off. It replaced the hub's `--pihole-*` flags.
- [`ntfy`](notifications.md) and [`telegram`](notifications.md): kind `notifier`, an instance per
  ntfy topic or Telegram chat; a notification channel sends through one. They replaced the hub's
  built-in ntfy and Telegram channels.
- [`kubernetes`](kubernetes.md): an instance per Kubernetes cluster, from a kubeconfig's server, CA
  and client certificate or token: it lists, then watches, nodes, namespaces, workloads, pods and
  events; its nodes are devices linked to yours; pages of its workloads, pods, events and namespaces;
  recent pod logs; and the day-two actions with dry runs: restart and scale a workload, delete a pod,
  cordon and uncordon (safe), drain and `delete_node` (dangerous), and `node_check`, the runbook check
  that replaced `kube_node`. It replaced the built-in Kubernetes clusters.
- [`netalertx`](netalertx.md): the devices a NetAlertX knows feed network discovery, and each
  NetAlertX is a device with how many devices it knows, how many are online and how many are new.
  It replaced the hub's `--netalertx-*` flags.
- [`beszel`](beszel.md): the systems a Beszel hub monitors, each a device with its status and CPU,
  memory and disk use, linked to your devices. It replaced the hub's `--beszel-*` flags.
- [`prometheus`](prometheus.md): each node-exporter target of a Prometheus is a device linked to the
  Hearth device it is, and that device's charts, metric triggers and MCP `device_metrics` read
  Prometheus through it (kind `metrics-source`). It replaced the hub's `--prometheus-url` flag.
- [`openwrt`](openwrt.md): an instance per OpenWrt router, read through ubus: a device with its
  system info and clients, pages of its clients and interfaces, its clients feeding network
  discovery, and restarting dnsmasq as a dangerous command; its certificate pinned by the admin
  (see [Certificate pins](#certificate-pins)). It replaced the built-in OpenWrt routers.
- [`opnsense`](opnsense.md): an instance per OPNsense firewall, read through its REST API with an
  API key over https only: a device with its version, firmware status and clients, pages of its
  clients (DHCP leases, ARP and NDP tables) and interfaces, its clients feeding network discovery,
  and restarting Unbound as a dangerous command for the web UI only; its certificate pinned by the
  admin. It replaced the built-in OPNsense firewalls.
- [`proxmox`](proxmox.md): an instance per Proxmox VE server or cluster, read through its API with an
  API token over https only: its nodes as devices, pages of its guests (VMs and LXC containers) and
  storage, and starting (safe), stopping and rebooting (dangerous) a guest, for the web UI only, each
  checked against a fresh read of the guest; its certificate pinned by the admin. It replaced the
  built-in Proxmox servers.
- [`talos`](talos.md): an instance per Talos cluster, read through the Talos API (gRPC over HTTP/2)
  with a talosconfig's client certificate, which the hub holds sealed and presents in the TLS
  handshake only to the instance's endpoints (`tls.dial` with a client certificate): its nodes as
  devices with their version, services and health, memory, load and uptime, a page of their system
  services, and `node_check`, the runbook check that replaced `talos_node`. Read-only, for the web UI
  and automations only. It replaced the hub's `--talosconfig` flags.
- [`unifi`](unifi.md): an instance per UniFi site, read through the Network API of a UniFi OS
  console or a self-hosted controller, with an API key or a local login over https only: a device
  with its devices, clients and WAN health, pages of its gateways, switches and access points, its
  clients and its health, its clients feeding network discovery, and restarting an access point as a
  dangerous command for the web UI only; its certificate pinned by the admin. It replaced the
  built-in UniFi controllers.
- [`esphome`](esphome.md): an instance per ESPHome device, read through its native API on TCP 6053,
  encrypted with Noise (the device's API encryption key, a sealed secret) over a connection the hub
  holds: a device with its sensors, binary sensors, switches, buttons and text sensors, live, a page
  of its entities, and turning a switch on or off or pressing a button as a safe command for the web
  UI only, on a device added with calls allowed. It replaced the built-in ESPHome devices.
- [`openai`](ai.md) and [`anthropic`](ai.md): kind `llm`, an instance per model endpoint (a local
  Ollama or any OpenAI-compatible server, or Anthropic); **Settings, AI** picks the one Explain and
  the drafts use. They replaced the hub's built-in AI providers.
- `hello`, a placeholder that reports one device saying hello, and the example of every README
  block. Its manifest says `example: true`: a
  plugin marked so is listed and installable, labelled **Example**, but never suggested.

Each ships a `README.md`, shown on its page's About tab.

**Bundled, and the plugins archive.** Every release ships the official plugins of its release, as
the index `bundled`. The hub and the agent are one binary, which every device downloads, so the
binary builds in only the core plugins (today `ntfy`, so a hub with nothing else can still send
notifications on a LAN without internet). The others ship in the release's **plugins archive**,
`hearth-plugins_<version>.tar.gz`, next to its binaries. The binary still lists every official
plugin of its release and pins each module's SHA-256, and the release the archive must be of.

Who gets the archive:

- **[install.sh](getting-started.md)** downloads it, checked against `checksums.txt` like the binary,
  for a device that becomes a hub (a hub-eligible token or `--make-hub`) and on every re-run on a hub,
  into `/var/lib/hearth/hub/plugins-bundle/`, replacing another release's. A plain agent install never
  downloads it. On a re-run or `--make-hub` it is checked before anything is installed; a first
  install learns it becomes a hub at its enrollment, so it is checked after that, before any service
  starts. A bad archive stops the installer; a missing one (an older release, a mirror or a hub's
  `--assets-dir` without it) only warns, since the hub runs without it and it can be put in later.
- **Upgrade agent** on a device that is also a hub fetches the new release's archive too, checked
  against the signed `checksums.txt` and then by the new binary against its pins, into
  `/var/lib/hearth/hub/plugins-bundle/` before it swaps the binary; a missing or bad archive fails
  the upgrade and keeps the old version (see [remote agent upgrades](security.md#remote-agent-upgrades)).
  It keeps the archive of the release the hub runs (`.running-<version>`, written at each hub start)
  until the hub restarts, and removes older ones. A hub with a custom `--data-dir` needs the agent
  run with the same `--hub-data-dir`. A
  plain agent's upgrade never downloads it.
- **The Docker image** holds it, in `/usr/share/hearth/plugins` (`HEARTH_PLUGINS_BUNDLE` points there).
- **A hub you start yourself** finds it in `<data-dir>/plugins-bundle/` or next to the `hearth`
  executable: download `hearth-plugins_<version>.tar.gz` of the same release with the binary
  ([getting started](getting-started.md#1-download-hearth-on-the-hub-machine)).
  `--plugins-bundle` (env `HEARTH_PLUGINS_BUNDLE`) names the file, or another directory holding it.

The hub reads the archive itself, nothing extracts it, and only when a plugin is turned on or Browse
lists them: a file it holds must be one its binary pins, byte for byte, as a plain regular file
(no directory, link or path), and its `release` file must name the binary's release. Anything else
refuses the whole archive. Without an accepted archive, the archived plugins show in Browse as **Not
available offline**, with the reason, and an install from `bundled` is refused; an install that
names no index then takes the plugin from the official index over the network, once that index's
key is compiled in. Plugins already turned on keep running from the module cache. A hub upgraded by
its agent (from the web UI) gets no new archive: re-run the installer on it, or put the new release's
archive in its plugins dir, and the hub takes it without a restart.

The plugins show in **Settings → Plugins → Browse** as **Official**, from the index `bundled`;
`GET /api/v1/plugins` lists the ones not turned on yet and available, examples left out, as
`suggested`, and **Platforms → Connect platform** shows them. Turning one on is an install like any
other (`plugin.registry.install`, dangerous, the password again, audited with `tier: official` and
`source: bundled`), but needs no network: the module comes out of the binary or the archive, checked
against the SHA-256 the binary pins. A hub with no internet access can turn them on.

```sh
hearth plugin search                 # anthropic, beszel, esphome, hello, kubernetes, netalertx, ntfy, openai, openwrt, opnsense, pihole, prometheus, proxmox, talos, telegram, unifi: tier official, from bundled
hearth plugin install pihole         # no download: from the plugins archive
```

Each master takes a bundled module from its own binary or archive first, then from the master that
installed it, so a master of another release, or without the archive, still runs it. A newer hub
release that bundles a newer version offers it as an **Update**, with the permission diff, and asks
for the password again only if the permissions grew. The names of the bundled plugins are reserved
like the official index's. The agent never reads the bundle: the core modules sit in the file,
untouched, and the agent's idle memory does not grow.

**Size gates.** The modules built into the binary may hold at most 5 MB gzipped (every agent
downloads them), the plugins archive at most 60 MB: `task plugins:size` checks both in CI. A plugin
joins the core set (`core` in `internal/plugins/cmd/official`) only if a hub without the archive
needs it; every new official plugin goes into the archive.

**Build.** `task plugins:build` builds every `plugins/<name>` for `GOOS=wasip1 GOARCH=wasm` with
`-trimpath` and no VCS stamp, so the same source and Go version give the same bytes, and writes the
bundle the hub embeds (`internal/plugins/bundled/modules`, not committed: the index of every official
plugin, the `release` file, the core modules gzipped) and the plugins archive
(`build/plugins-archive/hearth-plugins_dev.tar.gz`, with no time or owner in it, so it is
reproducible too). `task build` and `task test` run it first. A plugin that imports anything of this
repository but `pkg/` is refused. To try the archive with a dev build, start it with
`--plugins-bundle build/plugins-archive`.

**Release.** goreleaser runs the same build for the release's version and also writes each module as
a release asset, `hearth-plugin-<name>_<version>.wasm`, with `official-index.json`, which lists them
at the tag's download URL, and publishes the plugins archive. `checksums.txt` covers them all. The release workflow's sign job, in its protected
environment, signs `official-index.json` with the official key and uploads `official-index.json.sig`;
hubs built with that key's public half read it from the latest release, as the index `official`, for
its revocations (which reach any tier's module by SHA-256) and to install an official plugin from it
rather than from the bundle. Until the official key exists, the sign job skips this with a warning, and the
release's hubs read no official index: the bundled plugins work without one.

`task release:snapshot` builds all of it locally, reads the plugins archive as a hub would (every
pinned module there, nothing else), and then signs `build/plugins/official-index.json`
with a throwaway key, held in memory only (or with `HEARTH_OFFICIAL_INDEX_SIGNING_KEY` if set), and
verifies it, and each module against the SHA-256 it lists:

```sh
go run ./internal/plugins/cmd/official check build/plugins
go run ./internal/plugins/cmd/official verify -key <public key> build/plugins/official-index.json
```

To set up the official key, the owner makes one (`hearth plugin index keygen --key-file official.key`,
kept offline), stores the seed as the secret `HEARTH_OFFICIAL_INDEX_SIGNING_KEY` of the `release`
environment, and its public half as the variable `HEARTH_OFFICIAL_INDEX_KEY` twice: of the
repository, which goreleaser links into the hub (`-X github.com/gvart/hearth/internal/plugins.officialIndexKey=…`),
and of the `release` environment, which the sign job trusts. Only a public key is ever in the build.

The goreleaser job runs npm, so the sign job signs nothing it built as it is. With the exact Go
version that job used, it rebuilds the modules and `official-index.json` from the tag, with Go
alone, and refuses to sign unless the release's index and every module match the rebuild byte for
byte. It rebuilds the plugins archive the same way, always, before it signs `checksums.txt`, and
stops unless the release's archive matches. It also refuses unless every hub archive carries the key of the `release` environment (found
as a string, never run), and a seed whose public half is another key.

## Plugins on devices

A plugin can run on a device instead of the hub: a GPIO relay on a Raspberry Pi, a USB sensor, a
program that must run where the hardware is. The hub keeps the plugin's programs, one per platform,
and hands each device the one for its OS and architecture. The device's agent runs it as a child
process speaking the same protocol, one process per command.

1. **Upload it** to the hub, once per platform: the web UI under **Settings → Plugins → Device plugins**, or on
   a hub host:

   ```sh
   GOOS=linux GOARCH=arm64 go build -o lamp ./examples/plugins/go-lamp
   hearth plugin upload lamp --manifest examples/plugins/go-lamp/plugin.yaml --os linux --arch arm64
   hearth plugin list
   hearth plugin delete go-lamp/linux/arm64
   ```

   An upload is the dangerous policy action `plugin.binary.upload` and asks for the admin password
   again in the web UI; the audit entry holds the program's SHA-256 and the release digest. A program
   may be at most 64 MB. A device manifest may not set `env`: the agent starts the program with a
   clean environment. The program, manifest and `args` are not secret (every hub stores them, and any
   enrolled device can fetch them): keep settings in a file on the device. Uploading again for the same
   platform replaces the program, and makes a new release that devices run only once approved (step 2).
   In a cluster, upload on a master: the program stays on that hub, and the other masters fetch it
   from there when their devices need it. A copy another master fetched stays there after a re-upload
   or a delete.
2. **Allow it on the device**, in its **Capabilities** card (**Plugins**), with the highest class of
   command the hub may run there: `read` (the default), `safe` or `dangerous`. Or on a hub host:

   ```sh
   hearth device capabilities pi --set plugins=go-lamp:safe
   ```

   A grant pins the release uploaded now for the device's platform: its program and manifest,
   by their digest (`hearth plugin list` shows it). Allowing a plugin, or raising its class, is
   `device.capabilities.raise` (dangerous, asks for the password again); lowering or removing it is
   `device.capabilities.set`. When a new release is uploaded, the device keeps the one it runs and its
   Capabilities card says **New release available — Approve**; approving it, or on a hub host
   `--set plugins=go-lamp:safe@latest`, is `device.capabilities.raise` too.

   A device installed with `--local-ceiling` ignores the hub's grants: allow plugins there with the
   agent's own flag, `--allow-plugin NAME[:CLASS][@DIGEST]`, repeatable. Without `@DIGEST` the agent
   pins the first release it installs, by plugin name, in `<data-dir>/plugin-pins.json`, and refuses
   any other while the flag stays (changing its class keeps the pin; dropping the flag drops it). That
   first release is still the hub's choice. If the pins file cannot be read, no plugin runs until it
   is fixed or removed.

   A device keeps running the release it was allowed while a new one waits for approval, but only
   until its agent restarts: the hub offers the latest release only, so a restarted agent runs the
   plugin again once its grant is moved to the new release (a known gap).
3. **The agent installs it.** At its next heartbeat it downloads the program for its platform from
   the hub over mTLS, with its own certificate, and checks its SHA-256 against the one the hub pinned
   before it writes it, 0700, to `<data-dir>/plugins/<name>/<sha256>`. It checks the hash again
   before each start. It refuses a program bigger than 64 MB (512 MB of plugins in all), one for
   another platform, one whose hash differs, any plugin its ceiling does not allow and any release
   its grant does not pin. Taken off the ceiling, or deleted on the hub, the plugin is removed from
   the device, and its commands in flight are cancelled. Device plugins do not run on Windows yet.
4. **Run its commands** from the device page's **Plugins** card, or with MCP's `device_plugin_command`
   tool. Each one goes through policy as `device.plugin.command.read`, `.safe` or `.dangerous`, after
   the class the manifest declares, with the device as target; a command the manifest does not declare
   is denied as a dangerous one. A dangerous one from the web UI asks for the admin password again
   first, as on the hub. The hub denies a command above the plugin's class in the device's
   ceiling before it is held for approval or sent, and the agent checks it again against the manifest
   it installed and the ceiling it holds, whatever the hub decided. An agent runs at most 4 plugin
   commands at once.

| Action | Class | Actors |
| --- | --- | --- |
| `plugin.binary.upload` | dangerous | `admin`, `web` |
| `plugin.binary.delete` | safe | `admin`, `web` |
| `device.plugin.command.read` | read | `web`, `mcp` |
| `device.plugin.command.safe` | safe | `web`, `mcp` |
| `device.plugin.command.dangerous` | dangerous | `web`, `mcp` |

Any plugin grant lets whoever can upload plugins run arbitrary code on the device as the agent's
user, whatever the class: a class bounds which commands the hub may send, not what the program does.
Allow only plugins you built or read. Agents older than this release (protocol
minor 14) take no plugins: the device's cards ask to upgrade them.

On a device a plugin's discover and state messages are not relayed to the hub yet; it serves
commands only.

| | |
| --- | --- |
| `GET /api/v1/device-plugins` | The uploaded plugins, each for one platform, and `max_size`. |
| `POST /api/v1/device-plugins?os=linux&arch=arm64` | Uploads one: a multipart form, the `manifest` part first, then the `program`. Needs the password again. |
| `DELETE /api/v1/device-plugins/{id}` | Removes one. |
| `GET /api/v1/devices/{id}/plugins` | The plugins the device's ceiling allows, whether its agent installed each, their commands and what policy decides for each class. |
| `POST /api/v1/devices/{id}/plugins/{name}/commands` | Runs a command: `{"command": "turn_on", "device": "lamp", "args": {}}`. A dangerous one needs the password again (403 `reauth_required`). 409 when the plugin is not installed, 502 when it reports it failed. |

## Not yet

- A device plugin's devices and entities on the hub, and `plugin_command` steps for device plugins
  in automations.
- WASM plugins on devices (one module for every platform): a device plugin is an exec plugin, and
  an upload whose manifest says `runtime: wasm` is refused.
- WASM plugins on a Windows hub, which are not tested yet.
- Instances of one plugin are not isolated from each other: they share one module.
- Drop-in plugins in a cluster are not placed: a drop-in runs, with all its instances, on the hub
  whose data dir holds it, and its commands are not forwarded.
- The official key in a release build (until a release links it in, the official index is off;
  bundled official plugins work without it); paid plugins.
