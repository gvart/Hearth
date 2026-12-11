// How the audit log reads: who did it, what they did and to what, in plain words. The raw actor,
// action and target stay in a tooltip, since the CLI and policy files use them. Kept apart from
// the components so node --test can check it (web/test/audit.test.mjs).

import { webActorLabel } from './actor.ts';
import { clusterDownProblem, errorSummary, isClusterDown, refusalProblem } from './components/pluginErrors.ts';

/** What an action did, in a few words. An action not named here is spelled out from its name. */
const actionNames: Record<string, string> = {
  'admin.login': 'Signed in',
  'admin.reauth': 'Confirmed the password',
  'admin.set_password': 'Set the admin password',
  'token.create': 'Created an enrollment token',
  'token.revoke': 'Revoked an enrollment token',
  'device.enroll': 'Enrolled a device',
  'device.revoke': 'Revoked a device',
  'device.remove': 'Removed a device',
  'device.read': 'Viewed a device',
  'device.metrics': 'Viewed metrics',
  'device.logs': 'Read logs',
  'device.net_edges': 'Viewed neighbors and connections',
  'device.restart': 'Restarted a service',
  'device.exec': 'Ran a command',
  'device.shell': 'Opened a terminal',
  'device.shell.record': 'Opened a recorded terminal',
  'device.upgrade': 'Upgraded the agent',
  'device.capabilities.set': 'Changed what the hub may do',
  'device.capabilities.raise': 'Allowed the hub to do more',
  'device.docker.list': 'Listed containers',
  'device.docker.logs': 'Read container logs',
  'device.docker.start': 'Started a container',
  'device.docker.stop': 'Stopped a container',
  'device.docker.restart': 'Restarted a container',
  'network.topology': 'Viewed the network map',
  'network.scan': 'Scanned the network',
  'cluster.token.create': 'Created a hub join token',
  'cluster.join': 'A hub joined',
  'cluster.promote': 'Promoted a hub',
  'cluster.demote': 'Demoted a hub',
  'cluster.remove': 'Removed a hub',
  'cluster.ca.rotate': 'Started rotating the hub certificates',
  'cluster.ca.finish': 'Finished rotating the hub certificates',
  'cluster.ca.abort': 'Aborted rotating the hub certificates',
  'cluster.ca.fetch_key': 'Fetched the hub signing key',
  'cluster.node_cert.renew': 'Renewed a hub certificate',
  'automation.apply': 'Saved an automation',
  'automation.plan': 'Previewed an automation',
  'automation.webhook': 'Called a webhook',
  'automation.notify': 'Sent a notification',
  'automation.restart': 'Automation restarted a service',
  'automation.exec': 'Automation ran a command',
  'notify.test': 'Sent a test notification',
  'automation.run': 'Ran an automation by hand',
  'runbook.start': 'Started a runbook',
  'runbook.answer': 'Answered a runbook question',
  'runbook.retry': 'Retried a runbook step',
  'runbook.rollback': 'Rolled back a runbook run',
  'runbook.pass_over': 'Passed over a runbook step',
  'runbook.skip': 'Skipped a runbook step',
  'runbook.skip.dangerous': 'Skipped a dangerous runbook step',
  'runbook.stop': 'Stopped a runbook run',
  'approval.approve': 'Approved an action',
  'approval.deny': 'Denied an action',
  'hub.backup': 'Downloaded a backup',
  'hub.restore': 'Restored a backup',
  'hub.scheduled_backup': 'Made a scheduled backup',
  'hub.addresses.read': "Read the hub's network addresses",
  'config.import': 'Changed the configuration',
  'config.import.first': 'Loaded the first configuration',
  'config.export': 'Exported the configuration',
  'telemetry.set': 'Changed usage stats sharing',
  'ai.explain': 'Asked AI to explain a device',
  'ai.automation.draft': 'Asked AI to draft an automation',
  'ai.runbook.draft': 'Asked AI to draft a runbook',
  'plugin.start': 'Started a plugin',
  'plugin.command.read': 'Read from a plugin',
  'plugin.command.safe': 'Ran a plugin command',
  'plugin.command.dangerous': 'Ran a risky plugin command',
  'plugin.host.call': 'Plugin network request',
  'plugin.host.net': 'Plugin network use in an hour',
  'plugin.readme': "Read a plugin's README",
  'plugin.binary.upload': 'Uploaded a device plugin',
  'plugin.binary.delete': 'Deleted a device plugin',
  'plugin.registry.install': 'Installed a plugin',
  'plugin.registry.update': 'Updated a plugin',
  'plugin.registry.remove': 'Removed a plugin',
  'plugin.registry.settings': "Changed a plugin's settings",
  'plugin.index.add': 'Added a plugin index',
  'plugin.index.remove': 'Removed a plugin index',
  'plugin.revoke': 'Stopped a withdrawn plugin',
  'plugin.instance.create': 'Set up a plugin connection',
  'plugin.instance.update': 'Changed a plugin connection',
  'plugin.instance.remove': 'Removed a plugin connection',
  'plugin.view': 'Viewed plugin pages',
  'device.plugin.command.read': 'Read from a device plugin',
  'device.plugin.command.safe': 'Ran a device plugin command',
  'device.plugin.command.dangerous': 'Ran a risky device plugin command',
  'device.command': 'Sent a command to a device',
  'automation.log': 'Automation wrote to the log',
  'automation.script': 'Automation ran a script',
  'automation.probe': 'Checked a service from a device',
  'automation.vip.claim': 'Automation claimed a virtual IP',
  'automation.vip.release': 'Automation released a virtual IP',
  'automation.runs.read': 'Viewed automation runs',
  'mcp.token.create': 'Created an MCP token',
  'mcp.token.revoke': 'Revoked an MCP token',
  'network.host.mark': 'Marked a network host',
  'network.host.adopt': 'Adopted a network host',
  'network.import': 'Imported network hosts',
  'runbook.check': 'Checked a service',
  'panel.save': 'Saved a panel',
  'panel.delete': 'Deleted a panel',
  'panel.link.create': 'Created a panel link',
  'panel.link.revoke': 'Revoked a panel link',
  'dashboard.read': 'A dashboard read the summary',
  'dashboard.token.create': 'Created a dashboard token',
  'dashboard.token.revoke': 'Revoked a dashboard token',
};

