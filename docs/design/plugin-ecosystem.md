# Plugin ecosystem: tiers, sources, API v2, schema UI, extraction

**Status:** proposal. The tiers, the WASM-only rule for community and repo-URL plugins, permissions,
schema-driven UI and the extraction of every integration were decided by the owner. The rest is
proposed here; the open questions are at the end. Related: [#74](https://github.com/gvart/hearth/issues/74)
(WASM), [#75](https://github.com/gvart/hearth/issues/75) (registry), [plugins.md](../plugins.md).

## Problem

Plugins work today, but stay a side door. There is one signed index per hub, set with a flag. Installs
are per hub and not replicated. A plugin cannot hold a secret, declare settings, or add anything to the
UI beyond devices, entities and command buttons. The only host function is `http`, so it cannot hold
a connection open. Meanwhile 11 integrations, notifications and AI sit in core: about 22,000 lines
of Go with tests, six replicated tables, about 35 policy actions and about 19 web pages and dialogs.
Each is hand-wired into the hub, the API, the UI, CA rotation and sometimes automations, runbooks and
MCP.

The goal: integrations become plugins, the core gets smaller, and anyone can write a plugin without
asking the project. Every action still goes through policy.

## Goals

- Three tiers the UI always shows: **Official**, **Community**, **Custom**.
- Permissions are the real control: declared, shown as a risk rating, enforced by the hub, and asked
  for again only when they grow.
- One API (v2) that is rich enough to rebuild every built-in integration as a plugin.
- Plugin UI is described as JSON and drawn by Hearth's own components. No plugin JavaScript.
- Installs, settings and secrets replicate across the cluster. Each plugin instance runs on one master.
- Fresh install still works offline, and the headline demo (one command, device visible in < 10 s)
  does not change: it is all core.

## Non-goals

- Device plugins (`plugins on devices`, exec, pinned in ceilings) stay as they are. Tiers do not apply.
- Paid plugins and license keys (#75, [pro-edition.md](pro-edition.md)). Official plugins are free
  and AGPL, like the integrations they replace.
- Plugin JavaScript, iframes or custom CSS in the web UI.
- Back-compat with the old integration config. Before 1.0, a moved integration simply becomes a
  plugin: re-add its connection once. This is more than settings: automation and runbook files that
  use the Kubernetes actions or the `kube_node` and `talos_node` checks must be rewritten to
  `plugin_command` and `plugin_check`, MCP clients see new tool names, and notify channels are set up
  again as notifier instances. The release notes and each docs page say so.
- Protocol 1 plugins. After P2 the hub speaks protocol 2 only, and `--plugin` is gone. The
  `pkg/sdk` API changes in a v2 note (CLAUDE.md: `pkg/` is a contract) and the four examples move to
  v2 in the same PR.

## 1. Tiers and trust

| | Official | Community | Custom |
| --- | --- | --- | --- |
| Source | `plugins/<name>/` in this repo | a PR to `plugins-index/` listing a GitHub repo | a GitHub repo URL, or a drop-in directory |
| Review | project maintainers | automated CI checks only | none |
| Signed by | official key, compiled in | community key, compiled in | nothing: pinned on first install |
| Runtime | WASM (exec allowed, see §5) | WASM only | repo URL: WASM only; drop-in: WASM or exec |
| Install | password again, `plugin.install` dangerous | password again | password again, red banner, `plugin.install` dangerous, detail `tier: custom` |
| Badge | blue **Official** | grey **Community** | red **Custom: not reviewed** |

- **The tier comes from the source, never from the plugin.** The hub records it at install. A
  manifest cannot claim a tier.
- **Names.** The official index reserves its names. The hub refuses a community or custom plugin
  whose name an official one uses, and community CI refuses one too. So an attacker cannot shadow
  `proxmox`. Names are unique per hub (per cluster, since installs replicate).
- **Two keys, apart from the release key.** The public halves of the official index key and the
  community index key are compiled into the binary, like the release key
  (`internal/release/key.go`). The official key signs in the release workflow, as the release key
  does. The community key lives in CI secrets, because CI signs community entries without a person:
  if it leaks, an attacker can forge the community tier only, never official entries.
- **Extra indexes.** An admin can still add their own index and key (today's `--plugin-index`). It
  becomes a stored setting, `plugin.index.add` (dangerous, password again), and its plugins show as
  Custom.

### Threat model delta (threat-model.md §7)

| | Threat | Mitigation |
| --- | --- | --- |
| E | A community plugin doing more than it says | WASM sandbox. Network goes only to declared hosts. Each host function is granted by the manifest and enforced by the hub. The risk rating is shown before install |
| E | An update quietly widening access | Permissions are compared as sets (see §3). Any new or wider permission needs the password again. Exec plugins never update on their own |
| S | A community or custom plugin posing as official | The tier comes from the source. Official names are reserved. The badge is always shown, including in confirm dialogs |
| T | A replayed old index hiding a revocation | The index has a rising `serial` and an `expires` date. The hub refuses a serial lower than the one it holds, and warns once the index has expired |
| T | A GitHub tag moved to a new artifact | Every source pins a SHA-256. A different artifact under the same version is refused |
| T | A GitHub repo renamed, transferred or taken over | Repo-URL and community installs pin the repo's numeric ID. A change of ID or owner stops updates until an admin confirms |
| I | A plugin leaking its secrets | Secrets are sealed at rest and never logged or audited. Their values are scrubbed from the stderr tail. Hosts are allow-listed |
| I | A notifier plugin seeing approval links | A link can only deny (guardrails.md). Only notifiers the admin picked for `approval_notify` get them |
| D | A plugin flooding the hub | Host-call budgets per function, plus today's limits on lines, rate, memory and restarts |
| R | Unclear what ran | `plugin.start` records the tier, source, repo ID, SHA-256 and granted permissions |
| E | A declared host (`api.example.com:443`) resolving to the LAN, loopback or the hub's own ports | The hub resolves the name itself and refuses loopback, link-local and its own listening addresses for static hosts. LAN addresses stay allowed for hosts the admin typed into a setting. A static name that resolves into the LAN is shown as a warning, not refused: residual risk |
| E | A revoked plugin running while the hub is offline | Not mitigated: revocation needs a fresh index. Documented as a residual risk |

Still not defended: a malicious exec drop-in, which runs as the hub's user (as today).

## 2. Sources

### Indexes

Index format 2 is today's format with these additions: `serial` (rises with every publish),
`issued_at`, `expires` (30 days), `tier` (`official` | `community`, which must match the key that
signed it), and per entry `repo` (`github.com/o/r`, plus its numeric `repo_id`), `manifest` (the v2
manifest, embedded) and `revoked`. Every index is fetched together with its `.sig`.

- **Official:** published on each release as `official-index.json` and `.sig`, with the modules as
  release assets.
- **Community:** `plugins-index/` in this repo. Each plugin is one file,
  `plugins-index/plugins/<name>.yaml`: repo, tag, asset name, SHA-256, maintainer. A PR adds or
  bumps it. CI checks that the PR author owns or maintains the repo (GitHub API), that the release
  and asset exist, that the asset's SHA-256 matches, that the manifest in the release is a valid v2
  manifest with WASM runtime, that the name is free and not official, and that the module loads in
  wazero. On merge, a workflow builds `index.json`, bumps the serial, signs it with the community key
  and publishes it as a release asset of a rolling `plugins-index` tag. No server. The owner may
  move this to its own repo later; only the URL compiled into the hub changes.
- **Refresh:** the hub reads the indexes when an admin opens **Browse**, on install or update, and
  every 12 h while any plugin from that index is installed. Bundled official plugins need no index
  (§5). The official index is also read every 12 h whenever any non-bundled plugin is installed,
  whatever its tier, because only it can revoke a community or custom module by SHA-256. The refresh
  is outbound traffic: see open question 2.

### Repo URL (Custom)

`hearth plugin install github.com/owner/repo[@tag]`, or **Add from URL** in the UI.

1. The hub calls the GitHub API for the release (latest, or the tag).
2. It looks for the asset `hearth-plugin.yaml` (the v2 manifest), and the module that manifest names
   (`module: x.wasm`), in the same release. If the manifest is missing, or the module is not WASM, it
   refuses.
3. It downloads both, computes the SHA-256 and shows the review: tier Custom, repo, repo ID, tag,
   SHA-256, permissions and risk.
4. On confirm (password again) it pins `repo_id`, tag and SHA-256.
5. Updates check for newer releases of the same `repo_id` and show the permission diff.

### Drop-in directory (Custom)

`<data-dir>/plugins.d/<name>/` holds `hearth-plugin.yaml` plus a module or program.

- The hub runs today's trust checks (`internal/plugins/trust_unix.go`): owned by the hub user or
  root, not writable by others, all the way up.
- It scans the directory at start, and on `hearth plugin reload` or **Rescan** in the UI. It does not
  watch files: that would need a new dependency, and a rescan is enough.
- A new directory shows as **Found, not enabled**. Enabling it is `plugin.install` (custom, password
  again) and pins the digest of manifest and program. If the files later change on disk, the plugin
  stops and shows **Changed on disk: approve again**.
- This is the only way to run a third-party **exec** plugin. Its risk is always High: the network
  allow-list cannot be enforced on a native process.
- `--plugin` (manifest path) goes away, replaced by drop-ins (pre-1.0, no shim).
- What stays in core and is not a plugin: `--dhcp-leases` (files on the hub host), network discovery,
  and the Talos agent DaemonSet (it is the agent).

### Revocation

Each index carries `revoked: [{name, versions | sha256, reason}]`. On refresh the hub stops every
matching plugin, marks it `Revoked: <reason>` and audits `plugin.revoke` (actor `hub`). A revoked
plugin can be removed, or replaced by a version that is not revoked. It cannot be started again.
The official index may revoke any tier's plugin by SHA-256 (for example a known-malicious module);
the community index only its own entries.

### Updates

- WASM: never automatic. **Update** shows the version, changelog link and permission diff. If
  permissions did not grow, the confirm is a plain confirm (still `plugin.update`, dangerous, but no
  password). If they grew, it asks for the password again and lists exactly what is new.
- Exec: always manual, always with the password, as the digest changes.
- Bundled official plugins move with the hub release. An upgrade whose bundled version needs more
  permissions holds that plugin at **Update needs approval** and keeps the old version running until
  then.

### Cluster

| Table | Kind | Holds |
| --- | --- | --- |
| `plugin_installs` | global, critical | name, tier, source, repo ID, version, SHA-256, manifest digest, granted permissions, enabled, by whom |
| `plugin_instances` | global, critical | plugin, instance ID, plain settings, secret fields sealed, hosts granted from settings |
| `plugin_kv` | global | the instance's key/value store, written by its running master only |
| `plugin_devices` | global | the devices and entities an instance reports, and their last state (coalesced) |
| `plugin_indexes` | global | extra indexes and keys, and the last serial seen of each |

- **Only masters run hub plugins.** Secrets are sealed with a key derived from the CA key (as for
  kubeconfigs today), so only masters can open them. Storage-only members hold only ciphertext.
  The tables are global, not master-only like `masterTables`, because their rows grant no access by
  themselves (a sign-in or a token would): they are ciphertext and settings, and keeping them on
  storage members keeps them durable, as `kube_clusters` and `device_plugins` are today. A storage
  member cannot forge them: members take global rows only from a peer that proved it holds the CA
  key (`internal/cluster/replauth.go`).
- **One master per instance.** Each instance runs on the master that owns
  `plugin/<name>/<instance>` on the ring of live masters (the mechanism automations use,
  `internal/cluster/apnode.go`'s `OwnerOf`, and the singletons of `cmd/hearth/hub_ap_loops.go`). If
  that master dies, the instance moves. Commands, views and log streams for an instance on another
  master are forwarded over the masters' mutual TLS, as device calls are. During a split, both sides
  may run it, as for Beszel today: accepted.
- **Module bytes** are not in the store. Each master gets them by SHA-256: from its own binary
  (bundled), from another master over mTLS (as `device_plugins` does), or from the source URL. It
  checks the hash every time.
- **Drop-ins** are per host. An instance of a drop-in plugin runs only on masters holding the same
  digest; the ring is narrowed to them.
- **CA rotation** re-seals `plugin_instances` secrets with the new key, in `cmd/hearth/carotation.go`'s
  list, like the integrations' secrets today.

## 3. Plugin API v2

### Manifest v2

```yaml
manifest: 2
name: proxmox
version: 1.0.0
runtime: wasm                 # or exec (official or drop-in only)
module: proxmox.wasm
memory: 64                    # MiB
kinds: [integration]          # integration, notifier, metrics-source, discovery-source, llm
instances: many               # one | many: one module instance per configured connection
permissions:
  net:
    - setting: url            # the host:port of this settings field, granted per instance when saved
      tls: true
  inventory: write            # report devices and entities
  metrics: write              # push samples to the built-in metrics store
  kv: 256KiB
  events: [device.online, device.offline]
  devices: read
  notify: send
settings:                     # JSON Schema subset: object, string, number, boolean, enum, array of string
  type: object
  required: [url, token]
  properties:
    url:   {type: string, format: url, title: Server URL}
    token: {type: string, secret: true, title: API token}
    tls:   {type: string, enum: [system, ca, fingerprint], default: system}
    fingerprint: {type: string, title: Certificate SHA-256, visible_if: {tls: fingerprint}}
commands:
  - name: guest_stop
    class: dangerous
    description: Stop a guest
    dry_run: true             # the hub may send dry_run and show the plan first
    args: {type: object, properties: {vmid: {type: integer}}, required: [vmid]}
ui: {...}                     # §4
```

- **Permissions are atoms:** `net:host:port`, `net:setting:url`, `inventory:write`, `kv:<size>`,
  `events:<name>`, `devices:read`, `notify:send`, `metrics:write`, `command:<name>:<class>`, and
  `runtime:exec`. **"Grew"** means a new atom, a larger `kv` or `memory`, or a command whose class
  went up. Removed atoms never prompt.
- **User-supplied endpoints.** A manifest cannot know the user's Pi-hole address, so `net: setting:`
  grants whatever host:port the admin types into that field. Saving the instance shows it as **will
  reach 10.0.0.5:443**. No wildcards and no CIDRs, as today.
- **Risk rating**, computed by the hub, with its reasons listed:
  - **High:** exec runtime; a dangerous command; or `devices:read` or `events` together with any
    static internet host (a way to send your inventory out).
  - **Medium:** secrets, safe commands, or a static internet host.
  - **Low:** the rest (read-only, LAN hosts from settings).
- **Instances.** Each configured connection (a Proxmox server, a ntfy topic) is one instance, running
  as its own module instance with its own settings, secrets, KV and devices. This is simpler than one
  module juggling many connections: a crash stays inside one connection, and secrets do not mix.
- **Secrets** are fields with `secret: true`. Each value is sealed on its own with AES-GCM, using a
  key from the CA key (purpose `hearth plugin secret v1`, with the instance ID and field as associated
  data). The API never returns a secret: the UI shows **set** with a **Replace** button. Secrets are
  never logged, audited or exported in clear, and the hub scrubs their exact values from the stderr
  tail. The plugin gets them in its `configure` message: it is trusted with its own credentials,
  and nothing else.

### Lifecycle actions

| Action | Class | Actors | Notes |
| --- | --- | --- | --- |
| `plugin.install`, `plugin.update` | dangerous | `admin`, `web` | password again; an update whose permissions did not grow needs no password |
| `plugin.remove` | safe | `admin`, `web` | stops every instance, deletes its rows and secrets |
| `plugin.enable` / `plugin.disable` | dangerous / safe | `admin`, `web` | |
| `plugin.instance.create`, `plugin.instance.update` | dangerous | `admin`, `web` | password again: it stores credentials and grants the hosts typed into `net: setting:` fields. Changing such a field is a new grant and is shown as one. Today's `kube.cluster.add` and `proxmox.server.add` are safe; this is stricter on purpose |
| `plugin.instance.remove` | safe | `admin`, `web` | |
| `plugin.view` | read | `web`, `mcp`, `guest` (panels) | one decision per page load or MCP call, not per poll; audited as other reads are |
| `plugin.stream` | read, or the class a section declares | `web`, `mcp` | log-style streams, as `kube.pod.logs` (read) today |
| `plugin.index.add` / `plugin.index.remove` | dangerous / safe | `admin`, `web` | |
| `plugin.revoke` | dangerous | `hub` (fixed) | the hub stopping a revoked plugin |
| `plugin.command.read`, `.safe`, `.dangerous` | as today | the command's `actors` | |

### Host functions

Same ABI as today (`hearth.call` and `hearth.reply`). Policy decides each grant at `plugin.start`
from the manifest and the instance's settings: the manifest is the grant, as today. What changes is
when each call is audited.

| Function | Grant | Class | Audit |
| --- | --- | --- | --- |
| `http` (today's, plus TLS modes and client cert below) | `net` | safe | one decision per call; denials audited at once; allowed calls rolled up into one `plugin.host.net` entry per instance, host and hour (counts, bytes, errors) |
| `net.dial`, `tls.dial`, `net.write`, `net.close` | `net` | safe | connection open and close audited (host:port, duration, bytes); no entry per write |
| `inventory.put` | `inventory: write` | safe | not audited: it is the plugin's data, like agent facts; counted in status |
| `metrics.put` | `metrics: write` | safe | not audited; at most 1,000 samples a minute |
| `kv.get`, `kv.put`, `kv.delete`, `kv.list` | `kv` | safe | not audited; quota enforced |
| `notify.send` | `notify: send` | safe | audited per send, as `automation.notify` |
| `events.subscribe` | `events` | read | audited once at start; events then arrive on stdin |
| `devices.list`, `devices.get` | `devices: read` | read | audited once at start. Gives names, kinds, addresses, facts and online state: never logs, secrets, audit or terminal data |

There is no host function to run anything on a device, to call another plugin, or to read files.
A plugin acts on the systems it talks to; anything that touches Hearth devices goes through an
automation.

**TLS** (`tls.dial`, `http`): the hub does the handshake. The mode is `system`, `ca` (PEM from a
setting), `fingerprint` (SHA-256, as OpenWrt does today) or `insecure` (only if a settings field the
admin set says so, shown in the risk). An optional client certificate and key can be named by secret
fields, for Talos and kubeconfigs. `alpn` is passed through (`h2` for Talos). Today's 10-calls-a-second
cap becomes a budget per function: `net.write` 200/s, the others 10/s.

### Long-lived connections in WASM

wasip1 has no outbound sockets, and wazero polls only files and stdin, not sockets. So the module
cannot block on a socket: it runs one thread, and a blocking host call would freeze it, commands
and pings included. The design keeps every host call short and sends incoming bytes as messages on
stdin, which the SDK already polls without blocking:

- `net.dial` / `tls.dial` return a handle at once. `{"type":"io","conn":3,"event":"open"}` follows,
  or `"error"`.
- Bytes arrive as `{"type":"io","conn":3,"data":"<base64>"}` and the end as `"eof"`. Flow control: the
  hub reads up to 256 KiB ahead per connection, then waits until the plugin acks what it consumed
  (`net.ack`).
- `net.write` queues bytes and returns at once; it fails with `busy` if 256 KiB are already waiting.
- Up to 16 connections per instance. A connection idle for longer than its declared `idle` (default
  5 min) is closed.

The Go SDK wraps a handle in a `net.Conn`, so plugin code uses `net/http` with a custom
`DialContext`, `x/net/http2` for Connect/gRPC, or `flynn/noise` for ESPHome, unchanged. Kubernetes
watches and pod logs are long HTTP responses on such a connection. This has to be proven in the P2
spike: Go's `net/http` client on wasip1 over a custom dialer, and HTTP/2 through it.

### Protocol v2 (WASM and exec)

The same JSON lines; v1 messages keep their meaning. New messages:

| Direction | Message | For |
| --- | --- | --- |
| hub → plugin | `configure {instance, settings}` | settings and secrets, at start and on change |
| hub → plugin | `command {…, dry_run}` | as v1; a `result` may now carry `data` (JSON) and `outcome: done \| unknown \| partial` (Kubernetes' "write outcome unknown" and "drain incomplete") |
| hub → plugin | `view {id, view, params}` | the data of a UI section (§4); reply `view.data` |
| hub → plugin | `stream.open {id, view, params}` / `stream.close` | log-style views; the plugin sends `stream.line` |
| hub → plugin | `notify {channel, title, body, actions}` | notifier kind |
| hub → plugin | `metrics.query {device, metric, from, to, step}` | metrics-source kind |
| hub → plugin | `hosts {}` | discovery-source kind: the network hosts it knows (MAC, IP, name, vendor) |
| hub → plugin | `complete {messages, max_tokens}` | llm kind; the input is already redacted by the hub |
| hub → plugin | `event {name, device, …}`, `io {…}` | subscriptions, connections |
| plugin → hub | `call {id, fn, req}` → `call.result` | exec plugins only: the host functions above, minus `net` and `tls`. An exec plugin has its own network, which cannot be restricted: one more reason its risk is High |

Exec plugins get the same API over stdio. WASM plugins use `hearth.call` for host functions and stdin
for everything else.

`plugin_devices` rows carry **link keys** (`mac`, `ip`, `hostname`, `serial`, `k8s_node`) and the
core links them to Hearth devices in one place. This replaces the separate matching code in
`internal/integrations/kubernetes/link.go`, Beszel and Prometheus.

### What core gives back

Integrations call core today, and core calls them. The API above replaces each link:

- **Automations and runbooks:** the existing `plugin_command` action, plus `plugin_check` (a `read`
  command whose `data` the step's condition reads), with `outcome: unknown` mapped to today's "outcome
  unknown" handling in `internal/automation/runbook_engine.go`. New trigger: `plugin_state` (an
  entity's state changed).
- **MCP:** generic `plugin_command` (with each command's `args` schema as its input schema) and
  `plugin_view`. These replace the Kubernetes tools in `internal/mcpserver/tools.go`.
- **Metrics:** `internal/hub/metrics.go` asks a metrics-source instance first if one claims the
  device, then falls back to built-in metrics. Charts, metric triggers, MCP `device.metrics` and AI
  explain keep working.
- **Notifications:** a channel is a notifier instance. `automation.notify`, approval links and backup
  notices send through it.
- **AI:** redaction (`internal/ai/redact.go`) and prompt building stay in core: a plugin must never
  see unredacted data, and moving them out would mean giving the plugin `devices:read` plus logs and
  audit. Only the provider transport (OpenAI-compatible, Anthropic) becomes an `llm` plugin.
- **Policy granularity:** `policy.yaml` matches actor and class, not action names
  ([guardrails.md](../guardrails.md#policy-file)), so moving `kube.node.drain` to
  `plugin.command.dangerous` with target `kubernetes/<instance>/drain` keeps its class. But today
  each action also has its own set of actors (`internal/policy/policy.go`): `kube.node.delete` is
  automation only, Proxmox guest stop and reboot are web only, `kube.read` is MCP only. So a v2
  command declares `actors` (a subset of `web`, `automation`, `mcp`; default all), and the hub
  denies any other actor before policy runs. The official plugins copy today's sets. Audit searches
  by the old action names change: noted in the release notes.

## 4. Schema-driven UI

A manifest's `ui` declares **pages** and **device panels** made of **sections**. Each section names a
component and the `view` the plugin answers with its data.

```yaml
ui:
  nav: {label: Proxmox, icon: server}          # icon from Hearth's own set
  pages:
    - id: overview
      title: Guests
      sections:
        - {type: stats, view: summary, poll: 30s}
        - type: table
          view: guests
          live: true                            # the plugin pushes view.update
          columns:
            - {field: name, title: Name, link: device}   # to the linked Hearth device
            - {field: status, title: Status, format: status}
            - {field: mem, title: Memory, format: bytes}
          row_actions:
            - {command: guest_stop, args: {vmid: "{{row.vmid}}"}, label: Stop}
  device_panels:
    - {match: {plugin_device: true}, sections: [{type: card, view: guest}, {type: chart, view: cpu}]}
```

| Component | Data the view returns |
| --- | --- |
| `form` | none: drawn from `settings`; used for the instance's settings and command args |
| `card` | `{fields: [{label, value, format}]}` |
| `stats` | `[{label, value, format, status}]` |
| `table` | `{rows: [...], total}`; columns sort and filter on the client; up to 5,000 rows |
| `chart` | `{series: [{name, points: [[t, v]]}], unit}`; line, area or bar |
| `logs` | a stream (`stream.open`); drawn by today's `LogViewer` |
| `text` | plain text, never HTML or Markdown links |

**Formats:** `bytes`, `percent`, `duration`, `time`, `status` (ok, warn, error, unknown), `number`.

**Safety:** every string is rendered as text. Links are allowed only to `http(s)` URLs, open with
`rel="noopener noreferrer"`, and show the host. Each view reply is capped at 1 MiB. A view or field
the component does not know is dropped and logged once.

**Routes and nav:** the Integrations page (`#/integrations`) lists installed plugins and their
instances, with their tier badge and state, built from the API instead of the hard-coded list in
`web/src/integrations.ts`. A plugin's pages are at `#/integrations/<plugin>/<instance>/<page>`, under
the Integrations sheet, not as new top-level nav items. Device panels show on a device's page when
one of that plugin's devices is linked to it. Platforms (today Kubernetes, Proxmox, ESPHome) becomes
the plugins of kind `integration` that report hosts.

**Actions:** a row action or button is a manifest command. It goes to
`POST /api/v1/plugins/{name}/instances/{id}/commands`, through policy with the manifest's class:
confirm, hold for approval, or deny, as `PluginCommandDialog` does today. The confirm dialog shows the
plugin's tier badge, the command, its class and the target, all from the manifest, apart from the
plugin's own text. `dry_run` commands show the plan first.

## 5. Official plugins: packaging

- **Source:** `plugins/<name>/` in this repo, one Go `main` package each, importing only `pkg/sdk`
  and the standard library (a lint rule refuses `internal/` imports). AGPL-3.0, as today. The mocks
  that exist now (`pvemock`, `unifimock`, `esphomemock`…) move with them as test servers.
- **Build:** `task plugins:build` (GOOS=wasip1 GOARCH=wasm) runs in goreleaser's `before` hooks, next
  to the web build. The release publishes each `.wasm`, `official-index.json` and its `.sig`, signed
  with the official key.
- **Recommendation: bundle them in the binary.** Each module is gzipped and embedded with `embed.FS`
  (`internal/plugins/bundled`). On a fresh hub they show as **Available: Official**. Turning one on
  needs no network, works air-gapped, and the version always matches the hub. Bundled modules are
  trusted as part of the signed release binary. The official index is only used for updates between
  releases and for revocation.
  - Cost: Go wasip1 modules are about 3–8 MB each, roughly a third of that gzipped. That is an
    estimate of 15–25 MB for all of them, minus the integration code leaving core. The agent is the
    same binary, but embedded data is not touched at init, so idle RSS should not move
    ([agent-memory-budget.md](agent-memory-budget.md)); the download and the peak do grow.
  - **Gate:** P4 measures it. If the release archive grows by more than 15 MB, or `TestAgentIdleRSS`
    fails, ship them instead as `hearth-plugins_<version>.tar.gz` next to each release. `install.sh`
    fetches that for hubs, and `hearth plugin bundle import <file>` serves air-gapped labs. TinyGo
    could shrink the modules, but its support for `encoding/json` and reflection makes it a risk;
    try it only if the gate fails.
- **Exec official plugins:** allowed by the tier rules, but none planned. Kubernetes is the only
  candidate (§6).
- **Demo:** unchanged. Enrolling a device and showing it is core, and no plugin runs until an
  instance is configured. A disabled plugin costs nothing.
- **First-run suggestions:** discovery already classifies hosts (`internal/discovery/classify.go`:
  `_esphomelib._tcp`, vendors, names such as `openwrt` or `unifi`). Extend it with ports (Proxmox
  8006, Pi-hole). A found Pi-hole, Proxmox, UniFi, OPNsense or ESPHome host shows **Add the
  Proxmox plugin for 10.0.0.5?** on the Network page and in Integrations. One click opens the instance form with the URL filled in. A kubeconfig or talosconfig found next to
  `hearth hub` at install is offered the same way.

## 6. Extraction plan

The order runs from least coupled to most. Every PR deletes the old package, its tables (from
`globalTables` in `internal/store/partition.go`), its policy actions, flags, API routes and web
pages, and ports its tests to the plugin against the same mock.

| # | Integration | Kind | Needs from API v2 | Runtime | Risk | Replaces |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | Pi-hole | discovery-source | http, secret | WASM | low | `--pihole-*` flags; feeds `network.import` |
| 2 | NetAlertX | discovery-source | http, secret | WASM | low | `--netalertx-*` flags |
| 3 | Beszel | integration, metrics-source | http, secret, inventory, link keys | WASM | low | `--beszel-*`, `beszel.read`, `BeszelSystems.tsx` |
| 4 | Notifications (ntfy, Telegram: two plugins) | notifier | http, secret, notifier kind | WASM | medium: approvals ride on it | `notify.yaml` doc, `notify.test`, `NotificationsPage.tsx`, `internal/notify` |
| 5 | Prometheus | metrics-source | http, metrics.query, link keys | WASM | medium: charts, triggers, MCP, AI | `--prometheus-url`, `internal/hub/metrics.go` wiring |
| 6 | AI providers (one `llm` plugin per API style) | llm | http, secret, llm kind | WASM | medium | the `ai` config doc's provider part, `AISettings.tsx` provider form |
| 7 | OpenWrt | integration, discovery-source | http, TLS fingerprint, inventory, commands, schema UI | WASM | medium | `openwrt_routers`, `openwrt.*`, `OpenWrtPage.tsx`, `AddOpenWrtDialog.tsx` |
| 8 | OPNsense | same | same | WASM | medium | `opnsense_firewalls`, `opnsense.*`, two pages |
| 9 | UniFi | same | same | WASM | medium | `unifi_controllers`, `unifi.*`, two pages |
| 10 | Proxmox | integration | http, inventory, dangerous commands with dry run, tables, charts | WASM | medium | `proxmox_servers`, `proxmox.*`, three pages and dialogs |
| 11 | ESPHome | integration | tcp, long-lived connection, Noise in module, live state, mDNS suggestion | WASM | medium-high | `esphome_devices`, `esphome.*`, two pages |
| 12 | Talos | integration | tls.dial with client cert and `h2`, Connect in module, `plugin_check` | WASM | high | `--talos*` flags, `talos.read`, the runbook `talos_node` check |
| 13 | Kubernetes | integration | everything: watches, log streams, dry-run plans, `outcome`, `plugin_check`, MCP via generic tools, large memory | WASM (exec fallback) | **high** | `kube_clusters`, 12 `kube.*` actions, automation kube actions, runbook `kube_node`, MCP kube tools, `KubernetesPage`, three dialogs |

Steps that come first, inside P2 (not in any integration PR):

- **Move the Sealer** out of `internal/integrations/kubernetes/seal.go` into its own core package.
  ESPHome, Proxmox, UniFi, OpenWrt, OPNsense, notify, runbooks and audit keys all use it today.
- **Generic device linking** from link keys (see §3).

Flags:

- **Kubernetes is too costly to do early and may not fit WASM.** It is about 4,900 lines. A
  1,000-pod cluster's cache may need hundreds of MiB inside the module, and every message is JSON
  through stdin. Do it last, after a memory and CPU spike in P2 on a real cluster (the homelab
  Talos cluster, read-only). If WASM is too heavy, ship it as the one **official exec** plugin. That
  is allowed by the tiers, but it loses the sandbox, so its risk shows High.
- **Talos and Kubernetes are the headline.** CLAUDE.md names k8s and Talos nodes first. Moving them
  out must not make them harder to find: they are bundled, suggested at first run, and their docs
  stay in Getting started.
- **Notifications carry approvals.** If the notifier plugin is broken, approvals still work in the
  UI, and the Approvals page says the phone channel is failing. Migrate it only once plugin restarts
  and status are solid.
- **Backups stay in core** (the owner's open item). A fresh hub must be able to restore from S3
  before any plugin is installed or any secret can be opened. The S3 client (`internal/s3`) is small
  and stdlib-only, and archives that may hold the CA key should not pass through third-party code.
  A `backup-target` kind can come later for other targets (SFTP, B2), never as the only restore path.

## 7. Iterations

Every iteration is one PR or a few small ones. Each keeps `task test`, `task lint`, `task test:web`
and `task e2e` green.

**P1: Sources and tiers.** Index format 2 (serial, expiry, tier, revoked); the official and community
keys compiled in; extra indexes as stored settings; repo-URL install; `plugins.d` drop-ins replacing
`--plugin`; tier badges; revocation; `plugin_installs` replicated, installed by every master; the
`plugins-index/` directory with its CI checks and signing workflow. Runs today's v1 WASM plugins.
Done when:
- a community index with a lower serial than the stored one is refused (test), and an expired one warns;
- a revoked SHA-256 stops a running plugin within one refresh and audits `plugin.revoke`;
- repo-URL install pins repo ID and SHA-256, and a changed asset or repo ID is refused (negative tests);
- a drop-in changed on disk stops and asks for approval again; a group-writable one is refused;
- a community or custom plugin with an official name is refused;
- an install on one master runs on another master after the first is killed (`task e2e:cluster`);
- a PR adding a bad entry to `plugins-index/` fails CI.

**P2: API v2 and SDK.** Manifest v2, permission atoms, risk rating, re-prompt on growth; instances;
sealed secrets (Sealer moved to core, CA rotation re-seals them); placement on the master ring with
forwarding; host functions; async connections; protocol v2 for WASM and exec; plugin kinds; link
keys; `plugin_check`, `plugin_state` and generic MCP tools; `pkg/sdk` v2 (handles as `net.Conn`). Start
with a spike: `net/http` and HTTP/2 over SDK connections in wasip1, and a Kubernetes watch of 1,000
pods (memory, CPU). Done when:
- an update with a new permission atom needs the password, and one without does not (tests);
- a secret never appears in the API, the logs, the audit or the stderr tail (test that greps all of them);
- a module reaching a host outside its grants is denied and audited;
- a plugin holding a long-lived TCP stream still answers ping and commands on time;
- the risk rating is High for exec, and for `devices:read` together with an internet host;
- the spike's numbers are written into this note.

**P3: Schema UI.** The components, routes, the Integrations page from the API, device panels, row
actions through policy, the settings form with secret fields. It can start in parallel with P2 once
the `ui` JSON is frozen, using fixture plugins. Done when:
- the go-wasm-lamp example gets a page, a table with a row action and a device panel, with no web
  code of its own;
- a held command waits for approval from a row action;
- `<script>` and `javascript:` URLs in view data render as text (test);
- `task test:web` covers the view-model parser.

**P4: Official packaging.** `plugins/`, `task plugins:build`, the goreleaser hooks, the signed
`official-index.json`, bundling and the size gate, first-run suggestions. It can run in parallel with
P3. Done when:
- `task release:snapshot` produces the modules and a verifiable official index;
- the archive growth and `TestAgentIdleRSS` are measured and within the gate (or the separate-archive
  fallback is in place);
- a fresh hub with no network can turn on a bundled plugin.

**P5 and on: one PR per integration**, in the order of §6. Pi-hole, NetAlertX and Beszel can run in
parallel once P2 lands. Notifiers and AI can run in parallel with each other. OpenWrt, OPNsense and
UniFi in parallel after P3. Proxmox next, then ESPHome, then Talos, then Kubernetes alone. Each PR is
done when:
- the plugin passes the old package's tests, ported to the same mock;
- the old package, tables, actions, flags, routes and pages are gone, and `globalTables` and
  `carotation.go` no longer name them;
- its docs page describes the plugin, says the old config must be re-added once, and the threat model
  and `docs/plugins.md` are updated;
- `task e2e` still shows a device in < 10 s.

## Open questions for the owner

1. **Audit roll-up for network calls.** Today every `http` call writes two audit entries. This note
   proposes one decision per call, denials audited at once, and allowed calls rolled up per host per
   hour, with connections audited at open and close. Commands stay audited one by one. Acceptable
   under "every action audited"?
2. **Index refresh is outbound traffic.** Proposed: only while a plugin from that index is installed,
   or when Browse is opened; `--plugin-index-refresh off` turns it off (and with it, revocation). Fine,
   or opt-in like telemetry?
3. **Revocation override.** Proposed: none; a revoked plugin can only be replaced. An air-gapped lab
   may want "run it anyway" with the password. Allow it?
4. **Bundled or separate archive** if the size gate fails, and what the gate should be (15 MB proposed).
5. **Kubernetes:** official exec if WASM is too heavy, or keep it in core until 1.0?
6. **Official plugin license:** AGPL (proposed, same as today) or Apache-2.0, so others can fork them
   into closed plugins.
7. **Community key in CI:** acceptable that a leaked CI secret can forge community entries (never
   official ones)? The alternative is a maintainer signing each merge by hand.
8. **When to move `plugins-index/`** to its own repo or org.

## Decisions

The owner's answers to the questions above:

1. **Audit roll-up:** accepted. Allowed network calls are rolled up per host per hour; denials and
   commands stay audited one by one.
2. **Index refresh:** only while a plugin from that index is installed, or when Browse is opened;
   `--plugin-index-refresh off` turns it off.
3. **Revocation override:** none.
4. **Size gate:** 15 MB; a separate plugins archive is the fallback.
5. **Kubernetes:** an official exec plugin if WASM is too heavy.
6. **Official plugin license:** AGPL-3.0-only.
7. **Community key:** signed in CI with a key held in a protected GitHub environment.
8. **`plugins-index/`:** stays in this repo for now.
