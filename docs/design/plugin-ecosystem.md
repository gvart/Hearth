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
| E | A declared host (`api.example.com:443`) resolving to the LAN, loopback or the hub's own ports | The hub checks the address each dial of a static host connects to (DNS rebinding included) and refuses loopback, link-local, unspecified, multicast and its own listening addresses, audited. Hosts the admin typed into a setting are not checked. A static name that resolves into the LAN is shown as a warning, not refused: residual risk |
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
  `events:<name>`, `devices:read`, `notify:send`, `metrics:write`, `command:<name>:<class>`, `kind:<kind>`, and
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
| `plugin.readme` | read | `web` | the README of an installed plugin's package, or one of its images, by digest; audited once per README read, each image decided only |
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
| `http` (today's, plus TLS modes and client cert below) | `net` | safe | one decision per call; denials audited at once; allowed calls rolled up into one `plugin.host.net` entry per plugin, host and hour (counts, bytes, errors): an `http` call names no instance, and the instances of one module share it |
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

#### Spike results

**Verdict: it works.** HTTP/1.1, HTTP/2, and gRPC with trailers all run over a host-dialled handle,
with the client certificate held by the host. Talos fits the model as designed, except for the
`net.write` budget. Kubernetes fits after the changes listed at the end.

**Setup.** The prototype was a throwaway, not committed. The guest is a Go 1.26.6 `GOOS=wasip1`
module. The host is wazero 1.12 in compiler mode, set up as `startWasm` is: a real pipe on stdin,
a memory cap, and the module stopped when its context is cancelled. The host played the hub's part
of the handle model: `net.dial` returns at once, `open`, `eof` and data events arrive on stdin, and
`net.write` queues. It did the TLS 1.3 handshake itself, with the client certificate and ALPN. The
fake server ran in a separate process, required a client certificate, and offered `h2` and
`http/1.1`. Its pods are realistic at 3.9 KB of JSON each (3.8 MiB for 1,000). The Kubernetes run
sends 1,000 `ADDED` events, then 2,000 `MODIFIED` events at 200 a second, and the plugin keeps a
cache of all of them. The Talos run makes 200 unary calls back to back, then reads a server stream
of 2,000 messages at 500 a second, using the connect-go client and raw codec of
`internal/integrations/talos`. A ping went to the module every 20 ms throughout.

Everything ran on an Apple M2 Pro (darwin/arm64). It was not run on a Raspberry Pi or a real
cluster; expect a Pi 4 to be several times slower.

Three inbound paths were compared:

- **json:** as designed above, base64 in `io` JSON lines decoded with `encoding/json`.
- **fast:** the same lines, parsed by hand in the SDK.
- **pull:** a `readable` event on stdin, then a `net.read(conn, buf)` host call that copies into
  module memory.

**What works, per protocol:**

- **HTTP/1.1 watch.** `net/http` with a custom `DialContext` returning the handle as a `net.Conn`,
  and an `http://` URL, because the host already did TLS. It works.
- **HTTP/2.** `x/net/http2` is not needed. `http.Transport{Protocols: UnencryptedHTTP2 only}`
  speaks h2 with prior knowledge over the handle, and the host's TLS negotiates `h2`. The `open`
  event should carry the ALPN the host negotiated (`{"event":"open","alpn":"h2"}`), so the SDK can
  refuse a mismatch. It works.
- **gRPC (Talos).** Connect's `WithGRPC` over that client, unary and server streaming. Trailers
  arrive. It works on all three paths. On the json path as designed, with stop on cancel on and no
  yields: unary p50 1.1 ms (p99 2.8 ms), stream p50 0.26 ms, ping p99 0.8 ms, 19 % CPU, 14.5 MiB
  of module memory.
- **TLS in the module** (`crypto/tls` with the client certificate, over a raw handle) also works:
  the first call takes 17 ms, handshake included, against 6 ms with host TLS. Host TLS stays the
  design, because the key never enters the module.

**Inbound transport:** the time to take in one 3.8 MiB initial watch body, with the module
discarding it.

| Inbound path | Stop on cancel on (today) | Stop on cancel off |
| --- | --- | --- |
| json (as designed above) | 1.22 s | 0.21 s |
| fast | 0.16 s | 0.05 s |
| pull | 0.05 s | 0.06 s |

**Kubernetes watch:** 1,000 pods, then 2,000 events at 200 a second. The fast and pull paths, with
the yields of finding 4, come out within 10 % of each other: the column "on" is fast and pull, the
column "off" is pull.

| | Stop on cancel on (today) | Stop on cancel off |
| --- | --- | --- |
| Initial 1,000 pods, h1 / h2 | 2.4–3.0 s / 2.6–3.3 s | 0.40 s / 0.45 s |
| CPU over the 10 s run (host and module) | 8.3–9.1 s (71–80 % of a core) | 2.4 s (23 %) |
| CPU per event after the initial list | about 3 ms | about 1 ms |
| Event latency p50, h1 | 3.0 ms | 1.0 ms |
| Event latency p50, h2 | 0.35–0.39 s: the module falls behind | 1.0 ms |
| Event latency p99 (the backlog behind the initial list) | 0.7–2.8 s | 85–284 ms |
| Ping round trip, p99 / max | 8–43 ms / 66 ms | 2 ms / 9 ms |
| Module linear memory, high-water (typed cache) | 14–20 MiB | 14–20 MiB |

On the json path as designed (h2, stop on cancel on, no yields), the initial list takes 4.7 s, the
run takes 98 % of a core, and ping p99 is 234 ms.

- **Module memory.** Module memory never shrinks, so the high-water mark is the cost.
  - An idle module that links `net/http`, `crypto/tls` and connect starts at about 11 MiB.
  - The spike's typed cache holds one kind, pods, with eight fields: name, namespace, node, phase,
    ready, restarts, images and IP. For 1,000 pods it peaks at 19 MiB on h2, and at 22.5 MiB for a
    single 3.8 MiB `LIST`. A cache of `map[string]any` peaks at 61.5 MiB.
  - At 5,000 pods the typed cache peaks at 25 MiB, and the unstructured one at 197 MiB.
  - The smallest memory limit that passes the watch, the list and gRPC is 24 MiB; 16 MiB runs out.
  - The real plugin caches more kinds and fields than this (see `internal/integrations/kubernetes`),
    so its `memory` must be measured, not taken from these numbers.
- **Host memory: compiling is the cost.** The host process's resident memory (RSS) goes from
  29 MiB to 200 MiB when wazero compiles the 15.5 MiB module. After a GC and `FreeOSMemory` it stays
  at 205 MiB. The interpreter peaks at 348 MiB. Running a module then adds little: 2 MiB for the
  typed watch or gRPC. The unstructured cache took it to 360 MiB, because growing linear memory
  copies it. These are darwin numbers, and darwin may count freed pages late; measure on Linux and a
  Pi in P2. If they hold, every enabled module of this size costs a hub about 170 MiB, and §5's
  "a disabled plugin costs nothing" stays true only while it is disabled.
- **Interpreter** (wazero without its compiler, stop on cancel on), the worst case. Kubernetes does
  not fit: the initial list takes 17 s, and events fall 8 s behind at 200 a second. Talos does fit:
  unary p50 6.5 ms, stream p50 1.2 ms.

**Talos:** 200 unary calls and a stream of 2,000 messages, with host TLS and a client certificate.

| | json, on | pull, on | pull, off |
| --- | --- | --- | --- |
| Unary p50 / p99 | 1.1 / 2.8 ms | 0.90 / 2.7 ms | 0.42 / 1.1 ms |
| Stream message p50 / p99 | 0.26 / 0.61 ms | 0.40 / 2.6 ms | 0.26 / 2.2 ms |
| CPU | 19 % | 26 % | 17 % |
| Peak calls a second | `net.write` 406 | `net.write` 409, `net.read` 996 | `net.write` 372, `net.read` 1,280 |

The peaks come from 200 unary calls back to back. A Talos plugin polling a few nodes makes far
fewer calls, but a burst like this is what a budget per second has to allow.

**Findings that change the model above:**

1. **The cost is `encoding/json` on each data line, not base64.** With stop on cancel on, the
   module takes in about 3 MiB/s on the json path. Either of two changes is about 20 times faster:
   - Keep the lines and have the SDK parse `io` data lines by hand (`fast`).
   - Switch to pull: the hub buffers up to 256 KiB per connection, sends `readable` once when the
     buffer goes from empty to not empty, and `net.read` copies into module memory and never blocks
     (it returns 0 once the buffer is empty).

   The two measured the same in every run. Pull adds a third raw import next to `hearth.call` and
   `hearth.reply`, but it drops `net.ack` (the host buffer is the flow-control window) and base64.
   The fast path keeps the ABI and needs acks. The choice belongs to P2.
2. **Call budgets per second are too low.** Each host call takes microseconds, and the observed
   peaks are far above the proposed limits:
   - `net.write` peaked at 406–409 calls a second for gRPC, and 555 for an h2 watch, where h2 sends
     a frame for every window update.
   - `net.read` peaked at 996–1,341.
   - `net.ack` peaked at 15–62 a second, against the 10 a second of "the others".

   Budget by bytes (some MiB/s per connection), with a generous cap on calls (about 2,000 a second
   each), rather than 200 or 10 a second.
3. **Stop on cancel (`WithCloseOnContextDone`) costs 4 to 6 times the CPU of a Go module.**
   - The same binary, with only that flag changed: SHA-256 of 16 MiB takes 730 vs 170 ms, 2 M map
     operations 614 vs 122 ms, and 20,000 small `json.Unmarshal` calls 1.94 vs 0.52 s. Native Go
     (`GOMAXPROCS=1`) takes 61, 19 and 28 ms.
   - With the flag on, a 1,000-pod initial list takes 2.6 s instead of 0.4 s.
   - Without the flag, the hub cannot stop a module stuck in a loop that makes no host call.
   - **This is a P2 decision.** One option is to keep the flag for community and custom plugins,
     and turn it off for official modules: they are bundled and signed, so their runaway loop is a
     bug in a release.
   - Even with the flag on, Kubernetes at a homelab's few events a second is cheap, at about 3 ms
     of CPU per event. Only the initial list and resyncs are slow.
4. **The SDK must yield, or pings wait.** Go on wasm has no preemption, so the stdin loop runs only
   when every other goroutine is parked.
   - **Without yields**, a ping waits behind CPU work. On the json and fast paths the module parks
     whenever its buffer runs dry, and ping p99 is 147–234 ms (max 388 ms). On pull, `Read` copies
     straight from the host and never parks, and a ping waited 0.7–3.3 s.
   - **What does not help:** `runtime.Gosched()` (p99 836 ms) and a 1 µs sleep. Our guess is that
     the timer has fired before the scheduler polls stdin.
   - **What works** is parking for 100 µs at most every 2 ms, in the handle's `Read` and once per
     decoded item. Ping p99 is then 8–43 ms with stop on cancel on (max 66 ms), and 2 ms with it off
     (max 9 ms). The 100 µs depends on timing: P2 should check it on a Pi.
   - **What the SDK should do:** yield in its `net.Conn` and its stream helpers, and export
     `sdk.Yield()` for plugin loops.
   - **A single CPU burst still blocks.** One 3.8 MiB `json.Decode` of a `LIST` held a ping for
     139 ms. So plugins should decode a list one item at a time, and the P2 test "still answers ping
     and commands on time" needs a bound that covers a burst, for example 250 ms.

**Other numbers:**

- The module is 15.5 MiB (3.6 MiB gzipped) with `net/http`, `crypto/tls` and connect. That is
  above the 3–8 MB estimate in §5, so P4's size gate should count about 16 MiB each for Talos and
  Kubernetes. It is within `MaxProgramSize` (64 MiB).
- Compiling the module takes 3.1 s on the M2 Pro. The compilation cache is in memory, so every hub
  start pays this again for each enabled module, as does each new SHA-256.

**Recommendation:**

- **Talos:** WASM, as planned, with the `net.write` budget raised.
- **Kubernetes:** WASM, once findings 1, 2 and 4 are in the SDK and runtime and finding 3 is
  decided, with a typed cache and a `memory` limit measured on the real plugin. Keep the official
  exec plugin as the fallback. Decide between them at its extraction PR, after the read-only run on
  the homelab cluster this note already asks for. Exec becomes the better choice in any of these
  cases:
  - stop on cancel stays on for official modules, and 2.6 s per 1,000 pods for the initial list
    (longer on a Pi) is too slow;
  - the host memory of compiling holds up on Linux and is too much for a Pi hub;
  - a platform without wazero's compiler must run it.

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
| hub → plugin | `hosts {paged, cursor}` | discovery-source kind: the network hosts it knows (MAC, IP, name, vendor), in pages, each naming the `next` cursor until the last (#505; the Go SDK pages for the plugin, and one that does not page answers in one) |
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

**README:** a plugin's package may carry a `README.md` and images (a `hearth.docs` custom section of
the module, or files of a drop-in), rendered on an About tab as sanitized Markdown with Hearth blocks
(callouts, live entities, buttons for declared commands, mermaid diagrams). It is the one place a
plugin's text is not plain text, and still no HTML and no plugin code: see docs/plugins.md "README".

**Safety:** every string of a view is rendered as text. Links are allowed only to `http(s)` URLs, open with
`rel="noopener noreferrer"`, and show the host. Each view reply is capped at 1 MiB. A view or field
the component does not know is dropped and logged once.

**Routes and nav:** the Integrations page (`#/integrations`) lists installed plugins and their
instances, with their tier badge and state, built from the API instead of the hard-coded list in
`web/src/integrations.ts`. A plugin's pages are at `#/integrations/plugins/<plugin>/<instance>/<page>`, under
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

P2 lands in three PRs. The first (manifest v2, atoms, risk, the password on growth, instances and
their sealed secrets) settled these details:
- An index entry carries manifest v2's fields inline (`kinds`, `instances`, `permissions`,
  `settings`, `ui`, and `actors`, `dry_run` and `args` on its commands), not as a nested `manifest`
  object, so index format 2 and its tooling stay as P1 made them. Its static hosts stay in
  `host.http.allow`; `permissions.net` in an entry holds only the grants of settings fields.