/** Whether an action has a label of its own, not one spelled out from its name. */
export function isNamedAction(action: string): boolean {
  return action in actionNames;
}

/** What the hub knows of its plugins, to name them in the log as their pages do. */
export interface PluginNames {
  /** What its ui calls a plugin: "Lamps" for go-wasm-lamp. */
  label: (plugin: string) => string | undefined;
  /** What its ui calls a command: "Turn on" for turn_on. */
  command: (plugin: string, command: string) => string | undefined;
  /** A device's name, by its id. */
  device: (plugin: string, id: string) => string | undefined;
}

/** Verbs a command's label starts with, as done: "Turn on" reads "Turned on". */
const done: Record<string, string> = {
  turn: 'Turned',
  start: 'Started',
  stop: 'Stopped',
  restart: 'Restarted',
  reboot: 'Rebooted',
  open: 'Opened',
  close: 'Closed',
  lock: 'Locked',
  unlock: 'Unlocked',
  enable: 'Enabled',
  disable: 'Disabled',
  toggle: 'Toggled',
  switch: 'Switched',
  set: 'Set',
  reset: 'Reset',
  run: 'Ran',
  refresh: 'Refreshed',
  sync: 'Synced',
  scan: 'Scanned',
  update: 'Updated',
  wake: 'Woke',
  pause: 'Paused',
  resume: 'Resumed',
};

/** An AI explanation's entry that only previewed what would be sent (its detail's preview). */
function isAIPreview(e: { action?: string; detail?: unknown }): boolean {
  return e.action === 'ai.explain' && detailOf(e).preview === true;
}

function detailOf(e: { detail?: unknown }): Record<string, unknown> {
  return e.detail && typeof e.detail === 'object' ? (e.detail as Record<string, unknown>) : {};
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '');

