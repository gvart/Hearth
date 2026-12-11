// Following an automation run to its end (followRun in components/AutomationRuns.tsx), apart from
// React so node --test can check it (web/test/flashscope.test.mjs).

import type { Approval } from '../api/client.ts';

/**
 * The automation run an approval holds mid-way (a step of it): its automation and run ids. A
 * runbook's step is asked as an automation too (actor runbook/<id>), but its runs are no
 * automation's: it is not followed.
 */
export function heldStep(a: Pick<Approval, 'actor_kind' | 'actor_id' | 'detail'>): { automation: string; run: string } | undefined {
  const run = a.detail.run;
  if (a.actor_kind !== 'automation' || !a.actor_id || a.actor_id.startsWith('runbook/') || typeof run !== 'string' || run === '') {
    return undefined;
  }
  return { automation: a.actor_id, run };
}

/** The runs followed past their time (until, in ms): they stop being followed, whether the reads work or not. */
export function pastDue<T extends { until: number }>(followed: Iterable<T>, now: number): T[] {
  return [...followed].filter((f) => now >= f.until);
}

/** The pages a run's messages are about: its automation, Automations, and the page it was asked on. */
export function runScope(id: string, asked?: string): string[] {
  return [`#/automations/edit/${encodeURIComponent(id)}`, '#/automations', ...(asked ? [asked] : [])];
}
