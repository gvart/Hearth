# Apps: install, update, remove and open the software a plugin connects to

**Status:** decided 2026-12-06 by the owner (decisions folded in below; the remaining open questions are
in §10); nothing built yet. It comes after the IAM core ([iam-policies.md](iam-policies.md), phase 1
first), so every app step is an IAM action from the start. Related:
[plugin-ecosystem.md](plugin-ecosystem.md) (tiers, index, manifest v2), [docker.md](../docker.md),
[guardrails.md](../guardrails.md#device-capability-ceiling), [security.md](../security.md#plugins-on-devices),
[threat-model.md](../threat-model.md).

The owner's idea: "we can integrate with existing software, but what if we can come up with
install/update/remove routines so everything can be done from one place, and then maybe routines to
open this, so Hearth really becomes the hearth for all software you run on your node."

## Problem

Every official plugin (`plugins/`: pihole, beszel, netalertx, prometheus, ntfy, telegram, openai,
anthropic, openwrt, opnsense, unifi, proxmox, esphome, talos, kubernetes) only **connects** to software
that already runs somewhere. To get Pi-hole into Hearth a user installs it by hand (a compose file,
`curl | bash`, a NAS app store), picks a password, copies its URL and password into **Platforms →
Connect platform**, and keeps it updated by hand. Hearth sees the containers (`device.docker.list`) and
restarts them (`device.docker.restart`), but cannot create, pull, update or remove one: docker.md
promises "no exec, create, remove, pull, or passthrough".

The package that connects to an app should also, on a node the user picks, **install, configure,
update, roll back, remove and open** it, from the same page, under the same policy and audit, and an
app already running should be **adopted**, not reinstalled.

## Goals

- One **Apps** view per device and per hub: what runs, from where, at which version, managed or only
  linked, update available, open, remove.
- **Adopt first.** An app found running (by its containers' images) is linked in one click: plugin
  instance connected, UI opened. Taking over its updates is a separate, explicit step.
- **Install wires the plugin.** Installing Pi-hole leaves a running Pi-hole *and* a connected Pi-hole
  instance with a password Hearth generated and sealed.
- **Every step is an IAM action**, audited; install, update and data deletion are dangerous.
- **The agent decides for itself.** A device runs only app releases its ceiling allows and that it can
  verify without trusting the hub (§5.3), checking each spec and image digest itself.
- **Pinned supply chain.** Every image pinned by digest in a signed index entry; an update shows what
  changes (images, ports, mounts, permissions) before it runs.
- Web UI, CLI and MCP at parity; sensitive steps ask for the password again in the web UI.

## Non-goals (v0)

- An app store competing with Umbrel, CasaOS or TrueNAS. The catalog is the official plugins' apps,
  plus community entries later, under the community plugins' review.
- A user's own compose file in v0 (later as an unreviewed drop-in, §3.6), and never a paste box.
- systemd units, distro packages and `curl | bash` installers as install targets (§4, Targets).
- Kubernetes and Proxmox targets in v0. Both are official plugins now; neither has apply or create
  commands (the Kubernetes plugin restarts, scales, cordons and drains; the Proxmox role is
  `VM.Audit` + `VM.PowerMgmt`).
- A proxy through the hub (§3.7): v0 opens a link.
- App data backup and restore (§3.6).
- Automatic updates.
- Lifecycle logic inside the WASM plugin: plugins keep "no host function to run anything on a device"
  (plugin-ecosystem.md §3). Lifecycle is declared data that core and the agent execute.

## 1. How others do it

Read from public docs on 2026-12-06 (sources at the end). "[unverified]" marks what came from memory or
a secondary source.

| Platform | Manifest | Update / rollback | Open | What went wrong |
| --- | --- | --- | --- | --- |
| Home Assistant apps (ex add-ons) | `config.yaml`: image + version tag, ports, maps, options schema, privilege knobs; a 1–6 security rating computed from them | version bump in a Git repo; rollback via partial backup [unverified] | **ingress**: a single-origin proxy inside HA that signs the user in | CVE-2026-34205: `host_network` apps exposed unauthenticated endpoints to the LAN. CVE-2023-27482: Supervisor API auth bypass. Custom repos unvetted |
| Umbrel | `umbrel-app.yml` + compose; images `repo:tag@sha256:<index digest>`; no build, socket, privileged or broad mounts | team bumps apps; no documented rollback [unverified] | per-app proxy, auth on by default | weak default passwords until 0.4.8; CVE-2024-49379 (login-redirect XSS to RCE); community stores unvetted |
| CasaOS | compose + `x-casaos` | re-pull, no rollback [unverified] | plain host:port link | CVE-2023-37265/37266: gateway trusted 127.0.0.1, weak JWT secret, root RCE |
| Cosmos Server | compose-like + routes | market auto-updates [unverified] | own reverse proxy and auth | CVE-2023-49091, CVE-2026-49446, CVE-2026-49447: the auth proxy is the attack surface |
| Runtipi | `config.json` (integer `tipi_version`, generated `random` secrets) + compose | one-click update; roll back to a backup | Traefik route | CVE-2026-25116 (path traversal → host RCE), CVE-2026-24129 (command injection via backup names), CVE-2026-47277 (symlinked logos read `.env`) |
| YunoHost | `manifest.toml` v2 with resources the core provisions; bash scripts | **safety backup before every upgrade, restored on failure** | SSOwat portal + LDAP | upgrade scripts break native installs |
| Portainer templates | JSON: image, env, ports, volumes, privileged | none: deploy and forget, usually `:latest` | published port | templates age; nothing to update against |
| Coolify | compose + generated `SERVICE_PASSWORD_*` | redeploy | generated FQDN | Jan 2026: 11 critical flaws, mostly command injection from fields into shells |
| TrueNAS apps | `app.yaml` + values + questions + Jinja compose | update snapshots app datasets, **Roll Back**; host paths not snapshotted | portal links | k3s → Docker move stranded TrueCharts users; tag pins, not digests |
| Helm / Artifact Hub | chart + values; `.prov` or cosign on the OCI digest | `helm rollback` re-applies manifests, not PVC data; `helm diff` | Ingress | signing optional and rarely enforced |
| Proxmox helper scripts | bash per app, `curl \| bash` as root | `update` script; no pinning | prints `http://ct-ip:port` | unsigned scripts from a mutable branch; repo archived and moved |

**What Hearth takes from them:**

1. **Digest pins in a signed entry** (Umbrel's index digest, Helm's signature over the exact artifact),
   not tags, `:latest` or a mutable branch.
2. **A privilege score from the manifest** (HA's rating) becomes permission atoms, risk rating and atom
   diff, tied to the device ceiling.
3. **Host network is exposure, loopback is not trust**: `app:network:host` is an atom rated High, and
   nothing trusts a source address.
4. **The auth proxy is the attack surface**: link first; a later proxy on a separate origin.
5. **Generate secrets once, store them, let the user see them**; no default passwords.
6. **No shell strings from fields; store content is hostile input**: settings render only into typed
   env values and port numbers; the agent speaks HTTP to the engine.
7. **Package version apart from upstream version**: the plugin `version` is the package, `app.version`
   upstream.
8. **Updates must be reversible, and data is the hard part**: keep the old container for an image
   rollback, say plainly that data does not roll back.
9. **Deploy-and-forget cannot update**: record the desired state, label what is created, adopt by image
   identity.
10. **Don't strand users on a runtime change**: the `app:` block is target-neutral (`targets:`).

## 2. Where a lifecycle lives: an `app:` block in the plugin manifest

Decided: the plugin manifest v2 (`internal/plugins/manifest2.go`, `IndexEntry` in
`internal/plugins/registry.go`) gains an optional top-level **`app:`** block and a kind **`app`**:

| Package | `kinds` | `module` | Example |
| --- | --- | --- | --- |
| integration only (today) | `[integration, …]` | yes | `openai`, `telegram` |
| integration + app | `[integration, app, …]` | yes | `pihole`, `beszel`, `netalertx` |
| app only | `[app]` | none | Jellyfin, Uptime Kuma |

One package reuses everything the index does already (tiers from the signing key, reserved official
names, `serial` / `expires` replay protection, revocation, README rendering, the atom diff and risk
rating) and lets an install wire the plugin instance from the same document. The cost: the manifest
validator gains a rule for module-less `kinds: [app]` packages. The WASM code never runs a lifecycle
step; core parses the block on the hub and the agent executes a normalized spec.

```yaml
manifest: 2
name: pihole
version: 0.2.0
kinds: [integration, discovery-source, app]
runtime: wasm
module: pihole.wasm
# ... permissions, settings, commands, ui as today ...
app:
  id: pihole
  version: "2025.11.0"             # the app's own version, shown to people
  targets: [docker]                # docker (v0); later: kubernetes, proxmox-lxc
  platforms: [linux/amd64, linux/arm64]
  services:                        # a compose subset, parsed and normalized by the hub
    pihole:
      image: docker.io/pihole/pihole@sha256:<index digest>   # digest required; the tag is display only
      tag: "2025.11.0"
      restart: unless-stopped
      ports:
        - {name: dns-udp, container: 53, protocol: udp, host: 53}
        - {name: dns-tcp, container: 53, protocol: tcp, host: 53}
        - {name: web, container: 80, protocol: tcp, host: 8053, configurable: true}
        - {name: web_tls, container: 443, protocol: tcp, host: 8453, configurable: true}
      volumes:
        - {name: etc, container: /etc/pihole}               # a named volume, labelled with the install
      env:
        TZ: {from: setting.tz}
        FTLCONF_webserver_api_password: {secret: admin_password}
  secrets:                         # generated on a master at install, sealed
    admin_password: {generate: password, length: 24}
  settings:                        # asked at install; JSON Schema subset, as plugin settings
    type: object
    properties:
      web_port: {type: integer, default: 8053, title: Web port, maps_to: services.pihole.ports.web.host}
  health:
    http: {port: web, path: /admin/, expect: 200}
    within: 60s
  open:
    - {label: Admin, port: web, path: /admin/}
  connect:                         # the plugin instance an install creates and keeps in step
    settings:
      url: "https://{{device.address}}:{{port.web_tls}}"
      tls: fingerprint
      fingerprint: "{{tls.fingerprint.web_tls}}"   # captured by the hub at the first health check
    secrets:
      password: admin_password
  detect:                          # how a running app is recognised for adoption
    images: [docker.io/pihole/pihole, pihole/pihole]
    systemd: [pihole-FTL.service]
  data:
    keep_on_remove: true
  update:
    rollback: image                # image | none: data a newer version wrote may not read in an older one
```

The hub refuses, at index load and again on the agent (§5.4): `privileged`, `pid` / `ipc` / `userns:
host`, `devices`, `cap_add` beyond an allow-list, a `security_opt` that disables a profile, `build`,
`extends`, any host bind mount (v0 uses named volumes only), tags without a digest, and any unknown
key. What a spec may ask for only as a **permission atom**, shown in the risk rating and the update
diff: `app:port:<n>/<proto>` below 1024, `app:network:host`, `app:mount:docker-socket:ro`,
`app:mount:host:<path>:ro` from a short fixed list (`/proc`, `/sys`, `/etc/os-release`),
`app:cap:<NET_ADMIN|NET_RAW>`, `app:device:<path>`.

## 3. The lifecycle

### 3.1 Install

1. **Plan** on the hub (`internal/apps`, new): normalize the spec, apply settings, check the device's
   platform, reported ceiling, free disk, port conflicts with its containers, and the agent's protocol
   minor. The plan lists images by digest, ports, mounts, atoms, the ceiling change needed and the
   plugin instance it will create.
2. **Confirm** with the password again: one dialog, decided as two nested actions
   (`device.capabilities.raise`, then `app.install`), both audited.
3. **Secrets**: generated on the master with `crypto/rand`, sealed per field into `app_installs`
   (`internal/seal`, purpose `hearth app secret v1`), sent only inside the `AppApply` request on the
   agent's mTLS stream, sealed again into the plugin instance by `connect`. Never logged, audited, in a
   plan or in device-plugin args.
4. **Apply** on the agent (§5.4): pull each image by digest, check the pulled image's `RepoDigests`
   (assumption: the engine records the index digest there for a by-digest pull; verify on Docker and
   Podman), create labelled volumes and network, create and start the containers.
5. **Health**: polled until `within`; a failure leaves the containers for diagnosis, the install
   `failed`, with **Remove** and **Retry**.
6. **Connect**: `plugin.instance.create` with the rendered settings and secrets, its own decision on
   the install's re-auth. Where the app serves HTTPS with its own certificate (Pi-hole v6 does), the
   hub pins its SHA-256 at the first health check, on the connection it opened to the address it just
   installed to (trust on first use), so the generated password never crosses the LAN in clear. The
   Pi-hole manifest has no `tls` / `fingerprint` settings today: phase 5 adds them. An app without TLS
   connects over `http://` and the dialog says so.

### 3.2 Configure

Settings changes re-render the spec; the diff is shown; apply recreates the containers, data kept. A
`configurable` port is a new atom only below 1024.

### 3.3 Update, pinning, rollback

- **Where updates come from** (decided): pins live in the signed official index, read every 12 h while
  an app from it is installed; the bundled copy is the offline fallback.
- **Manual** (decided): an install stays on its release until someone updates it, after a review: app
  version, image digests old → new, ports, mounts, env keys (never values), atoms added (in red),
  changelog link, whether rollback is possible. "Hold" (`app.configure` with `hold: true`) silences the
  badge.
- **Apply**: the agent pulls the new images first (nothing stops if a pull fails), renames the running
  containers `<name>.hearth-prev`, stops them, creates and starts the new ones.
- **Automatic image rollback** (decided): if health fails within `within` after an update of an app
  declaring `rollback: image`, the hub rolls back by itself, audited.
- **Rollback**: removes the new containers, renames `.hearth-prev` back, starts them. Only images roll
  back, never data; an app whose new version migrates data declares `rollback: none`, and the dialog
  says so. The previous container goes on the next update or when the admin accepts the release
  (**Keep**): one step of history.

### 3.4 Remove

**Keep data** (the default, from `data.keep_on_remove`) removes the containers and marks the install
`removed`; reinstalling reuses the volumes. **Delete data** (`app.data.delete`) removes the app's named
volumes, found by their `io.hearth.install` label. The plugin instance is offered for removal in the
same dialog (`plugin.instance.remove`), and the ceiling grant is lowered (`device.capabilities.set`).

Named volumes, not bind mounts, in v0: the engine creates, labels and deletes them through its API, so
the agent never touches files a container's user owns, and rootless Podman or a Talos DaemonSet agent
works the same.

### 3.5 Health

From the `health` block (HTTP or TCP from the hub, or from the device with `probe`), plus the engine's
own `HEALTHCHECK` state and restart count, already in `device.docker.list`. Automations use the
existing `check` action; an `app_state` trigger comes later.

### 3.6 Later

- **Backup and restore** of app data: tar the app's volumes through a pinned helper container, stream
  to the hub's S3 target (`internal/s3`), encrypted like hub backups; `app.backup` (safe) and
  `app.restore` (dangerous).
- **A user's own compose file** (decided): later, as an unreviewed drop-in package under `plugins.d`,
  tier Custom with a red badge, pinned by digest, under the same refusal rules and atoms. No paste box:
  that would make Hearth a generic container manager, which Portainer and Komodo already are.

### 3.7 Open

Decided: a link first. `open` entries name a port and path; the hub renders
`http(s)://<device address>:<host port><path>`. `app.open` is decided and audited per click. It works on
the LAN and over the tailnet when the device's address is a tailnet one. An entry may carry `app_url:`
for a phone app scheme, shown as a second link.

A proxy through the hub, if ever, gets its own design note, and only on **a separate origin per app**
(`<app>-<device>.<hub name>` with a hub-CA certificate, or its own port), never under the hub's origin:
an app's XSS there would run next to the admin session. It would authenticate with an origin-scoped
cookie minted from a one-time ticket `app.open` returns, strip the hub's cookies and `Authorization`,
keep the app's own login in front, reach only the install's declared ports, and audit each session.

## 4. Policy: IAM actions, actors and resources

Each step is an action in the table (`internal/policy/policy.go`), with its class, the actor kinds it
admits, and its resource ([iam-policies.md](iam-policies.md) §2.3): `device/<id>` for an install (with
the app named in the detail, matched as `app/<app>/*`) and `app/<app>/<install id>` after it.

| Step | Action | Class | Admits | Re-auth (web) |
| --- | --- | --- | --- | --- |
| Browse the catalog, the installs, found apps | `app.list` | read | `web`, `admin`, `mcp`, `automation`, `runbook` | no |
| Plan any step | the step's action with `dry_run` | as the step | as the step | no |
| Open | `app.open` | read | `web`, `admin`, `mcp`, `automation`, `runbook` | no |
| Remove, keep data | `app.remove` | safe | `web`, `admin` | no |
| Adopt (link) | `app.adopt` | safe | `web`, `admin` | no (the plugin instance it connects takes its own) |
| Install | `app.install` (+ `device.capabilities.raise` for a new grant) | dangerous | `web`, `admin` | yes |
| Configure | `app.configure` | dangerous | `web`, `admin` | when atoms grow |
| Update | `app.update` | dangerous | `web`, `admin`, `mcp`, `automation`, `runbook` | when atoms grow |
| Roll back | `app.rollback` | dangerous | `web`, `admin`, `mcp`, `automation`, `runbook` | no |
| Take over | `app.takeover` | dangerous | `web`, `admin` | yes |
| Remove, delete data | `app.data.delete` | dangerous | `web`, `admin` | yes |
| Show the generated password | `app.secret.reveal` | dangerous | `web`, `admin` | yes |
| Start, stop, restart | `device.restart` and the Docker actions, as today | safe | as today | no |

Decided (who may act): install, take-over and data deletion only from the web UI, with the password
again, and the CLI on a hub host; the actor kinds are a floor in the table that no policy widens.
Update and rollback are also allowed from MCP, automations and runbooks, and `HearthDefaults` holds
them for approval (`confirm`); approving takes the password again. An admin may attach
`allow app.update on app/pihole/*` to one automation, which waits for approval once, as any widening
save does. Each app package ships managed policies `<App>ReadOnly` (list, open, health),
`<App>Operator` (plus restart and update) and `<App>Admin` (everything above the floors).

Every entry is audited with the app, tier, release digest, image digests and granted atoms, never a
secret or a generated value. The hub denies a step beyond the device's reported ceiling before it can
be held. Dry runs (`dry_run`, CLI `--dry-run`, MCP `dry_run`) plan and audit the decision as
`dry-run`.

### State: desired on the hub, actual on the device

The store holds only the desired state; the actual state is read from the engine by labels.

- A new global, critical table `app_installs` (like `plugin_installs`): install ID, device, app, tier,
  release digest, settings, secrets sealed per field, mode (`managed` | `adopted` | `removed`), the
  previous release, who and when. Replicated, re-sealed on a CA rotation (`cmd/hearth/carotation.go`),
  in the backup.
- Every container the agent creates carries `io.hearth.app`, `io.hearth.install` and
  `io.hearth.release` labels, which `device.docker.list` returns (bounded), so the Apps view is the
  join of `app_installs` with one list call, and drift shows as drift.

### Targets

| Target | Via | Order |
| --- | --- | --- |
| **Docker / Podman on an agent device** | a new `AppRequest` on the agent stream, Engine API over the unix socket (`internal/agent/docker.go` already discovers the socket and lists, logs, starts, stops, restarts) | **v0** |
| Kubernetes | the Kubernetes plugin: server-side apply of digest-pinned manifests, or adopting a Flux `HelmRelease` / Argo `Application` | later |
| Proxmox LXC | the Proxmox plugin creates an LXC (assumption, unverified: `POST /nodes/{node}/lxc`, needing `VM.Allocate` and `Datastore.AllocateSpace`), installs the agent, then a Docker app | later |
| systemd units, distro packages | | adopt only, never install |

Docker first: the agent already speaks the Engine API with bounds and a ceiling; Pi-hole, Beszel,
NetAlertX, ntfy and Prometheus ship official images; one runtime covers Pi, NAS, VM and laptop; the spec
is declarative and checkable entry by entry. Packages need root `exec` with distro logic (YunoHost's
whole burden), and a ceiling cannot bound what a postinst does.

**No compose binary on the device.** The hub parses the compose subset and sends a normalized protobuf
`AppSpec`; the agent maps it to Engine API calls (`POST /images/create?fromImage=repo@sha256:…`,
`/containers/create`, `/start`, `/stop`, `/rename`, `DELETE /containers/{id}`, `/volumes/create`,
`DELETE /volumes/{name}`, one bridge network per install). Podman's compatible API is checked for list,
logs and start/stop today, not yet for create, pull, rename and volumes (phase 4). The RSS cost is
measured against the 25 MB budget.

## 5. Security

### 5.1 The ceiling: a separate `apps` grant, enforced by the agent

Decided: a per-device `apps` grant, by app name plus atom set, verified by the agent, **never implied
by `docker` control**. Creating a container is root on the host (a bind mount of `/` is enough), so
every device with Docker control on would silently gain root-equivalent create.

- `agentv1.Ceiling` gains `repeated AppGrant apps`, shaped like `PluginGrant`: `{name, tier, atoms[],
  release}`. `CheckHubCeiling` validates it entry by entry; the agent's `union` and `equal` include it;
  agents below the new protocol minor take no app requests and their card asks to upgrade.
- Raising it is `device.capabilities.raise` (dangerous, password again); lowering it
  `device.capabilities.set`. CLI: `hearth device capabilities pi --set apps=pihole`.
- `--local-ceiling` devices take apps only from a new agent flag `--allow-app NAME[@DIGEST]`, mirroring
  `--allow-plugin` and its trust-on-first-use pin file.
- The agent checks every `AppRequest` itself (`policy.AppWithinCeiling`, new): app granted, release
  verifiable, every atom the spec uses granted, and the spec's hard rules.

**What a compromised hub can still do.** On a device without `--local-ceiling` the hub pushes the
ceiling, so a compromised hub can raise `apps` (the password protects the web UI, not a taken hub
process). The real bound is that the agent installs only a release it verifies **without the hub**, with
that release's own spec: the hub can start Pi-hole or the Beszel agent as the catalog declares them,
never an image, mount or privilege of its choosing. It can still choose settings rendered into env
(point the Beszel agent's `HUB_URL` elsewhere): residual. An app with `app:mount:docker-socket:ro` is
root-equivalent by design, and the rating says so.

### 5.2 Phase 0 first

Decided: the agent verifies app releases itself, and nothing that installs ships before it.

### 5.3 The agent's trust root

- **The bundle in its own binary (v0).** The agent is the same binary as the hub, and
  `internal/plugins/bundled` embeds the official bundle's `index.json` (the agent never reads it
  today). The agent recomputes the release digest of the spec it was sent and finds it in **its own**
  bundle; the release workflow's checksums and Sigstore signature already cover the binary. The agent
  reports the release digests it carries in its facts (bounded) and the hub offers only those; an agent
  older than the hub is offered **Upgrade agent first**. App specs must be embedded even when modules
  are not (check the size gate).
- **Signed index entries, next.** The community index key is compiled into every build; the official
  key is linked in when a release is built (docs/plugins.md). The index is signed whole, so the agent
  would need the whole index and its signature; proposed instead: a per-entry signature (`entry_sig`
  over one entry's canonical JSON) in index format 2, so an `AppApply` carries a few KiB.
- **Admin-added indexes and custom apps** install only on a grant that pins the release digest
  (`--set apps=name@digest`, or `--allow-app name@digest`), as device plugins are pinned today.

### 5.4 The agent request

A new `AppRequest` (oneof `apply`, `remove`, `rollback`, `inspect`) beside `DockerRequest`, so
docker.md's promise about the Docker capability stays true. `AppApply` carries the normalized `AppSpec`,
the release digest, the per-entry signature when there is one, the rendered settings and the secret
values for env. The agent recomputes the digest (never trusting the one sent), builds every Engine API
URL itself from validated names, pulls by digest only and checks it after the pull, reads progress
streams bounded, writes no secret to its disk or log, and holds no engine connection between requests.
Secrets reach the engine as container env, readable by anyone with that host's Docker socket: a
residual risk the docs state.

### 5.5 Supply chain

Image references are `repo@sha256:<image index digest>`; `platforms:` lists what the index covers, and
the plan refuses a device whose arch is missing. Entries carry `serial` / `expires` and revocation as
plugins do. Decided: **a revoked app release is marked Revoked and notified**, with update or removal
offered; it keeps running (stopping a revoked Pi-hole takes the LAN's DNS down; plugins stop on
revocation because they run inside the hub, an app does not). Community app entries get CI checks in
`plugins-index/` (every image pinned, the digest resolves for each platform, no refused key, atoms match
the spec). The `tag` is display only. Upstream cosign verification may come later.

### 5.6 Secrets, shell-outs, open

Secrets are generated on a master, sealed per field, re-sealed on CA rotation, never in the audit log,
plans, logs, the replication stream in clear, device-plugin args or the agent's disk. **Show password**
is `app.secret.reveal` (dangerous, password again), audited, the value not. No shell-outs: the agent
speaks HTTP to the engine; settings render only into declared env values and port numbers,
type-checked. Link mode adds no path into anything.

### Threat model delta (threat-model.md §6, §7)

| | Threat | Mitigation |
| --- | --- | --- |
| E | A compromised hub installs a root container | Only releases the agent verifies without the hub, with their spec; never through Docker control; hard rules and atoms checked on the agent. Residual: raising `apps` on a device without `--local-ceiling`, and choosing settings |
| T | An image tag moved upstream | Pinned by index digest in a signed entry; the pulled digest checked |
| T | A replayed old index hides a revoked release | `serial` / `expires` |
| S | A community app poses as official | Tier from the signing key; reserved names; badge in every dialog |
| E | An update quietly adds host network, a socket mount or a low port | Atoms compared as sets; growth needs a ceiling raise with the password; shown in red |
| I | Generated secrets leak | Sealed at rest; only in `AppApply` over mTLS; never logged or written by the agent. Residual: container env readable by Docker-socket users |
| E | Proxied app JavaScript reaches the admin session | No proxy in v0; later a separate origin per app |
| D | An app fills the disk or takes a needed port | The plan checks free disk and port conflicts; volumes labelled |
| R | Unclear what was installed | `app.install` / `app.update` entries record tier, release and image digests, atoms |
| T | A managed container changed by hand | Drift shown from the labels; take-over or update re-applies the spec |

Not defended: what the app does once running, as powerful as its atoms say.

## 6. Adopt, don't replace

- **Detect**: on `device.docker.list` (read), match containers against catalog `detect.images`
  (repository, ignoring tag): **Found: Pi-hole (pihole/pihole:2025.10.0), not managed**. systemd matching
  needs a small bounded fact later (`internal/agent/facts.go` lists no units today); v0 adopts
  containers only.
- **Link** (`app.adopt`): records an `adopted` install, opens it, offers **Connect** with the URL
  prefilled from the published port. Nothing changes on the device.
- **Take over** (`app.takeover`, optional, after v0): recreates the container from the catalog spec,
  mapping its existing volumes and only the paths the spec declares; refused when the plan cannot map
  cleanly.
- **Ignore** hides it, as network hosts can be ignored.

A user who runs everything under Portainer, Komodo, a NAS app store or Flux keeps doing so: Hearth
links, opens, restarts and watches, and never requires a take-over.

## 7. UX

- **Device page → Apps card**: managed, adopted and found apps; version, health, update badge,
  **Open**, **Update**, **Restart**, and a menu (Configure, Roll back, Remove).
- **Apps page**: every app on every device; **Install app** → catalog (tier badges, README, platforms,
  risk) → device (Docker reported, right arch, new-enough agent) → settings → plan → confirm with the
  password.
- **Platforms → Connect platform** gains **Install it for me** for plugins with an `app:` block, and
  shows found instances first.
- **CLI** (hub host, `--dry-run` on all): `hearth app list|catalog|install|update|rollback|remove
  [--delete-data]|adopt|takeover|open`.
- **API**: `GET /api/v1/apps`, `GET /api/v1/apps/catalog`, `POST /api/v1/devices/{id}/apps`,
  `POST /api/v1/apps/{install}/update|rollback|configure|adopt|takeover|open`,
  `DELETE /api/v1/apps/{install}?delete_data=true`; typed client in `web/src/api/`.
- **MCP**: `list_apps`, `open_app`, `plan_app` (read), `update_app` (held for approval by default). No
  install or remove tools.
- **Automations and runbooks**: an `app_update` action (held by default) and an `app_state` trigger
  after v0.

## 8. v0: the smallest slice that ships the demo

**Demo:** on a fresh Raspberry Pi with Docker, enrolled with the one-command install: **Apps → Install
app → Pi-hole → this Pi → Install** (password once). Within a minute Pi-hole runs, the Pi-hole instance
is connected with a generated password, its stats show, and **Open** goes to its admin UI. **Update**
shows a diff and applies; **Remove** asks keep or delete data.

In v0: Docker/Podman on a Linux agent (amd64, arm64); **Pi-hole** and the **Beszel agent**, both in the
bundled official catalog. Pi-hole v6 needs 53/udp and 53/tcp (atoms) plus a web port; DHCP's
`NET_ADMIN` is left out ([docker-pi-hole](https://github.com/pi-hole/docker-pi-hole)). The Beszel agent
uses `network_mode: host` and mounts `/var/run/docker.sock:ro`, with env `LISTEN`, `KEY`, `HUB_URL`,
`TOKEN` ([Beszel agent installation](https://beszel.dev/guide/agent-installation)): atoms rated High,
and a read-only socket is still root-equivalent, which the dialog says. If its wiring proves heavy,
Pi-hole ships first. Steps: plan, install (ceiling raise, connect), update with review, automatic and
manual image rollback, remove with or without data, adopt (link), open. Surfaces: device card, Apps
page, CLI, API, MCP read tools (`update_app` with phase 7). The trust root, the `apps` ceiling,
`--allow-app` and an agent protocol minor bump.

Out of v0: take-over; Kubernetes, Proxmox LXC and package targets; a proxy; data backup; automatic
updates; community app entries; custom compose; the `app_state` trigger and `app_update` action;
several installs of one app per device; Windows and macOS agents as targets.

## 9. Phases (each one PR, after IAM phase 1)

0. **Agent trust root.** Release digests read from the agent's embedded bundle, reported in its facts,
   a verifier; app specs embedded even without modules; size gate checked.
1. **Policy actions and store.** The `app.*` actions of §4 in the table, as IAM actions with classes,
   actors and re-auth flags; tests (denied, wrong actor, beyond the reported ceiling);
   `app_installs` (global, critical, sealed fields, CA-rotation re-seal); no behaviour.
2. **Manifest `app:` block.** Parser, normalizer to `AppSpec`, refusal rules and atoms, risk rating and
   atom diff, module-less `kinds: [app]`, release digest over the normalized spec; a test per refused
   key; a fuzzed normalizer.
3. **Ceiling `apps` and `--allow-app`.** Proto, `CheckHubCeiling`, `AppWithinCeiling`, the flag and its
   pin file, protocol minor, the Capabilities card; negative tests; CLAUDE.md's security rules gain the
   `apps` line.
4. **Agent Engine apply.** `AppRequest` apply/remove/inspect, pull by digest and check, volumes,
   network, labelled containers, bounded streams, hard rules re-checked; negative tests; RSS measured;
   Podman checked.
5. **Hub install, remove, open, CLI.** `internal/apps`, secrets, health wait, TLS pinning, connect,
   link open, API, `hearth app`; Pi-hole's `app:` block and `tls` settings; `task e2e:apps` (compose
   with a local registry), in Taskfile.yml and CLAUDE.md.
6. **Web UI.** Apps page, device card, install with re-auth, remove dialog, **Install it for me**; MCP
   read tools.
7. **Update and rollback.** Review diff, `.hearth-prev`, automatic image rollback, `update_app` held
   for approval.
8. **Adopt.** Labels and images matched to `detect`, link, connect; the Beszel agent's `app:` block.
9. **Docs.** `docs/apps.md`, getting-started, landing, README, the "?" tips, security.md and
   threat-model.md; each of 5–8 updates its part.

Later, each its own issue: per-entry signatures; take-over; systemd adoption facts; a proxy on a
separate origin; app data backups; the Kubernetes and Proxmox LXC targets; community app entries; the
`app_state` trigger and `app_update` action; opt-in automatic patch updates.

### Risks

- **Scope creep into an app store.** Each app is maintenance (Pi-hole v5 → v6 changed env and API).
  Only apps with a Hearth plugin in v0, digests bumped by a scheduled CI job.
- **Docker socket = root.** The `apps` ceiling and the agent's checks are the line; a bug there is a
  root escalation: fuzzing, and a security review of phases 0, 3 and 4.
- **Port 53 on Pi distros** may be taken (systemd-resolved's stub); the plan must explain, not fail
  obscurely.
- **Rollback after data migration** corrupts data: `rollback: none` and clear copy.
- **Agent memory**: pull progress and create bodies stay bounded.
- **Adoption mismatch**: forked or renamed images (lscr.io vs docker.io) need `detect` aliases.

## 10. Decisions and open questions

Decided by the owner, 2026-12-06:

- Phase 0 first: the agent verifies app releases itself (§5.2, §5.3).
- The `app:` block in the plugin manifest v2, with an `app` kind and app-only packages (§2).
- Image pins in the signed official index, refreshed every 12 h, the bundle as offline fallback (§3.3).
- A separate per-device `apps` grant, never implied by `docker` control (§5.1).
- Install, take-over and data deletion from the web UI (re-auth) and the CLI only; update and rollback
  also from MCP, automations and runbooks, held for approval by default (§4).
- Manual updates, automatic image rollback on failed health (§3.3).
- A user's own compose later, as an unreviewed drop-in; no paste box (§3.6).
- Open as a link first; a proxy only on a separate origin, in its own note (§3.7).
- A revoked release is marked and notified, and keeps running (§5.5).

Open:

- **Re-auth on a plain update or configure.** §4 asks for the password again only when atoms grow, as
  plugin updates do today; IAM decision 8 (every dangerous web action) would ask every time. Settle it
  with decision 8's PR.
- **Per-entry signatures** (format and key handling) before admin-added and community app entries.
- **Automatic patch updates**, opt-in per install, as a later issue.

## Sources

Read 2026-12-06.

- Home Assistant apps: [configuration](https://contributors.home-assistant.io/apps/reference/configuration/),
  [security rating](https://contributors.home-assistant.io/apps/guides/security/),
  [repositories](https://contributors.home-assistant.io/apps/guides/repository/),
  [ingress](https://www.home-assistant.io/blog/2019/04/15/hassio-ingress/),
  [CVE-2026-34205](https://www.tenable.com/cve/CVE-2026-34205),
  [Supervisor disclosure (CVE-2023-27482)](https://home-assistant.io/blog/2023/03/08/supervisor-security-disclosure).
- Umbrel: [umbrel-apps](https://github.com/getumbrel/umbrel-apps/blob/master/README.md),
  [0.4.8 default passwords](https://community.umbrel.com/t/umbrel-0-4-8-is-out-with-cryptographically-secure-default-app-passwords/4696),
  [CVE-2024-49379](https://cve.circl.lu/vuln/CVE-2024-49379),
  [community app stores](https://umbrel.com/support/apps/how-to-add-a-community-app-store).
- CasaOS: [AppStore](https://github.com/IceWhaleTech/CasaOS-AppStore),
  [x-casaos](https://www.zimaspace.com/docs/developer/app-store-compose-x-casaos),
  [SonarSource on CVE-2023-37265/37266](https://www.sonarsource.com/blog/security-vulnerabilities-in-casaos),
  [CVE-2025-34171](https://www.tenable.com/cve/CVE-2025-34171).
- Cosmos: [compose](https://cosmos-cloud.io/docs/cosmos-compose/), [market](https://cosmos-cloud.io/docs/market),
  [CVE-2023-49091](https://nvd.nist.gov/vuln/detail/CVE-2023-49091),
  [CVE-2026-49446](https://advisories.gitlab.com/golang/github.com/azukaar/cosmos-server/CVE-2026-49446/).
- Runtipi: [config.json](https://runtipi.io/docs/reference/config-json),
  [backup and restore](https://runtipi.io/docs/guides/backup-and-restore),
  [CVE-2026-25116](https://nvd.nist.gov/vuln/detail/CVE-2026-25116),
  [CVE-2026-24129](https://nvd.nist.gov/vuln/detail/CVE-2026-24129),
  [CVE-2026-47277](https://nvd.nist.gov/vuln/detail/CVE-2026-47277).
- YunoHost: [manifest](https://doc.yunohost.org/en/dev/packaging/manifest),
  [resources](https://doc.yunohost.org/en/dev/packaging/resources),
  [scripts](https://doc.yunohost.org/en/dev/packaging/scripts).
- Portainer: [template format](https://docs.portainer.io/advanced/app-templates/format),
  [templates](https://github.com/portainer/templates).
- Coolify: [compose](https://coolify.io/docs/knowledge-base/docker/compose),
  [eleven critical flaws](https://thehackernews.com/2026/01/coolify-discloses-11-critical-flaws.html),
  [CCB warning](https://ccb.belgium.be/advisories/warning-critical-coolify-vulnerabilities-patch-immediately).
- TrueNAS: [apps](https://github.com/truenas/apps),
  [managing apps](https://www.truenas.com/docs/truenasapps/managingapps),
  [host paths not snapshotted](https://forums.truenas.com/t/hostpath-snapshots-on-app-update/51114),
  [TrueCharts deprecation](https://truecharts.org/news/scale-deprecation).
- Helm: [rollback](https://helm.sh/docs/helm/helm_rollback/), [provenance](https://helm.sh/docs/topics/provenance/),
  [helm-diff](https://github.com/databus23/helm-diff),
  [Artifact Hub repositories](https://artifacthub.io/docs/topics/repositories/).
- Proxmox helper scripts: [community-scripts](https://github.com/community-scripts/ProxmoxVE),
  [archived tteck/Proxmox](https://github.com/tteck/Proxmox),
  [forum thread](https://forum.proxmox.com/threads/how-safe-are-the-updatable-pve-helper-scripts.174400/).