/**
 * A hub plugin's entry in the words of its pages: what was done and on what. A command reads as its
 * label, done ("Turned on", on "Desk (Lamps)"); a host call as the plugin and the host it reached.
 * Undefined for any other entry, or when the plugin is not known: the generic label stands.
 */
export function pluginEntryWords(
  e: { action: string; target: string; detail?: unknown },
  names: PluginNames,
): { what?: string; on?: string } | undefined {
  if (!e.action.startsWith('plugin.')) {
    return undefined;
  }
  const d = detailOf(e);
  const plugin = str(d.plugin) || e.target.split('/')[0] || '';
  const label = names.label(plugin);
  if (!plugin || !label) {
    return undefined;
  }
  if (e.action.startsWith('plugin.command.')) {
    const command = str(d.command) || e.target.slice(plugin.length + 1);
    const cmd = names.command(plugin, command);
    const device = str(d.device);
    const on = device ? `${names.device(plugin, device) ?? device} (${label})` : label;
    if (!cmd) {
      return { on };
    }
    if (e.action === 'plugin.command.read') {
      return { what: `Read ${cmd}`, on };
    }
    const [verb = '', ...rest] = cmd.split(' ');
    const past = done[verb.toLowerCase()];
    return { what: past ? [past, ...rest].join(' ') : `Ran ${cmd}`, on };
  }
  if (e.action === 'plugin.host.call') {
    const host = str(d.host);
    return { on: host ? `${label}: ${host}` : label };
  }
  return { on: label };
}

/**
 * Why an entry failed or was refused, as its row says it: a host the hub or a plugin could not
 * reach reads as a sentence ("Cannot reach 127.0.0.1:9: nothing answers there.") instead of the
 * chain of wrappers around it; the entry's detail keeps the raw result.
 */
export function resultText(e: { result: string; detail?: unknown }, names: Pick<PluginNames, 'label'>): string {
  const raw = e.result.startsWith('error:') ? e.result.slice('error:'.length).trim() : e.result;
  const plugin = str(detailOf(e).plugin) || /\(plugin ([\w.-]+)\)/.exec(raw)?.[1] || '';
  return errorSummary(raw, plugin ? (names.label(plugin) ?? plugin) : 'The hub');
}

/** Words of action names that read better spelled out. */
const words: Record<string, string> = {
  kube: 'Kubernetes',
  ca: 'CA',
  mcp: 'MCP',
  ai: 'AI',
  vip: 'virtual IP',
  esphome: 'ESPHome',
  openwrt: 'OpenWrt',
  opnsense: 'OPNsense',
  unifi: 'UniFi',
  ap: 'access point',
  dnsmasq: 'dnsmasq',
  net_edges: 'neighbors',
  docker: 'container',
};

