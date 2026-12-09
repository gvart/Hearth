// Home after the first steps: a row of key figures (devices online, runs failed in the last day,
// approvals waiting, platforms with errors), each a link to its list, and the latest runs. Kept apart
// from the components so node --test can check it (web/test/home.test.mjs).

import type { AutomationRun } from './api/admin.ts';
import type { Approval, Device, RunbookRun } from './api/client.ts';
import { navPage } from './nav.ts';

const hour = 60 * 60 * 1000;
/** How far back "failed runs" looks. */
export const failedWindow = 24 * hour;

// A run whose step did not answer (unknown) may have done its work: not counted as failed.
const failedRunbook = new Set(['failed', 'rollback_failed']);
const failedAutomation = new Set(['failed', 'denied']);

/** How many runs the lists Home reads hold at most (GET /runbook-runs, /automation-runs?limit=100). */
export const runbookRunsRead = 50;
export const automationRunsRead = 100;

export interface Kpi {
  id: 'devices' | 'runs' | 'approvals' | 'platforms';
  label: string;
  /** The figure; undefined while its source loads or could not be read: shown as "—", never as 0. */
  value?: number;
  /** The figure is a floor: the list it counts was cut, and older runs of the window were not read. */
  atLeast?: boolean;
  /** A line under the figure ("1 offline"). */
  detail?: string;
  /** attention: the figure wants a look (offline devices, failures, waiting approvals, errors). */
  tone: 'calm' | 'attention';
  href: string;
}

/** A platform as Home counts it: set up, and whether it reports an error. */
export interface PlatformHealth {
  setUp: boolean;
  error: boolean;
}

export interface OverviewSources {
  devices?: Device[];
  approvals?: Approval[];
  runbookRuns?: RunbookRun[];
  automationRuns?: AutomationRun[];
  platforms?: PlatformHealth[];
}

function within(iso: string | undefined, now: number): boolean {
  if (!iso) {
    return false;
  }
  const t = Date.parse(iso);
  return Number.isFinite(t) && now - t < failedWindow;
}

/**
 * The four key figures. A revoked device is in neither count: it can never come back, and Devices
 * lists it apart. A source that is undefined (loading, failed, or not on this hub) has no figure.
 */
export function overviewKpis(src: OverviewSources, now: number): Kpi[] {
  const devices = src.devices?.filter((d) => d.status !== 'revoked');
  const online = devices?.filter((d) => d.status === 'online').length;
  const offline = devices?.filter((d) => d.status === 'offline').length ?? 0;

  const failedRunbooks =
    src.runbookRuns === undefined ? undefined : src.runbookRuns.filter((r) => failedRunbook.has(r.status) && within(r.finished_at ?? r.updated_at, now)).length;
  const failedAutomations =
    src.automationRuns === undefined ? undefined : src.automationRuns.filter((r) => failedAutomation.has(r.status) && within(r.finished_at, now)).length;
  const failed = failedRunbooks === undefined && failedAutomations === undefined ? undefined : (failedRunbooks ?? 0) + (failedAutomations ?? 0);
  // A full list whose oldest run is still inside the window may have dropped some of it.
  const cut =
    capped(src.runbookRuns, runbookRunsRead, (r) => r.started_at, now) || capped(src.automationRuns, automationRunsRead, (r) => r.started_at, now);

  const waiting = src.approvals?.filter((a) => a.status === 'pending').length;
  const setUp = src.platforms?.filter((p) => p.setUp);
  const erring = setUp?.filter((p) => p.error).length;

  return [
    {
      id: 'devices',
      label: 'Devices online',
      value: online,
      detail: devices === undefined ? undefined : offline > 0 ? `${String(offline)} offline` : `of ${String(devices.length)}`,
      tone: offline > 0 ? 'attention' : 'calm',
      href: navPage('devices').hash,
    },
    {
      id: 'runs',
      label: 'Failed runs, last 24 h',
      value: failed,
      atLeast: cut || undefined,
      detail: failed === undefined ? undefined : cut ? `At least ${String(failed)}: older runs not read` : failed > 0 ? 'Automations and runbooks' : 'None failed',
      tone: (failed ?? 0) > 0 ? 'attention' : 'calm',
      // Where the failures are: runbooks when only runbooks failed, else automations.
      href: navPage(failedRunbooks && !failedAutomations ? 'runbooks' : 'automations').hash,
    },
    {
      id: 'approvals',
      label: 'Approvals waiting',
      value: waiting,
      detail: waiting === undefined ? undefined : waiting > 0 ? 'Waiting for you' : 'Nothing to decide',
      tone: (waiting ?? 0) > 0 ? 'attention' : 'calm',
      href: navPage('approvals').hash,
    },
    {
      id: 'platforms',
      label: 'Platforms with errors',
      value: erring,
      detail: setUp === undefined ? undefined : `of ${String(setUp.length)} connected`,
      tone: (erring ?? 0) > 0 ? 'attention' : 'calm',
      href: navPage('platforms').hash,
    },
  ];
}

function capped<T>(runs: readonly T[] | undefined, max: number, at: (r: T) => string, now: number): boolean {
  if (!runs || runs.length < max) {
    return false;
  }
  const oldest = Math.min(...runs.map((r) => Date.parse(at(r))).filter(Number.isFinite));
  return now - oldest < failedWindow;
}

export interface RecentRun {
  key: string;
  kind: 'Automation' | 'Runbook';
  name: string;
  status: string;
  at: string;
  href: string;
}

/** The latest runs of automations and runbooks, newest first. */
export function recentRuns(src: Pick<OverviewSources, 'runbookRuns' | 'automationRuns'>, max = 5): RecentRun[] {
  const runs: RecentRun[] = [
    ...(src.runbookRuns ?? []).map(
      (r): RecentRun => ({
        key: `runbook/${r.id}`,
        kind: 'Runbook',
        name: r.runbook_id,
        status: r.status,
        at: r.started_at,
        href: `#/runbooks/run/${encodeURIComponent(r.id)}`,
      }),
    ),
    ...(src.automationRuns ?? [])
      .filter((r) => r.automation_id)
      .map(
        (r): RecentRun => ({
          key: `automation/${r.id}`,
          kind: 'Automation',
          name: r.automation_id ?? '',
          status: r.status,
          at: r.started_at,
          href: `#/automations/edit/${encodeURIComponent(r.automation_id ?? '')}`,
        }),
      ),
  ];
  return runs.sort((a, b) => Date.parse(b.at) - Date.parse(a.at)).slice(0, max);
}

/**
 * The platforms as Home counts them: set up, and in error when the plugin cannot be reached, or a
 * read of one of its connections failed (a Pi-hole that does not answer, its plugin running).
 */
export function platformHealth(
  cards: readonly { name: string; setUp: boolean; state: string }[],
  runtime: readonly { name: string; instances?: { health?: { status: string } }[] }[],
): PlatformHealth[] {
  return cards.map((c) => ({
    setUp: c.setUp,
    error: c.state === 'unreachable' || (runtime.find((p) => p.name === c.name)?.instances ?? []).some((i) => i.health?.status === 'error'),
  }));
}
