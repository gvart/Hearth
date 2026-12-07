# Named policies you attach: an IAM-style model, sized for a homelab

**Status:** decided 2026-12-06 by the owner (decisions in §8); nothing built yet. Phase 1 (§7) comes
first, then the app lifecycle ([app-lifecycle.md](app-lifecycle.md)) defines its actions in this model
from the start. Related: [guardrails.md](../guardrails.md), [security.md](../security.md),
[mcp.md](../mcp.md), [plugin-ecosystem.md](plugin-ecosystem.md).

The owner's request: "an AWS IAM-like protocol where we can have different policies; each new
service/plugin defines the permissions it has and then we can attach them, so it will be easier."

## Summary

Keep the engine (`internal/policy.Engine.Do`: decide, audit before running, hold for approval) and the
built-in action table. Replace what hurts: `policy.yaml`'s **class × actor-kind** modes. Instead there
are **named policies** of `allow` / `confirm` / `deny` statements over **actions and resources**,
**attached** to a principal: one MCP token, one automation, one runbook, a group, the admin. Hearth and
every plugin and app ship **managed policies** generated from what they already declare.
Re-authentication, the approval floors, fixed protocol actions, token scopes and the device ceiling
become **floors and boundaries** that no policy edit removes. Every decision names what made it. Most of
AWS IAM is left out on purpose (§4).

## 1. Today's model

### What decides an action

`Engine.Do` (`internal/policy/engine.go`) runs these steps for every `Request{ActorKind, ActorID,
Action, Target, Detail, Precheck, DryRun}`:

1. **The rule table** (`rules` in `internal/policy/policy.go`, 104 actions). Each has a class (`read` /
   `safe` / `dangerous`), the actor kinds it admits, and `fixed` or `fixedFor` for protocol actions no
   operator could stop to approve. An action not listed is denied ("unknown action"); a wrong actor kind
   is denied.
2. **The configuration** (`policy.Config`, the `policy.yaml` document in the store, applied live by
   `internal/hubconfig`): `classes`, `actors` (a mode per class for one actor kind) and
   `dangerous_automations`. The most specific setting wins (`Config.mode`). Defaults: everything
   allowed, except dangerous actions of automations (denied), of MCP clients (held) and of guests
   (denied).
3. **The credential's scope** (`WithScope`): an MCP token's `--scope` caps the class.
4. **Fail-closed** (`FailClosedWhen`): a master cut off from its cluster refuses dangerous actions and
   enrollments.
5. **`Precheck`**, which each handler passes. Two different things live there:
   - **re-authentication**: `api.recentAuth(r)` (`internal/hub/reauth.go`), passed by hand at 20 call
     sites in `internal/hub` (§3, "Re-auth before phase 1");
   - **the device ceiling**: `ErrBeyondCeiling`, from the checks in `internal/policy/ceiling.go`.
6. **Audit and hold**, written before anything runs. `confirm` becomes a pending approval; approving it
   is `approval.approve`, which takes the password again.

Outside the engine, the agent enforces its own ceiling (`internal/agent/ceiling.go`), and plugin
manifests declare each command's `class` and `actors` and the host-function permission atoms
(`net:<host>:<port>`, `inventory:write`, `kv:<size>`, …), diffed on update and rated for risk.

### What already resembles IAM

| IAM idea | Hearth today |
| --- | --- |
| Action catalog with access levels | the `rules` table: action, class, admissible actor kinds |
| Service-declared actions | plugin manifest `commands` with `class` and `actors` |
| Service permissions | plugin permission atoms, enforced by the hub on every host call |
| Permission boundary | the device capability ceiling (agent-enforced); the MCP token scope |
| Principal-specific grant | `dangerous_automations: [id]`, the only one |
| Policy simulator | **Settings → Policy → Test a request** (client kind × class) |
| Explicit deny wins | `deny` modes; fixed actions no mode can stop |

### Where it hurts

- **No resource dimension.** "MCP may restart" is all devices or none. "The Claude token may restart
  containers on `pi4` only" cannot be written.