/** An action's name in plain words: "network.topology" reads "Viewed the network map". */
export function actionLabel(action: string): string {
  const named = actionNames[action];
  if (named) {
    return named;
  }
  const text = action
    .split('.')
    .map((w) => words[w] ?? w.replaceAll('_', ' '))
    .join(' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** What a held action asks to do, for actions that are held for approval. */
const requestNames: Record<string, string> = {
  'automation.exec': 'Run a command',
  'automation.restart': 'Restart a service',
  'automation.notify': 'Send a notification',
  'automation.webhook': 'Call a webhook',
  'device.exec': 'Run a command',
  'device.restart': 'Restart a service',
  'device.shell': 'Open a terminal',
  'device.shell.record': 'Open a recorded terminal',
  'device.upgrade': 'Upgrade the agent',
  'device.revoke': 'Revoke a device',
  'device.remove': 'Remove a device',
  'device.capabilities.set': 'Change what the hub may do',
  'device.capabilities.raise': 'Allow the hub to do more',
  'device.docker.start': 'Start a container',
  'device.docker.stop': 'Stop a container',
  'device.docker.restart': 'Restart a container',
  'automation.run': 'Run an automation by hand',
  'runbook.start': 'Start a runbook',
  'config.import': 'Change the configuration',
  'hub.backup': 'Download a backup',
  'hub.restore': 'Restore a backup',
  'plugin.command.safe': 'Run a plugin command',
  'plugin.command.dangerous': 'Run a risky plugin command',
  'device.plugin.command.safe': 'Run a device plugin command',
  'device.plugin.command.dangerous': 'Run a risky device plugin command',
  'device.command': 'Send a command to a device',
  'automation.script': 'Run a script',
  'automation.vip.claim': 'Claim a virtual IP',
  'automation.vip.release': 'Release a virtual IP',
  'token.create': 'Create an enrollment token',
  'token.revoke': 'Revoke an enrollment token',
  'admin.set_password': 'Set the admin password',
  'cluster.token.create': 'Create a hub join token',
  'cluster.promote': 'Promote a hub',
  'cluster.demote': 'Demote a hub',
  'cluster.remove': 'Remove a hub',
  'cluster.ca.rotate': 'Start rotating the hub certificates',
  'cluster.ca.finish': 'Finish rotating the hub certificates',
  'cluster.ca.abort': 'Abort rotating the hub certificates',
  'notify.test': 'Send a test notification',
  'automation.apply': 'Save an automation',
  'mcp.token.create': 'Create an MCP token',
  'mcp.token.revoke': 'Revoke an MCP token',
  'network.host.mark': 'Mark a network host',
  'network.host.adopt': 'Adopt a network host',
  'runbook.retry': 'Retry a runbook step',
  'runbook.rollback': 'Roll back a runbook run',
  'runbook.pass_over': 'Pass over a runbook step',
  'runbook.skip': 'Skip a runbook step',
  'runbook.skip.dangerous': 'Skip a dangerous runbook step',
  'runbook.stop': 'Stop a runbook run',
  'telemetry.set': 'Change usage stats sharing',
  'panel.save': 'Save a panel',
  'panel.delete': 'Delete a panel',
  'panel.link.create': 'Create a panel link',
  'panel.link.revoke': 'Revoke a panel link',
  'dashboard.token.create': 'Create a dashboard token',
  'dashboard.token.revoke': 'Revoke a dashboard token',
  'plugin.binary.upload': 'Upload a device plugin',
  'plugin.binary.delete': 'Delete a device plugin',
  'plugin.registry.install': 'Install a plugin',
  'plugin.registry.update': 'Update a plugin',
  'plugin.registry.remove': 'Remove a plugin',
  'plugin.registry.settings': "Change a plugin's settings",
  'plugin.index.add': 'Add a plugin index',
  'plugin.index.remove': 'Remove a plugin index',
  'plugin.instance.create': 'Set up a plugin connection',
  'plugin.instance.update': 'Change a plugin connection',
  'plugin.instance.remove': 'Remove a plugin connection',
};

/** Whether an action has a request label of its own, not its audit label. */
export function hasRequestName(action: string): boolean {
  return action in requestNames;
}

/**
 * What an approval request asks to do, before it is done: "automation.exec" reads "Run a command".
 * An action not named here reads as its audit label.
 */
export function requestLabel(action: string): string {
  return requestNames[action] ?? actionLabel(action);
}

/**
 * Who acted, with where from when the web UI acted: "admin (web, 192.168.1.5)". The one vocabulary
 * for a request's asker or decider; actorLabel otherwise.
 */
export function actorText(kind: string, id: string, names?: ActorNames): string {
  return kind === 'web' && id ? webActorLabel(id) : actorLabel(kind, id, names);
}

/** What people call an automation or a runbook, by its id: its description. Undefined when it has none or is not known. */
export interface ActorNames {
  automation: (id: string) => string | undefined;
  runbook: (id: string) => string | undefined;
}

/** Names automations and runbooks by their description, from the lists the hub serves. */
export function actorNames(
  automations: readonly { id: string; description: string }[] | undefined,
  runbooks: readonly { id: string; description?: string }[] | undefined,
): ActorNames {
  const a = new Map((automations ?? []).filter((x) => x.id && x.description).map((x) => [x.id, x.description]));
  const r = new Map((runbooks ?? []).filter((x) => x.description).map((x) => [x.id, x.description ?? '']));
  return { automation: (id) => a.get(id), runbook: (id) => r.get(id) };
}

/**
 * An automation or a runbook as people know it: its name, with its id as secondary text
 * ("automation check-fail"), or "Automation check-fail" when it has no name. Undefined for any
 * other actor.
 */
export function actorParts(kind: string, id: string, names?: ActorNames): { name: string; id?: string } | undefined {
  if (kind !== 'automation') {
    return undefined;
  }
  const runbook = id.startsWith('runbook/') ? id.slice('runbook/'.length) : undefined;
  const what = runbook === undefined ? 'automation' : 'runbook';
  const bare = runbook ?? id;
  const name = runbook === undefined ? names?.automation(bare) : names?.runbook(bare);
  return name ? { name, id: `${what} ${bare}` } : { name: `${what === 'automation' ? 'Automation' : 'Runbook'} ${bare}` };
}

/** Runbook steps act as automations do; the row says which one acted. */
const runbookActions: Record<string, string> = {
  'automation.restart': 'Runbook restarted a service',
  'automation.exec': 'Runbook ran a command',
};

/**
 * What one entry did: actionLabel, except that a runbook's step reads as the runbook's, not as an
 * automation's ("Runbook restarted a service"). Given its outcome, an action policy denied or held
 * for approval reads as asked for, since it did not run (then): "Automation tried to run a command",
 * "Automation asked to run a command" while held;
 * and an AI explanation that was only previewed reads as such.
 */
export function entryActionLabel(action: string, actorKind: string, actorId: string, outcome?: { decision: string; detail?: unknown }): string {
  if (outcome && isAIPreview({ action, detail: outcome.detail })) {
    return 'Previewed what AI would be sent';
  }
  const runbook = actorKind === 'automation' && actorId.startsWith('runbook/');
  if ((outcome?.decision === 'deny' || outcome?.decision === 'confirm') && hasRequestName(action)) {
    const asked = requestLabel(action);
    const what = asked.charAt(0).toLowerCase() + asked.slice(1);
    // Held, it waits for a person: it asked; denied (or withdrawn), it tried.
    const verb = outcome.decision === 'confirm' ? 'asked to' : 'tried to';
    return actorKind === 'automation' ? `${runbook ? 'Runbook' : 'Automation'} ${verb} ${what}` : `${verb === 'asked to' ? 'Asked' : 'Tried'} to ${what}`;
  }
  return (runbook ? runbookActions[action] : undefined) ?? actionLabel(action);
}

/**
 * Who acted, in plain words: "admin/env:HEARTH_ADMIN_PASSWORD" reads "admin (password from environment)".
 * The web UI has one user, admin, signed in: "web/192.168.1.5" reads "admin", and so does the CLI on
 * the hub, "admin/vlad" (actorSource has the address, or the CLI).
 */
export function actorLabel(kind: string, id: string, names?: ActorNames): string {
  switch (kind) {
    case 'admin':
      if (id === 'env:HEARTH_ADMIN_PASSWORD') {
        return 'admin (password from environment)';
      }
      if (id === 'operator') {
        return 'admin (configuration files)';
      }
      return 'admin';
    case 'web':
      return 'admin';
    case 'automation': {
      const p = actorParts(kind, id, names);
      return p?.id ? `${p.name} (${p.id})` : (p?.name ?? id);
    }
    case 'hub':
      // The hub running its plugins: starting them, and making their HTTP requests for them.
      if (id === 'hub/plugins') {
        return 'Hearth (plugin runtime)';
      }
      return id ? `Hub ${id}` : 'Hub';
    case 'token':
      return 'A device enrolling';
    case 'join_token':
      return 'A hub joining';
    case 'approval_link':
      return id ? `Approval link from ${id}` : 'Approval link';
    case 'mcp':
      return `AI assistant ${id}`;
    case 'guest':
      return id.startsWith('panel/') ? `Guest of panel ${id.slice('panel/'.length)}` : 'Panel guest';
    case 'dashboard':
      return 'Dashboard';
  }
  return id ? `${kind}/${id}` : kind;
}

/** The kinds of actor the "Who" filter offers. */
export const actorKinds: { id: string; label: string }[] = [
  { id: 'web', label: 'Web UI' },
  { id: 'admin', label: 'Admin on the hub' },
  { id: 'automation', label: 'Automations and runbooks' },
  { id: 'mcp', label: 'AI assistants' },
  { id: 'hub', label: 'Hubs' },
  { id: 'token', label: 'Devices enrolling' },
  { id: 'join_token', label: 'Hubs joining' },
  { id: 'approval_link', label: 'Approval links' },
  { id: 'guest', label: 'Panel guests' },
  { id: 'dashboard', label: 'Dashboards' },
];

/** The hub's configuration documents, as the settings that hold them are called. */
const configDocs: Record<string, string> = {
  'policy/policy.yaml': 'Policy',
  'notify/notify.yaml': 'Notification channels',
  'ai/ai.yaml': 'AI settings',
};

/**
 * A target as people know it: a device's name for its id, a setting for its configuration file
 * ("AI settings" for ai/ai.yaml), an automation or a runbook for its file; else the target itself.
 */
export function targetLabel(target: string, names: Map<string, string>): string {
  const named = names.get(target) ?? configDocs[target];
  if (named) {
    return named;
  }
  const file = /^(automation|runbook)\/([^/]+?)(\.ya?ml)?$/.exec(target);
  if (file?.[1] && file[2]) {
    return `${file[1] === 'automation' ? 'Automation' : 'Runbook'} ${file[2]}`;
  }
  return target;
}

/**
 * What an entry acted on, as people know it: targetLabel, except that a decision on an approval
 * names what was held and where ("Run a command on lab-node-2"), not the approval's id.
 */
export function entryTargetLabel(e: { action: string; target: string; detail?: unknown }, names: Map<string, string>): string {
  if (e.action === 'approval.approve' || e.action === 'approval.deny') {
    const d = detailOf(e);
    const held = str(d.action);
    if (held) {
      const on = str(d.target);
      const label = on ? targetLabel(on, names) : '';
      // Its id beside a name, as the Approvals page shows a target.
      return `${requestLabel(held)}${on ? ` on ${label === on ? on : `${label} (${on})`}` : ''}`;
    }
  }
  return e.target ? targetLabel(e.target, names) : '';
}

/**
 * Where an actor acted from, for an entry's detail: "Web UI from 192.168.1.5", "CLI on the hub";
 * '' when its label says it all.
 */
export function actorSource(kind: string, id: string): string {
  if (kind === 'web') {
    return id ? `Web UI from ${id}` : 'Web UI';
  }
  if (kind === 'admin' && id !== 'env:HEARTH_ADMIN_PASSWORD' && id !== 'operator') {
    return 'CLI on the hub';
  }
  return '';
}

/**
 * Who acted, for a row of the log, in one shape: who, then how and from where in brackets
 * ("admin (web, 192.168.1.5)", "admin (CLI on the hub)"). A sign-in is asked before anyone is signed
 * in, so a sign-in reads as admin only if it succeeded: the web UI has one user, and only the admin
 * password lets one in. A wrong password, a refusal or one still running is no one signed in.
 */
export function entryActorLabel(
  kind: string,
  id: string,
  action: string,
  outcome?: { decision: string; result: string },
  names?: ActorNames,
): string {
  if (kind === 'web') {
    const who = action === 'admin.login' && !signedIn(outcome) ? 'Not signed in' : 'admin';
    return webActorLabel(id, who);
  }
  if (kind === 'admin' && actorSource(kind, id) !== '') {
    return 'admin (CLI on the hub)';
  }
  return actorLabel(kind, id, names);
}

/** Whether a sign-in's entry records it succeeded. */
const signedIn = (e: { decision: string; result: string } | undefined) => e?.decision === 'allow' && e.result === 'ok';

/**
 * Who acted on an entry, as its row and its detail both show it: the label (entryActorLabel), which
 * names where the web UI or the CLI acted from, and the raw actor beside it ("web/127.0.0.1"). The
 * address is never left out: on a failed sign-in or a refusal it is what matters.
 */
export function entryWho(
  e: { actor_kind: string; actor_id: string; action: string; decision: string; result: string },
  names?: ActorNames,
): { label: string; raw: string } {
  return {
    label: entryActorLabel(e.actor_kind, e.actor_id, e.action, e, names),
    raw: e.actor_id ? `${e.actor_kind}/${e.actor_id}` : e.actor_kind,
  };
}

/** Who started a runbook run, as the run names them ("web/127.0.0.1"), in plain words. */
export function startedByLabel(startedBy: string): string {
  const i = startedBy.indexOf('/');
  return i < 0 ? startedBy : actorLabel(startedBy.slice(0, i), startedBy.slice(i + 1));
}

/**
 * One line of a run's log as it reads: "admin answered: yes", "[check] succeeded". The hub names
 * who acted as the run names who started it ("web/127.0.0.1"), shown as people know them.
 */
export function runLogText(l: { step?: string; actor?: string; message: string }): string {
  const who = l.actor ? `${startedByLabel(l.actor)} ` : '';
  return `${l.step ? `[${l.step}] ` : ''}${who}${l.actor ? l.message : stepEndText(l.message)}`;
}

/** How the hub logs a step that did not succeed: "denied: <error>", "rollback failed: <error>". */
const stepEnd = /^(rollback )?(denied|failed|unknown): ([\s\S]+)$/;

/**
 * A step's end as the run's log says it, in words: a refusal by policy, an approval that did not go
 * through, an exit status (as refusalProblem says them) or a cluster that cannot record it ("Denied: Policy does not let this runbook…").
 * Any other line, or an error not known, reads as the hub wrote it: the step's own Details on the
 * run page keep the raw text.
 */
function stepEndText(message: string): string {
  const m = stepEnd.exec(message);
  const raw = m?.[3];
  const refusal = raw ? (refusalProblem(raw, 'runbook', startedByLabel) ?? (isClusterDown(raw) ? clusterDownProblem(raw) : undefined)) : undefined;
  if (!m || !refusal) {
    return message;
  }
  const status = m[2] === 'denied' ? 'denied' : m[2] === 'failed' ? 'failed' : 'outcome unknown';
  const head = m[1] ? `rollback ${status}` : status;
  return `${head.charAt(0).toUpperCase()}${head.slice(1)}: ${refusal.title}`;
}

/** The actions on a run of a runbook that name the run as their target. */
const runTargetActions = new Set([
  'runbook.answer',
  'runbook.retry',
  'runbook.rollback',
  'runbook.pass_over',
  'runbook.skip',
  'runbook.skip.dangerous',
  'runbook.stop',
]);

/**
 * The runbook run an entry acted on, if any: the target of an answer, retry, rollback or pass
 * over; the run a start began (its detail), unless the start was refused or failed, when no run
 * was made. Undefined otherwise.
 */
export function entryRun(e: {
  action: string;
  target: string;
  decision?: string;
  result?: string;
  detail?: unknown;
}): string | undefined {
  if (runTargetActions.has(e.action)) {
    return e.target || undefined;
  }
  const began = e.decision === 'allow' && !(e.result ?? '').startsWith('error:') && !(e.result ?? '').startsWith('dry-run');
  if (e.action === 'runbook.start' && began && e.detail && typeof e.detail === 'object') {
    const run = (e.detail as Record<string, unknown>).run;
    return typeof run === 'string' && run ? run : undefined;
  }
  return undefined;
}

/** A run as a short label: "Run bfn3ngov…". */
export function runLabel(id: string): string {
  return `Run ${id.length > 8 ? `${id.slice(0, 8)}…` : id}`;
}

export type OutcomeTone = 'ok' | 'warn' | 'danger' | 'neutral';

/** The status a tone is shown as: an icon and the outcome's word. */
export function outcomeStatus(tone: OutcomeTone): 'success' | 'warning' | 'error' | 'stopped' {
  return tone === 'ok' ? 'success' : tone === 'warn' ? 'warning' : tone === 'danger' ? 'error' : 'stopped';
}

/** What became of an entry's action, as one chip. */
export interface Outcome {
  label: string;
  tone: OutcomeTone;
  /** Why, in a sentence, for a tooltip. */
  title: string;
}

/**
 * One outcome for an entry, from its decision and result: Done, Failed, Denied, Withdrawn, Waiting for
 * approval (a hold still pending; pending holds the ids of the approvals that wait), Held for
 * approval (a hold since decided or expired: a later entry says how), Test, Preview (an AI
 * explanation only previewed, given the entry's action and detail) or No outcome recorded.
 */
export function outcomeOf(e: { decision: string; result: string; action?: string; detail?: unknown }, pending: ReadonlySet<string> = new Set()): Outcome {
  // A held request whose requester stopped waiting (a run cancelled, an automation deleted): no one refused it.
  if (e.decision === 'deny' && e.result.startsWith('approval withdrawn by the requester')) {
    return { label: 'Withdrawn', tone: 'neutral', title: 'The requester stopped waiting before anyone decided: nothing ran.' };
  }
  if (e.decision === 'deny') {
    return { label: 'Denied', tone: 'danger', title: 'Policy refused it: nothing ran.' };
  }
  if (e.decision === 'confirm') {
    const id = e.result.startsWith('pending approval ') ? e.result.slice('pending approval '.length).trim() : '';
    return pending.has(id)
      ? { label: 'Waiting for approval', tone: 'warn', title: 'Held until someone approves or denies it on the Approvals page.' }
      : { label: 'Held for approval', tone: 'neutral', title: 'It was held for approval; a later entry says how it was decided.' };
  }
  if (e.result.startsWith('error:')) {
    return { label: 'Failed', tone: 'danger', title: 'Policy allowed it, and it failed while it ran.' };
  }
  // Only what would be sent was shown: the model was not asked, so the outcome is not the explanation's.
  if (e.decision === 'allow' && e.result === 'ok' && isAIPreview(e)) {
    return { label: 'Preview', tone: 'neutral', title: 'Only what would be sent was shown: nothing went to the model.' };
  }
  if (e.result.startsWith('dry-run')) {
    return { label: 'Test', tone: 'neutral', title: 'Policy allowed it; it was only a test, nothing ran.' };
  }
  if (e.result === 'started') {
    return {
      label: 'No outcome recorded',
      tone: 'warn',
      title:
        'The action is still running, the hub stopped before it could report the result, or a cluster lost its leader while writing this entry and the action was refused. It may also have run with its result unrecorded.',
    };
  }
  return { label: 'Done', tone: 'ok', title: 'Policy allowed it, and it ran.' };
}

/** How policy decided an entry, for its detail. */
export function decisionText(decision: string): string {
  switch (decision) {
    case 'allow':
      return 'Allowed by policy';
    case 'confirm':
      return 'Held for approval by policy';
    case 'deny':
      return 'Denied by policy';
  }
  return decision;
}

/**
 * Whether a target is something typed or copied (an address, an id, a hash, a path or a file),
 * set in monospace, rather than a name (admin, offline-alert, pihole-pi), which is not.
 */
export function isIdLike(text: string): boolean {
  // IPv4 and IPv6 addresses and networks, lists of them, MAC addresses.
  if (/^[\d.:/,a-f]+$/i.test(text) && /\d/.test(text) && /[.:]/.test(text)) {
    return true;
  }
  // A path or a file.
  if (/\/|\.(ya?ml|json|sh)$/.test(text)) {
    return true;
  }
  // A generated id or hash: one long word of letters and digits.
  return /^[A-Za-z0-9_]{8,}$/.test(text) && /\d/.test(text) && /[A-Za-z]/.test(text);
}