- A protocol 1 hub manifest is lifted into the v2 model where it is parsed, so atoms, risk and growth
  apply to every hub plugin until the runtime speaks protocol 2 only.
- "Grew" also counts a command that more actors may run. A downgrade always asks for the password,
  whatever it grants.
- `memory:<n>MiB` is an atom, so a larger memory cap is growth, as §3 says.
- Secrets are one row each in `plugin_secrets` (global, critical), so the CA rotation's re-seal,
  which works per row, covers them unchanged. Instances are stored in the first PR and handed to the
  plugin by `configure` in the second.

The second (protocol 2, connections, the SDK v2) settled these:
- **One module per plugin.** A plugin of manifest 2 runs one module for all its instances, each sent
  by one `configure` after the hello. Its grants are its static hosts plus the hosts its instances'
  settings grant; any change to an instance changes the runtime manifest, so the existing reconcile
  restarts the plugin, and its connections with it. Start and stop on masters are unchanged.
- **Protocol per manifest.** The hub offers the manifest's protocol (1 or 2) and the plugin must
  answer it; the SDK answers the version offered, up to its own. Device plugins stay at protocol 1.
- **Pull model, no acks.** `net.dial`/`tls.dial` return a handle at once; the hub sends `readable`
  when a connection's buffer goes from empty to not empty, and the module's `read` copies what is
  buffered without blocking. Byte budgets (8 MiB/s each way, 256 KiB buffered) and a cap of 2,000
  `read`/`write` calls a second replace per-call accounting; the dial and the close are audited.