- **Nothing attaches to one principal** but `dangerous_automations`. Two MCP tokens with the same scope
  are identical to policy. A runbook's steps run as kind `automation` with the ID `runbook/<id>`
  (`automation.RunbookActor`), under the class modes of every automation.
- **Plugin commands are three actions**, `plugin.command.read|safe|dangerous`, targeted
  `<plugin>/<command>`. A policy cannot treat `pihole/disable_blocking` apart from
  `proxmox/guest_stop`, and since the integrations moved to official plugins (the Proxmox, Kubernetes,
  Talos, ESPHome, OpenWrt, OPNsense and UniFi integrations are all under `plugins/` now), every
  Proxmox stop and Kubernetes drain is one of those three actions.
- **Re-auth is invisible to policy.** It is a `Precheck` at 20 handler call sites: the simulator cannot
  show it, a new handler can forget it, and security.md lists it by hand.
- **Knobs per feature.** Token scopes, `dangerous_automations`, the hub's `--allow-dangerous-automation`
  host flag (compared across members by `internal/cluster/configdigest.go`), manifest `actors`, guest
  rules in `Config.Validate` and `fixed` rules each say a piece of "who may do what".
- **No reusable names.** "Read-only for dashboards and assistants" cannot be written once and given to
  three tokens.
- **One verb, several actions.** A restart is `device.restart` (MCP, guests), `automation.restart`
  (automations) and `device.docker.restart` (web); exec is `device.exec` and `automation.exec`.
- **Targets are not names.** `Request.Target` is set ad hoc at 136 `policy.Request{` sites: a device
  ID, a plugin name, `"automations"`, `"token/<id>"`, `<device name>/<command>`. Nothing can match on
  them reliably today.

## 2. The model

### 2.1 Principals

Only operator-facing principals are attachable (decision 5).

| Principal | ID form | Attachable | Notes |
| --- | --- | --- | --- |
| The admin, web UI | `web` (`user/admin` once there are users) | yes | one admin credential today (decision 3) |
| The admin, CLI on a hub host | `admin` | yes, with floors | the recovery path: `admin.set_password` and `hub.restore` stay fixed for it |
| MCP clients | `mcp/<token name>` | yes | the main reason for this design |
| Automations | `automation/<id>` | yes | replaces `dangerous_automations` |
| Runbooks | `runbook/<id>` | yes | already the actor ID of runbook steps, so a grant to an automation never reaches a runbook of the same ID |
| Groups | `group/<name>` | yes | a flat list of the principals above; attaching to a group is attaching to each member |
| Panel guests, dashboards | `guest/panel/<id>`, `dashboard/<token id>` | open question (§9) | floors: guests never dangerous, dashboards only `dashboard.read` |
| Plugins and plugin instances | `plugin/<name>/<instance>` | no | their manifest is their policy: host calls are fixed `plugin.host.*` decisions from manifest atoms |
| Agents, joining hubs, peer hubs, enrollment tokens | `token`, `join_token`, `hub` | no | they prove themselves mid-protocol; their rules stay `fixed`, and attaching risks locking a cluster out |

There are no roles to assume (decision 3): Hearth principals do not switch identity, and re-auth
already plays the part of "elevate".

### 2.2 Actions

Names stay dotted and lowercase (decision 4), with three changes:

- **One action per verb.** The per-actor duplicates merge; the actor kind becomes the `source`
  condition: `automation.restart`, `device.restart` and `device.docker.restart` → `device.restart`;
  `automation.exec` and `device.exec` → `device.exec`; `automation.probe` → `device.probe`. Each keeps
  the union of the actor kinds the old ones admitted.
- **Plugin commands** become `cmd.<plugin>.<command>` (`cmd.pihole.disable_blocking`,
  `cmd.kubernetes.drain`), in their own namespace so `plugin.*` (installs, instances, indexes) never
  sweeps in commands and no plugin name collides with a core action. Their class comes from the
  installed manifest, as today. Device plugin commands become `device.cmd.<plugin>.<command>`. An
  undeclared command stays an unknown action, denied.
- **App lifecycle**: `app.install`, `app.update`, … ([app-lifecycle.md](app-lifecycle.md) §4), with the
  app in the resource, not the action.

