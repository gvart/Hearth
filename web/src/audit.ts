// How the audit log reads: who did it, what they did and to what, in plain words. The raw actor,
// action and target stay in a tooltip, since the CLI and policy files use them. Kept apart from
// the components so node --test can check it (web/test/audit.test.mjs).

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
  'device.exec': 'Ran a program',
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
  'automation.exec': 'Automation ran a program',
  'notify.test': 'Sent a test notification',
  'runbook.start': 'Started a runbook',
  'runbook.answer': 'Answered a runbook question',
  'runbook.retry': 'Retried a runbook step',
  'runbook.rollback': 'Rolled back a runbook run',
  'runbook.pass_over': 'Passed over a runbook step',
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
};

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

/** Runbook steps act as automations do; the row says which one acted. */
const runbookActions: Record<string, string> = {
  'automation.restart': 'Runbook restarted a service',
  'automation.exec': 'Runbook ran a program',
};

/**
 * What one entry did: actionLabel, except that a runbook's step reads as the runbook's, not as an
 * automation's ("Runbook restarted a service").
 */
export function entryActionLabel(action: string, actorKind: string, actorId: string): string {
  const runbook = actorKind === 'automation' && actorId.startsWith('runbook/') ? runbookActions[action] : undefined;
  return runbook ?? actionLabel(action);
}

/**
 * Who acted, in plain words: "admin/env:HEARTH_ADMIN_PASSWORD" reads "admin (password from environment)".
 * The web UI has one user, admin, signed in: "web/192.168.1.5" reads "admin", and so does the CLI on
 * the hub, "admin/vlad" (actorSource has the address, or the CLI).
 */
export function actorLabel(kind: string, id: string): string {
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
    case 'automation':
      return id.startsWith('runbook/') ? `Runbook ${id.slice('runbook/'.length)}` : `Automation ${id}`;
    case 'hub':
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

/** A target as people know it: a device's name for its id, else the target itself. */
export function targetLabel(target: string, names: Map<string, string>): string {
  return names.get(target) ?? target;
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
 * Who acted, for a row of the log. A sign-in is asked before anyone is signed in, so a sign-in,
 * even with a wrong password, reads as where it came from, not as admin.
 */
export function entryActorLabel(kind: string, id: string, action: string): string {
  return kind === 'web' && action === 'admin.login' ? actorSource(kind, id) : actorLabel(kind, id);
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
  return `${l.step ? `[${l.step}] ` : ''}${who}${l.message}`;
}

/** The actions on a run of a runbook that name the run as their target. */
const runTargetActions = new Set(['runbook.answer', 'runbook.retry', 'runbook.rollback', 'runbook.pass_over']);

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

/** What became of an entry's action, as one chip. */
export interface Outcome {
  label: string;
  tone: OutcomeTone;
  /** Why, in a sentence, for a tooltip. */
  title: string;
}

/**
 * One outcome for an entry, from its decision and result: Done, Failed, Denied, Waiting for
 * approval (a hold still pending; pending holds the ids of the approvals that wait), Held for
 * approval (a hold since decided or expired: a later entry says how), Test or No outcome
 * recorded.
 */
export function outcomeOf(e: { decision: string; result: string }, pending: ReadonlySet<string> = new Set()): Outcome {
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