- **SDK.** Handlers of protocol 2 run on goroutines; `Conn.Read` parks on its event and yields;
  `sdk.Yield()` parks 100 µs at most every 2 ms.
- **Secrets** are opened by the hub when the plugin starts, never put into the manifest (only a
  digest of the sealed blobs, so a changed secret restarts it), and scrubbed before anything is
  stored: in what the plugin wrote once decoded (field by field, JSON values leaf by leaf, so a
  secret such as `true` cannot break a line), in its host calls' audit details, and in a stderr line
  cut short, which drops whatever it ends in that starts a secret. A failed `http` call's error
  names its host, not its URL.
- **Static hosts are checked at the dial** (threat row E): a `net.Dialer` Control checks the address
  each `net.dial`, `tls.dial` and `http` dial of a static host connects to, so DNS rebinding is
  closed; loopback, link-local, unspecified, multicast and this machine's addresses at the hub's
  listening ports (from its listen flags) are refused and audited. Hosts an instance's setting
  grants, typed by an admin, are not checked; a host both grant counts as the instance's.
- **Configure before commands.** The SDK starts a discover or a command only once every `configure`
  before it returned, without blocking its read loop (a `Configure` may dial). A dry run goes only
  to `Handle`, never to a `Command` handler, which predates dry runs.
- **Moved to the third PR:** the kv, devices, events, notify, metrics and `inventory.put` host
  functions, the exec `call` message, and an audit roll-up of http calls.
- **Deferred:** running official plugins without stop-on-cancel, with a watchdog, waits for P4 (a
  spinning module cannot be stopped otherwise, and no official key is compiled in yet); TLS client
  certificates and unchecked TLS are not offered.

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

P4 settled these details:
- **One placeholder plugin.** `plugins/hello` (one device, one read command, no network) is the only
  official plugin until P5 moves the first integration. Its name is reserved.
- **The bundle is one more built-in index**, `bundled`, of tier official, read from the binary
  (`internal/plugins/bundled`, an `embed.FS` written by `task plugins:build` and not committed;
  `internal/plugins/bundle.go`). So Browse, install, update, audit and the CLI need nothing new:
  turning a plugin on is `plugin.registry.install` with `source: bundled`, and an install stores no
  module URL. It has no serial and no expiry (it is part of the binary, which the release key and
  Sigstore cover). Each master takes a module from its own bundle first, by SHA-256, then from the
  holder; nothing is decompressed until a plugin is turned on, so the agent never touches it.
- **Reproducible builds.** `GOOS=wasip1 GOARCH=wasm -trimpath -buildvcs=false -ldflags=-s -w`,
  gzipped with no timestamp: two builds give the same bytes. The same bytes go into the bundle and
  the release assets; each module is built once.
- **The official key at build time.** `officialIndexKey` is a variable that goreleaser links in from
  the repo variable `HEARTH_OFFICIAL_INDEX_KEY` (a public key); empty, the official index stays off.
  The private half is the secret `HEARTH_OFFICIAL_INDEX_SIGNING_KEY` of the `release` environment.
  The sign job signs with `internal/plugins/cmd/signindex` (standard library only, as the release
  signer), refusing a key whose public half is not the one linked in, and skips with a warning while
  neither is set. The goreleaser job never holds it. The sign job trusts the public key of its own
  environment (the same variable, set there too), checks every hub archive carries it, and signs
  only an index and modules it rebuilt from the tag with Go alone, at the goreleaser job's exact Go
  version, byte for byte the same as the release's: the goreleaser job runs npm.
- **Every official plugin's name is in `officialNames`** (a test and `official build` check it), so
  a hub of a release that does not bundle a plugin still keeps community and custom plugins off its
  name. `bundled` is refused as a custom index's name.
- **Module URLs are pinned to the tag** (`releases/download/<tag>/hearth-plugin-<name>_<version>.wasm`),
  not `latest`, so an index read later still names its own release's modules. The index's serial is
  the release commit's time.
- **Suggestions** are the bundled plugins not installed and not marked `example: true` in their
  manifest, as `suggested` in `GET /api/v1/plugins`, shown in Platforms → Connect platform. `hello`
  is an example: bundled and installable from Browse, labelled Example, never suggested. Matching them to discovered hosts (Proxmox on 8006 and so
  on) waits for P5: no integration is a plugin yet.
- **Measured** (`hello` only, Go 1.26.6): its module is 5.2 MB, 1.49 MB gzipped. The linux/amd64
  binary grows by 1.49 MB and its archive by 1.43 MB, a tenth of the gate (the gate counts the
  gzipped modules, which is what the binary and so the archive grow by). `TestAgentIdleRSS` in a
  Linux container: idle VmRSS 10.9 MB with the bundle, 12.1 MB without (noise; peak 33 MB both).
- **Residual risk: a bundled plugin cannot be revoked while no official key exists.** Revocation
  comes from a signed index; with none, a hub does not stop a bundled module. The remedy is a new
  release without it (or with a fixed version) and uninstalling it. Once the key exists, the official
  index revokes a bundled module by SHA-256 as any other. An embedded revoked list would not help: a
  hub's binary already decides what it bundles.
- **Left for later:** a scheduled re-sign of the official index before its 30 days run out (as the
  community index has), the separate archive and `hearth plugin bundle import` (only if the gate
  fails), bundled plugins moving to the new version on a hub upgrade without an Update, and running
  official plugins without stop-on-cancel behind a watchdog (deferred from P2).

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

The first, Pi-hole (`plugins/pihole`), settled these:
- **The built-in was a discovery source only**: no tables, policy actions, routes or pages of its
  own, so its PR removes `internal/integrations/pihole`, the `--pihole-*` flags and env, and the
  hard-coded Integrations card; no migration is needed. The import (`network.import`) and the
  `pihole` host source stay in core.
- **The core asks `discovery-source` plugins.** The importer takes a dynamic list of sources, asked
  at each import: one per instance of each running plugin of that kind, recorded under the plugin's
  name and audited as `plugin:<name>/<instance>` in the one `network.import` entry. The `hosts`
  answer gains `seen` (Unix seconds) and `lease`, additive in `pkg/sdk`, so the merge rules (a
  lease's name wins, the network table's time moves *Last seen*) hold as before.
- **Beyond parity, asked for the extraction:** it is also kind `integration`, so it has a Platforms
  card, a page and a device per Pi-hole with its blocking state and today's queries, and the
  commands `status` (read), `enable_blocking` (safe) and `disable_blocking` (dangerous: it is
  reversible and changes no configuration, but it weakens filtering for the whole LAN, and deny by
  default puts the weakening direction in the dangerous class, so an automation or MCP client needs a
  grant to turn blocking off, never to turn it back on).
- **Limits:** the network table is read up to 1,000 devices (was 10,000): an `http` call's answer is
  at most 1 MiB, and a kind's answer 256 KiB. The plugin spaces its http calls 150 ms apart, across
  instances, as the hub stops a WASM plugin making more than 10 host calls a second.
- **Measured** (Go 1.26.6): the module is 5.55 MB, 1.57 MB gzipped; the bundle (hello and pihole)
  is 3.06 MB gzipped, a fifth of the gate.
- **Telemetry** still reports `pihole`, now when the store holds an instance of the plugin.
- Home's **Connect what you already run** counts a hub plugin platform once it is set up.

The second, NetAlertX (`plugins/netalertx`), settled these:
- **Same shape as Pi-hole.** The built-in was a discovery source only: no tables, policy actions,
  routes, pages, templates or AI drafts of its own, so its PR removes
  `internal/integrations/netalertx`, the `--netalertx-*` flags and `HEARTH_NETALERTX_*` env, and
  the hard-coded Integrations card; no migration is needed. The `netalertx` host source (badge,
  `HostnameSource`) stays, now the plugin's name. It uses the core path Pi-hole added
  (`hub.PluginHostSources`).
