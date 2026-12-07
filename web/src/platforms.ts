// Platforms: the clusters and servers Hearth reads next to its own devices, on
// one page. Each is a hub plugin's (Kubernetes, Talos, Proxmox VE, ...): no
// platform is built in. Kept apart from the components so node --test can
// check it (web/test/platforms.test.mjs).

import type { Plugin } from './api/plugins.ts';
import type { PluginView } from './api/pluginviews.ts';
import { parseUI, pluginPageHash } from './pluginui.ts';

/** How a platform reads now, whatever its kind calls it. */
export type PlatformState = 'connecting' | 'connected' | 'unreachable';

export const stateLabel: Record<PlatformState, string> = {
  connecting: 'Connecting',
  connected: 'Connected',
  unreachable: 'Unreachable',
};

/** The Platforms page, under Integrations. */
export const platformsHash = '#/integrations';

function count(n: number, one: string, many = `${one}s`): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/** The line under the page's title. */
export function platformSummary(cards: { state: PlatformState }[]): string {
  if (cards.length === 0) {
    return 'None connected yet';
  }
  const down = cards.filter((c) => c.state === 'unreachable').length;
  return `${String(cards.length)} connected${down > 0 ? ` · ${String(down)} unreachable` : ''}`;
}

/** An integration a hub plugin provides, as its card on the Platforms page shows it. */
export interface PluginPlatformCard {
  name: string;
  /** What its ui calls it. */
  label: string;
  tier: string;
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

/** One row of the Platforms list: a connected instance of a plugin, or a plugin not set up yet. */
export interface PlatformRow {
  key: string;
  plugin: string;
  /** What its ui calls it. */
  label: string;
  tier: string;
  /** The instance's name; empty for a plugin that takes none, or one not set up. */
  instance: string;
  /** Connected, connecting, unreachable, or not set up (no instance yet). */
  status: PlatformState | 'unset';
  /** What it reaches or reports: its hosts, else its devices. */
  detail: string;
  /** Why it is unreachable. */
  error: string;
  /** Its page (an instance's page, or the plugin's). */
  hash: string;
  /** Where it is changed: the instance's settings tab. */
  settingsHash: string;
  /** The row is an instance that can be disconnected (removed) here. */
  removable: boolean;
}

/**
 * The Platforms list: one row per instance of each integration, so a plugin is Connected only when an
 * instance exists. A plugin that needs settings and has no instance is one row, Not set up.
 */
export function platformRows(views: PluginView[], runtime: Plugin[]): PlatformRow[] {
  const rows: PlatformRow[] = [];
  for (const card of pluginPlatformCards(views, runtime)) {
    const v = views.find((x) => x.name === card.name);
    const r = runtime.find((p) => p.name === card.name);
    const base = { plugin: card.name, label: card.label, tier: card.tier, error: card.error, removable: false };
    if (!card.setUp) {
      rows.push({ ...base, key: card.name, instance: '', status: 'unset', detail: 'Needs its settings', hash: card.settingsHash, settingsHash: card.settingsHash });
      continue;
    }
    const ids = [...new Set([...Object.keys(v?.instance_hosts ?? {}), ...(r?.instances ?? []).map((i) => i.id)])].sort();
    if (!v?.settings || ids.length === 0) {
      rows.push({ ...base, key: card.name, instance: '', status: card.state, detail: card.line, hash: card.hash, settingsHash: card.settingsHash });
      continue;
    }
    for (const id of ids) {
      const hosts = v.instance_hosts?.[id] ?? [];
      rows.push({
        ...base,
        key: `${card.name}/${id}`,
        instance: id,
        status: card.state,
        detail: hosts.length > 0 ? hosts.join(', ') : card.line,
        hash: pluginPageHash(card.name, id),
        settingsHash: pluginPageHash(card.name, id, 'settings'),
        removable: true,
      });
    }
  }
  return rows;
}

/** The words of a row's status. */
export function rowStatusLabel(status: PlatformRow['status']): string {
  return status === 'unset' ? 'Not set up' : stateLabel[status];
}