Wildcards match whole dotted segments (`device.docker.*`, `cmd.pihole.*`, `*`), never an action fixed
for that principal, and never past a floor (§3). Each action keeps its class; the floors are keyed on
it. A plugin command's manifest `actors` stay a floor checked before policy, which no policy widens.

### 2.3 Resources

`Request.Target` becomes a **resource name**, set by one helper per kind instead of ad hoc strings
(phase 2):

| Resource | Name | Used by |
| --- | --- | --- |
| a device | `device/<id>` | `device.*`, `app.install` |
| a container or service | `device/<id>/docker/<name>`, `device/<id>/systemd/<unit>` | restart, Docker actions |
| a plugin instance | `plugin/<name>/<instance>` | `cmd.<name>.*` |
| an app install | `app/<app>/<install id>` | `app.*` after install |
| a Kubernetes object | `kube/<cluster>/<namespace>/<kind>/<name>` | `cmd.kubernetes.*` |
| an automation, a runbook | `automation/<id>`, `runbook/<id>` | `runbook.start`, `automation.apply` |
| the hub, cluster, config | `hub`, `cluster`, `config/<kind>/<name>` | `cluster.*`, `config.import` |

A statement names resources exactly, by segment wildcard (`device/*/docker/jellyfin`), or by a label
selector (`device.labels: {role: dns}`).

**Labels become security inputs.** They come from the enrollment token today (`enroll.go`), plus
system labels such as `store.LabelSource`. Once a policy matches on them, changing one changes
permissions, so setting a label is a new `device.labels.set` action (dangerous, re-auth), the system
keys (`hearth.*`) cannot be set by anyone, and a device never sets its own.

### 2.4 The policy document

One document kind in the store, as `policy.yaml` is today (replicated, not sealed: it holds no
secrets), version 2:

```yaml
version: 2

policies:
  DnsOperator:
    description: Restart Pi-hole and toggle blocking, nothing else
    statements:
      - id: restart-pihole
        effect: allow                # allow | confirm | deny
        actions: [device.restart]
        resources: [device/*/docker/pihole, device/*/systemd/pihole-FTL.service]
      - id: blocking
        effect: allow
        actions: [cmd.pihole.enable_blocking, cmd.pihole.disable_blocking]
        resources: [plugin/pihole/*]
        when:
          hours: "07:00-23:00"       # hub local time
  NoNightlyExec:
    statements:
      - {id: no-exec-at-night, effect: deny, actions: [device.exec], when: {hours: "23:00-07:00"}}

groups:
  assistants: [mcp/claude, mcp/ops]

attach:
  everyone: [HearthDefaults]         # the baseline of a principal with nothing attached
  group/assistants: [ReadOnly, DnsOperator]
  automation/nightly-dns: [DnsOperator, NoNightlyExec]
  runbook/pi-reflash:
    - statements:                    # inline, for one principal
        - {id: reflash, effect: allow, actions: [device.exec], resources: [device/pi4]}

approval_timeout: 10m
approval_notify: {channel: phone}
```

**Conditions (`when`)**, a small fixed set: `source` (`web`, `cli`, `mcp`, `automation`, `runbook`,
`guest`, `dashboard`), `hours` and `days` (hub local time), `device.labels`, and `dry_run: true`. No
arbitrary expressions, string operators, IP ranges (LAN addresses mean little to the hub), MFA or
principal tags.

**Effects** (decision 2). `allow`, `confirm` and `deny`: approval is an effect, which is where Hearth
goes past AWS. Re-auth is not an effect: it is a floor in code (§3). A statement may add
`require: reauth` to ask for the password where the floor does not; no statement can remove it.

### 2.5 Managed policies

Shipped, read-only, versioned with their source:

- **Hearth's**, generated from the rule table: `HearthDefaults` (today's defaults exactly: allow what
  the table admits, except dangerous actions of automations and runbooks (deny), of MCP clients
  (confirm) and of guests (deny), plus `confirm` for `app.update` and `app.rollback` by automations,
  runbooks and MCP); `ReadOnly` (every `read` action); `Operator` (read and safe); `FullAccess`
  (everything, still under the floors).