- **Kinds `integration` and `discovery-source`,** `instances: many`, its URL a `net: setting:`
  grant, its API token a required secret field; one command, `status` (read): the plugin only
  reads, as the built-in did.
- **Beyond parity, asked for the extraction:** one device per NetAlertX with `devices`, `online`,
  `offline` and `new` (`devIsNew`) as entities, so a `plugin_state` trigger can act on new devices
  or a NetAlertX going offline. Each host's presence is not a device of its own: up to thousands of
  them would flood the inventory.
- **Limits:** the built-in read up to 16 MiB; an `http` call's answer is at most 1 MiB, about 1,000
  of NetAlertX's full device rows (about 900 bytes each), so a longer list now fails with an error.
  The 4096-device cap stays, and the plugin refuses a hosts answer over 240 KiB itself (the hub
  takes 256 KiB), about 2,000 hosts with names. Asking NetAlertX's GraphQL endpoint for only the
  fields used would lift this; not done, as it is untested against a real NetAlertX.
- **Measured** (Go 1.26.6): the module is 5.50 MB, 1.56 MB gzipped; the bundle (hello, pihole and
  netalertx) is 4.62 MB gzipped, under a third of the gate.
- **Telemetry** still reports `netalertx`, now when the store holds an instance of the plugin.

The third, Beszel (`plugins/beszel`), settled these:
- **No tables, no migration.** The built-in reader kept what it read in memory only; the plugin's
  devices live in the plugin runtime and its samples in the metrics store.
- **Devices through discover, not `inventory.put`.** `inventory: write` gives the discover
  capability, and the hub's minute discover replaces every device of the plugin with what `Discover`
  answers, so a plugin that also used `inventory.put` would lose its devices each minute. The plugin
  answers `Discover` with the last reads and pushes each read with `SetDevices`, each device naming
  its instance (`instances: many`, as Pi-hole: one Beszel hub each).
- **Within the hub's limits:** at most 256 systems of all instances (the hub's device cap; the rest
  of a Beszel hub are counted under "Not shown"), names cut to 128 bytes of valid UTF-8, a read a
  minute (three samples a system stay under 1,000 a minute), and 150 ms between any two host calls
  of its reads (requests, devices and samples), across instances (10 host calls a second stop a
  module; a test reads six Beszel hubs at once).
- **Its page reads its own commands.** The built-in `devices` view gives entity states as text, with
  units, so a table's `percent` and `duration` formats do not apply to it; the page's table and a
  system's card read the `systems` and `system` commands (class `read`) instead, from the last read.
- **`sdk.HTTP`, not a dialled connection.** The http host function blocks the module for up to its
  10 s timeout; a pong then waits that long, as long as the hub's reply timeout. A test runs the module
  against a server that never answers and checks it is not restarted. `net/http` over `Dial` would
  not block, but adds about 1.4 MB gzipped to the module.
- **Gaps:** a system is linked only to enrolled devices (link keys), no longer to unenrolled network
  hosts; the audit has the hourly `plugin.host.net` roll-up instead of one `beszel.read` entry per
  read; and nothing in core draws a plugin device's samples yet (`chart` sections are not drawn, and
  a device's charts read Hearth devices only).
- **Measured:** the module is 6.27 MB, 1.76 MB gzipped (Go 1.26.6).
- **Telemetry** still reports `beszel`, now when the store holds an instance of the plugin.

The notifiers, ntfy and Telegram (`plugins/ntfy`, `plugins/telegram`), settled these:
- **Core keeps the routing, the providers move.** Channels, the `notify` action, `approval_notify`,
  `notify.test`, the Notifications page and the 10 s send timeout stay in core; `internal/notify`
  keeps only `type: plugin` channels, each naming a notifier plugin instance. The built-in
  `type: ntfy` and `type: telegram` and their fields are gone, with no migration: a document written
  with one and its settings is refused naming the channel and its plugin; a stored one is skipped
  (see Upgrade below), and docs say to re-add each channel once. The web editor picks an instance of an
  installed notifier plugin; the provider forms are the plugins' settings forms.
