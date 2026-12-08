// The pure parts of the create flows (the Wizard primitive, the Connect wizard, the channel
// picker): which step is open, how a plugin's settings are grouped and which credential it needs,
// and what the picker does with a channel handed back. No React here: web/test/createflow.test.mjs.

import { knownChannel } from './automations/channelreturn.ts';

/**
 * The index of the open step among titles. It is found by its title, so a step that drops out of
 * the list (an install done already) or comes in before it never moves the user; a title that is
 * gone leaves them at the step nearest where it was, never back at the first.
 */
export function stepIndex(titles: readonly string[], title: string, lastIndex: number): number {
  const i = titles.indexOf(title);
  if (i >= 0) {
    return i;
  }
  return Math.max(0, Math.min(lastIndex, titles.length - 1));
}

/**
 * The first step that still says what it needs, or -1 when none does: the review's primary opens it
 * instead of submitting, as a step reached again from the list of steps may have been emptied.
 */
export function firstInvalid(reasons: readonly (string | undefined)[]): number {
  return reasons.findIndex((r) => r !== undefined && r !== '');
}

/** How a plugin's settings are laid out in the Connect wizard: what it reaches, how it signs in, the rest. */
export interface FieldGroups {
  connection: readonly string[];
  /** Sets of fields, one of which must be filled in whole: a token, or a certificate and its key. */
  authentication: readonly (readonly string[])[];
  /** Seldom needed: behind an expandable section. */
  additional: readonly string[];
}

/**
 * The plugins whose settings the wizard groups. The CA stays with the connection: a homelab cluster
 * signs its own, and an empty one trusts only the system's roots.
 */
export const fieldGroups: Record<string, FieldGroups> = {
  kubernetes: {
    connection: ['server', 'ca'],
    authentication: [['token'], ['client_cert', 'client_key']],
    additional: ['tls_server_name'],
  },
};

/** Which group a field of a grouped plugin goes in; connection for a field the table does not name. */
export function groupOf(groups: FieldGroups, name: string): 'connection' | 'authentication' | 'additional' {
  if (groups.authentication.some((set) => set.includes(name))) {
    return 'authentication';
  }
  return groups.additional.includes(name) ? 'additional' : 'connection';
}

/**
 * What is missing of a grouped plugin's credential, or undefined when one set is filled in whole.
 * filled says whether a field has a value; label names a field as the form does.
 */
export function credentialProblem(groups: FieldGroups, filled: (name: string) => boolean, label: (name: string) => string): string | undefined {
  const sets = groups.authentication;
  if (sets.length === 0 || sets.some((set) => set.every(filled))) {
    return undefined;
  }
  const partial = sets.find((set) => set.some(filled));
  if (partial) {
    const missing = partial.filter((n) => !filled(n)).map(label);
    return `Authentication: add the ${missing.join(' and ').toLowerCase()} too.`;
  }
  const options = sets.map((set) => set.map(label).join(' and ').toLowerCase());
  return `Authentication: set a ${options.join(', or a ')}.`;
}

/** What the channel picker does with the channel the notifier wizard handed back. */
export type ReturnStep = 'pick' | 'wait' | 'refetch' | 'drop';

/**
 * Hubs apply a new channel within seconds, so the first list fetched after it was saved may not have
 * it yet: while the list is fetching, wait; once it has the name, pick it; while it does not, fetch
 * it again, up to maxTries; then drop the name (the address is anyone's to write, so a name the hub
 * never lists is never picked).
 */
export function channelReturnStep(name: string, names: readonly string[], fetching: boolean, tries: number, maxTries = 5): ReturnStep {
  if (fetching) {
    return 'wait';
  }
  if (knownChannel(name, names) !== '') {
    return 'pick';
  }
  return tries < maxTries ? 'refetch' : 'drop';
}
