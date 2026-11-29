---
title: MCP (AI assistants)
description: Let Claude Code or another MCP client see and operate the homelab, through policy and the audit log.
---

The hub is a [Model Context Protocol](https://modelcontextprotocol.io) server. An AI assistant such
as Claude Code can list your devices, read their facts, metrics, container and pod logs, restart a service or container, run
a command or write an automation, with the same guardrails as every other client: each tool call is
decided by the hub's [policy](guardrails.md) and lands in the audit log, as `mcp/<token name>`.

## Tokens

Each MCP client gets its own token. Create one on the hub host:

```sh
hearth mcp token create claude              # scope safe (the default)
hearth mcp token create ops --scope dangerous
hearth mcp token list
hearth mcp token revoke claude              # refused from its next request
```

The token is printed once; the hub stores only its SHA-256 hash. Its name identifies the client in
policy and the audit log, and is never reused, even after a revocation.

The web UI does the same in **Settings → Access & tokens → MCP tokens**: **New token** shows the token once, with the
`claude mcp add` command for it, and **Revoke** cuts a client off. Both ask for the admin password
again (see [security](security.md#sensitive-actions-ask-for-the-password-again)) and go through
policy as `mcp.token.create` (dangerous) and `mcp.token.revoke` (safe) by `web`.

A token's **scope** is the highest class of action it may request, whatever the policy file allows:

| Scope       | The client may                                                                 |
| ----------- | ------------------------------------------------------------------------------ |
| `read`      | list and read devices, metrics, containers and their logs, Kubernetes objects and pod logs; plan automations |
| `safe`      | also restart services, start, stop and restart containers, and act on Kubernetes (restart, scale, delete a pod, cordon) |
| `dangerous` | also run commands, drain nodes and apply automations                           |

A client is only offered the tools its scope allows. A request beyond the scope is denied and
audited.

## Connecting Claude Code

Over stdio, with `hearth mcp` bridging to the hub (any machine with the `hearth` binary):

```sh
claude mcp add hearth --env HEARTH_MCP_TOKEN=hearth_mcp_... -- hearth mcp --hub http://hub.lan:7080
```

Or straight to the hub's streamable HTTP endpoint, `/mcp` on the web port:

```sh
claude mcp add --transport http hearth http://hub.lan:7080/mcp \
  --header "Authorization: Bearer hearth_mcp_..."
```

Over plain HTTP the token crosses the LAN in the clear, as the web session does. Prefer
`https://hub.lan:7443/mcp` (see [https.md](https.md)); `hearth mcp --hub https://hub.lan:7443
--ca-file ca.crt` trusts the hub's CA from `http://hub.lan:7080/ca.crt`.

## Tools

| Tool                | Class        | Policy action                              |
| ------------------- | ------------ | ------------------------------------------ |
| `list_devices`      | read         | `device.read`                              |
| `get_device`        | read         | `device.read`                              |
| `device_metrics`    | read         | `device.metrics`                           |
| `list_kube_objects` | read         | `kube.read`                                |
| `pod_logs`          | read         | `kube.pod.logs`                            |
| `plan_automation`   | read         | `automation.plan`                          |
| `list_containers`   | read         | `device.docker.list`                       |
| `container_logs`    | read         | `device.docker.logs`                       |
| `restart_service`   | safe         | `device.restart`                           |
| `container_action`  | safe         | `device.docker.start`, `.stop` or `.restart` |
| `kube_action`       | safe or dangerous | `kube.workload.*`, `kube.pod.delete`, `kube.node.*` (drain is dangerous) |
| `exec_command`      | dangerous    | `device.exec`                              |
| `apply_automation`  | dangerous    | `automation.apply`                         |
| `list_plugins`      | read         | `device.read` (target `plugins`)           |
| `plugin_command`    | the manifest's | `plugin.command.read`, `.safe` or `.dangerous` |
| `plugin_check`      | read         | `plugin.command.read` (read commands only) |
| `plugin_state`      | read         | `device.read` (target `plugins/<name>`)    |
| `list_device_plugins` | read       | `device.read` (target the device)          |
| `device_plugin_command` | the manifest's | `device.plugin.command.read`, `.safe` or `.dangerous` |

`list_plugins` and `plugin_command` are offered only by a hub that runs [exec plugins](plugins.md).
`list_plugins` shows each plugin's state, devices, entities and commands, but not its stderr.
`plugin_command` runs with the class the plugin's manifest declares for the command, capped by the
token's scope: a read token runs only read commands; it takes `instance` and `dry_run`, and answers
the command's `data` and `outcome` when it has them. `plugin_check` runs a read command only (any
other class is refused before it is decided) and answers its `outcome` and `data`. `plugin_state`
answers the last state of a plugin's entities, with the Hearth device each is linked to. `list_device_plugins` and
`device_plugin_command` do the same for [plugins on devices](plugins.md#plugins-on-devices), within
the device's capability ceiling.

`restart_service` and `exec_command` reach the device through its agent, within the agent's own
ceiling (**Restart services** and **Run programs** in its Capabilities, see [guardrails.md](guardrails.md#device-capability-ceiling)): a service or
program the agent does not allow is denied before anything is sent. `exec_command` answers with the
exit code, not the output. The command it runs is in the approval and the audit log, so the
operator sees what they approve: keep secrets out of commands.

`list_containers`, `container_logs` and `container_action` reach the device's Docker or Podman
engine through its agent, as the device page's **Containers** does (see [docker.md](docker.md)), and
only when its ceiling allows Docker (**Containers** in its Capabilities card; `container_action` needs control): otherwise they are denied before anything is
sent. `list_containers` shows each container with its Compose project and service, and the images.
`container_logs` reads the last lines of a container's log, 100 by default and at most 200; every
read is audited, as a log may carry secrets. `container_action` starts, stops or restarts one
container, named by its id or name; nothing else of the engine's API is reachable.

`apply_automation` writes the automation file `<id>.yaml` into the hub's store, which every hub then loads;
its plan is in the approval, and the audit log names only the file. Every action also takes `dry_run`: the decision is
audited, and nothing runs.

A file is checked as a save in the web editor is: it must load as the hub would load it (a notification
channel it names must exist), use no named templates (`define`, `template`, `block`), stay within the
template render limits and have at most 64 steps. It never replaces a file that is a link, a file named
after another automation's id, or the file of a different automation, and it is refused while another
file of the directory does not load. When policy would let the automation run a dangerous action
without asking, by a grant to its id or by a mode, the apply is held for approval even if `actors.mcp`
allows dangerous actions. A request that policy denies is refused before the file is read.

## Approvals

With no policy file, a dangerous MCP request is held for approval: the tool call waits, for up to
`approval_timeout` (10 minutes by default), until an operator decides on the hub host or in the web
UI. The held request shows as `mcp/<token name>`:

```sh
hearth approval list
hearth approval approve <id>      # asks for the admin password; the tool call then returns
```

The policy file sets it like any other actor kind ([guardrails.md](guardrails.md)):

```yaml
actors:
  mcp:
    safe: confirm       # hold restarts too
    dangerous: deny     # never run commands from an assistant
```

`classes` applies to MCP clients too: `classes: {dangerous: allow}` lets them run dangerous actions
without approval, unless `actors.mcp` says otherwise.

## In a cluster

The MCP endpoint is on every master. A call for a device whose agent streams to another master is
forwarded to it, so point clients at any master. Automations written by `apply_automation` go into
the replicated store, so every hub has them.
