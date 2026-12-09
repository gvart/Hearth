---
title: Automation reference
description: Triggers, conditions, actions and templates of automation YAML files.
---

An automation is a YAML file held in the hub's store, the same on every hub of a cluster. Write files
in a directory (keep it in git) and load them with `hearth config import DIR` on the hub host, which
imports `automations/*.yaml` and `*.yml` (not in subdirectories) of DIR, one automation per file, along
with the rest of the configuration (see [guardrails](guardrails.md#configuration-documents)). `hearth
config export DIR` writes them back, byte for byte, and `hearth config delete automation FILE` removes
one. On its first start a hub imports its `<data-dir>/automations` directory (or `--automations-dir`)
once; after that the directory is not read.

```yaml
id: hello                  # lowercase letters, digits, - and _; unique across files
description: Say hello.    # optional
mode: single               # single (default), queued or restart
triggers:                  # any of these starts a run
  - id: by-hand            # step ids are optional: the default is <type>-<position>
    type: manual
conditions: []             # optional: all must hold, or the run is skipped
actions:                   # run in order; the first failure or policy denial ends the run
  - id: greet
    type: log
    description: write a line to the hub log
    message: hello from Hearth
```

`mode` says what happens when a trigger fires while a run is in progress: `single` ignores it,
`queued` runs it afterwards (at most 10 waiting), `restart` cancels the current run and starts again.

Built in: the triggers below and the actions in [Actions on devices and webhooks](#actions-on-devices-and-webhooks)
and [plugin commands](#plugin-commands), such as the [Kubernetes actions](#kubernetes-actions).
No condition types are built in yet: `conditions` must be left out or empty, and a condition of any
type is rejected when the file is loaded.

## Triggers

| type       | fires when                                                    |
|------------|---------------------------------------------------------------|
| `manual`   | run by hand: **Run now** in the web UI, or `hearth automation run` ([Run by hand](#run-by-hand)) |
| `device`   | a device goes online or offline                               |
| `network`  | network discovery finds a new host, or one back after an hour |
| `metric`   | a metric has been above or below a threshold for a duration   |
| `http`     | an HTTP GET fails or returns the wrong status                 |
| `dns`      | a DNS server does not resolve a name                          |
| `tcp`      | a TCP port does not accept connections                        |
| `schedule` | a cron schedule comes due                                     |
| `plugin_state` | an entity a hub plugin reports changes state ([plugins.md](plugins.md#read-a-plugin-from-automations-and-runbooks)) |

### Device online/offline

```yaml
triggers:
  - type: device
    device: nas        # device id, name or hostname; leave out for any device
    to: offline        # online or offline
```

A device goes offline when the hub has not heard from its agent for 30 s.

### Network hosts

```yaml
triggers:
  - type: network
    event: new         # new or returned; leave out for both
    batch: true        # optional: one firing per scan instead of one per host
```

Fires once for each host a [network discovery](discovery.md) scan finds for the first time (`new`),
or finds again after an hour or more unseen (`returned`). Hosts marked known or ignored, or adopted, on the
Devices page, and hosts that are an enrolled device's interface, never fire it. Use `mode: queued`
so that several hosts found by one scan each get their run, up to 11 at a time: the rest are dropped.

With `batch: true` a scan fires once for its new hosts and once for its returned hosts, however many
it found, so none are dropped. `.Trigger.Count` is how many hosts it found and `.Trigger.Hosts` lists
them, one per line. The list fits in one notification: it always holds at least 50 hosts, and ends
with `and N more` when there are too many. The other fields are those of the first host. The hub's
built-in [new-device alerts](discovery.md#new-device-alerts) automation is made of this trigger.

### Metric threshold

`cpu > 90 for 5m`:

```yaml
triggers:
  - type: metric
    device: nas        # id, name or hostname
    metric: cpu        # cpu, memory or disk (root filesystem), in percent
    above: 90          # or below:
    for: 5m            # optional: how long it must stay past the threshold
    every: 30s         # optional: how often to read it (default 30s)
    timeout: 5s        # optional: per read (default 5s, or every if shorter)
```

or any PromQL query, which fires when any of its series is past the threshold:

```yaml
triggers:
  - type: metric
    query: 'up{job="pihole"}'
    below: 1
    for: 1m
```

With the official [Prometheus plugin](prometheus.md) set up, a device that one of its node-exporter
targets links to reads its metric from Prometheus, as its charts do. Otherwise, a `device` metric is the newest
of the [built-in metrics](prometheus.md#built-in-metrics) the device's agent sent, if it is under a
minute old. In a cluster each master keeps the metrics of the agents streaming to it, so the master
that owns the automation reads the value from the master holding the device's stream; while that
master is down, there is no value. A `query` goes to the Prometheus plugin, which needs exactly one instance set up; without one its trigger logs an error and does not fire. A value that cannot be
read does not count as past the threshold, and starts the `for` duration over. A metric trigger
fires once per spell past the threshold: again only after the value has come back.

### Synthetic checks: HTTP, DNS, TCP

```yaml
triggers:
  - type: http
    url: http://grafana.lan:3000/api/health
    status: 200          # optional: the status to expect; default any 2xx or 3xx
  - type: dns
    name: example.com    # asks for its A record
    server: 192.168.1.2  # the DNS server to ask (e.g. Pi-hole): host or host:port, default port 53
  - type: tcp
    address: nas.lan:22
```

Every check also takes `every` (how often; default 10s), `timeout` (per check; default 5s, or
`every` if shorter) and `for` (how long it must keep failing; default 0: the first failure fires).
A check fires once per outage: again only after it has passed. The DNS check asks the server
directly over UDP, so the hub's own resolver and `/etc/hosts` play no part. With the defaults, a
stopped Pi-hole is noticed within about 15 s.

An HTTP check's URL is shown (in plans, logs, run history and templates) with its password and
query values replaced by `REDACTED`, as health-check URLs often carry a token.

Checks run from the hub (the master that owns the automation, in a cluster), unless they set `from`: a device (id, name or
hostname) whose agent runs the check instead, to test a service from inside a VLAN, or one bound
to the device's localhost, that the hub cannot reach:

```yaml
triggers:
  - type: http
    url: http://127.0.0.1:8080/health   # as the device sees it
    from: pi5
    for: 20s
```

A check from a device:

- needs the device to allow it: **Checks** in its Capabilities card (or the agent's own
  `--allow-probe` flag). It is off by default:
  the check only connects and reads, but it lets the hub use the device as a vantage point into
  any network the device can reach. The agent reports the setting with its ceiling; the hub
  refuses to send a check to an agent without it, and the agent refuses it again. Agents older
  than this release cannot run checks.
- goes through policy as `automation.probe` (class `read`), once when the trigger starts (at hub
  start, when its master takes the automation over, when its file changes), with one audit entry; the checks then run
  under that decision. A denial (by policy, or because the device's reported ceiling does not
  allow probes) stops the trigger, logged as `automation trigger stopped`.
- takes a `timeout` of at most 1m.
- does not fire while it cannot run (the agent is offline, too old, or refuses the check): that is
  neither a failure nor a recovery, so an outage in progress neither fires again nor ends. The hub
  logs a warning once when the check stops running and again when it runs once more. Pair it with
  a `device` trigger (`to: offline`) to hear about the agent itself.

The agent never logs the URL it checks.

### Running on the device

A check from a device needs a hub to watch it. A watchdog for the service the hub itself depends on,
such as the Pi-hole every host resolves through, should not: mark the automation `local: true`, and the
device its checks run `from` runs it itself, also while no hub is reachable.

```yaml
id: dns-watchdog
local: true                  # the device in from runs it
triggers:
  - id: dns-down
    type: dns
    name: example.com
    server: 127.0.0.1
    from: pi4
    every: 5s                # check every 5 s
    for: 15s                 # fire after 15 s of failures: 3 checks in a row
actions:
  - id: restart-dns
    type: restart
    device: pi4              # its own device, written as from is
    service: systemd:pihole-FTL.service
  - id: verify
    type: check              # fails the run if DNS still does not answer
    check: dns
    name: example.com
    server: 127.0.0.1
    from: pi4
```

In the web editor this is **Run on the device (works when the hub is down)**, under **More options**
below the description.

- **Only a narrow subset qualifies**, checked when the file loads, so a save or an import of anything
  else is refused with the line of the problem: triggers that are `http`, `tcp` or `dns` checks, all
  `from` the same device; actions that `restart` a service on that device (`device` written as `from`
  is, not a template) or run a `check` from it; `mode: single` (the default), and no conditions.
  "Fail N times in a row" is `for`: N checks `every` apart fail for `(N-1) × every`.
- **The hub never watches it.** It runs on the device only, so its actions are never taken twice.
- **Pushed with policy.** The hub holding the device's stream sends the agent its local automations on
  every connect, and within a heartbeat (10 s) of a change. Before it sends one it asks policy, as
  `automation/<id>`, about the checks (`automation.probe`, read) and each restart (`automation.restart`,
  safe), with the device's reported ceiling as the precheck. These decisions are audited, marked
  `"local": "pushed to the device"`, when the automation or what would be decided changes. An
  automation with any step denied, beyond the ceiling or held for approval is not sent: it runs while
  the hub is down, so it cannot wait for anyone to approve it.
- **The device's ceiling still rules.** The agent checks every probe and restart against its effective
  [capability ceiling](guardrails.md#device-capability-ceiling) when it runs it: turn **Checks** and the
  restart on in the device's **Capabilities** card. A restart beyond it ends the run `denied`.
- **Kept on the device.** The agent saves its local automations in `<data-dir>/rules.json` (0600) and
  runs them from the moment it starts, before any hub connects. A set older than the one it has is
  ignored; a file that cannot be read runs none until a hub sends them again. Agents older than this
  release get none, and the editor says so.
- **Results come back.** Each run goes to a log of the newest 100 runs in `<data-dir>/localruns.json`
  (0600), which the agent sends to a hub as soon as it has one, until the hub acknowledges it. The hub
  writes an audit entry for each action, by `automation/<id>` with the device as target and
  `"local": "ran on the device while the hub was unreachable"` (or `"ran on the device"`), and the run
  to the run history, where the web UI marks it. A device can only report runs of its own local
  automations. The log keeps the check's target with its password and query values redacted.

### Schedule

```yaml
triggers:
  - type: schedule
    cron: "0 3 * * *"    # minute hour day-of-month month day-of-week
```

Standard five-field cron, or `@hourly`, `@daily`, `@weekly`, `@monthly`, `@every 15m`. It runs in
the hub's local time unless the spec starts with a zone: `CRON_TZ=Europe/Berlin 0 3 * * *`. Times
missed while no hub was leading are not made up.

### Run by hand

An automation with a `manual` trigger (**Run by hand** in the editor) runs when you ask:

- **Run now** in the web UI: in the **Automations** list (select one, or the button on its row) and
  at the top of its editor. A message says when the run has started and links to its runs.
- `hearth automation run <automation-id>` on any machine that reaches the hub's web address
  (`--hub-url`, env `HEARTH_HUB_URL`), signed in with the admin password (env
  `HEARTH_ADMIN_PASSWORD`, or asked for). It runs the automation as saved now, or with
  `--revision <sha256>` only that revision of the file.

A run is of what you saw: the web UI sends the revision (SHA-256) of the file it shows, and the hub
refuses, before asking policy, if the file changed since (reload it and run it again).

The request goes through policy as `automation.run` (class `safe`) with actor `web/<address>`, and is
in the audit log with the run's id, the trigger and the file's SHA-256; an approval also shows the
plan of the file. With `safe: confirm` for the web actor it waits for approval on
the **Approvals** page, and nothing runs until someone approves it; with `deny` nothing runs. The run
it starts is the one the manual trigger starts, as any trigger's: its conditions are checked, the
automation's `mode` applies, and each action is decided by policy as `automation/<id>`, so running by
hand never lets an action through that the automation itself may not take.

A run uses the automation as saved: save your changes first. A request right after a save waits a few
seconds for the hub to load it. The hub refuses to start a run, before asking policy, when the
automation has no manual trigger (its other triggers pass data its actions may read) or the hub cannot
load it. In a cluster, only the master that owns the automation runs it by hand, as it runs its
schedules: another master refuses and names the one to run it on. After policy allows it, nothing runs when the file changed while the request waited for
approval (run it again), or when the automation's mode turns the run away (a `single` automation that
is running, a `queued` one with 10 waiting). The run shows in its history once it has finished.

## Checking a file

```sh
hearth automation plan automations/hello.yaml
```

validates the file and prints what the automation would do, without running anything. Problems are
reported with their line, as `file:line: message`.

## The visual editor

The web UI's **Automations** page lists the automation files of the store, and edits them in the
**Visual** view or as **YAML**. Both views change the same file: switch between them at any time.
Export the files with `hearth config export` to keep them in git.

The Visual view reads top to bottom: **When** (the triggers, any one of which starts it), **Only if**
(the conditions) and **Then do** (the actions, in order). Each step is a card with one line that says
what it does; open it to edit its fields, move it or remove it. A card with a required field left
empty says **Missing** and the field's name, also while it is closed. **Add trigger** and **Add
action** list the kinds of step to pick from. A step's id and note, and the automation's run mode and
**Run on the device**, are under **More options**. **Save** is the one main button; **Delete** is at
the end of the page.

- **Write it with AI.** With AI set up, a new automation can start from a description: the model
  drafts the file, the hub validates it, and the draft opens here unsaved, with its dry run. See
  [Draft an automation](ai.md#draft-an-automation).
- **Your file stays yours.** An edit replaces only the text of what you changed: every other byte of
  the file, comments, key order, quoting and spacing included, stays as written. An edit that cannot
  be made that way is refused, and the editor sends you to the YAML view.
- **What the form cannot show is kept.** A step with a type the editor has no form for, YAML anchors,
  aliases or tags, a key it does not know, or a value of an unexpected shape appears as a read-only
  YAML block. So does a value the form could change by showing it: a number such as `010` or `0750`,
  which is not the number it looks like, and a list item or header with spaces around it. It is written
  back untouched; change it in the YAML view. A file that does not parse opens in the YAML view only,
  and so does a file holding the invisible characters U+0085, U+2028 or U+2029, or a carriage return
  with no line feed after it, which the hub reads as line breaks, or defining one anchor name twice.
  The form refuses those characters too.
- **Dry run** sends the file to the hub, which validates it as it would when loading it, and asks
  policy about saving it and about each action, as the automation would ask when it runs. Each
  decision is shown (allowed, needs approval, denied) and audited with the result `dry-run`. Nothing
  is saved, no trigger starts and no action runs. A check that runs `from` a device is decided when
  its trigger starts, and is not part of the dry run.
- **Save** needs a signed-in session. The hub validates the file again, with the notification channels
  and other settings it really has, and refuses it, with the line of each problem, if it would not load.
  It also refuses a save when another automation file is invalid, since one invalid file stops
  the reload of all of them, when the file changed since you opened it, and when the file has
  more than 64 steps. The form is locked until the save is answered.

Saving goes through policy as `automation.apply` (class `dangerous`) with actor `web/<address>`. The
audit log, and any approval, show the file's name, its SHA-256 and its steps by id and type. Commands,
messages, queries and descriptions may hold secrets, so they stay out of the audit log and out of
approval notifications. The plan, with each command and its device, is shown only on the
**Approvals** page to someone signed in; an approval link says to sign in to read it. Of a webhook
even the plan shows only the site. To require approval for saves, or to forbid them:

```yaml
actors:
  web:
    dangerous: confirm   # or deny
```

With `confirm`, the save finishes once someone approves it on the **Approvals** page. That setting
covers every dangerous action from the web UI. Saving asks for the admin password again first, unless you
entered it in the last 5 minutes, before the save is held: a session alone cannot even ask.

A save of a file with a dangerous action that policy would let the automation run without asking
anyone, through [`dangerous_automations`](guardrails.md) or an `allow` mode for automations, always
waits for approval, whatever the modes say about saves, and is refused if the hub cannot hold
approvals: saving is the last moment a person sees what the file does. A mode of `deny` for the web UI
still denies it. The person who made the save may approve it, with the admin password: approving
always asks for it again, so a session alone cannot approve its own save.

An automation's id cannot be changed in the editor: create a new one and delete the old one with
**Delete** at the end of its editor (`config.import` by `web`, with the password again, like `hearth config delete automation`). Files
that are symbolic links are not opened or saved here, and nothing of what they point to is shown. The
built-in [new-device alerts](discovery.md#new-device-alerts) automation has no file, so it is not
listed. In a cluster, a save is in the store, so every hub has it within seconds; the master that owns it runs it.
The MCP `apply_automation` tool writes the same store.

## How the hub runs them

- The hub checks its automation files every 2 s, whichever hub or command wrote them. A new or
  changed file is loaded; a changed automation
  is stopped (its run in progress cancelled) and started again; a removed one is stopped. If any
  file is invalid, the reload is refused as a whole and logged, and the automations already running
  carry on.
- In a cluster, each automation's schedule, check and metric triggers run on the master that owns it
  on a hash ring over the live masters, and move to another master when it goes away. Device and
  network-discovery triggers fire on the master where the event happens, so an event fires an
  automation once (see [cluster mode](cluster.md#masters)). A run by hand runs only on the master that owns
  the automation; another one refuses and names it ([Run by hand](#run-by-hand)).
- Every action goes through policy with actor `automation/<id>`, and is in the audit log.
  `hearth hub --automations-dry-run` sends every action to policy as a dry run: the decisions are
  audited (result `dry-run`) and nothing runs.
- Runs are kept in the run history (the newest 100 per automation):

  ```sh
  hearth automation runs [automation-id]
  ```

  The web UI shows the recent runs of an automation, with each step's outcome, below its editor, and
  the output of each command it ran (see [Command output](#command-output)).

## Actions on devices and webhooks

| type      | does                                              | policy class | runs on |
|-----------|---------------------------------------------------|--------------|---------|
| `log`     | writes a line to the hub log                      | read         | hub     |
| `webhook` | sends one HTTP request                            | safe         | hub     |
| `notify`  | sends a notification through a channel (ntfy, Telegram plugins) | safe | hub |
| `restart` | restarts a systemd unit or Docker container       | safe         | device  |
| `check`   | runs an http, tcp or dns check once; fails if it fails | read    | hub or device |
| `exec`    | runs a command                                    | dangerous    | device  |
| `vip_claim` | adds a virtual IP to an interface and announces it (gratuitous ARP) | dangerous | device (Linux) |
| `vip_release` | removes a virtual IP from an interface          | dangerous    | device (Linux) |

```yaml
actions:
  - id: restart-dns
    type: restart
    device: pi4                  # device id, name or hostname
    service: systemd:pihole-FTL.service   # or systemd-user:UNIT (systemctl --user), docker:CONTAINER
    timeout: 1m                  # optional, default 1m, at most 10m
  - id: disk-report
    type: exec
    device: pi4
    command: [/usr/bin/df, -h]   # a list: program, then arguments; never a shell
    timeout: 1m                  # optional, default 1m, at most 10m
  - id: notify
    type: webhook
    url: https://ntfy.sh/my-lab
    method: POST                 # default POST
    headers: {Title: DNS restarted}
    body: pi4 restarted pihole-FTL
    timeout: 10s                 # optional, default 10s, at most 1m
```

`vip_claim` and `vip_release` take `device`, `interface` (such as `eth0`), `address` (an IPv4
address with its prefix length, such as `192.168.1.53/24`) and an optional `timeout`; see
[Self-heal Pi-hole](#self-heal-pi-hole). Only `device` may be a template.

A `check` action names its kind in `check` (`http`, `tcp` or `dns`) and takes that
[check trigger](#synthetic-checks-http-dns-tcp)'s fields (`url`, `status`, `address`, `name`, `server`,
`from`, `timeout`), without `every` and `for`: it runs once, as `automation.probe`, to verify that a
restart worked.

Two gates stand before anything runs on a device, and both must agree:

- **Hub policy.** `exec` is dangerous: by default an automation may take it only when the hub
  grants it by id, `hearth hub --allow-dangerous-automation disk-report` (repeatable; or
  `dangerous_automations` in the policy file; in a cluster, give every hub the same). Without the
  grant the action is denied, or held for approval if the policy file says `confirm` (see
  [guardrails.md](guardrails.md)).
- **The device's capability ceiling.** An agent runs only what its ceiling allows, and nothing by
  default. It reports its ceiling to the hub, which refuses anything beyond it before sending it
  (and denies it in policy), and the agent refuses it again. Turn on what an automation needs in the
  device's **Capabilities** card, or from a hub host:

  ```sh
  hearth device capabilities <device-id> --set restart=systemd:pihole-FTL.service,docker:jellyfin \
    --set exec=/usr/bin/df
  ```

  **Run programs** matches the command's first word exactly as the automation writes it, with any
  arguments. **Restart services** takes `systemd:UNIT`, `systemd-user:UNIT` or `docker:CONTAINER`, a
  glob in the name included. **Checks** lets checks run from the device (see above), and
  [runbook](runbooks.md) check steps that set `from` too. **Virtual IPs** lists the
  `interface=address/prefix` pairs `vip_claim` and `vip_release` may take. The agent's own flags
  (`--allow-exec`, `--allow-restart`, `--allow-probe`, `--allow-vip`) add the same from the device; see
  [Guardrails](guardrails.md#device-capability-ceiling).

A denial by either gate stops the run with status `denied`, shown in `hearth automation runs`, and
is in the audit log with actor `automation/<id>`. A failed action (non-zero exit, a non-2xx answer,
an offline device) stops it with status `failed`.

A `notify` action sends to a channel configured on the hub, by name: see
[Notifications](notifications.md).

## Self-heal Pi-hole

Every host of a homelab resolves through the Pi-hole, and most routers hand out one DNS server only,
so a Pi-hole that stops answering takes the whole LAN with it. Two shipped automations,
in [`examples/automations`](https://github.com/gvart/hearth/tree/main/examples/automations), fix it
without you: restart it, and if that does not help, move its address to a standby Pi-hole and tell you.

The setup: two devices with Hearth agents, each running its own, already configured Pi-hole
(Hearth does not install or sync Pi-hole: use its Teleporter or a sync tool for that). The hosts of
the LAN resolve through a **virtual IP**, an address of its own that one of the two holds at a time,
and the router's DHCP hands it out as the DNS server. Here the primary is `pihole-primary` at
192.168.1.11, the standby `pihole-standby` at 192.168.1.12, and the virtual IP 192.168.1.53/24 on
`eth0`; change them to yours. The hub runs on a third device, or on the standby: on the primary, it
would go down with it.

1. **Let the devices move the address.** On each of the two devices, turn on **Virtual IPs** with
   `eth0=192.168.1.53/24` in its **Capabilities** card, or from a hub host:

   ```sh
   hearth device capabilities pihole-primary --set vip=eth0=192.168.1.53/24
   hearth device capabilities pihole-standby --set vip=eth0=192.168.1.53/24
   ```

   (or start the agents with `--allow-vip eth0=192.168.1.53/24`). It is a raise: the hub asks for the
   admin password again. On the primary, also turn on **Checks** and **Restart services** with
   `systemd:pihole-FTL.service` (`docker:pihole` for Pi-hole in Docker) for the watchdog.
2. **Give the primary the address**, once, by hand: `sudo ip address add 192.168.1.53/24 dev eth0`.
   It is not kept across a reboot (see below). Point the router's DHCP DNS server at 192.168.1.53.
3. **Load the automations.** Copy
   [`pihole-watchdog.yaml`](https://github.com/gvart/hearth/blob/main/examples/automations/pihole-watchdog.yaml)
   and [`pihole-selfheal.yaml`](https://github.com/gvart/hearth/blob/main/examples/automations/pihole-selfheal.yaml)
   into the `automations/` directory of your configuration, edit the names and addresses, and
   `hearth config import DIR` (or paste each into the web UI's editor). Check them first with
   `hearth automation plan FILE`.
4. **Grant the failover its dangerous actions** on every hub: `hearth hub
   --allow-dangerous-automation pihole-selfheal`, or `dangerous_automations: [pihole-selfheal]` in
   the policy file. Without it, the claim is denied (or held for approval with `confirm`, which is too
   late for DNS). Add a [notification channel](notifications.md) named `phone`.

What happens when the primary's Pi-hole stops answering:

- **Within 15 s,** `pihole-watchdog`, a [local automation](#running-on-the-device) the primary's agent
  runs itself, also while no hub is reachable, restarts `pihole-FTL` and checks that it answers again.
  Most outages end here. Its checks ask for `pi.hole`, which Pi-hole answers itself, so an Internet
  outage does not count as a dead Pi-hole.
- **A minute in,** if the primary still does not answer, `pihole-selfheal` on the hub checks that the
  standby's Pi-hole answers (if it does not, nothing moves and the run fails), claims 192.168.1.53 on
  the standby, which announces it with gratuitous ARP so every host sends its queries there within a
  second or two, notifies you, releases the address on the primary, and claims it on the standby
  once more, which announces it again.
- When the primary is off, the release is the step that fails: the run ends `failed` after the
  failover and the notification. Each step is in the audit log as `automation/pihole-selfheal`.

The demo script [`examples/automations/selfheal-demo.sh`](https://github.com/gvart/hearth/blob/main/examples/automations/selfheal-demo.sh)
breaks the primary's Pi-hole on purpose, so you can watch the steps happen, and puts it back.

### What to know before you rely on it

- **The failover needs a hub.** Only restarts and checks run on a device without one; moving the
  address is decided by policy on a hub, so a hub that goes down with the primary cannot fail it over.
  In a [cluster](cluster.md) any master runs it.
- **Split brain.** From the claim on the standby to the release on the primary, both hold the
  address: for the notification and the release, a few seconds. A host that asks who holds it in
  that time may learn the primary; the second claim after the release announces the standby again.
  If the primary is cut off from the hub but still on the LAN (its agent
  unreachable, its network up), the release fails and both keep it: hosts then reach whichever
  answered their ARP last. Remove it on the primary by hand (`sudo ip address del 192.168.1.53/24 dev
  eth0`). Hearth has no fencing and no quorum for this.
- **ARP caches.** Gratuitous ARP updates the caches of most hosts and switches at once. A host that
  ignores it keeps sending to the primary until its ARP entry expires, usually within a minute.
  Hosts and the router that cache DNS answers are not affected by the move itself.
- **No failback.** Hearth does not move the address back when the primary recovers, and does not
  fail over again from the standby. Move it back by hand: `sudo ip address del 192.168.1.53/24 dev
  eth0` on the standby, then on the primary `sudo ip address add 192.168.1.53/24 dev eth0` and
  `sudo arping -U -c 3 -I eth0 192.168.1.53` (iputils-arping): Linux does not announce an address
  added by hand, so without it hosts keep sending to the standby until their ARP entry expires. Or
  write the reverse automation, whose `vip_claim` announces it.
- **Not saved.** The address a claim adds is gone after a reboot of that device, on purpose: a
  primary that reboots does not take the address back from the standby. After a reboot of the device
  that held it, add it again.
- **What Hearth does not do:** install, configure or sync Pi-hole; check that the standby's blocklists
  and local records match the primary's; run VRRP or keepalived; handle IPv6 (the virtual IP is IPv4,
  and IPv6 hosts that resolve through the primary's IPv6 address are not moved).
- **Privileges.** The agent adds the address with `ip address` (iproute2) and sends ARP from a raw
  socket: it needs `CAP_NET_ADMIN` and `CAP_NET_RAW`. The agent `install.sh` sets up runs as root and
  has both. Linux only.

## Kubernetes actions

The [Kubernetes actions](kubernetes.md#actions) are the official Kubernetes plugin's commands: an
automation runs them with a [`plugin_command`](#plugin-commands) of the plugin's instance for the
cluster.

| command            | does                                                         | class     |
|--------------------|--------------------------------------------------------------|-----------|
| `restart_workload` | rolling restart of a Deployment, StatefulSet or DaemonSet    | safe      |
| `scale_workload`   | sets the replicas of a Deployment or StatefulSet             | safe      |
| `delete_pod`       | deletes a pod; its controller, if any, recreates it          | safe      |
| `cordon`           | marks a node unschedulable                                   | safe      |
| `uncordon`         | marks a node schedulable again                               | safe      |
| `drain`            | cordons a node and evicts its pods, honouring PodDisruptionBudgets | dangerous |
| `delete_node`      | deletes a Node object, as `kubectl delete node`; nothing to do if it is not there | dangerous |

```yaml
id: nightly-web
triggers:
  - type: schedule
    cron: "0 4 * * *"
actions:
  - id: restart-web
    type: plugin_command
    plugin: kubernetes
    instance: homelab            # the plugin's instance for the cluster
    command: restart_workload
    args: {kind: Deployment, namespace: default, name: web}
  - type: plugin_command
    plugin: kubernetes
    instance: homelab
    command: scale_workload
    args: {kind: Deployment, namespace: media, name: jellyfin, replicas: 0}
  - type: plugin_command
    plugin: kubernetes
    instance: homelab
    command: drain               # dangerous
    args: {node: pi-2, timeout_seconds: 300}
```

- `drain` and `delete_node` are dangerous: like `exec`, an automation may run them only when the hub
  grants it by id (`hearth hub --allow-dangerous-automation <id>` or `dangerous_automations` in the
  policy file), or when the policy file says `confirm` and an operator approves it (see
  [guardrails.md](guardrails.md)). Without either, they are denied. `delete_node` is the clean-up
  after a node was reset or its Kubernetes uninstalled, typically a [runbook](runbooks.md)'s rollback;
  only automations and runbooks can run it.
- A drain waits 2 minutes for its pods (`timeout_seconds`, up to 600). When some are left it answers
  partial, naming them, the node stays cordoned, and the run fails: run it again to go on. A write the cluster received but
  never answered fails the run as unknown.
- Policy decides on each one before the plugin sees it, and audits it with the object the command
  names (its `args`).

Webhook URLs and headers often carry secrets: errors, logs and the audit log name only the URL's
scheme and host. Command arguments are never logged either; a failed command's error ends with up
to 256 bytes of its stderr.

### Command output

An `exec` action keeps what its command wrote on the run, so the web UI shows it under the step
(**Output**, closed until you open it):

- **What:** the last 4 KiB of the command's stdout and stderr together. The agent keeps only that
  tail while the command runs (a fixed 4 KiB buffer) and nothing once it ends. When the start was
  cut off, the partial line the tail begins with is dropped too, so a secret's name is never cut
  from its value. `restart` and
  terminal sessions never report output; a terminal is never recorded this way.
- **Redacted:** the hub takes credentials out before it keeps it (the same redaction as
  [AI](ai.md): passwords, tokens, API keys, PEM blocks, `Authorization` headers, URL passwords), and
  in a runbook also the run's secret answers; a PEM block whose start was cut off is hidden as well.
  The stderr tail in a failed command's error, including one a device reports for a local
  automation, is redacted the same way. Redaction is a safety net, not a guarantee: a command that prints a bare
  secret with nothing naming it is kept as printed, so don't print secrets.
- **Where:** on the run's step record only (a runbook step keeps its latest attempt). It is never
  logged, never in the audit log, and never in the run's error. Run records are in the hub's store,
  so the output is replicated to the cluster's members and is in backups with the run, until the run
  is pruned (the newest 100 runs per automation).
- An agent older than this hub sends no output: the step shows none.

## Plugin commands

A `plugin_command` action runs a command an [exec plugin](plugins.md) declares. Automations and
runbooks run on the master that owns them: a plugin installed from an index or a GitHub release runs
on every master, so any of them runs the command; a [drop-in](plugins.md#run-a-plugin) runs only on
the hub whose data dir holds it, so in a cluster the action is denied on a master without it.

```yaml
actions:
  - id: lamp-on
    type: plugin_command
    plugin: go-lamp              # the plugin's name in its manifest
    command: turn_on             # a command the manifest declares
    instance: lan                # a plugin of protocol 2 with more than one instance: which one (not a template)
    device: lamp                 # optional: the plugin's device id; may be a template
    args: {scene: evening}       # optional: the command's arguments, as is
```

- Its policy action is `plugin.command.read`, `plugin.command.safe` or `plugin.command.dangerous`,
  after the class the plugin's manifest declares for the command. The automation cannot set it. A
  dangerous command needs the automation's grant, as `exec` does, or an approval when the policy
  file says `confirm`.
- The audit target, and an approval's, is `<plugin>/<command>@<device>`, with the device rendered
  (`<plugin>/<command>` when the action names none). The arguments are never audited.
- Saving one, from the web editor or MCP, is judged as if the command were dangerous, whatever this
  hub's manifest says: another hub of a cluster may declare it dangerous. So an automation granted
  dangerous actions, or a mode that lets them run unasked, needs a person to approve the save.
- A `device` template that renders empty fails the action; the command is not sent. In a runbook,
  prompt answers cannot fill `device`: they are data, never a target.
- A command the hub's plugins do not declare, or a plugin not installed on the hub, still loads (a
  hub of a cluster may run other plugins), as a dangerous command: when it runs it is denied, and
  audited as a denied `plugin.command.dangerous`. The plugin never sees it.
- `plugin` and `command` may not be templates: the class follows from them alone. It is looked up
  each time the action runs, in the manifest the plugin has then: an automation loaded before its
  plugin started, or before it was installed or updated, runs at the class the plugin declares now.
- An installed plugin that is not running on the hub yet, as right after a restart, keeps the class
  its installed manifest declares: the run fails, the command not sent, as `plugin not running yet`,
  and the next run tries again.

## Using the trigger's event in actions

Some action fields are [Go templates](https://pkg.go.dev/text/template) over the event that started
the run, so one automation can act on whichever device went offline:

```yaml
id: revive
triggers:
  - id: down
    type: device
    to: offline                  # no device: any device
actions:
  - type: restart
    device: "{{ .Trigger.Device }}"
    service: systemd:hearth-agent.service
  - type: webhook
    url: https://ntfy.sh/my-lab
    headers: {Title: "{{ .Trigger.Name }} is {{ .Trigger.State }}"}
    body: "{{ .Trigger.Hostname }} went {{ .Trigger.State }} at {{ .Trigger.At }}"
```

Templated fields: `device` (exec, restart, vip_claim, vip_release), `body` and header values (webhook), `message` (log),
`title` and `message` (notify), `device` (plugin_command).
The webhook `url`, `command` and `service` are not templates.

| field                  | trigger types              | value                                              |
|------------------------|----------------------------|----------------------------------------------------|
| `.Trigger.ID`          | all                        | the trigger's id                                   |
| `.Trigger.Type`        | all                        | its type: `device`, `metric`, ...                  |
| `.Trigger.At`          | all                        | when it fired, RFC 3339 in UTC                     |
| `.Trigger.Time`        | all                        | when it fired, for people: `Sat 28 Nov 14:05 CET`, in the time zone of the hub (or, for a local automation, the device) |
| `.Trigger.Device`      | device                     | the device's id                                    |
| `.Trigger.Name`        | device                     | the device's name                                  |
| `.Trigger.Hostname`    | device                     | the device's hostname                              |
| `.Trigger.State`       | device                     | `online` or `offline`                              |
| `.Trigger.Event`       | network                    | `new` or `returned`                                |
| `.Trigger.MAC`         | network                    | the host's MAC address, lower-case                 |
| `.Trigger.IP`          | network                    | the address it answered on                         |
| `.Trigger.Vendor`      | network                    | from the MAC, or empty                             |
| `.Trigger.Name`        | network                    | its mDNS or reverse DNS name, or empty             |
| `.Trigger.Private`     | network                    | `true` for a randomized ("private") MAC            |
| `.Trigger.Count`       | network with `batch: true` | how many hosts the scan found                      |
| `.Trigger.Hosts`       | network with `batch: true` | those hosts, one per line, then `and N more` if cut |
| `.Trigger.Device`      | metric with `device`       | the device as the trigger names it                 |
| `.Trigger.Value`       | metric                     | the value past the threshold (a number)            |
| `.Trigger.Target`      | http, dns, tcp             | the URL (password and query values hidden), name or address checked |
| `.Trigger.Error`       | http, dns, tcp             | why the check failed                               |

Only text/template's built-in functions are there (`printf`, `eq`, `if`, ...): format a value with
`{{ printf "%.1f" .Trigger.Value }}`. A field the event does not have is an error, never an empty
string, and it is caught when the file is loaded: every template is tried against each trigger of
its automation, so `{{ .Trigger.Device }}` next to a `schedule` trigger is rejected with its line.
A `device` that renders empty fails the run.

Templates are bounded, so that a file cannot exhaust the hub. Each time a field renders, it may
produce at most 1 MiB, build at most 8 MiB of text along the way, and take at most 100,000 steps and
2 seconds. A `printf` width or precision may have at most 3 digits. A render over a limit fails that
run with an error naming the limits.

What happens to a file that goes further depends on how it reaches the hub:

| | File on disk, or applied over MCP | Saved in the web UI |
|---|---|---|
| Template over a limit for its sample event | Loads, with a warning in the hub log naming the file. Runs that reach it fail. | Refused |
| `define`, `template` or `block` | Loads and runs | Refused |

A file on disk never stops the rest of the directory loading because of these limits. To change a
file that uses `define`, `template` or `block`, edit it on the hub.

`hearth automation plan` shows templates as written, and lists the fields each trigger provides.
Policy decides on, and the audit log records, the rendered device. Run history keeps the trigger's
fields as the first step of each run.

## Scripts

When YAML cannot say it (a loop, a computed value, a decision over several devices), a `script`
action runs a [Starlark](https://github.com/google/starlark-go/blob/master/doc/spec.md) script on
the hub. Starlark is a small, deterministic dialect of Python:

```yaml
id: attic-reboot
triggers:
  - type: schedule
    cron: "0 4 * * 0"
actions:
  - id: reboot-attic
    type: script
    timeout: 30s                 # optional, default 10s, at most 1m
    max_steps: 1000000           # optional, default 1,000,000, at most 100,000,000
    max_memory_mib: 16           # optional, default 16, at most 256
    source: |
      for d in devices():
          if d["labels"].get("room") == "attic" and d["status"] == "online":
              action("restart", device=d["name"], service="systemd:hearth-agent.service")
      action("log", message="attic restarted at " + trigger["At"])
```

A script sees only these, on top of Starlark's core (no `load`, and its built-ins compute only):

| name                 | does                                                                                    |
|----------------------|-----------------------------------------------------------------------------------------|
| `trigger`            | the trigger's fields, as a dict: `trigger["ID"]`, `trigger["Device"]` ... (the `.Trigger` fields above) |
| `devices()`          | every device, as dicts: `id`, `name`, `hostname`, `os`, `arch`, `status`, `labels`, `last_seen` |
| `device(name)`       | the device with this id, name or hostname, or `None`                                    |
| `action(type, ...)`  | takes one action of any type above but `script`, with its fields as keyword arguments   |

There is no file, network, exec or environment access, and `print` is refused: write to the hub log
with `action("log", message=...)`.

Scripts cannot get around policy:

- The `script` action is `automation.script`, class **safe**: running the script only computes. Each
  `devices()` or `device()` is a `device.read` (read), and each `action()` is the action of its
  type, with that type's class: an `action("exec", ...)` is dangerous and needs the same grant as an
  `exec` step. Every one of them is decided and audited on its own, as `automation/<id>`, with the
  run, the step and a call number in the audit entry's detail.
- A denied call stops the script, and the run ends `denied`. Starlark has no `try`, so a script
  cannot carry on past a denial.
- Field values are values only: a string holding `{{` is refused, never parsed as a template, so
  text from a device's name or labels cannot become one.
- A script makes at most 100 calls per run.

A script that runs too long or grows too big is stopped: at `max_steps` Starlark steps, at
`max_memory_mib` of memory, or at `timeout` of wall-clock time, including the time spent in the
actions it calls (one waiting for approval too). The run fails with an error naming the limit.
Memory counts everything the script allocates in the run, including what it has since dropped, and
is checked before an allocation is made: `"x" * 1000000000` or `list(range(100000000))` fails at
once instead of taking the memory. Hearth runs scripts with
[Canonical's Starlark](https://github.com/canonical/starlark), which accounts for the steps and
memory of every built-in and refuses any that does not.

The script is parsed when the file loads, so a syntax error or an unknown name is reported with its
line. In a dry run (`--automations-dry-run`, or the web UI's dry run) policy decides on the
`automation.script` step itself; the script does not run, so the calls it would make are not
decided. Scripts are for automations only, not [runbooks](runbooks.md).
