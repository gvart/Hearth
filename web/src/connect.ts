// The Connect platform wizard's model: what it offers (grouped as Infrastructure, Network,
// Notifications and AI), the notify mode other pages open it in (#/platforms/connect?category=notify),
// the page it returns to, and the checks of its last steps. Kept apart from the components so
// node --test can check it (web/test/connect.test.mjs).

import type { InstalledPlugin, RegistryEntry } from './api/pluginregistry.ts';
import type { PluginView } from './api/pluginviews.ts';
import { matches, pluginLabel } from './pluginregistry.ts';

export type ConnectCategory = 'infrastructure' | 'network' | 'notifications' | 'ai' | 'other';

export const categoryOrder: ConnectCategory[] = ['infrastructure', 'network', 'notifications', 'ai', 'other'];

export const categoryLabel: Record<ConnectCategory, string> = {
  infrastructure: 'Infrastructure',
  network: 'Network',
  notifications: 'Notifications',
  ai: 'AI',
  other: 'Other',
};

/** Where the official plugins sit. A plugin that is none of these (a community one) is Other. */
const categoryByName: Record<string, ConnectCategory> = {
  kubernetes: 'infrastructure',
  talos: 'infrastructure',
  proxmox: 'infrastructure',
  esphome: 'infrastructure',
  beszel: 'infrastructure',
  prometheus: 'infrastructure',
  pihole: 'network',
  openwrt: 'network',
  opnsense: 'network',
  unifi: 'network',
  netalertx: 'network',
  ntfy: 'notifications',
  telegram: 'notifications',
  anthropic: 'ai',
  openai: 'ai',
};

/** The notify flow offers these, and any installed plugin of kind notifier. */
const notifiers = ['ntfy', 'telegram'];

export function categoryOf(name: string, kinds: readonly string[] = []): ConnectCategory {
  const known = categoryByName[name];
  if (known) {
    return known;
  }
  if (kinds.includes('notifier')) {
    return 'notifications';
  }
  return kinds.includes('integration') ? 'infrastructure' : 'other';
}

/** One plugin the wizard's first step offers. */
export interface ConnectChoice {
  name: string;
  label: string;
  description: string;
  tier: string;
  category: ConnectCategory;
  /** The hub has it installed already: the wizard skips its install. */
  installed: boolean;
  /** What to install, when it is not: the catalog's entry. */
  entry?: RegistryEntry;
  /** Why it cannot be installed here. */
  unavailable?: string;
}

export interface ConnectOptions {
  /** notify: only the plugins that send notifications. */
  purpose?: 'notify';
}

/**
 * What the wizard offers: every plugin the catalog lists or the hub has installed, minus the
 * examples, sorted by name. Example plugins (they show how plugins work) are never offered. In
 * notify mode only the notifiers are.
 */
export function connectChoices(
  available: RegistryEntry[],
  installed: InstalledPlugin[],
  views: PluginView[],
  opts: ConnectOptions = {},
): ConnectChoice[] {
  const byName = new Map<string, ConnectChoice>();
  for (const e of available) {
    if (e.example) {
      continue;
    }
    byName.set(e.name, {
      name: e.name,
      label: pluginLabel(e),
      description: e.description ?? '',
      tier: e.tier,
      category: categoryOf(e.name),
      installed: installed.some((p) => p.name === e.name),
      entry: e,
      unavailable: e.unavailable,
    });
  }
  for (const p of installed) {
    const v = views.find((x) => x.name === p.name);
    const known = byName.get(p.name);
    byName.set(p.name, {
      name: p.name,
      label: pluginLabel({ name: p.name, label: p.label ?? known?.label }),
      description: p.description ?? known?.description ?? '',
      tier: p.tier,
      category: categoryOf(p.name, v?.kinds),
      installed: true,
      entry: known?.entry,
    });
  }
  const all = [...byName.values()];
  const kept = opts.purpose === 'notify' ? all.filter((c) => notifiers.includes(c.name) || c.category === 'notifications') : all;
  return kept.sort((a, b) => a.label.localeCompare(b.label));
}

