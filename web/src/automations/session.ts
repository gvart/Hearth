// What the editor says and allows around a save. No React here: test/ runs
// this under Node.

import { parse } from 'yaml';

export interface SaveAnswer {
  file: string;
  /** The address of the hub that holds the file now. */
  hub: string;
  /** This hub is one of several. */
  cluster: boolean;
  /** This hub runs automations now. */
  leader: boolean;
  /** The automation is in the cluster's store, on every hub. */
  stored?: boolean;
  /** What to know about a save that worked. */
  warning?: string;
}

export interface ApprovalDetailParts {
  planText: string;
  /** An approval link does not carry the plan: it is shown to those signed in. */
  planWithheld?: boolean;
  rest: Record<string, unknown>;
}

/** Splits an approval's plan, which is read as text, from its other details. */
export function approvalDetail(detail: Record<string, unknown>): ApprovalDetailParts {
  const { plan_withheld: withheld, ...others } = detail;
  const note = withheld === true ? { planWithheld: true } : {};
  const { plan, ...rest } = others;
  return typeof plan === 'string' ? { planText: plan, ...note, rest } : { planText: '', ...note, rest: others };
}

/** What an approver reads a held action's plan as: the command it runs, the service it restarts, or its plan. */
export function planLabel(action: string): string {
  switch (action) {
    case 'automation.exec':
      return 'Command';
    case 'automation.restart':
      return 'Service';
  }
  return 'Plan';
}

/** The plan of a held restart reads "restart systemd:x"; the Service row shows only the service. */
export function planValue(action: string, plan: string): string {
  return action === 'automation.restart' ? plan.replace(/^restart /, '') : plan;
}

/** The words for the keys of a held action's detail; keys not listed read as written. */
const detailWords: Record<string, string> = {
  run: 'Run',
  step: 'Step',
  trigger: 'Trigger',
  phase: 'Phase',
  attempt: 'Attempt',
  started_by: 'Run started by',
  file: 'File',
  args: 'Arguments',
};

/** A held action's other details, as label and text pairs: never as JSON. */
export function detailPairs(rest: Record<string, unknown>): { label: string; value: string }[] {
  return Object.entries(rest)
    .filter(([, v]) => v !== undefined && v !== null && v !== '')
    .map(([k, v]) => ({ label: detailWords[k] ?? k.replace(/_/g, ' '), value: detailText(v) }));
}

function detailText(v: unknown): string {
  if (typeof v === 'string') {
    return v;
  }
  if (typeof v === 'number' || typeof v === 'boolean') {
    return String(v);
  }
  if (Array.isArray(v)) {
    return v.map(detailText).join(', ');
  }
  if (typeof v === 'object' && v !== null) {
    return Object.entries(v)
      .map(([k, x]) => `${k}: ${detailText(x)}`)
      .join(', ');
  }
  return '';
}

/**
 * The approvals still waiting for an answer, and those listed as pending whose time ran out: the
 * hub refuses to approve them, and its sweep closes them as expired a few minutes later.
 */
export function splitPending<T extends { status: string; expires_at: string }>(list: readonly T[], now: number): { waiting: T[]; lapsed: T[] } {
  const waiting: T[] = [];
  const lapsed: T[] = [];
  for (const a of list) {
    (a.status === 'pending' && Date.parse(a.expires_at) <= now ? lapsed : waiting).push(a);
  }
  return { waiting, lapsed };
}

/**
 * The id a new automation takes from its name, as the hub accepts ids: lowercase letters, digits,
 * - and _, at most 64, starting with a letter or digit. Empty when the name has none of them.
 */
export function idFromName(name: string): string {
  return name
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9_]+/g, '-')
    .replace(/^[-_]+/, '')
    .slice(0, 64)
    .replace(/-+$/, '');
}

/** Whether a save worked with nothing more to say than that: the hub runs it, every hub has it. */
export function savedQuietly({ cluster, stored, warning }: SaveAnswer): boolean {
  return !warning && (!cluster || stored === true);
}

/** A pending save is of the file as it was sent: nothing may change under it. */
export function mayEdit(savePending: boolean): boolean {
  return !savePending;
}

/** Says where the file is, and what still has to happen for it to run. */
export function savedNotice({ file, hub, cluster, leader, stored, warning }: SaveAnswer): string {
  const where = `Saved to ${file} on ${hub} only.`;
  const notice = !cluster
    ? `Saved to ${file}. The hub loads it within seconds.`
    : stored
      ? `Saved to ${file}. Every hub has it within seconds, and the cluster's leader runs it.`
      : leader
      ? `${where} This hub leads the cluster and runs it now. Copy the file to the other hubs, or it stops running when another hub takes over.`
      : `${where} This hub is a follower and only the leader runs automations: copy the file to the leader and the other hubs.`;
  return warning ? `${notice} ${warning}` : notice;
}

/** The actions of an automation file, for comparing two saves; the whole file when it does not parse. */
export function actionsKey(source: string): string {
  try {
    const doc: unknown = parse(source);
    const actions = doc && typeof doc === 'object' ? (doc as { actions?: unknown }).actions : undefined;
    return JSON.stringify(actions ?? null);
  } catch {
    return source;
  }
}

/** The actions each automation was last checked against policy with, in this tab. */
const checkedActions = new Map<string, string>();

/**
 * Whether a save of automation id with source should check its actions against policy: not
 * when they are what the last check in this tab saw, so saves spare the hub's dry-run budget.
 */
export function preflightDue(id: string, source: string): boolean {
  const key = actionsKey(source);
  if (checkedActions.get(id) === key) {
    return false;
  }
  checkedActions.set(id, key);
  return true;
}
