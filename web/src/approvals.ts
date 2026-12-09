// An approval as an approver reads it: its state, what it acts on and its facts, in words. Pure, so
// node tests cover it (test/runs-approvals.test.mjs).

import type { Approval, ApprovalStatus } from './api/client.ts';
import { actorText, requestLabel } from './audit.ts';

/**
 * An approval's state as the approver should read it. A pending request whose time ran out is
 * expired (the hub's sweep closes it a few minutes later). A request closed before its expiry with
 * "timeout" as the decider was withdrawn: hubs before the withdrawn status stored a requester that
 * stopped waiting that way, and only an expiry is ever closed on time.
 */
export function approvalState(a: Pick<Approval, 'status' | 'expires_at' | 'decided_at' | 'decided_by'>, now: number): ApprovalStatus {
  if (a.status === 'pending' && Date.parse(a.expires_at) <= now) {
    return 'expired';
  }
  if (a.status === 'expired' && a.decided_by === 'timeout' && a.decided_at && Date.parse(a.decided_at) < Date.parse(a.expires_at) - 1000) {
    return 'withdrawn';
  }
  return a.status;
}

/** What a request acts on, by name when the hub knows it: "old-laptop", not the device's id. */
export function approvalTarget(a: Pick<Approval, 'target' | 'target_name'>): string {
  return a.target_name || a.target;
}

/** The request in words, with what it acts on: "Revoke a device (old-laptop)". */
export function approvalTitle(a: Pick<Approval, 'action' | 'target' | 'target_name'>): string {
  const target = approvalTarget(a);
  return target ? `${requestLabel(a.action)} (${target})` : requestLabel(a.action);
}

/** Who closed a request, in words, by its state. */
export function closedByText(state: ApprovalStatus, decidedBy: string | undefined): string {
  switch (state) {
    case 'pending':
      return '—';
    case 'expired':
      return 'No one: it expired';
    case 'withdrawn':
      return 'The requester withdrew it';
  }
  if (!decidedBy) {
    return '—';
  }
  const cut = decidedBy.indexOf('/');
  return cut < 0 ? decidedBy : actorText(decidedBy.slice(0, cut), decidedBy.slice(cut + 1));
}

/** The words for a held request's detail keys; a key not listed reads as written, capitalised. */
const factWords: Record<string, string> = {
  documents: 'Documents',
  run: 'Run',
  step: 'Step',
  trigger: 'Trigger',
  phase: 'Phase',
  attempt: 'Attempt',
  started_by: 'Run started by',
  file: 'File',
  args: 'Arguments',
  command: 'Command',
  plugin: 'Plugin',
  instance: 'Instance',
  hosts: 'Hosts',
};

/**
 * A held request's other details as labelled facts, never policy keys or JSON: the run's phase only
 * when it rolls back, the first attempt not at all, and who started a run in words.
 */
export function approvalFacts(rest: Record<string, unknown>): { label: string; value: string }[] {
  const out: { label: string; value: string }[] = [];
  for (const [k, v] of Object.entries(rest)) {
    const label = factWords[k] ?? sentence(k.replace(/_/g, ' '));
    if (v === undefined || v === null || v === '') {
      continue;
    }
    if ((k === 'phase' && v === 'forward') || (k === 'attempt' && (v === 1 || v === '1'))) {
      continue;
    }
    let value = factText(v);
    if (k === 'phase' && v === 'rollback') {
      value = 'Rolling back';
    } else if (k === 'started_by' && typeof v === 'string') {
      const cut = v.indexOf('/');
      value = cut < 0 ? v : actorText(v.slice(0, cut), v.slice(cut + 1));
    }
    if (value) {
      out.push({ label, value });
    }
  }
  return out;
}

const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

function factText(v: unknown): string {
  if (typeof v === 'string') {
    return v;
  }
  if (typeof v === 'number' || typeof v === 'boolean') {
    return String(v);
  }
  if (Array.isArray(v)) {
    return v.map(factText).join(', ');
  }
  if (typeof v === 'object' && v !== null) {
    return Object.entries(v)
      .map(([k, x]) => `${k}: ${factText(x)}`)
      .join(', ');
  }
  return '';
}