- **Approval links stay safe.** Only the channel `approval_notify` picks is sent a link, so only the
  instance it sends through sees one; a link can only deny. `notify` requests gain `link_label`
  (additive in `pkg/sdk`), so ntfy keeps its **Review** button. `notify.send` stays usable: what
  stops a loop is that a notifier plugin may not call it (by its running manifest's kinds), and that
  `Manager.Notify` refuses a notification whose context says a notifier sent it, or that would go
  back to its sender. That mark does not cross the master link (`Forwarded` has no field for it):
  every master enforces the kind rule on its own plugins. `notify.send` is capped at 3 at once, then
  6 a minute per plugin.
- **Upgrade.** A stored `notify.yaml` with built-in channels does not stop the hub: those channels
  are skipped with a warning and listed on the Notifications page, their names still known; the first
  save from the web UI keeps each one's name and type only, dropping its credentials. A static host a
  setting also names (`api_url` set to `https://api.telegram.org`) stays static, its dial checked.
- **Secrets.** The ntfy topic and token, the Telegram bot token and chat id are secret settings. The
  ntfy plugin reaches only its `url` setting's host; Telegram has a fixed `api.telegram.org:443` grant
  and an optional `api_url` setting for a self-hosted Bot API server (which is also how its tests reach
  a local fake: no test ever calls ntfy.sh or api.telegram.org).
- **Bursts.** Each plugin spaces its http calls 150 ms apart, under the 10 host calls a second limit;
  15 notifications at once are sent in about 2.3 s. A notifier answering a `notify` after the hub
  stopped waiting (a slow server) was stopped as sending "a result without the command capability":
  a late result to a request the hub issued is now dropped, as for any plugin.
- **Measured** (Go 1.26.6): ntfy 5.39 MB, 1.53 MB gzipped; telegram 5.39 MB, 1.53 MB gzipped; the
  bundle of six (hello, beszel, netalertx, ntfy, pihole and telegram) is 9.44 MB gzipped, under two
  thirds of the gate.
- **Telemetry** reports nothing new: notifications were never in it.

Prometheus (`plugins/prometheus`, row 5 of the plan) settled these:
- **The core path is generic.** `hub.PluginMetricsSources` asks a running plugin of kind
  `metrics-source` for a Hearth device's metrics when one of its devices links to it by its link keys
  (the first by plugin, instance and device ID), then falls back to the built-in metrics. Device
  charts, metric triggers and MCP `device_metrics` go through it; a plugin of another kind is never
  asked, whatever its devices link to. That makes `linked_device` decide one read, not only display:
  `plugins.md` and the threat model say so. The linked listing is kept 5 seconds, read without the
  request's cancellation.
- **One device per node-exporter target.** The plugin reads `node_uname_info` at each discover (an
  error keeps the last read's targets, so their devices stay claimed and say unreachable) and links
  each by `ip` (the instance host) and `hostname` (the node name). The old matching preferred the
  node name over an address; with link keys an address that names exactly one device comes first.
  Device IDs come from the instance label (`10.0.0.5-9100`), with a hash when taken or too long; at
  most 256 targets in all, the rest counted in `status`.
- **`metrics.query` grew a `query` field** (PromQL), in `pkg/sdk` too, for the metric trigger's
  `query`: it goes to the one metrics-source instance set up, and fails with two or more.
- **Within the host-call budget.** A chart is one `query_range` call (the three series marked by
  `label_replace` and joined with `or`), a trigger one instant query; calls are spaced 150 ms from
  the end of one to the start of the next; a Prometheus that did not answer is not asked again for
  15 s, checked again when a queued call's turn comes. A test sends 40 chart reads at once to the real
  module (at least 31 answered, the rest refused as busy, never 10 calls in a second) and queues reads
  behind a Prometheus that never answers: one 10 s wait, no restart.
- **A discover has a budget.** A read of targets starts only in the first 10 s of a discover, so a
  discover ends within about 20 s (that and one read the hub's http timeout ends), under the hub's
  30 s, however many Prometheus servers stall; those not read in time are unavailable until the next
  discover, and those whose last read failed go last, so a stalled one holds up no other once tried.
  With N stalled servers set up before the first discover, the others' targets show after up to N
  discovers. A test runs four stalled servers sorted before a healthy one: no restart.
- **Credentials are secrets.** A URL with `user:pass@` is refused; a username setting with a
  password secret, or a bearer token secret, instead.
- **Removed:** `internal/integrations/prometheus`, `--prometheus-url` and `HEARTH_PROMETHEUS_URL`,
  the Integrations card, `?source=prometheus` (now `plugin`) and the `no_target` status: a device no
  target links to is charted from the built-in metrics. No tables, policy actions or routes of its own
  existed. AI explain reads the built-in metrics only, before and after.
- **Measured** (Go 1.26.6): the module is 6.23 MB, 1.74 MB gzipped; the bundle of seven (hello, beszel, netalertx, ntfy, pihole, prometheus and telegram) is 11.18 MB gzipped, of the 15 MB gate.
- **Telemetry** still reports `prometheus`, now when the store holds an instance of the plugin.

The sixth, the AI providers (`plugins/openai`, `plugins/anthropic`), settled these:
- **Core keeps everything but the HTTP clients:** prompts, redaction, policy, audit and which
  features ask. `ai.yaml` names a `plugin` and an `instance`; the hub asks it through the generic
  `plugins.Manager.Complete`, which redacts every message again before it leaves core (the hub's
  `ai.Prepare*` already did), so no caller can hand a plugin an unredacted prompt.
- **`HandleComplete` returns `sdk.Answer`** (text, model, stop reason, tokens), not a string, and
  `sdk.Completion` gained `timeout_seconds`. A breaking change of `pkg/sdk`, made before any tag
  holds the `llm` kind, so no released plugin breaks.
- **Larger limits for `llm` plugins only:** an `http` request body up to 1 MiB (64 KiB otherwise), a
  host request up to 2 MiB, and a timeout the request names, up to an hour (10 s otherwise); a
  `complete` request waits for its own `timeout_seconds` plus 10 s, not the 30 s command timeout. A
  forwarded request to another master takes up to 1 MiB. Negative tests hold a non-llm plugin to the
  old limits.
- **Answers are capped, never cut:** an answer above the 1 MiB http response, or a text above 200 KiB
  (a result's data is 256 KiB), fails with an error that says to lower `max_tokens`.
- **A legacy `ai.yaml` does not brick a hub:** one naming `provider` loads as AI off, logs a warning
  and shows a banner; importing one is refused. No migration: the key was not carried over.
- **Gaps:** a plugin answers one completion at a time for all its instances (one module); a caller's
  cancel does not abort a call in flight (it ends at the timeout); an instance's settings change or a
  restart fails the completion in flight; `ai_auth`, `ai_not_found` and `ai_rate_limited` are now
  `ai_error` with the reason in the message. Core never streamed, so nothing is lost there.
- **Measured:** each module is 5.37 MB, 1.52 MB gzipped (Go 1.26.6); the bundle of nine (with the
  notifiers and Prometheus) is 14.23 MB of the 15 MB gate. **The gate is reached:** each Go module adds
  about 1.5 MB gzipped, so the next extraction (OpenWrt) does not fit. It needs smaller modules
  (TinyGo, or sharing a runtime) or a decision on the gate first: the plugins archive, below.
- **Hardened in review:** a kind is a permission atom (`kind:llm`), so an update that adds one asks
  for the password; the larger host-call request is an llm plugin's `http` call's only, its other host
  calls keep 128 KiB; and an instance update that reaches other hosts clears the secrets not given
  again, for every plugin.

**The plugins archive (owner decision, after the AI providers).** Nine bundled modules came to 14.2
MB of the 15 MB gate, and each Go module is about 1.5 MB gzipped.
Hub and agent are one binary, so every Pi agent downloaded all of it. The owner took the fallback
of §5 and decision 4: the binary builds in only a few core plugins, the rest ship in a signed
plugins archive that hub installs and the Docker image include by default and agent installs skip,
and offline hubs still work. Settled:
- **Core: `ntfy` alone.** A hub started from the bare binary, without the archive, should still
  act: a notifier that works on a LAN with no internet. `telegram` needs the internet anyway, the
  integrations need the system they read, and `hello` is an example. `core` in
  `internal/plugins/cmd/official` names it; every other plugin, new ones too, goes in the archive.
- **The binary pins the archive.** The bundle it embeds keeps the index of every official plugin
  of the release, with each module's SHA-256, and a `release` file. The archive,
  `hearth-plugins_<version>.tar.gz`, holds that `release` file and the modules the binary does not
  build in, as `<name>.wasm`, nothing else: no metadata the hub would trust. It is written with no
  time, owner or order of its own, so the sign job rebuilds it from the tag and compares it byte
  for byte, always, before it signs `checksums.txt`; `checksums.txt`, and so `checksums.txt.sig` and its Sigstore bundle,
  cover it.
- **The hub reads it, nothing extracts it.** `--plugins-bundle` (env `HEARTH_PLUGINS_BUNDLE`) names
  the file or a directory holding it; by default `<data-dir>/plugins-bundle`, then the directory of
  the executable (the getting-started download). It is read only to list or turn on a plugin, and
  read again only when the file changes (size or time), so an archive put in place later is taken
  without a restart. Every read checks every file: a module that differs from its pin, a file the
  binary does not pin (a core module too), a second copy, another release's `release`, a name that
  is not a plain file name, or an entry that is not a regular file (a symlink, a hard link, a
  directory) refuses the whole archive. A module read to turn a plugin on comes out of a read that
  checked all of it.
- **Missing archive:** the archived plugins show as not available offline (`unavailable` in the
  Browse JSON, a pill in the UI, a note in `hearth plugin search`), are not suggested, and an
  install from `bundled` is refused with the reason; an install naming no index falls through to
  the next index listing the plugin, the official one once its key exists. Installed plugins keep
  running from the module cache, or come from the master that installed them.
- **Who downloads it:** install.sh, only once the device has a hub to run (a hub-eligible token's
  join, or `--make-hub`), and on every re-run on a hub; it checks it against `checksums.txt`
  (before installing anything on a re-run or `--make-hub`; after the enrollment, before any service
  starts, on a first install, which learns only then that it becomes a hub), stops on a mismatch,
  warns and goes on when the release or a hub's `--assets-dir` has none (the hub runs without it),
  rejects a name that is not a plain file name, and removes another release's. The Docker image copies it to `/usr/share/hearth/plugins`, outside the
  data volume. A release mirror copies it as any asset `checksums.txt` lists.
- **Gates:** the modules built in at most 5 MB gzipped (core and room for one or two more), the
  archive at most 60 MB; `task plugins:size` checks both in CI.
- **Migration:** none for an installed plugin: its module is in the module cache, by SHA-256, and a
  master without it fetches it from the holder. A hub whose agent upgrades its binary (the web UI's
  upgrade) gets no new archive: the archived plugins of the new release are not available offline
  until the installer is re-run on it or the archive is put in its plugins dir. A follow-up can let
  the agent fetch it on a device that has a hub.
- **Measured** (Go 1.26.6): with seven plugins, `ntfy` built in (1.53 MB gzipped) made the
  linux/amd64 binary 9.6 MB smaller than with all seven; with nine (the AI providers too), the
  modules built in stay 1.53 MB of the 5 MB gate, about 12.7 MB less than all nine, and the archive
  of the other eight is 12.7 MB of the 60 MB gate.

OpenWrt (`plugins/openwrt`, row 7 of the plan, the first extraction into the archive) settled these:
- **Certificate pins, set by the admin.** A `net: setting:` grant may name a `fingerprint:` field:
  a string setting (not a secret) holding the SHA-256 of the leaf certificate's DER, hex with or
  without colons. The hub, not the plugin, pins: for that instance's exact `host:port`, an `https`
  call checks the leaf against the pin in constant time instead of against the system roots; any
  other host still gets the roots. The pin comes from the instance's settings, so creating or
  changing it is `plugin.instance.create`/`update` with the password again; a plugin cannot set,
  widen or skip it (no `insecure` mode), and the grant check and dial guard run first. A mismatch is
  a refused `plugin.host.call`, audited at once. A pin on a non-https URL, or one that is not 64 hex
  digits, is refused when the instance is saved; a stored one that does not read pins the host to
  nothing (fail closed). It is the atom `net:pin:<field>`. SHA-256 of the leaf, not of the SPKI: it
  is what `openssl x509 -fingerprint -sha256` prints and what the built-in OpenWrt, OPNsense and
  UniFi took, so a router's old fingerprint is typed again unchanged.
- **The table is dropped, not carried.** Migration 00049 drops `openwrt_routers` with its sealed
  logins (pre-1.0, no shims); the open that runs it reads the routers' names first and the hub logs
  them once, asking to add each again as an instance. In a cluster each hub runs it on its own
  store; `Merge` leaves out rows of a dropped table (`droppedTables`) instead of refusing the
  batch, so a member still on the old binary does not make the upgraded ones error-loop, and an
  upgraded one writes none. Backups and config export carry no table that is gone. An older member's
  `AddOpenWrtRouter` op is refused by an upgraded one as unknown.
- **Parity.** Kept: system info, interfaces, clients (leases and Wi-Fi), clients feeding discovery
  under the `openwrt` source, re-login once on an expired session, remembered ACL denials, missing
  packages listed rather than failing, a refused redirect, the restart as dangerous and for the web
  UI only (`actors: [web]`), the http warning. Changed: reads every minute and on demand instead of
  every 15 s (the plugin pages poll); the restart's re-auth is now policy's for `plugin.command.dangerous`
  (`dangerous: confirm` holds it), not a password prompt of its own; the restart whose answer does
  not come back is `OutcomeUnknown`. Dropped: the router's own platform page and dialog (the plugin's
  pages, About tab and settings form instead), the `openwrt.router.add`/`remove` and
  `openwrt.dnsmasq.restart` actions, `/api/v1/openwrt`.
- **Within the budgets.** Calls are spaced 150 ms; a discover starts router reads only in its first
  10 s, failed routers last (as Prometheus); a hosts answer reuses a read under 2 minutes old, else
  reads within 15 s; answers and view data are trimmed under 240 KiB of the 256 KiB result cap.
- **Telemetry** reports `openwrt` when the store holds an instance of the plugin: new, as the
  built-in routers were never reported.
- **Measured** (Go 1.26.6): the module is 5.74 MB, 1.59 MB gzipped; the archive of nine (all but
  `ntfy`) is 14.36 MB of the 60 MB gate; the modules built in stay 1.53 MB of the 5 MB gate.

OPNsense (`plugins/opnsense`, row 8 of the plan) followed OpenWrt's shape and settled these:
- **https only, both credentials secret.** The API key and secret are both `secret: true` settings
  (both were sealed before), sent as HTTP basic auth on every request, so the plugin refuses an
  `http://` URL in `configure` and makes no request; the hub's pin rule refuses plain http to a pinned
  host anyway. The pin is the same `net: setting: url` + `fingerprint:` grant: a changed pin clears
  both secrets not sent again.
- **The table is dropped, not carried.** Migration 00050 drops `opnsense_firewalls` with its sealed
  keys, as 00049 did the routers: the open reads the firewalls' names first (one helper for both
  tables) and the hub logs them once; `droppedTables` lists the table so an older member's rows are
  left out of a merge; an older member's `AddOPNsenseFirewall` op is refused as unknown.
- **Parity.** Kept: system info, firmware status (as of the firewall's last check, never started),
  the three lease servers with one read server hiding the others' refusals, the ARP table (the
  firewall's own permanent entries left out), the NDP table's IPv6 addresses on the clients page
  only, the interface counters (string counters read as numbers), refused privileges and missing
  plugins listed as not read while a part that does not answer fails the whole read, a refused
  redirect, the clients feeding discovery under the `opnsense` source with vendor and
  seen-at-the-read for ARP hosts, the restart's `{}` POST body and `"OK"` check, the restart as
  dangerous and for the web UI only (`actors: [web]`). Changed: reads every minute and on demand
  instead of every 15 s; the hosts answer reads again when the last read is over 2 minutes old
  instead of serving the cache only; answers are capped at the hub's 1 MiB, not 4 MiB; the lease's
  time left, how a client is known and the firmware line are worked out by the plugin, not the web UI;
  the restart's re-auth is policy's (`plugin.command.dangerous`); a restart whose answer does not
  come back is `OutcomeUnknown`. Dropped: the firewall's own platform page and dialog, the
  `opnsense.firewall.add`/`remove` and `opnsense.unbound.restart` actions, `/api/v1/opnsense`.
- **Within the budgets.** About ten GETs a read, 150 ms apart (1.5 s a firewall); a discover starts
  reads only in its first 10 s, failed firewalls last; answers and views trimmed under 240 KiB.
- **Already official.** `opnsense` was in `officialNames` since the plan; telemetry reports it when the
  store holds an instance of the plugin, new, as the built-in firewalls were never reported.
- **Measured** (Go 1.26.6): the module is 5.77 MB, 1.61 MB gzipped; the archive of ten (all but
  `ntfy`) is 15.99 MB of the 60 MB gate; the modules built in stay 1.53 MB of the 5 MB gate.

UniFi (`plugins/unifi`, row 9 of the plan) followed OPNsense's shape and settled these:
- **Sessions live in the plugin.** A UniFi OS console takes an API key (`X-API-KEY`) or a local
  login (the `TOKEN` cookie and an `X-CSRF-Token` it wants back on a POST, rotated by
  `X-Updated-Csrf-Token`); a self-hosted controller a local login (`unifises`, next to a
  `csrf_token` cookie). The plugin keeps the cookies and token in its memory, logs in on the first
  call and again at most once a read when the controller forgot the session; a 401 right after a
  login is a refusal. A master that takes an instance over logs in anew.
- **Every `Set-Cookie` reaches a plugin.** The `http` host function hands a header's first value
  only; a classic login sets two cookies, the session one not always first. `Set-Cookie` now carries
  every cookie of the answer, one a line (a header line holds no newline), in the WASM host function
  and the exec SDK alike; every other header is unchanged. A change of the `pkg/sdk` contract:
  `HTTPResponse.Header["Set-Cookie"]` held the first cookie, and now holds all of them joined by
  `\n`, so a login that sets several is usable at all. A plugin that copies it into a `Cookie` header
  must split it on `\n` and keep each `name=value` (as UniFi's `cookieHeader` does): copied whole,
  the request fails, as `net/http` refuses a header value with a newline, rather than injecting a
  header. With one cookie, nothing changes.
- **A manifest may raise the http answer cap.** An http call reads 1 MiB; `permissions.http_response`
  raises it up to 8 MiB (more is refused at install), an `http_response:<size>` atom that grows like
  `kv`, shown in the install review. A site's client list is about 2 KiB a client, so UniFi asks for
  8 MiB, as the built-in integration read, and 96 MiB of memory to decode it.
- **The key or the password, both secret.** `api_key` and `password` are `secret: true`; the key
  stays shown whatever the kind, so a key left from a console is never a hidden secret: a
  self-hosted controller with one is refused until it is cleared; `required` cannot say "one of", so the plugin checks the old rules in `configure`
  and refuses an `http://` URL there, before any request.
- **An argument from a row.** `restart_ap` is the first dangerous command with args: the Devices
  table's row action sends `{mac: "{{row.mac}}"}` to the page's instance, shown only on an access
  point (`when: {field: restartable, is: true}`); the plugin restarts only an access point its last
  read listed, never a gateway or a switch, and refuses anything else without a request.
- **The table is dropped, not carried.** Migration 00051 drops `unifi_controllers`; `legacyNames`
  now reads only a table `droppedTables` lists, with that table's fixed query: no name goes into SQL.
- **Parity.** Kept: both controller kinds and both sign-ins, the site's short name, devices (required)
  with kind, state, model, firmware and clients; clients with alias over hostname, vendor, uplink,
  SSID, signal or switch port; health with WAN address, ISP, throughput, latency; a 403 or 404 on
  clients or health listed as not read; no site, wrong kind and redirect named; the clients feeding
  discovery under the `unifi` source, seen when the controller last heard of them; the restart as
  dangerous and for the web UI only. Changed: reads every minute and on demand instead of every
  15 s; the hosts answer reads again past 2 minutes; the health line and where a
  client is connected are worked out by the plugin; a restart with no answer is `OutcomeUnknown`.
  Dropped: the platform page and dialog, `unifi.controller.add`/`remove` and `unifi.ap.restart`,
  `/api/v1/unifi`.
- **Within the budgets.** Three GETs a read (four with a login), 150 ms apart; a discover starts
  reads only in its first 10 s, failed controllers last; views trimmed under 240 KiB.
- **The hosts answer pages (#505).** It was refused over 240 KiB, so a site past about 1,600 clients
  fed discovery nothing. A `hosts` request now carries `{"paged": true, "cursor": "…"}` and its answer
  a `next` cursor, until a page names none; the hub reads at most 4,096 hosts in 128 pages and 2 min. In
  `pkg/sdk` (the contract), additive: the SDK pages every `HandleHosts` answer itself, in pages of up
  to 192 KiB cut from one call and kept a minute (one list an instance), so no plugin's code changes,
  and an SDK or plugin that does not page leaves out `next` and is read as one page, as before
  (`TestPagedHosts`, `TestHostsPages`). Each page stays a result's data under `maxData`, so the
  cluster forwarding of kind requests is unchanged. Measured on the plugin's mock: see the PR.
- **Already official.** `unifi` was in `officialNames`; telemetry reports it when the store holds an
  instance, new.
- **Measured** (Go 1.26.6): the module is 5.78 MB, 1.60 MB gzipped; the archive of eleven (all but
  `ntfy`) is 17.61 MB of the 60 MB gate; the modules built in stay 1.53 MB of the 5 MB gate.

Proxmox VE (`plugins/proxmox`, row 10 of the plan) followed OPNsense's shape and settled these:
- **Nodes are devices, guests are a view.** Each node is a device of the plugin (`<instance>.<node>`),
  linked by hostname; guests and storage are command views, as they were tables of the built-in page
  and guests of a cluster run to the thousands, over `maxDevices`. One `GET /cluster/resources` a
  read, which answers while a node is down; a view re-reads when the last read is over 15 s old.
  An entry is a few hundred bytes, so a cluster past about 3,000 of them outgrows the default 1 MiB:
  the manifest asks for `http_response: 8MiB`, which holds the 20,000 entries a read takes, and
  96 MiB of memory to decode it, as UniFi.
- **https with a port.** The token goes with every request, so `http://` is refused before it is
  sent. The URL must name its port: the grant and pin are the host:port typed, and a URL with no port
  means 443, where Proxmox VE does not listen. The built-in CA PEM trust is dropped: a fingerprint pin
  or the system roots only (the hub has no CA-PEM trust for plugins yet).
- **The guest is audited.** A command's manifest may name, under `audit`, arguments that hold no
  secret (strings and numbers, clipped); they go into the audit entry and the approval, so an
  approver sees the guest before it runs. start, stop and reboot name `vmid`, `kind` and `name`;
  UniFi's `restart_ap` names `mac`.
- **The actions keep their classes and actors.** start safe, stop and reboot dangerous, all three
  `actors: [web]`, as `proxmox.guest.*` were web only. A row action sends the VMID with the kind and
  name the row showed; right before acting, held for approval or not, the plugin reads the guest
  again, follows a migration to its node now, and refuses a guest of another kind or name. A POST
  whose answer does not come back is `OutcomeUnknown`. No dry run: the commands' result already says
  what was sent, and the web UI offers none for plugin commands.
- **The table is dropped, not carried.** Migration 00052 drops `proxmox_servers` with its sealed
  tokens, as 00049, 00050 and 00051 did, read by its fixed query in `droppedTables`.
- **Telemetry** reports `proxmox` when the store holds an instance of the plugin, as it did a server.
- **Measured** (Go 1.26.6): the module is 6.25 MB, 1.72 MB gzipped; the archive of twelve (all but
  `ntfy`) is 19.35 MB of the 60 MB gate; the modules built in stay 1.53 MB of the 5 MB gate.

Talos (`plugins/talos`, row 12 of the plan) settled these:
- **The client certificate is named, not sent.** `tls.dial` takes `instance`, `client_cert` and
  `client_key`: the names of two secret settings of an instance the plugin runs. The hub reads them
  from the secrets it opened for that instance, accepts a PEM or the base64 of a PEM (as a
  talosconfig writes it), and presents the pair only to a host that instance's settings grant; any
  other dial naming them is denied, audited with the field names, never the values. `configure` still
  hands the module the secrets, as for every plugin: the module could send the key to its own hosts,
  but no further, and the handshake never needs it there.
- **gRPC by hand, not connect.** connect-go made the module 15.7 MB (3.8 MB gzipped). Six unary read
  calls over `net/http`'s HTTP/2 with prior knowledge on the handle (`Protocols:
  UnencryptedHTTP2`, `http://` URLs: the hub already did TLS and ALPN `h2`), framed and checked by
  hand (5-byte frame, `grpc-status` in headers or trailers, no compression, at most one message of
  8 MiB), decoded with `protowire`, as the built-in was: 11.5 MB, 3.03 MB gzipped. `protowire` is the
  one import outside `pkg/sdk` and the standard library; the build tool refuses only `internal/`. Only the six read
  methods can be called, whatever the certificate allows.
- **Two endpoint fields.** A grant is one setting, so the talosconfig's endpoints become `endpoint`
  and an optional `endpoint_2`, tried in turn, each with `default_port: 50000` so an endpoint goes in
  as the talosconfig writes it; `nodes` is an array, read through the endpoint that answers, as
  `talosctl -n` does. The client certificate goes to a host in the one form grants and dials have
  (`allowedHost`): `[::ffff:10.0.0.2]` is `10.0.0.2`.
- **`max_length` on string settings.** A string field took at most 1,024 bytes, short of an RSA
  certificate or key (PEM 1.7 to 3.3 KB, more as base64 or with a chain). A field may declare
  `max_length` up to 16 KiB, checked at install; the default stays 1,024. `ca`, `crt` and `key`
  declare 16,384. The instance body cap (64 KiB) holds the three.
- **`node_check` replaces `talos_node`.** A read command for `plugin_check`, args `node`, `version`,
  `healthy`, with the old check's rules and messages; it reads the cluster live on every attempt.
  `talos.read` is gone: a check is `plugin.command.read` on `talos/node_check`, and a command names
  the node in its audit detail (`audit: [node, version]`), a runbook's `plugin_check` and an
  automation's `plugin_command` too: `RunGranted` records nothing, so the decision before it takes
  the args from `Manager.AuditArgs`. The commands keep the
  old action's actors, `[web, automation]`: no MCP. The recipes moved to it; a runbook with a
  `talos_node` check no longer loads (pre-1.0, no shim).
- **No table, no migration.** The built-in kept nodes in memory, so nothing is dropped; the flags and
  `HEARTH_TALOS*` are removed, and a hub started with one of the variables set logs one warning that
  points to docs/talos.md. `GET /api/v1/talos/nodes` and its Devices table are gone.
- **The raw call budget holds.** 100 `node_check`s back to back (600 gRPC calls on one HTTP/2
  connection) peak at about 1,250 `net.write` and as many `net.read` calls a second, under the 2,000
  P2b set; past it a call is busy and the SDK tries again, never a failure: a test drives the module
  through a budget of 5 a second and the check still passes, only slower. No change to the budget.
- **Telemetry** reports `talos` when the store holds an instance of the plugin, as it did the flag.
- **Measured** (Go 1.26.6): the module is 11.5 MB, 3.03 MB gzipped; the archive of fourteen with ESPHome (all but
  `ntfy`) is 24.20 MB of the 60 MB gate; the modules built in stay 1.53 MB of the 5 MB gate.

Kubernetes (`plugins/kubernetes`, row 13 of the plan, the last) settled these:
- **WASM, measured first.** The plugin keeps the built-in's typed reflectors (list page by page, then
  watch, relist on 410, backoff 1 to 30 s) on one HTTP/2 connection the hub dials and does TLS for.
  Measured with the hub's real settings against a fake API server (`kubemock`) on an M2 Pro, and in a
  `golang:1.26` arm64 container for Linux, stop on cancel on (finding 3 is not decided here):

  | | Result |
  | --- | --- |
  | Module | 11.87 MB, 3.13 MB gzipped (12.06 MB as `task plugins:build` builds it) |
  | Compile | 2.4 s darwin, 2.6 s Linux; host RSS 30 MiB before, 170 MiB after, 86 MiB after a GC |
  | Initial list, 1,000 pods (3.9 KB each) | 1.6 s over h2 or HTTP/1.1, 1.7 s CPU; ping p99 31 to 54 ms meanwhile |
  | Same, stop on cancel off (for comparison) | 0.29 s |
  | Watch, 200 events/s for 10 s | lag p50 6 ms, p99 24 ms; ping p99 15 ms; about 3 ms CPU an event, module and hub; 0 restarts |
  | Module memory | about 9 MiB (Go `Sys`); runs at `memory: 16`, not 12; the manifest asks 64 |
  | Interpreter (an armv7 hub) | list 16.8 s; at 20 events/s lag p99 330 ms, ping p99 200 ms (max 570 ms); 0 restarts |
  | After the pod reader (below): before / after, alternated on a loaded machine, best of 3 | list interpreted 24 s / 4.8 s (CPU 20 s / 4.9 s), compiled 1.7 s / 0.40 s; ping p99 during an interpreted list 240 / 125 ms; interpreted watch at 20/s lag p99 340 / 350 ms (unchanged); at 200/s the interpreter fell behind and never caught up before, and catches up 13 s after the last event now |

  **Every platform runs WASM** (the owner's call): one sandbox, and an exec fallback on armv7 would
  bypass the hub's network grants. To make the interpreter cheap enough, pods (most of a cluster's
  objects) are read by a hand-written JSON reader that keeps only the fields the plugin shows and
  skips the rest without reflection, decoding each item in place as the body comes; other kinds keep
  encoding/json. Measured first: a 1,000-pod list took 14.3 s of interpreted CPU to decode with
  encoding/json and 3.0 s with the reader (1.0 s of it is scanning the bytes at all). Protobuf
  (`application/vnd.kubernetes.protobuf`) would skip unread fields by length, but its framing could
  not be checked against a real API server here, so JSON stays.
- **The commands keep the built-in actions' classes and actors.** `restart_workload`,
  `scale_workload`, `delete_pod`, `cordon`, `uncordon` (safe; web, automation, MCP), `drain`
  (dangerous; web, automation, MCP), `delete_node` (dangerous; automation), `node_check` (read;
  automation: `kube.node.ready`), `pod_logs` (read; web, MCP), and the reads `status`, `nodes`,
  `node`, `pods`, `workloads`, `namespaces`, `events` (web, MCP: `kube.read` was MCP's). Every write
  declares `dry_run` and plans as the built-in did (summary, steps, warnings). Each audits the object
  it names. Arguments are a DNS-1123 name each, refused otherwise before anything is sent.
- **A drain declares its own timeout.** A command may declare `timeout` in its manifest (1 s to
  15 min; the hub's 30 s otherwise), and the hub waits that long for that command only, forwarded
  too; a caller that gives up sends the plugin `cancel`. `drain` declares 11 minutes and waits for its
  pods 2 minutes by default, up to 600 s, as the built-in did; past that it answers `partial`, naming
  the pods left and why, the node left cordoned: run it again to go on. A write that was sent and not
  answered answers `unknown`. With protocol 2 each command runs on its own goroutine, so a drain
  holds up neither the pings nor the instance's other commands (a test pins it).
- **`partial` and `unknown` reach runbooks.** The SDK drops a result's outcome when `Handle` returns
  an error, so the plugin answers them as results, and the automation runtime now takes a
  `plugin_command` answered `unknown` or `partial` as an unknown outcome (the step stops, as the
  built-in's drain and unanswered writes did). It did not look at the outcome before.
- **A first dial holds no lock a command needs.** A command's reply in WASM waits for every goroutine
  that blocks: a status that waited for the client's lock, held across the paced dial of an instance
  whose server refused it, went past the 2 s test timeout and restarted the module in a loop. The dial
  takes its own lock now; a test pins it.
- **Logs are read, never streamed.** `pod_logs` reads the last 1 to 1,000 lines, at most 60 KiB, and
  is audited with the pod: a stream would hold a command open past the timeout. No exec or shell into
  a pod, as before.
- **Credentials: a client certificate or a token.** The certificate goes through `tls.dial` as
  Talos's does; the token is a secret the module sends in its `Authorization` header to the granted
  server only, never in an error, a status or a log (a test greps the audit and the hub log for it).
  `exec` and `auth-provider` credentials, username and password, and files by path have no field.
- **The table is dropped.** Migration 00054 drops `kube_clusters` with its sealed kubeconfigs; the
  names are read once by `droppedTables`' fixed query, the hub warns once (`DroppedKubeClusters`),
  merge skips the table, and the CA rotation reseals no kubeconfig. Automations with `kube_*` actions
  and runbooks with `kube_node` checks no longer load, naming the plugin command to use (pre-1.0, no
  shim). The MCP tools `list_kube_objects`, `pod_logs` and `kube_action` are gone: the generic plugin
  tools cover them. The web UI's Kubernetes page and dialogs are gone; old links go to the plugin's
  page; **Platforms** lists the plugin platforms only.
- **Telemetry** reports `kubernetes` when the store holds an instance of the plugin, as it did a
  cluster.
- **Measured** (Go 1.26.6): the archive of fifteen (all but `ntfy`) is 27.37 MB of the 60 MB gate; the
  modules built in stay 1.53 MB of the 5 MB gate.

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
9. **Re-signing the official index (open since P4).** A release's `official-index.json` expires 30
   days after its commit, and nothing signs it again: the community index has a weekly re-sign, the
   official one waits for a release. Hubs warn once it expires. Add a scheduled re-sign in the
   `release` environment, or a longer validity?
10. **Two official sources (open since P4).** Once the official key exists, a bundled plugin is
    offered both by `official` (over the network) and by `bundled` (from the binary). An install
    that names no index takes the bundled one, which comes first. Keep both, or hide the official index's copy of a plugin the binary holds?

## Decisions

The owner's answers to the questions above:

1. **Audit roll-up:** accepted. Allowed network calls are rolled up per host per hour; denials and
   commands stay audited one by one.
2. **Index refresh:** only while a plugin from that index is installed, or when Browse is opened;
   `--plugin-index-refresh off` turns it off.
3. **Revocation override:** none.
4. **Size gate:** 15 MB; a separate plugins archive is the fallback. Since taken: only core
   plugins are built in (5 MB gate), the rest ship in the plugins archive (60 MB gate); see "The
   plugins archive" in §6.
5. **Kubernetes:** an official exec plugin if WASM is too heavy.
6. **Official plugin license:** AGPL-3.0-only.
7. **Community key:** signed in CI with a key held in a protected GitHub environment (`plugins-index`);
   its public half is compiled in (`internal/plugins/keys.go`), so every build reads the community index.
8. **`plugins-index/`:** stays in this repo for now.
