// Home after the first steps: a row of key figures (devices online, automations and runbooks
// failing, approvals waiting, platforms with errors), each a link to its list, and the latest runs.
// The figures count the same items Needs attention lists (home.ts), so the two never disagree.
// Kept apart from the components so node --test can check it (web/test/home.test.mjs).

import type { AutomationRun } from './api/admin.ts';
import type { Approval, Device, RunbookRun } from './api/client.ts';
import { actorNames } from './audit.ts';
import { deviceCounts } from './devices.ts';
import { erringPlatforms, type AttentionItem, type PlatformHealth } from './home.ts';
import { navPage } from './nav.ts';

export interface Kpi {
  id: 'devices' | 'runs' | 'approvals' | 'platforms';
  label: string;
  /** The figure; undefined while its source loads or could not be read: shown as "—", never as 0. */
  value?: number;
  /** A line under the figure ("1 offline"). */
  detail?: string;
  /** attention: the figure wants a look (offline devices, failures, waiting approvals, errors). */
  tone: 'calm' | 'attention';
  href: string;
}

export interface OverviewSources {
  devices?: Device[];
  approvals?: Approval[];
  runbookRuns?: RunbookRun[];
  automationRuns?: AutomationRun[];
  platforms?: PlatformHealth[];
  /** The devices plugins report, and adopted network hosts: Devices counts them too. */
  pluginDevices?: { as?: 'online' | 'offline' }[];
  adopted?: { online: boolean }[];
  /** What Needs attention lists (home.ts attentionItems): Failing counts its failed runs. */
  items?: AttentionItem[];
}

function count(n: number, one: string, many: string): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/**
 * The four key figures. Devices are counted as Devices counts them (devices.ts deviceCounts): a
 * revoked device is in neither count, and the offline figure is what its Offline filter lists. A source that is undefined (loading, failed, or not on this hub) has no figure.
 * Failing counts the automations and runbooks whose last run failed, the items Needs attention
 * lists for them; platforms with errors are those it lists too (erringPlatforms).
 */
export function overviewKpis(src: OverviewSources): Kpi[] {
  // Counted as Devices counts them: its header, and its list filtered to Offline.
  const devices = src.devices && deviceCounts(src.devices, src.pluginDevices ?? [], src.adopted ?? []);
  const online = devices?.online;
  const offline = devices?.offline ?? 0;

  const items = src.items ?? [];
  const known = src.runbookRuns !== undefined || src.automationRuns !== undefined;
  const failingAutomations = items.filter((i) => i.group === 'failed-automation').length;
  const failingRunbooks = items.filter((i) => i.group === 'failed-runbook').length;
  const failing = known ? failingAutomations + failingRunbooks : undefined;

  const waiting = src.approvals?.filter((a) => a.status === 'pending').length;
  const setUp = src.platforms?.filter((p) => p.setUp);
  const erring = src.platforms === undefined ? undefined : erringPlatforms(src.platforms).length;

  return [
    {
      id: 'devices',
      label: 'Devices online',
      value: online,
      detail: devices === undefined ? undefined : offline > 0 ? `${String(offline)} offline` : `of ${String(devices.total)}`,
      tone: offline > 0 ? 'attention' : 'calm',
      // Offline devices are what wants a look: the list opens filtered to them.
      href: offline > 0 ? `${navPage('devices').hash}?status=offline` : navPage('devices').hash,
    },
    {
      id: 'runs',
      label: 'Failing',
      value: failing,
      detail:
        failing === undefined
          ? undefined
          : failing === 0
            ? 'No automation or runbook'
            : [
                failingAutomations > 0 ? count(failingAutomations, 'automation', 'automations') : '',
                failingRunbooks > 0 ? count(failingRunbooks, 'runbook', 'runbooks') : '',
              ]
                .filter(Boolean)
                .join(' · '),
      tone: (failing ?? 0) > 0 ? 'attention' : 'calm',
      // Where the failures are: runbooks when only runbooks fail, else automations.
      href: navPage(failingRunbooks > 0 && failingAutomations === 0 ? 'runbooks' : 'automations').hash,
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

export interface RecentRun {
  key: string;
  kind: 'Automation' | 'Runbook';
  /** Its description, else its id. */
  name: string;
  /** Its id, when the name is its description. */
  id?: string;
  status: string;
  at: string;
  href: string;
}

/** The latest runs of automations and runbooks, newest first, named by their description where they have one. */
export function recentRuns(
  src: Pick<OverviewSources, 'runbookRuns' | 'automationRuns'> & {
    automations?: readonly { id: string; description: string }[];
    runbooks?: readonly { id: string; description?: string }[];
  },
  max = 5,
): RecentRun[] {
  const names = actorNames(src.automations, src.runbooks);
  const named = (name: string | undefined, id: string) => (name ? { name, id } : { name: id });
  const runs: RecentRun[] = [
    ...(src.runbookRuns ?? []).map(
      (r): RecentRun => ({
        key: `runbook/${r.id}`,
        kind: 'Runbook',
        ...named(names.runbook(r.runbook_id), r.runbook_id),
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
          ...named(names.automation(r.automation_id ?? ''), r.automation_id ?? ''),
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
  cards: readonly { name: string; label: string; setUp: boolean; state: string; error: string; hash: string }[],
  runtime: readonly { name: string; instances?: { health?: { status: string; error?: string } }[] }[],
): PlatformHealth[] {
  return cards.map((c) => {
    const failed = (runtime.find((p) => p.name === c.name)?.instances ?? []).find((i) => i.health?.status === 'error');
    const unreachable = c.state === 'unreachable';
    return {
      name: c.name,
      label: c.label,
      setUp: c.setUp,
      error: unreachable || failed !== undefined,
      raw: (unreachable ? c.error : failed?.health?.error) || undefined,
      href: c.hash,
    };
  });
}