/** Choices matching a search, by name, label, description or category. */
export function filterChoices(choices: ConnectChoice[], query: string): ConnectChoice[] {
  const q = query.trim().toLowerCase();
  if (q === '') {
    return choices;
  }
  return choices.filter(
    (c) => categoryLabel[c.category].toLowerCase().includes(q) || matches({ name: c.name, label: c.label, description: c.description } as RegistryEntry, q),
  );
}

/** The choices by category, in the order the wizard lists them; an empty category is left out. */
export function groupChoices(choices: ConnectChoice[]): { category: ConnectCategory; label: string; choices: ConnectChoice[] }[] {
  return categoryOrder
    .map((category) => ({ category, label: categoryLabel[category], choices: choices.filter((c) => c.category === category) }))
    .filter((g) => g.choices.length > 0);
}

/** The route of the wizard: the canonical hash, which #/platforms/connect also reaches. */
export const connectRoute = '#/integrations/connect';

export interface ConnectQuery {
  purpose?: 'notify';
  /** A hash to go back to when the wizard ends, when the link names one. */
  back?: string;
}

/** Whether a hash is a page of this app the wizard may return to: "#/..." (not "#//", no scheme), never the wizard itself. */
export function isAppHash(h: string | undefined): h is string {
  return h !== undefined && h.startsWith('#/') && !h.startsWith('#//') && !h.startsWith(connectRoute) && !h.startsWith('#/platforms/connect');
}

/** The wizard's options from the hash: ?category=notify, and ?return=<hash> (a hash of this app only). */
export function parseConnectHash(hash: string): ConnectQuery | undefined {
  const [path, query = ''] = hash.split('?', 2);
  if (path !== connectRoute && path !== '#/platforms/connect') {
    return undefined;
  }
  const p = new URLSearchParams(query);
  const back = p.get('return') ?? '';
  return {
    ...(p.get('category') === 'notify' ? { purpose: 'notify' as const } : {}),
    ...(isAppHash(back) ? { back } : {}),
  };
}

/** The link that opens the wizard. */
export function connectHash(opts: { purpose?: 'notify'; back?: string; plugin?: string } = {}): string {
  const p = new URLSearchParams();
  if (opts.purpose) {
    p.set('category', opts.purpose);
  }
  if (opts.back) {
    p.set('return', opts.back);
  }
  const q = p.toString();
  return `${connectRoute}${q ? `?${q}` : ''}`;
}

/**
 * Where the wizard goes back to: the link's return, else the page the user came from (the last
 * hash outside the wizard, kept by rememberHash), else Platforms.
 */
export function returnTarget(query: ConnectQuery | undefined, previous: string | undefined, fallback: string): string {
  if (isAppHash(query?.back)) {
    return query.back;
  }
  return isAppHash(previous) ? previous : fallback;
}

/** The return hash with the new channel's name added (channel=<name>), for the page it returns to to pick up. */
export function withChannel(hash: string, channel: string): string {
  const [path = '', query = ''] = hash.split('?', 2);
  const p = new URLSearchParams(query);
  p.set('channel', channel);
  return `${path}?${p.toString()}`;
}

/** The hash of a URL (#/devices), for hashchange's oldURL. */
export function hashOfURL(url: string): string {
  const at = url.indexOf('#');
  return at >= 0 ? url.slice(at) : '';
}

/** The channel name the wizard takes: the rule the hub keeps (lowercase letters, digits, - and _). */
export function channelNameError(name: string, taken: readonly string[]): string | undefined {
  if (name === '') {
    return 'Give the channel a name.';
  }
  if (name.length > 64 || !/^[a-z0-9_-]+$/.test(name)) {
    return 'Use lowercase letters, digits, - and _, up to 64.';
  }
  return taken.includes(name) ? `A channel named ${name} exists: pick another name.` : undefined;
}

/** A first channel name from what it sends through: ntfy-home for the instance home of ntfy. */
export function suggestChannelName(plugin: string, instance: string, taken: readonly string[]): string {
  const base = `${plugin}-${instance === 'default' || instance === '' ? 'alerts' : instance}`.toLowerCase().replace(/[^a-z0-9_-]/g, '-').slice(0, 60);
  let name = base;
  for (let n = 2; taken.includes(name); n++) {
    name = `${base}-${String(n)}`;
  }
  return name;
}

/** The name an instance of a plugin that takes one only gets: "default". */
export const onlyInstance = 'default';
