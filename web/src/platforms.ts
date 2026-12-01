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
