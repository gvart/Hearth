---
title: Runbooks
description: Multi-step procedures with checks, prompts, retry and rollback.
---

A runbook is a procedure a person starts and follows: a list of steps that act, check the result, ask
a question or wait. When a step fails the run stops, and you choose to retry the step or roll back
what the run already did.

An [automation](automations.md) reacts to an event and runs by itself. A runbook is started by someone
signed in, and keeps its place across hub restarts until someone finishes it.

Runbooks are YAML files held in the hub's store, the same on every hub of a cluster, imported with
`hearth config import DIR` from `DIR/runbooks` (see [guardrails](guardrails.md#configuration-documents));
on its first start a hub imports its `<data-dir>/runbooks` directory (or `--runbooks-dir`) once. Every
`*.yaml` and `*.yml` file (not in subdirectories) is one runbook. A runbook is read when it is listed,
planned or started, so an import needs no restart.

The web UI's **Runbooks** page also creates, edits and deletes them: **New runbook**, or **Edit** on a
runbook, opens it in the **Steps** view: its description (and id, for a new one), then a card per step with one line
on what it does and any problem marked. Pick a card to change its values in the panel beside the
steps (a sheet on a phone); **Add step** adds one after the selected step. A value the step does not
have yet, such as a rollback or a timeout, is added in the **YAML** view, the file itself, checked as
you type. Both views change the same text and leave the rest of it, comments included, as it was.
**Check and plan** validates it and shows its plan (each step, and the policy decision for those that
act: allowed, needs approval or denied) without running anything; **Save** checks it again and asks
before saving. A new runbook is saved as `<id>.yaml`. Saving and deleting (**Delete**, at the end of
the page) are `config.import` by `web`, with the admin password again, decided by policy and audited, like an import.

A new runbook can also start from a terminal session: do the procedure once in a device's terminal
opened with **Record for a runbook**, then **Make a runbook**, and the configured model drafts it into
the editor, unsaved. See [Capture a runbook from a terminal session](ai.md#capture-a-runbook-from-a-terminal-session).

## A worked example

This runbook upgrades an app behind a load balancer. It asks for a go-ahead and a reason, takes the
app out of rotation, deploys, waits, and checks that the app is healthy.

```yaml
id: upgrade-app            # lowercase letters, digits, - and _; unique across files
description: Upgrade the app behind the load balancer.
steps:
  - id: go-ahead
    type: prompt
    prompt: confirm
    message: Upgrade the app now?
    timeout: 15m

  - id: reason
    type: prompt
    prompt: input
    message: Why is this upgrade happening?

  - id: drain
    type: action
    description: Take the app out of rotation.
    action:
      type: webhook
      url: http://lb.lan:8080/drain
      body: 'reason={{ .Input.reason }}'
    rollback:
      type: webhook
      url: http://lb.lan:8080/undrain

  - id: settle
    type: wait
    duration: 30s

  - id: deploy
    type: action
    action:
      type: webhook
      url: http://deploy.lan:8080/upgrade
    rollback:
      type: webhook
      url: http://deploy.lan:8080/downgrade

  - id: healthy
    type: check
    check:
      type: http
      url: http://app.lan:8080/health
      status: 200
    within: 2m
    every: 5s
```

Ready-to-copy runbooks for adding a Talos node, a k3s node or a Docker host are in
[Runbook recipes](runbook-recipes.md).

See what it would do, then start it:

```sh
hearth runbook plan upgrade-app
hearth runbook start upgrade-app
```

Suppose `deploy` fails. The run stops there, and the Runbooks page offers **Retry step** and
**Roll back**. Retrying runs `deploy` again. Rolling back runs the rollback of `drain`; `deploy` itself
failed, so its rollback does not run.

## Steps

Every step has an `id`, unique in the file, a `type`, and optionally a `description`. A runbook has at
most 100 steps, in a file of at most 64 KiB.

| Type     | Fields                                                  | Done when                         |
| -------- | ------------------------------------------------------- | --------------------------------- |
| `action` | `action`, optional `rollback`                           | the action succeeds               |
| `check`  | `check`, optional `within`, `every`                     | the check passes                  |
| `prompt` | `prompt`, `message`, optional `secret`, `timeout`       | someone answers                   |
| `wait`   | `duration` (at most 24h)                                | the time has passed               |

- **action** takes any action of the [automation reference](automations.md), with the same fields.
  `rollback` is another action, which undoes this one.
- **check** takes an `http`, `tcp` or `dns` check as in the automation reference, or a `plugin_check` (see [plugins.md](plugins.md#read-a-plugin-from-automations-and-runbooks)), and is tried every `every` until it passes or `within` has passed. It runs
  from the hub unless it sets `from`; see [Checks from a device](#checks-from-a-device).
- **prompt** is `input` for a line of text or `confirm` for yes or no. Answering no fails the step.
  `timeout` is 1 hour by default and at most 7 days. A prompt nobody answers in time fails the step.
- **wait** keeps its deadline across a hub restart.

### Checks from a device

A check with `from` (a device id, name or hostname) runs on that device's agent, to verify something
only reachable from inside the device's network or on its localhost:

```yaml
  - id: db-reachable
    type: check
    check: {type: tcp, address: 10.20.0.5:5432, from: pi5, timeout: 5s}
    within: 1m
    every: 5s
```

- The device's agent must allow it: **Checks** on in its Capabilities card, as for an
  [automation check from a device](automations.md). The hub never sends a check beyond the ceiling
  the agent reports, and the agent refuses it again.
- `timeout` is at most 1m.
- Each attempt at the step is decided as `automation.probe` (class `read`) on the device, with one
  audit entry, however often it polls within `within`. A retry is a new decision.
- A policy denial, or an agent that is too old or whose ceiling does not allow probes, marks the step
  `denied`; plan mode shows that denial too. An unknown device, or an agent that is offline, fails the
  step at once, without waiting for `within`.
  The check never falls back to running from the hub. Retry or roll back as for any failed step.

### A Kubernetes node is Ready

The [Kubernetes plugin](kubernetes.md)'s `node_check` is a read command for a `plugin_check`: it
reads the Node from the API server now, and passes when it is there and Ready. `instance` is the
plugin's instance for the cluster:

```yaml
  - id: node-ready
    type: check
    check:
      type: plugin_check
      plugin: kubernetes
      instance: homelab
      command: node_check
      args: {node: pi-3}
    within: 15m
    every: 15s
```

- Each attempt at the step is decided as `plugin.command.read` on `kubernetes/node_check`, with one
  audit entry naming the node, however often it polls.
- A node that is not there yet fails the check like one that is not Ready, so the step keeps trying
  while a new node registers.
- It always runs from the hub: it has no `from`. Only automations and runbooks can run it.

To remove a Node object, such as the one a node leaves behind after a rollback, use the plugin's
`delete_node` command (dangerous) in a `plugin_command` action (see the
[automation reference](automations.md#kubernetes-actions)).

### A Talos node runs a version

The [Talos plugin](talos.md)'s `node_check` is a read command for a `plugin_check`: it reads the
cluster through the Talos API now, and passes when the node answers, runs `version` if set, and has
every service healthy if `healthy: true` is set:

```yaml
  - id: upgraded
    type: check
    check:
      type: plugin_check
      plugin: talos
      instance: homelab
      command: node_check
      args: {node: 192.0.2.50, version: v1.12.8, healthy: true}
    within: 20m
    every: 15s
```

- `instance` is the plugin's instance that reads the cluster, by its name under Integrations.
- `node` is the node's address as the instance's **Nodes** name it, or its hostname. A node that is
  down has no hostname to match, so name it by address in a check that waits for a reboot.
- `version` is the Talos version tag; `v1.12.8` and `1.12.8` are the same. Without it, any version
  passes.
- `healthy: true` needs every service Running (or Finished) and none failing its health check. It is
  stricter than the plugin's Health column: apid, containerd, cri, etcd, kubelet and trustd must have
  passed their health check, as they may run with their health still unknown right after a reboot.
  The error names the services that are not healthy.
- Each attempt at the step is decided as `plugin.command.read` (class `read`) on `talos/node_check`,
  with one audit entry, however often it polls. The entry names the node and the version checked
  (`args`); a policy that denies an automation read commands denies the step.
- A node that cannot be read, a version that does not match, an unhealthy service, a node not among
  those read, and a Talos API that does not answer at all fail the check, so the step keeps trying
  while the node reboots. A hub without the Talos plugin, or without that instance, fails it too.
- It always runs from the hub: it has no `from`.

Before the plugin, this was a built-in `talos_node` check, read with the hub's `--talosconfig`. A
runbook that still has one no longer loads: replace `type: talos_node` with the `plugin_check` above,
its `node`, `version` and `healthy` going under `args`.

## Vars

A runbook can name the values its steps repeat, such as a device, an address or a node, once in a
`vars` block, and use them in any step as `${{ vars.<name> }}`:

```yaml
id: add-node
vars:
  device: talos-new
  node-ip: 192.0.2.50
steps:
  - id: api
    type: check
    check: {type: tcp, address: "${{ vars.node-ip }}:50000"}
    within: 10m
  - id: apply
    type: action
    action:
      type: exec
      device: ${{ vars.device }}
      command: [/usr/local/bin/talosctl, apply-config, --nodes, "${{ vars.node-ip }}"]
```

- Vars are filled in when the file is loaded, from the file only. The plan shows every step with its
  values filled in. A var is used as written, so keep secrets out of vars, as out of the rest of the
  file.
- A var's value is a literal: it cannot hold a template (`{{ ... }}`) or another var. A prompt answer can
  never set a var, so a var can name a device, an address or a command where an answer cannot.
- A step that uses a var that is not declared, and a var that no step uses, are load errors, as is any
  other `${{ ... }}`.
- Var names are lowercase letters, digits, `-` and `_`. Field names are not filled in, only values.
- Quote a value that starts with `${{` inside `[...]` or `{...}`, such as `["${{ vars.node-ip }}"]`:
  YAML reads an unquoted `{` there as the start of a mapping.

## Plan mode

`hearth runbook plan <id>`, or **Plan** on the Runbooks page, lists every step and rollback step with
the policy decision it would get now: allow, confirm or deny. A plan executes nothing.

## When a step fails

A run that stops can be continued, or ended:

- **Retry** runs the step it stopped at again, with a new policy decision.
- **Skip step** marks the step it stopped at as skipped and goes on with the next one
  (`hearth runbook skip <run> <step>`). What the step should have done stays undone, and a later
  roll back leaves it alone: only completed steps are undone. A prompt step cannot be skipped, since
  skipping a declined "Go ahead?" would pass its gate by, and neither can a step of a rollback (pass
  over it instead). Skipping a step whose own action is dangerous, when the run started or now, is itself dangerous
  (`runbook.skip.dangerous`): the web UI and the CLI ask for the admin password again, as the steps
  after it run as if it had done its part. For a step of unknown outcome, check the device first: it
  may have half happened.
- **Roll back** runs the declared rollback steps of the completed steps, last step first.
- **Stop run** ends the run for good (`hearth runbook stop <run>`). It then counts as finished, no
  longer shows on Home as needing attention, forgets its secret answers, and cannot be resumed: start a
  new run instead. A run can be stopped while it waits for an answer, while it runs a step, or while it
  rolls back. A step it is running is cancelled, on whichever master runs it, within a second: its
  context is cancelled, so a plugin command gets the protocol's `cancel`. A cancelled action may or may
  not have completed, and the step is marked `cancelled` with that said.

If a rollback step fails, the rollback stops too. Retry that rollback step, or pass over it and go on
with the rest (`hearth runbook pass-over <run> <step>`, **Pass over and continue** on the page). The
step named has to be the one the rollback stopped at. Passing over
is its own audited decision: what that step should have undone stays as it is.

Each decision names the version of the run it was made on. A repeated or late request is refused, and
the run is left as it is.

### A step with an unknown outcome

If the hub dies while a step is running, or an action or rollback step times out or loses its
connection before the answer comes, nobody knows whether it happened. The run stops with the status
`unknown`, and Hearth never runs that step again by itself: look at the device, then retry or roll back.
A roll back includes the rollback of the unknown step, as it may have happened. Only a definite refusal
or error from the target, or a first hop that could not be reached at all, makes a step `failed`. A node
drain that stops after cordoning the node, a Kubernetes write that was sent and not answered or that
the API server answered with a timeout, a webhook write (POST, PUT, PATCH or DELETE) answered `504`, and an
action that ran but whose outcome could not be written to the audit log are `unknown` too. An action
refused because its first audit entry could not be written never ran, so it is `failed`.

Each runbook keeps its newest 100 `failed` runs. Runs that are `unknown` or `rollback_failed` are kept until
you resolve them, and a runbook with 100 of those refuses new runs until you do.

Secret answers are dropped from the hub's memory when a run stops, so a retry asks for them again.

Completed steps are never repeated after a restart or when the run moves to another master. A wait or a prompt carries on
where it was.

## Prompts and their answers

An answer is data. It can fill in text with `{{ .Input.<step id> }}`, and it can never choose what runs:

| Where                                 | Answers it can use |
| ------------------------------------- | ------------------ |
| webhook `body` and header values      | all, also secret   |
| log `message`, notify text            | not secret         |
| anything else, such as a device, a cluster or an object name | none |

The webhook `url`, `command` and `service` are not templates at all. A runbook that uses an answer
where it may not is rejected when it is loaded. To name a target once, use a [var](#vars): it comes
from the file, never from an answer.

Mark a prompt `secret: true` for a password or a token. A secret answer is held only in the memory of
the hub running the steps. It is never stored, replicated, logged or shown in the run log. So:

- After a hub restart, or when the run moves to another master, the run asks for the secret again
  before any later step whose templates use `.Input` in any form, even one that never reads that secret.
- In a cluster, send a secret answer to the master running the run. Other masters refuse it (409) and
  name that master.

## Policy and audit

Every action step, rollback and retry gets its own policy decision and audit entry, as a run of an
automation does. The actor is `automation/runbook/<id>`, so a dangerous action needs its own grant:

```sh
hearth hub --allow-dangerous-automation runbook/upgrade-app
```

A grant for an automation with the same id does not apply. A denied step does not run, and the run
stops with the step marked `denied`. `hearth hub --automations-dry-run` also applies to runbooks.

The editor says before you start a run which steps policy will deny or hold for approval, from the
same plan **Test** shows (nothing runs and nothing is audited). A step held for approval shows
**Waiting for approval** on the run page, with a link to the request. The approval shows the device
and the command (or service) the step runs, with the credentials Hearth recognises redacted (a bare
`--password hunter2` is shown as written); the command is shown only to a signed-in approver and is
cleared once the request is decided, never written to the audit log.

An `exec` step keeps the last 4 KiB of what its command wrote, redacted, on the run: see
[command output](automations.md#command-output).

People act through a signed-in session. These actions are audited with who took them:

| Action             | Class | Meaning                 |
| ------------------ | ----- | ----------------------- |
| `runbook.start`    | safe  | start a run             |
| `runbook.answer`   | safe  | answer a prompt         |
| `runbook.retry`    | safe  | retry a stopped step    |
| `runbook.rollback` | safe  | roll a stopped run back |
| `runbook.pass_over` | safe | pass over a stopped rollback step |
| `runbook.skip`     | safe  | skip the step a run stopped at, when its own action is read or safe, or it is a check or a wait |
| `runbook.skip.dangerous` | dangerous | skip the step a run stopped at whose own action is dangerous; the password again |
| `runbook.stop`     | safe  | stop a run for good, cancelling the step it runs |
| `runbook.check`    | read  | run a check step        |
| `automation.probe` | read  | run a check step `from` a device |
| `plugin.command.*` | the manifest's | run a `plugin_command` action step (see [automations.md](automations.md#plugin-commands)) |
| `plugin.command.read` | read | run a `plugin_check` check: a read command of a hub plugin (see [plugins.md](plugins.md#read-a-plugin-from-automations-and-runbooks)) |

## A run keeps its definition

A run keeps a sealed copy of the runbook file it started from. Editing or deleting the file changes
later runs only, so a run in progress can always finish or roll back as it was planned.

The hub keeps the newest 100 finished runs, and every unfinished one.

## In a cluster

Run state is kept on every master and on no storage-only member, so any master can show a run or take an
operator's decision, and the master that owns the run on the master ring runs the steps. Starting a run
and each save of it need a majority of the masters (both of two, two of three; the hub alone in a
cluster of one): a step is recorded as running on a majority before it runs, so when its master dies
the next owner finds it running and stops the run as `unknown` instead of running the step again. On
the side of a network split without that majority nothing runs: a start, retry or answer there is
refused with "cluster split: runbook steps need a majority of masters; retry when the cluster heals",
and a run under way waits, then goes on once the split heals (a step already running when the split
came stops the run as `unknown`, as when its master dies;
[Runbook runs across a split](cluster.md#how-data-is-kept)). Runbook files are documents of the replicated
store, so every hub starts a run from the same file.

## Commands

```sh
hearth runbook list                       # the runbooks on the hub
hearth runbook plan <runbook>             # what a run would do
hearth runbook start <runbook>            # start a run
hearth runbook runs [runbook]             # recent runs
hearth runbook show <run>                 # a run's steps and log
hearth runbook answer <run> <step> [value] # answer a prompt; a secret is only ever asked for, unechoed
hearth runbook retry <run>                # run the stopped step again
hearth runbook rollback <run>             # roll a stopped run back
hearth runbook pass-over <run> <step>     # give up on a stopped rollback step and go on
hearth runbook skip <run> <step>          # skip the stopped step and go on (enters the password again)
hearth runbook stop <run>                 # end a run for good, cancelling the step it runs
```

The commands use the hub's API (`--hub-url`, default `http://127.0.0.1:7080`) and sign in with the admin
password, from `HEARTH_ADMIN_PASSWORD` or asked for. Leave the value out of `answer` for a secret, so it
does not end up in your shell history.