- **Each plugin's and app's**, generated from its manifest with no work for the author:
  `<Plugin>ReadOnly`, `<Plugin>Operator`, `<Plugin>FullAccess`.
- **Named policies a plugin ships** under the manifest's `policies:` (decision 6), such as
  `PiholeBlockingToggle`, limited to its own namespace: the hub refuses one naming an action outside
  `cmd.<name>.*`, `plugin.view` and `app.*`, or a resource outside `plugin/<name>/*` and
  `app/<name>/*`. A plugin cannot ship a policy that grants `device.exec`.

A managed policy updates with its source. A plugin update that changes `<Plugin>Operator` (a command
whose class went from read to safe) is already a permission "grow" in the atom diff, so the install
review shows it.

### 2.6 Attachment and evaluation

**Attaching replaces the baseline** (decision 1), as today's "most specific setting wins": a principal
with policies attached, to itself or a group it is in, is decided by those; one with none by
`everyone`'s; and `deny` statements attached to `everyone` apply to every principal (a lab-wide "no
exec at night"). That makes "the Claude token may restart containers on `pi4` only" one attachment.

For a request `(principal P, action A, resource R, context C)`:

1. **Unknown action or wrong actor kind**: deny (today's table check).
2. **Fixed** for P: allow (protocol and recovery paths).
3. **Collect** the statements of the policies deciding P, plus `everyone`'s denies, whose actions match
   A, resources match R and `when` holds for C.
4. **Combine**: any `deny` → deny; else any `confirm` → confirm; else any `allow` → allow; else
   **default deny**.
5. **Floors** (§3), which only make it stricter.
6. **Audit**, with the decision, what decided it (`policy/statement`, `floor:<name>` or
   `default-deny`) and the policy version.

No NotAction or NotResource, no policy variables, no session or resource-based policies, no SCP tree,
no cross-account anything.

### 2.7 Boundaries

Two exist and stay: **the device ceiling**, enforced by the agent after policy and never trusting the
hub (an explanation shows both: "allowed by `DnsOperator/restart-pihole`; the ceiling allows
`docker:pihole`"); and **the MCP token scope**, a cap set at `mcp.token.create` that holds whatever is
attached. A boundary policy on a principal (attached ∩ boundary) is cheap but can wait: attachments
replace the baseline already.

## 3. Floors

Enforced in code (`internal/policy`), after the policies, changeable only by changing Hearth:

| Floor | Rule |
| --- | --- |
| Deny by default | no matching allow, or an unknown action: deny |
| Every decision audited | audit before running; refused if the write fails |
| Re-auth | an action whose table entry says `reauth` needs a recent re-authentication when taken by `web`, decided by the engine, not by each handler (phase 1) |
| Approval for unattended principals | a dangerous action by `mcp`, an automation or a runbook is never allowed by a statement attached to `everyone`, a group or a wildcard: only by one attached to that principal, and saving it waits for approval. Absent that, today's defaults hold |
| Never | guests and dashboards never get `dangerous`; each action's admissible actor kinds stay in the table (`device.shell`, `device.shell.record`, `device.upgrade`: `web` only; `app.install`, `app.takeover`, `app.data.delete`: `web` and `admin`); a plugin command's manifest `actors` stay a floor |
| Fixed protocol actions | enrollment, joins, renewals, revocations, `admin.set_password` on the host: never held or denied by a document |
| Self-lockout | a policy that would deny `config.import` to `admin` is refused; one denying it to `web` is refused from the web editor (`internal/hubconfig`) |
| Ceiling | agent-enforced, prechecked by the hub |
| Isolation | a cut-off master refuses dangerous actions |

**Changing policy is the most powerful action.** It stays `config.import` (dangerous, re-auth in the
web UI). A change that widens what an unattended principal may do without approval is also held for
approval: today's mechanism generalized. `automation.SaveEngine` (`internal/automation/files.go`)
already saves an automation whose dangerous step would be allowed through `Engine.Holding`
(`internal/policy/hold.go`), which turns that save's `allow` into `confirm`; the policy editor does the
same with the old and new effective permissions of every unattended principal. A change that only
narrows is a plain save.

### Re-auth before phase 1

Re-auth is decision 2's floor and decision 8's subject. Before phase 1 it was a `Precheck` (`recentAuth`)
passed at 20 call sites in `internal/hub` (a snapshot: the list in force now is the action table, shown
by **Test a request**, and the gaps below are closed):

| Action (web) | Where | When |
| --- | --- | --- |
| `hub.backup` | `backup.go` | always |
| `plugin.command.dangerous` | `plugins.go` (#511) | always (covers Proxmox stop and reboot, Kubernetes drain) |
| `device.remove`, `device.command` | `deviceprotoapi.go` (×2) | always |
| `device.upgrade` | `upgrade.go` | always |
| `cluster.token.create` | `tokens.go` (hub-eligible token), `clusterca.go` (Add hub), `devicehub.go` | always |
| `token.revoke` | `tokens.go` | a hub-eligible token only |
| `device.shell.record` | `shell.go` | always |
| `plugin.registry.install`, `.settings`, `plugin.index.add`, `.remove`, `plugin.instance.create`, `.update` | `pluginregistry.go` (`webActor`, used by `plugininstances.go` too) | always |
| `plugin.registry.update` | `pluginregistry.go` | only when the update grows what the plugin may do (`NeedsPassword`) |
| `device.revoke`, `mcp.token.create`, `mcp.token.revoke` | `webadmin.go` (×3) | always |
| `cluster.ca.rotate`, `.finish`, `.abort` | `clusterca.go` | always |
| `cluster.promote` | `cluster.go` | to master only |
| `config.import` | `configedit.go` | sensitive writes only: policy, notification channels, `ai.yaml` |
| `device.capabilities.raise` | `capabilities.go` | always |
| `plugin.binary.upload`, `device.plugin.command.dangerous` | `deviceplugins.go` (×2) | always |

Phase 1 moves exactly this into the action table as a per-action flag, `reauth: always` or
`reauth: sensitive`. The four sensitive-only actions (`token.revoke`, `cluster.promote`,
`config.import`, `plugin.registry.update`) are re-authenticated when the request marks its sensitive
form. `admin.set_password` from the web checks the current password itself, and `approval.approve` its
approver's password: both stay as they are. Since decision 8's PR (gaps below), `cluster.promote` and
`config.import` ask in every form, and only `token.revoke` and `plugin.registry.update` remain
sensitive-only.

### Re-auth gaps (decision 8, closed)

Decision 8: every dangerous web action asks for the password again. These dangerous actions admitted
`web` and took no re-authentication after phase 1 (all in `internal/hub`):

| Action | Where | Today |
| --- | --- | --- |
| `cluster.demote` | `cluster.go` (`clusterChange`) | the session alone |
| `cluster.remove` | `cluster.go` (`clusterChange`) | the session alone |
| `cluster.promote` to storage | `cluster.go` | only a promotion to master asks |
| `device.shell` | `shell.go` | opening a terminal asks nothing; only `device.shell.record` asks |
| `automation.apply` | `automations.go` (`saveRequest`, create and update) | the session alone; a save that would let a dangerous step run unasked is held for approval (`SaveEngine`) |
| `config.import`, non-sensitive writes | `configedit.go`: `putRunbookFile`, `deleteRunbookFile`, `deleteAutomation` (`deleteDoc`) | the session alone |
| `plugin.registry.update` that grows nothing | `pluginregistry.go` | by design: `NeedsPassword` is false |

Decision 8's PR closed them: `cluster.promote` (to either role), `cluster.demote`, `cluster.remove`,
`device.shell`, `automation.apply` and `config.import` (every write) are `reauth: always`, and the web UI
asks before each (a terminal before its WebSocket opens, a save before it can be held). It also moved
`runbook.skip.dangerous` (#471), which asked through a hand-passed `Precheck`, into the table. The
last row stays an exception: a no-growth plugin update grants nothing new. `admin.set_password` (the
current password) and `approval.approve` (the approver's) check a password of their own. A policy test
(`TestReauthEveryDangerousWebAction`) keeps every dangerous web action asking, but these. The CLI's
commands for these actions run as `admin` on a hub host (cluster role changes, `config import` and
`delete`), never asked; `hearth runbook skip` already enters the password; there is no CLI terminal or
`automation apply`.

## 4. Cost, simplicity, explanations

- **Scale.** One admin, a handful of tokens, tens of automations, 10–30 policies of a few statements:
  a linear scan of one principal's statements with precompiled segment globs, microseconds, no cache.
  The compiled form is rebuilt where `Engine.SetConfig` already swaps the config.
- **"Why?"** Every decision carries what made it: the statement, the floor, or the default deny. It
  shows in the API error (`403 {"code":"forbidden","by":"floor:reauth"}`), the audit entry, the web UI
  and MCP tool errors.
- **Simulator.** **Test a request** grows from (client kind × class) to (principal × action × resource
  × time), answering with the decision, the chain (statements, floors, ceiling) and the effective
  permissions of a principal. CLI parity: `hearth policy test|explain|list|show`, reading the store on
  a hub host as `hearth config import` does, with the same evaluation code.
- **MCP tool lists.** `session.offered()` (`internal/mcpserver`) also hides a tool no statement
  attached to the token could ever allow, computed once per policy version.
- **Editing.** Settings → Policy keeps a rules view, with rows becoming statements; **Attach** on each
  principal's page (MCP token, automation, runbook); YAML stays the source of truth. The automation
  editor gets a **Permissions** tab.
- **Left out, as a decision:** roles and AssumeRole, resource-based policies, organizations and SCPs,
  NotAction and NotResource, policy variables, IP and MFA conditions, policy versions with a default
  pointer, nested groups. None has a homelab use the floors, the ceiling or a flat group does not
  cover. Adding any of it needs an issue with a real homelab case. The part that matters: statements
  with action, resource and effect; attaching to one token, automation or runbook; managed policies
  from manifests; floors in code; explanations.

AWS's model, for comparison: [policy evaluation logic](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_evaluation-logic.html),
[permission boundaries](https://docs.aws.amazon.com/IAM/latest/UserGuide/access_policies_boundaries.html).

## 5. Migration (pre-1.0, no shims)

Decision 7:

- `policy.yaml` v1 (`classes`, `actors`, `dangerous_automations`) is not read by the new hub: no
  converter, no dual format.
- **Fail closed until a v2 is saved.** A hub whose stored document is v1 allows reads, holds every safe
  and dangerous action by anyone but the CLI admin for approval, and denies guests and dashboards, until
  an admin saves a v2 document. This covers v1 files that tightened safe or read actions too. The web UI
  shows a banner with the v2 equivalent; guardrails.md gives a v1 → v2 table. Plain defaults instead
  would silently loosen a lab whose v1 file denied things.
- With no policy document, `everyone: [HearthDefaults]`: today's behaviour by construction.
- `hearth hub --allow-dangerous-automation` goes away (attach a policy). MCP token scopes stay.
  Automation files keep working; only the audited action names change (`plugin.command.safe` →
  `cmd.pihole.enable_blocking`, `automation.restart` → `device.restart`). Old audit rows keep old
  names. The release notes say so.

## 6. Apps in this model

The app lifecycle's actions ([app-lifecycle.md](app-lifecycle.md) §4) are table entries like any
other. The owner's actor decisions for apps are **floors**, not defaults: `app.install`,
`app.takeover` and `app.data.delete` admit only `web` (with re-auth) and `admin`. `app.update` and
`app.rollback` also admit `mcp`, `automation` and `runbook`, and `HearthDefaults` holds them for
approval; an admin may attach `allow app.update on app/pihole/*` to `automation/weekly-updates`,
which waits for approval once, as any widening save does. Each app package ships `<App>ReadOnly`,
`<App>Operator` and `<App>Admin`. The **ceiling stays the boundary**: no policy installs an app on a
device whose `apps` grant does not allow it, and no policy edit makes the agent trust a release it
cannot verify.

## 7. Phases (each one PR)

1. **Re-auth in the engine and reasons, no behaviour change.** A `reauth` flag per action in the table,
   set exactly where the 20 call sites ask today (always, or sensitive-only where marked); checked in
   `Engine.Do` before any hold, from the session's re-auth on the request context, so a handler can no
   longer forget it. Every decision names what decided it, in the audit entry, the denial error and
   the API response. Test a request shows which actions ask. Tests over every action × actor × class
   prove the decisions unchanged.
2. **Resource names**: one helper per resource kind; every `policy.Request{` site sets `Target`
   through it; the audit log's device filter keeps working.
3. **Merged verbs**: `device.restart`, `device.exec`, `device.probe`.
4. **Per-command actions**: `cmd.<plugin>.<command>` and `device.cmd.<plugin>.<command>` replace
   `plugin.command.*` and `device.plugin.command.*`; `SaveEngine` and the MCP tools follow.
5. **Policy document v2, parser and evaluation**: KnownFields parsing, compiler, baseline replacement,
   floors; `HearthDefaults`, `ReadOnly`, `Operator`, `FullAccess` generated from the table. Negative
   tests: deny wins, default deny, a floor beats an allow, a wildcard never reaches a fixed or "never"
   action, an `everyone` allow never allows an unattended dangerous action; a fuzz test on the matcher;
   every `(actor kind, action)` pair against the floors.
6. **Policy document v2, saving**: self-lockout refusal, widening saves held through `Engine.Holding`,
   the v1 fail-closed mode and its banner.
7. **Managed plugin and app policies**, plus manifest `policies:` limited to the plugin's namespace,
   shown in the plugin review and its diff.
8. **Simulator and explain**, web and CLI; MCP tool list filtered by effective permissions.
9. **Attach in the UI**: MCP token, automation and runbook pages, groups, the automation editor's
   Permissions tab, labels as conditions with `device.labels.set`.
10. **Docs**: guardrails.md around policies, security.md's re-auth list generated from the table,
    mcp.md and threat-model.md deltas.

Decision 8's re-auth for every dangerous web action was its own PR after phase 1 (gaps in §3, closed).

### Risks

- **A policy model is an attack surface.** Matching bugs widen access. Floors after policies, a fuzzed
  matcher and the every-pair test.
- **Lockout or overreach.** Self-lockout refusal, widening changes held, effective permissions shown
  before a save.
- **Creep toward full IAM.** §4's left-out list stays a decision.
- **Labels as security inputs** need an audited, dangerous way to change.
- **Per-command actions** multiply the list: the UI needs search and grouping.
- **Migration friction**: a v1 lab runs fail-closed until re-saved; the banner gives the exact snippet.

## 8. Owner decisions (2026-12-06)

1. Attaching a policy replaces the `everyone` baseline for that principal; global denies (attached to
   `everyone`) still apply.
2. Approval is a policy effect (`allow` / `confirm` / `deny`); re-auth is a floor in code that a
   policy can add but never remove.
3. A single admin with flat groups, no roles; the principal model is ready for `user/<name>` later.
4. Dotted action names, duplicate per-actor verbs merged, plugin commands under
   `cmd.<plugin>.<command>`.
5. Only operator-facing principals are attachable: MCP tokens, automations, runbooks, groups and the
   admin. Plugins and agents keep their manifests and ceilings.
6. Plugins may ship named policies, limited to their own namespace.
7. A v1 policy document fails closed until a v2 is saved; no shims (pre-1.0).
8. Re-auth for every dangerous web action: today's places moved into the engine in phase 1, all the
   rest in its own PR (§3, closed).

Order: this IAM core before the app work, so app actions are IAM actions from the start.

## 9. Open questions

- **Panel guests and dashboards.** Decision 5 names MCP tokens, automations, runbooks, groups and the
  admin; it does not say whether guests and dashboards are attachable. Their floors hold either way
  (guests never dangerous, dashboards only `dashboard.read`); attaching would mostly mean deny-only
  narrowing of one panel's guests. Proposed: not attachable until a case asks.
- **Boundary policies** on a principal: later, if a case asks.
- **More users** than the one admin (`user/<name>`), with sessions and recovery: its own feature.
- **Time zones per policy**: hub local time only for now.
- **The no-growth plugin update** (§3, re-auth gaps): kept an exception in decision 8's PR; revisit if a
  case asks.
