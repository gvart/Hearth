// Platforms: the clusters and servers Hearth reads next to its own devices, on
// one page. Each is a hub plugin's (Kubernetes, Talos, Proxmox VE, ...): no
// platform is built in. Kept apart from the components so node --test can
// check it (web/test/platforms.test.mjs).

import type { InstanceHealth, Plugin } from './api/plugins.ts';
import type { PluginView } from './api/pluginviews.ts';
import { parseUI, plain, pluginPageHash } from './pluginui.ts';

/** How a plugin's process reads now, whatever its kind calls it. */
export type PlatformState = 'connecting' | 'connected' | 'unreachable';

/** The Platforms page, under Integrations. */
export const platformsHash = '#/integrations';

/** The default instance: a protocol 2 plugin with no settings runs as it (internal/plugins). */
const defaultInstance = 'default';

function count(n: number, one: string, many = `${one}s`): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/** The line under the page's title, from the rows of the list. */
export function platformSummary(rows: { status: RowStatus }[]): string {
  if (rows.length === 0) {
    return 'None connected yet';
  }
  const ok = rows.filter((r) => r.status === 'connected').length;
  const bad = rows.filter((r) => r.status === 'error' || r.status === 'unreachable').length;
  const unset = rows.filter((r) => r.status === 'unset').length;
  return [`${String(ok)} connected`, bad > 0 ? `${String(bad)} with ${bad === 1 ? 'an error' : 'errors'}` : '', unset > 0 ? `${String(unset)} not set up` : '']
    .filter(Boolean)
    .join(' · ');
}

/** An integration a hub plugin provides, as its card on the Platforms page shows it. */
export interface PluginPlatformCard {
  name: string;
  /** What its ui calls it. */
  label: string;
  tier: string;
  /** Its process: running, starting, or not running. Not whether it reaches anything: see rowStatus. */
  state: PlatformState;
  /** Set up: it has an instance, or needs none. */
  setUp: boolean;
  line: string;
  error: string;
  hash: string;
  /** Its settings tab, where it is set up. */
  settingsHash: string;
}

/**
 * The integrations hub plugins provide: each installed plugin of kind integration, or with pages of
 * its own. One that needs settings and has none says so.
 */
export function pluginPlatformCards(views: PluginView[], runtime: Plugin[]): PluginPlatformCard[] {
  return views
    .map((v) => ({ v, ui: parseUI(v.ui, v.name, v.commands) }))
    .filter(({ v, ui }) => v.kinds.includes('integration') || ui.pages.length > 0)
    .map(({ v, ui }): PluginPlatformCard => {
      const r = runtime.find((p) => p.name === v.name);
      const setUp = !v.settings || v.configured > 0;
      const state: PlatformState = v.revoked !== undefined || !r || (r.state === 'stopped' && r.error) ? 'unreachable' : r.state === 'running' ? 'connected' : 'connecting';
      const devices = r?.devices.length ?? 0;
      return {
        name: v.name,
        label: ui.nav.label,
        tier: v.tier,
        state,
        setUp,
        line: !setUp ? 'Not set up yet' : count(devices, 'device'),
        error: v.revoked ?? r?.error ?? (r ? '' : 'not running on this hub'),
        hash: pluginPageHash(v.name),
        settingsHash: pluginPageHash(v.name, undefined, 'settings'),
      };
    })
    .sort((a, b) => a.label.localeCompare(b.label));
}

/**
 * How a connection reads: connected only once its plugin answered a read of it; error when that
 * read failed; unchecked while none was answered yet; starting or not running from the plugin's
 * process; unset when it has no settings yet; running when its plugin runs and declares no read,
 * so nothing ever checks it.
 */
export type RowStatus = 'connected' | 'error' | 'unchecked' | 'connecting' | 'unreachable' | 'unset' | 'running';

/**
 * The words of a row's status: one vocabulary for the Platforms list, a plugin's page and the
 * Connect wizard (Not set up, Checking, Connected, Error). A plugin starting is Checking; one not
 * running is an Error, whose reason says it does not run. Not checked yet is a connection no read
 * was answered for and none is running now (policy holds reads, or its plugin has no status read).
 */
export const rowStatusLabels: Record<RowStatus, string> = {
  connected: 'Connected',
  error: 'Error',
  unchecked: 'Not checked yet',
  connecting: 'Checking',
  unreachable: 'Error',
  unset: 'Not set up',
  running: 'Running · no status check',
};

/** The words of a row's status. */
export function rowStatusLabel(status: RowStatus): string {
  return rowStatusLabels[status];
}

