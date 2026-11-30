---
title: Notifications
description: Phone notifications through ntfy or a Telegram bot, from automations, approvals and the web UI.
---

Hearth sends phone notifications through [ntfy](https://ntfy.sh) or a Telegram bot, so you need no
Hearth app. Each provider is an official [hub plugin](plugins.md#official-plugins) of kind
`notifier`, shipped with every release: **ntfy**, built into the binary, and **Telegram**, in the
[plugins archive](plugins.md#official-plugins) that hub installs include. An **instance** of the plugin is one
ntfy topic or one Telegram chat, with its server and tokens in the instance's settings (sealed, never
shown again). A **channel** is a name that sends through one instance. Automations, approvals, the
web UI and the audit log name channels only: no token, topic or chat id ever leaves the plugin's
settings. (A failed send may name the server it could not reach, as `cannot reach ntfy.lan:443`, like
a webhook names its site.)

> **Moved from the built-in channels.** Before this release ntfy and Telegram were built into the
> hub, and their URL, topic and tokens sat in `notify.yaml`. They are plugins now, with no migration
> (Hearth is before 1.0): re-add each channel once. A hub whose stored `notify.yaml` still has a
> channel of `type: ntfy` or `type: telegram` starts as usual, with its other channels: it skips
> those, logs a warning naming each and its plugin, and the **Notifications** page lists them to add
> again. Until then they send nothing (a send fails, saying so), but their names stay known, so the
> automations and `approval_notify` that name them still load. To re-add one:
>
> 1. Set up an instance of the plugin (below), with the server, topic or chat and tokens the old
>    file had.
> 2. **Notifications → New channel** with the same name, sending through that instance.
>
> The first channel saved this way rewrites the file: each channel still to add again keeps its name
> and type there, its old settings (credentials) are dropped. An import of a channel of those types
> with its settings is refused; `hearth config import` of the file rewritten with `type: plugin`
> channels works as well.

## Set up ntfy or Telegram

1. **Settings → Plugins → Browse**: turn on **ntfy** or **Telegram** (Official; it comes with the
   hub, no download). Or `hearth plugin install ntfy`.
2. On its page (**Platforms → ntfy**), add an instance: its name (such as `phone`) and settings.
3. **Notifications → New channel**: a name, and the instance it sends through.

**ntfy** settings:

| Setting | |
| --- | --- |
| Server URL | the ntfy server only, such as `https://ntfy.sh` (the default) or `http://ntfy.lan`: the only host the plugin may reach. Over `http://` the topic and token cross the network unencrypted: use it on a network you trust only |
| Topic | secret. On ntfy.sh a topic without an access token is readable by anyone who guesses its name: pick a long random topic, or run your own ntfy server |
| Access token | secret, optional: an ntfy access token (`ntfy token add`) |

**Telegram** settings:

| Setting | |
| --- | --- |
| Bot token | secret: create a bot with [@BotFather](https://t.me/BotFather) |
| Chat id | secret: send the bot a message (or add it to a group), and read the chat id from `https://api.telegram.org/bot<TOKEN>/getUpdates`; or `@channelname` |
| Bot API URL | optional: leave it empty for `api.telegram.org`, the plugin's one fixed host; a self-hosted [Bot API server](https://github.com/tdlib/telegram-bot-api)'s URL otherwise. Over `http://` the bot token crosses the network unencrypted. Set to `api.telegram.org` itself, it is still the fixed host, its connections checked as the fixed host's are |

The install dialog says both: the plugin may reach `api.telegram.org:443`, and the address set as Bot
API URL. Saving an instance shows what it will reach, and marks a URL setting of plain `http://`,
then asks for the admin password again; it is audited
as `plugin.instance.create` or `.update`, never with a secret's value. Both plugins run in the hub's
WASM sandbox and reach only those hosts.

## The channels file

`notify.yaml`, imported with `hearth config import` (see
[guardrails](guardrails.md#configuration-documents)), or edited channel by channel on the web UI's
**Notifications** page (below). On its first start a hub imports `<data-dir>/notify.yaml`, or
`hearth hub --notify-config FILE` (env `HEARTH_NOTIFY_CONFIG`), once:

```yaml
channels:
  phone:                 # the channel's name: lowercase letters, digits, - and _
    type: plugin
    plugin: ntfy         # a hub plugin of kind notifier: ntfy, telegram, or any other
    instance: phone      # one of its instances; left out for a plugin of one
  family:
    type: plugin
    plugin: telegram
    instance: family
```

It holds no credential any more, and the store keeps it sealed all the same. Every hub applies an
import within seconds, without a restart. A file with an error is refused at import. Whether the
plugin and instance exist is checked when the web UI saves a channel, not at import: an import may
come before the plugin is set up.

Any hub plugin whose manifest declares `kinds: [notifier]` can be a channel's plugin (see
[plugins](plugins.md#kinds)). A channel sends on the master running the instance it names. In a
cluster, every hub holds the same channels, so whichever master sends, it sends the same way.

### Editing channels in the web UI

**New channel**, **Edit** and **Delete** on the Notifications page change `notify.yaml` in the store.
A channel picks one instance of an installed notifier plugin; with none set up yet, the dialog says
where to set one up. Each change is checked with the rest of the configuration, as an import is,
then saved as `config.import` by `web` after the admin password is entered again (see
[security](security.md#sensitive-actions-ask-for-the-password-again)). A channel an automation or
`approval_notify` still uses cannot be deleted. The editor rewrites the file, so comments in it are
not kept.

## Sending from an automation

```yaml
id: nas-down
triggers:
  - type: device
    device: nas
    to: offline
actions:
  - type: notify
    channel: phone
    title: "{{ .Trigger.Name }} is {{ .Trigger.State }}"   # optional
    message: "{{ .Trigger.Name }} stopped reporting at {{ .Trigger.Time }}"
```

`title` and `message` are templates over the trigger's event: see
[Using the trigger's event in actions](automations.md#using-the-triggers-event-in-actions) for the
fields each trigger provides. `channel` is not a template, and must name a channel in the hub's
file, or the automation is rejected when it is loaded (`hearth automation plan`, which does not
know the hub's channels, accepts any name).

The `notify` action is in policy class `safe`, so any automation may take it; each one is in the
audit log as `automation.notify` with the channel's name as its target, and the plugin's `http` call
as `plugin.host.call`. A send that fails (the server is down, the token is wrong) fails the run, with
the provider's reason, its secrets scrubbed. A send gives up after 10 s. Each plugin spaces its
sends 150 ms apart, so a burst of notifications queues rather than tripping the hub's limit of 10
host calls a second.

ntfy gets the title and message as they are. Telegram gets the title, a newline and the message, as
plain text.

A plugin's own notifications (`notify.send`, the `notify: send` permission, such as an integration's
alert) go to a channel by name, as an automation's do, with the title `[plugin <name>]` so they cannot
pass for Hearth's own, its secrets scrubbed, and never an approval link. Each is audited as
`plugin.host.call`; a plugin sends at most 3 at once, then 6 a minute, and a refusal past that is
audited once a minute. A notifier plugin (kind `notifier`) cannot send one, and a notification is
never sent while one is being delivered or back to the plugin that sent it: no notifier waits on
itself, nor two on each other. That rule is checked on the master running the plugin, which is also
where it calls `notify.send`.

## Approvals

A channel can also get every action policy holds for approval, with a single-use link to deny
it from the phone (approving takes your password, in the web UI): `approval_notify` in `policy.yaml`, see
[Approve from your phone](guardrails.md#approve-from-your-phone). Only the channel picked there gets
approval links, so only the notifier plugin instance it sends through sees them: ntfy shows the link
as a **Review** button, Telegram on a line of its own. If the plugin is stopped or failing, the
approval still waits on the Approvals page, and the hub's log says the notification was not sent.

## Test-send

The web UI's **Notifications** page lists the channels by name and the plugin instance each sends
through, with a **Send test** button that sends "Test notification from Hearth" to the channel and
shows whether the provider accepted it. The test goes through policy as `notify.test` and is in the
audit log.

The API behind it:

```
GET  /api/v1/notify/channels               {"channels": [{"name": "phone", "type": "plugin", "plugin": "ntfy", "instance": "phone"}]}
POST /api/v1/notify/channels/{name}/test   204, or 404 no such channel, or 502 with the reason
```