/**
 * The status of instance id (the default one when none) of a plugin, and why it is an error: its
 * process first (a plugin that does not run reaches nothing), then the last read of it the hub
 * kept. A plugin with no instances at all (protocol 1) has no health: it is Connected while it runs.
 */
export function instanceStatus(view: PluginView | undefined, runtime: Plugin | undefined, id?: string): { status: RowStatus; error: string; at?: string } {
  if (view?.revoked !== undefined) {
    return { status: 'unreachable', error: `Withdrawn by its publisher: ${view.revoked}` };
  }
  if (!runtime) {
    return { status: 'unreachable', error: 'It is not running on this hub.' };
  }
  if (runtime.state !== 'running') {
    return runtime.state === 'stopped' ? { status: 'unreachable', error: runtime.error || 'It is not running on this hub.' } : { status: 'connecting', error: '' };
  }
  if (!runtime.instances || runtime.instances.length === 0) {
    return { status: 'connected', error: '' };
  }
  const health: InstanceHealth | undefined = runtime.instances.find((i) => i.id === (id || defaultInstance))?.health;
  if (!health) {
    // The hub keeps a connection's health from a read of it: a plugin that declares no read (a
    // notifier such as ntfy) is never checked, so it is not "Not checked yet" but running unchecked.
    const reads = view?.commands.some((c) => c.class === 'read') ?? true;
    return { status: reads ? 'unchecked' : 'running', error: '' };
  }
  return health.status === 'ok'
    ? { status: 'connected', error: '', at: health.at }
    : { status: 'error', error: plain(health.error ?? '', 1000) || 'Its last read failed.', at: health.at };
}

/** One row of the Platforms list: a connected instance of a plugin, or a plugin not set up yet. */
export interface PlatformRow {
  key: string;
  plugin: string;
  /** What its ui calls it. */
  label: string;
  tier: string;
  /** The instance's name; empty for a plugin that takes none, or one not set up. */
  instance: string;
  status: RowStatus;
  /** What it reaches or reports: its hosts, else its devices. */
  detail: string;
  /** The hosts it reaches, when detail lists them (an address, shown in monospace). */
  hosts: string[];
  /** Why it is an error or not running: the raw text, for pluginProblem. */
  error: string;
  /** When the read its status is from was answered. */
  at?: string;
  /** Its page (an instance's page, or the plugin's). */
  hash: string;
  /** Where it is changed: the instance's settings tab. */
  settingsHash: string;
  /** The row is an instance that can be disconnected (removed) here. */
  removable: boolean;
}

/**
 * The Platforms list: one row per instance of each integration, so a plugin is Connected only when an
 * instance exists and its plugin answered a read of it. A plugin that needs settings and has no
 * instance is one row, Not set up.
 */
export function platformRows(views: PluginView[], runtime: Plugin[]): PlatformRow[] {
  const rows: PlatformRow[] = [];
  for (const card of pluginPlatformCards(views, runtime)) {
    const v = views.find((x) => x.name === card.name);
    const r = runtime.find((p) => p.name === card.name);
    const base = { plugin: card.name, label: card.label, tier: card.tier, removable: false };
    if (!card.setUp) {
      rows.push({ ...base, key: card.name, instance: '', status: 'unset', error: '', detail: 'Needs its settings', hosts: [], hash: card.settingsHash, settingsHash: card.settingsHash });
      continue;
    }
    const ids = [...new Set([...Object.keys(v?.instance_hosts ?? {}), ...(r?.instances ?? []).map((i) => i.id)])].sort();
    if (!v?.settings || ids.length === 0) {
      rows.push({ ...base, key: card.name, instance: '', ...instanceStatus(v, r), detail: card.line, hosts: [], hash: card.hash, settingsHash: card.settingsHash });
      continue;
    }
    for (const id of ids) {
      const hosts = v.instance_hosts?.[id] ?? [];
      rows.push({
        ...base,
        key: `${card.name}/${id}`,
        instance: id,
        ...instanceStatus(v, r, id),
        detail: hosts.length > 0 ? hosts.join(', ') : card.line,
        hosts,
        hash: pluginPageHash(card.name, id),
        settingsHash: pluginPageHash(card.name, id, 'settings'),
        removable: true,
      });
    }
  }
  return rows;
}

/**
 * The read that tells whether a plugin's connection answers: the command of the first stats view
 * its pages declare (a status view), else none. Platforms runs it once for a connection not checked
 * yet, as the plugin's own page would.
 */
export function statusCommand(view: PluginView): string | undefined {
  const ui = parseUI(view.ui, view.name, view.commands);
  for (const page of ui.pages) {
    for (const s of page.sections) {
      if (s.type === 'stats' && s.source.kind === 'command') {
        return s.source.command;
      }
    }
  }
  return undefined;
}
