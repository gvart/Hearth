// What Settings → Plugins shows of a plugin index: which plugins match a search,
// what each may do once installed, and whether one is installed or has an update.
// Kept apart from the components so node --test can check it (web/test/pluginregistry.test.mjs).

import type { DropIn, InstalledPlugin, PluginIndex, RegistryEntry, RegistrySettings, Tier } from './api/pluginregistry.ts';

/** What the UI calls a plugin: its ui label (such as Pi-hole), its name when it has none. */
export function pluginLabel(p: { name: string; label?: string }): string {
  return p.label?.trim() || p.name;
}

/** Whether an entry's name, label, description or author holds the search text. */
export function matches(e: RegistryEntry, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (q === '') {
    return true;
  }
  return [e.name, e.label ?? '', e.description ?? '', e.author ?? ''].some((s) => s.toLowerCase().includes(q));
}

/** What an entry says it may reach: hosts it names, and the settings whose address it reaches. */
export type ReachEntry = Pick<RegistryEntry, 'runtime' | 'http_allow' | 'permissions' | 'settings_schema'>;

/**
 * The settings fields whose address the plugin reaches (its net:setting:<field> grants), by title:
 * "Relay URL" for a field relay titled so. The admin types the address in; the manifest cannot know it.
 */
export function settingReach(
  e: Pick<RegistryEntry, 'permissions' | 'settings_schema'>,
  over?: 'http' | 'tcp',
): string[] {
  const out: string[] = [];
  for (const a of e.permissions ?? []) {
    if (!a.startsWith('net:setting:')) {
      continue;
    }
    const field = a.slice('net:setting:'.length);
    const f = e.settings_schema?.properties[field];
    // A url field is an http(s) address; a host:port one is any connection the plugin opens to it.
    if (over && (f?.format === 'url') !== (over === 'http')) {
      continue;
    }
    const title = f?.title || field;
    if (!out.includes(title)) {
      out.push(title);
    }
  }
  return out;
}

/**
 * The settings fields that pin a certificate (its net:pin:<field> atoms), by title: the admin types
 * the fingerprint in, and the hub trusts that certificate for the address the plugin reaches.
 */
export function settingPins(e: Pick<RegistryEntry, 'permissions' | 'settings_schema'>): string[] {
  const out: string[] = [];
  for (const a of e.permissions ?? []) {
    if (!a.startsWith('net:pin:')) {
      continue;
    }
    const field = a.slice('net:pin:'.length);
    const title = e.settings_schema?.properties[field]?.title || field;
    if (!out.includes(title)) {
      out.push(title);
    }
  }
  return out;
}

/** "the address you set as Relay URL", or as A and B. */
function settingWords(titles: string[]): string {
  return `the address you set as ${titles.join(' and ')}`;
}

/** Whether an entry reaches anything outside its sandbox over the network. */
export function reachesNetwork(e: ReachEntry): boolean {
  return isExec(e) || e.http_allow.length > 0 || settingReach(e).length > 0;
}

/** A size atom's size in words: 256KiB is "256 KiB". */
function sizeWords(s: string): string {
  return s.replace(/(\d)([KM]iB|B)$/, '$1 $2');
}

/** Atoms whose words accessLines writes itself, grouped: network, memory, answers, inventory, commands (listed apart). */
const groupedAtoms = ['runtime:exec', 'net:', 'memory:', 'http_response:', 'inventory:write', 'command:'];

/**
 * One permission atom in words, as the install and update reviews say it: kv:256KiB is "Keep up to
 * 256 KiB of data on the hub, for each connection". An atom this UI has no words for is shown as it
 * is, so no grant is ever left out.
 */
export function grantLine(atom: string, e?: Pick<RegistryEntry, 'settings_schema'>): string {
  const after = (prefix: string) => atom.slice(prefix.length);
  const title = (field: string) => e?.settings_schema?.properties[field]?.title || field;
  if (atom === 'runtime:exec') {
    return 'Run as a program on this hub, as the hub’s user, with no sandbox';
  }
  if (atom.startsWith('net:setting:')) {
    const f = after('net:setting:');
    return e?.settings_schema?.properties[f]?.format === 'hostport'
      ? `Open TCP or TLS connections to ${settingWords([title(f)])}`
      : `Make HTTP requests to ${settingWords([title(f)])}`;
  }
  if (atom.startsWith('net:pin:')) {
    return `Trust the certificate whose SHA-256 you set as ${title(after('net:pin:'))}, instead of a CA`;
  }
  if (atom.startsWith('net:')) {
    return `Make HTTP requests to ${after('net:')}`;
  }
  if (atom.startsWith('memory:')) {
    return `Use up to ${sizeWords(after('memory:'))} of memory`;
  }
  if (atom.startsWith('http_response:')) {
    return `Read HTTP answers of up to ${sizeWords(after('http_response:'))}, instead of 1 MiB`;
  }
  if (atom.startsWith('kv:')) {
    return `Keep up to ${sizeWords(after('kv:'))} of data on the hub, for each connection`;
  }
  if (atom.startsWith('events:')) {
    return `Be told of hub events: ${after('events:')}`;
  }
  if (atom.startsWith('kind:')) {
    const k = after('kind:');
    return k === 'llm'
      ? 'Answer the AI features as a model (kind llm), with HTTP requests of up to 1 MiB'
      : `Be asked by the hub as ${/^[aeiou]/.test(k) ? 'an' : 'a'} ${k} plugin`;
  }
  const actors = /^command:(.+):actors:(.+)$/.exec(atom);
  if (actors) {
    return `Let ${(actors[2] ?? '').split(',').join(', ')} run its command ${actors[1] ?? ''}`;
  }
  const command = /^command:(.+):(read|safe|dangerous)$/.exec(atom);
  if (command) {
    return `Offer the command ${command[1] ?? ''}, decided by policy as ${command[2] ?? ''}`;
  }
  switch (atom) {
    case 'inventory:write':
      return 'Report devices and their entities to the hub';
    case 'metrics:write':
      return 'Push metric samples to the hub, charted on its devices’ pages';
    case 'devices:read':
      return 'Read your Hearth devices: names, kinds, addresses, facts and whether each is online';
    case 'notify:send':
      return 'Send notifications through your channels';
  }
  return atom;
}

/** The lines of the atoms accessLines does not group: metrics, devices, notify, events, kv, kinds, and any atom it has no words for. */
function otherGrantLines(e: RegistryEntry): string[] {
  const atoms = (e.permissions ?? []).filter((a) => !groupedAtoms.some((g) => a === g || (g.endsWith(':') && a.startsWith(g))));
  const lines: string[] = [];
  const events = atoms.filter((a) => a.startsWith('events:')).map((a) => a.slice('events:'.length));
  for (const a of atoms) {
    if (a.startsWith('events:')) {
      if (a === `events:${events[0] ?? ''}`) {
        lines.push(`Be told of hub events: ${events.join(', ')}`);
      }
      continue;
    }
    lines.push(grantLine(a, e));
  }
  return lines;
}

/** What installing an entry grants, line by line, as the install dialog lists it: every permission atom it has. */
export function accessLines(e: RegistryEntry, added: string[] = []): string[] {
  if (isExec(e)) {
    return [
      'Run as a program on this hub, as the hub’s user, with everything that user can reach',
      'Not limited to any host or file: a program cannot be fenced in like a WASM module',
      ...((e.permissions ?? []).includes('inventory:write') ? [grantLine('inventory:write')] : []),
      ...otherGrantLines(e),
    ];
  }
  const lines = e.http_allow.map((h) =>
    added.includes(h) ? `Make HTTP requests to ${h} (added by you: the index does not grant it)` : `Make HTTP requests to ${h}`,
  );
  const fields = settingReach(e, 'http');
  if (fields.length > 0) {
    lines.push(`Make HTTP requests to ${settingWords(fields)}, once you set it up`);
  }
  const raw = settingReach(e, 'tcp');
  if (raw.length > 0) {
    lines.push(`Open TCP or TLS connections to ${settingWords(raw)}, once you set it up`);
  }
  const pins = settingPins(e);
  if (pins.length > 0) {
    lines.push(
      `Trust the certificate whose SHA-256 you set as ${pins.join(' and ')} for that address, instead of a CA: the hub checks it, the plugin cannot`,
    );
  }
  if (lines.length === 0) {
    lines.push('Reach nothing outside its sandbox: no network, no files');
  }
  lines.push(`Use up to ${String(e.memory)} MiB of memory`);
  const answer = (e.permissions ?? []).find((a) => a.startsWith('http_response:'));
  if (answer) {
    lines.push(grantLine(answer));
  }
  if (e.capabilities.includes('discover') || (e.permissions ?? []).includes('inventory:write')) {
    lines.push('Report devices and their entities to the hub');
  }
  lines.push(...otherGrantLines(e));
  return lines;
}

/** A short summary of an entry's host access, for a table cell. */
export function accessSummary(e: ReachEntry): string {
  if (isExec(e)) {
    return 'A program: no sandbox';
  }
  const parts = [...e.http_allow];
  const fields = settingReach(e);
  if (fields.length > 0) {
    parts.push(`the address set as ${fields.join(' and ')}`);
  }
  return parts.length > 0 ? `Network: ${parts.join(', ')}` : 'No network';
}

/**
 * Where an installed plugin may connect, for its details: each host it names, and for a setting the
 * address an admin set there, once set (configured: the hosts its instances' settings grant).
 */
export function mayReach(e: ReachEntry, configured: string[] = []): string {
  if (isExec(e)) {
    return 'Anything the hub’s user can reach: a program is not sandboxed';
  }
  const parts = [...e.http_allow];
  const fields = settingReach(e);
  if (fields.length > 0) {
    const set = configured.filter((h) => !e.http_allow.includes(h));
    parts.push(`${settingWords(fields)}${set.length > 0 ? ` (now ${set.join(', ')})` : ', none set yet'}`);
  }
  const s = parts.join('; ');
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : 'Nothing outside its sandbox';
}

/** Compares two semantic versions, as the hub does: -1, 0 or 1. */
export function compareVersions(a: string, b: string): number {
  const split = (v: string) => {
    const [core = '', pre = ''] = v.replace(/^v/, '').split(/-(.*)/s);
    return { core: core.split('.'), pre: pre === '' ? [] : pre.split('.') };
  };
  const idents = (x: string[], y: string[]): number => {
    for (let i = 0; i < Math.min(x.length, y.length); i++) {
      const xs = x[i] ?? '';
      const ys = y[i] ?? '';
      const xn = /^\d+$/.test(xs);
      const yn = /^\d+$/.test(ys);
      if (xn && yn) {
        const d = Number(xs) - Number(ys);
        if (d !== 0) {
          return Math.sign(d);
        }
      } else if (xn !== yn) {
        return xn ? -1 : 1;
      } else if (xs !== ys) {
        return xs < ys ? -1 : 1;
      }
    }
    return Math.sign(x.length - y.length);
  };
  const x = split(a);
  const y = split(b);
  const c = idents(x.core, y.core);
  if (c !== 0) {
    return c;
  }
  if (x.pre.length === 0 || y.pre.length === 0) {
    return Math.sign(y.pre.length - x.pre.length);
  }
  return idents(x.pre, y.pre);
}

export type BrowseState = 'install' | 'installed' | 'update';

/** What Browse offers for an entry: install it, or it is installed, or an update of it. */
export function browseState(e: RegistryEntry, installed: InstalledPlugin[]): BrowseState {
  const i = installed.find((p) => p.name === e.name);
  if (!i) {
    return 'install';
  }
  return compareVersions(e.version, i.version) > 0 ? 'update' : 'installed';
}

/** The DNS name of a host an operator adds; no wildcard: a grant is matched exactly. */
const hostnameRE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*\.?$/;

/**
 * Checks a host the operator lets a plugin reach, as the hub does: host:port ([v6]:port), the host a
 * DNS name or an IP address, no wildcard. Returns it normalized (lower case), or why it is refused.
 */
export function checkHost(input: string): { host: string } | { error: string } {
  const s = input.trim().toLowerCase();
  const m = /^(?:\[([0-9a-f:.]+)\]|([^:[\]]+)):(\d{1,5})$/.exec(s);
  if (!m) {
    return {
      error: 'Want host:port, such as 192.168.1.50:80 or relay.lan:8080.',
    };
  }
  const v6 = m[1];
  const name = m[2] ?? '';
  const port = Number(m[3]);
  if (port < 1 || port > 65535) {
    return { error: 'The port must be 1 to 65535.' };
  }
  if (name.includes('*')) {
    return { error: 'No wildcards: each host is matched exactly.' };
  }
  if (v6 === undefined && (name.length > 253 || !hostnameRE.test(name))) {
    return { error: 'The host must be a DNS name or an IP address.' };
  }
  return { host: `${v6 !== undefined ? `[${v6}]` : name}:${String(port)}` };
}

/** A host as the hub matches it (lower case), so an index's Relay.lan:80 and a dropped relay.lan:80 are one. */
export function normalHost(h: string): string {
  const r = checkHost(h);
  return 'host' in r ? r.host : h;
}

/** One arg per line, as the settings form takes them; blank lines are dropped. */
export function argsFromText(text: string): string[] {
  return text.split('\n').filter((l) => l.trim() !== '');
}

/** The form's settings: index hosts unchecked are dropped, the hosts added added, args only when overridden. */
export function buildSettings(f: {
  dropped: string[];
  added: string[];
  overrideArgs: boolean;
  argsText: string;
}): RegistrySettings {
  const s: RegistrySettings = {};
  if (f.overrideArgs) {
    s.args = argsFromText(f.argsText);
  }
  if (f.added.length > 0) {
    s.add_hosts = [...f.added];
  }
  if (f.dropped.length > 0) {
    s.drop_hosts = [...f.dropped];
  }
  return s;
}

/** Whether two settings are the same, hosts in any order: a settings change to them changes nothing. */
export function sameSettings(a: RegistrySettings, b: RegistrySettings): boolean {
  const hosts = (h: string[] | undefined) => [...(h ?? [])].sort().join(',');
  const args = (s: RegistrySettings) => (s.args === undefined ? undefined : JSON.stringify(s.args));
  return (
    hosts(a.add_hosts) === hosts(b.add_hosts) && hosts(a.drop_hosts) === hosts(b.drop_hosts) && args(a) === args(b)
  );
}

export type ChangeKind = 'install' | 'update' | 'downgrade' | 'installed';

/** What picking version does to a plugin installed at installed, if any. */
export function changeKind(installed: string | undefined, version: string): ChangeKind {
  if (installed === undefined) {
    return 'install';
  }
  const c = compareVersions(version, installed);
  return c > 0 ? 'update' : c < 0 ? 'downgrade' : 'installed';
}

/** Whether an entry is a native program: only a drop-in can be one, and nothing fences it in. */
export function isExec(e: Pick<RegistryEntry, 'runtime'>): boolean {
  return e.runtime !== 'wasm';
}

export interface TierInfo {
  label: string;
  tone: 'info' | 'neutral' | 'danger';
  /** One line for the hover: who vouches for it. */
  about: string;
}

const tiers: Record<Tier, TierInfo> = {
  official: {
    label: 'Official',
    tone: 'info',
    about: 'Built and signed by the Hearth project, and reviewed by its maintainers.',
  },
  community: {
    label: 'Community',
    tone: 'neutral',
    about: 'Listed in the community index after automated checks only. Written by others, not reviewed by the Hearth project.',
  },
  custom: {
    label: 'Custom',
    tone: 'danger',
    about: 'Not reviewed by anyone. Run it only if you trust its author.',
  },
};

/** What a tier is called and what it means; an unknown one is treated as custom, the least trusted. */
export function tierInfo(tier: string | undefined): TierInfo {
  return tiers[tier === 'official' || tier === 'community' ? tier : 'custom'];
}

export interface Risk {
  level: 'low' | 'medium' | 'high';
  label: string;
  /** Plain words: what it can do. */
  words: string;
}

const riskLabels: Record<Risk['level'], string> = { low: 'Low access', medium: 'Medium access', high: 'High access' };

/**
 * How much a plugin can do: the level is the hub's rating of what its entry grants (computed here
 * only for an entry without one), the words what it reaches. A WASM module is sandboxed; a program
 * never is: the words never say both.
 */
export function riskOf(e: ReachEntry & Pick<RegistryEntry, 'risk'>): Risk {
  if (isExec(e)) {
    return {
      level: 'high',
      label: riskLabels.high,
      words: 'Not sandboxed: a program on the hub host, as the hub’s user. Nothing limits what it can read, change or reach.',
    };
  }
  const n = e.http_allow.length;
  const fields = settingReach(e, 'http');
  const raw = settingReach(e, 'tcp');
  const level = e.risk?.level ?? (n > 0 ? 'medium' : 'low');
  // One fixed host is named, so that the words say where it goes (api.telegram.org:443).
  const hosts = n === 1 ? (e.http_allow[0] ?? '') : n > 1 ? `${String(n)} hosts it names` : '';
  const http = [hosts, fields.length > 0 ? settingWords(fields) : ''].filter(Boolean).join(' and ');
  const reach = [http ? `${http} over HTTP` : '', raw.length > 0 ? `${settingWords(raw)} over TCP or TLS` : '']
    .filter(Boolean)
    .join(' and ');
  return {
    level,
    label: riskLabels[level],
    words: reach ? `Sandboxed. May reach ${reach}; no files.`: 'Sandboxed. No network, no files: it can only answer the hub.',
  };
}

/** The tone of a risk level's pill. */
export const riskTone = { low: 'pill-ok', medium: 'pill-warn', high: 'pill-bad' } as const;

/**
 * What a plugin's access rating is, for a hover: its ceiling, not an action's class. Each command
 * still has its own class (View only, Safe or Risky), and policy decides it.
 */
export function accessHint(label: string): string {
  return `${label}: the most this plugin can reach or do, as the hub rates it. Not an action's class: each of its commands is still View only, Safe or Risky, and policy decides it.`;
}

/** The hub's reasons for its rating, for a hover, with the action classes named as the UI names them. */
export function riskReasons(e: Pick<RegistryEntry, 'risk'>): string | undefined {
  const reasons = (e.risk?.reasons ?? []).map((r) => r.replace(/^dangerous commands:/, 'Risky commands:').replace(/^safe commands:/, 'Safe commands:'));
  return reasons.length > 0 ? `Why: ${reasons.join('; ')}` : undefined;
}

/** A command as people read it: "turn_on" is "Turn on". */
export function commandTitle(name: string): string {
  const s = name.replace(/[_.-]+/g, ' ').trim();
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** What an installed plugin or a drop-in is installed from, in a few words. */
export function sourceLabel(p: Pick<InstalledPlugin, 'kind' | 'repo' | 'tag' | 'index'> & { source?: string }, short = false): string {
  switch (p.kind) {
    case 'repo':
      return `${p.repo ?? p.source ?? ''}${p.tag ? `@${p.tag}` : ''}`;
    case 'dropin':
      return short ? `Drop-in ${(p.source ?? '').split('/').pop() ?? ''}` : `Drop-in ${p.source ?? ''}`;
    default:
      return short ? indexLabel(p.index ?? p.source ?? '') : (p.index ?? p.source ?? '');
  }
}

/** The hub's command timeout, for a command that declares none. */
const defaultCommandSeconds = 30;

/** A Go duration (11m, 90s, 1m30s) in seconds; undefined when it is not one. */
export function durationSeconds(d: string): number | undefined {
  const units: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 0.001 };
  let total = 0;
  let rest = d;
  if (rest === '') {
    return undefined;
  }
  while (rest !== '') {
    const m = /^(\d+(?:\.\d+)?)(ms|h|m|s)/.exec(rest);
    if (!m) {
      return undefined;
    }
    total += Number(m[1]) * (units[m[2] ?? 's'] ?? 1);
    rest = rest.slice(m[0].length);
  }
  return total;
}

/** A command's timeout in words: 11m is "11 min", 90s "90 s"; anything else as written. */
export function durationWords(d: string): string {
  const m = /^(\d+)(s|m|h)$/.exec(d);
  if (!m) {
    return d;
  }
  const unit = m[2] === 's' ? 's' : m[2] === 'm' ? 'min' : 'h';
  return `${m[1] ?? ''} ${unit}`;
}

/** A command an update lets run longer before the hub gives up on it. */
export interface LongerTimeout {
  command: string;
  /** As the manifests declare them; empty is the hub's 30 s. */
  from: string;
  to: string;
}

/** What a newer version asks for that the installed one did not: the "permissions changed" a person must see. */
export interface PermissionDiff {
  addedHosts: string[];
  removedHosts: string[];
  addedCapabilities: string[];
  addedCommands: string[];
  longerTimeouts: LongerTimeout[];
  memoryFrom?: number;
  memoryTo?: number;
  /**
   * The other grants the update adds, in words: of the atoms the hub says grew (its review's
   * permissions_added), those the fields above do not say already, such as metrics:write, a larger
   * kv, or a command whose class went up.
   */
  addedGrants: string[];
}

/** Whether a grown atom is one a field of the diff says already. */
function saidBy(d: PermissionDiff, atom: string): boolean {
  if (atom.startsWith('net:') && !atom.startsWith('net:setting:') && !atom.startsWith('net:pin:')) {
    return true; // a static host: addedHosts
  }
  if (atom.startsWith('memory:')) {
    return true;
  }
  if (atom === 'inventory:write' && (d.addedCapabilities.includes('discover') || d.addedCapabilities.includes('state'))) {
    return true;
  }
  const command = /^command:(.+):(read|safe|dangerous)$/.exec(atom);
  return command !== null && d.addedCommands.includes(command[1] ?? '');
}

/**
 * What a newer version asks for that the installed one did not. grown are the atoms the hub's review
 * says grew (permissions_added): every grant is said, whatever the fields compared here.
 */
export function permissionDiff(
  from: Pick<RegistryEntry, 'http_allow' | 'capabilities' | 'commands' | 'memory'>,
  to: Pick<RegistryEntry, 'http_allow' | 'capabilities' | 'commands' | 'memory' | 'settings_schema'>,
  grown: string[] = [],
): PermissionDiff {
  const norm = (h: string) => normalHost(h);
  const had = new Set(from.http_allow.map(norm));
  const has = new Set(to.http_allow.map(norm));
  const d: PermissionDiff = {
    addedHosts: to.http_allow.filter((h) => !had.has(norm(h))),
    removedHosts: from.http_allow.filter((h) => !has.has(norm(h))),
    addedCapabilities: to.capabilities.filter((c) => !from.capabilities.includes(c)),
    addedCommands: to.commands.map((c) => c.name).filter((n) => !from.commands.some((c) => c.name === n)),
    longerTimeouts: [],
    addedGrants: [],
  };
  d.addedGrants = grown.filter((a) => !saidBy(d, a)).map((a) => grantLine(a, to));
  const seconds = (t?: string) => (t ? (durationSeconds(t) ?? defaultCommandSeconds) : defaultCommandSeconds);
  for (const c of to.commands) {
    const was = from.commands.find((o) => o.name === c.name);
    if (was && seconds(c.timeout) > seconds(was.timeout)) {
      d.longerTimeouts.push({ command: c.name, from: was.timeout ?? '', to: c.timeout ?? '' });
    }
  }
  if (to.memory > from.memory) {
    d.memoryFrom = from.memory;
    d.memoryTo = to.memory;
  }
  return d;
}

/**
 * Whether the update asks for more than the installed version had: more hosts, capabilities, commands,
 * memory or other grants, or a command the hub waits for longer.
 */
export function permissionsGrew(d: PermissionDiff): boolean {
  return (
    d.addedHosts.length + d.addedCapabilities.length + d.addedCommands.length + d.longerTimeouts.length + d.addedGrants.length > 0 ||
    d.memoryTo !== undefined
  );
}

/** The diff as lines for the review: what is new, in words. */
export function diffLines(d: PermissionDiff): string[] {
  const lines = [
    ...d.addedHosts.map((h) => `New: may make HTTP requests to ${h}`),
    ...d.addedCapabilities.map((c) => `New capability: ${c}`),
    ...d.addedCommands.map((c) => `New command: ${c}`),
    ...d.addedGrants.map((g) => `New: ${g.charAt(0).toLowerCase()}${g.slice(1)}`),
    ...d.longerTimeouts.map(
      (t) =>
        `Longer timeout: ${t.command} may run up to ${durationWords(t.to)}, was ${t.from ? durationWords(t.from) : '30 s'}`,
    ),
  ];
  if (d.memoryTo !== undefined) {
    lines.push(`More memory: up to ${String(d.memoryTo)} MiB, was ${String(d.memoryFrom ?? 0)} MiB`);
  }
  return lines;
}

export type IndexState = 'ok' | 'expired' | 'unreadable' | 'unpublished';

/** Whether an index can be installed from: expired ones are read for revocations only. */
export function indexState(ix: Pick<PluginIndex, 'warning' | 'error' | 'unpublished'>): IndexState {
  return ix.unpublished ? 'unpublished' : ix.error ? 'unreadable' : ix.warning ? 'expired' : 'ok';
}

/** Whether nothing new installs from the index an entry came from. */
export function entryInstallable(e: Pick<RegistryEntry, 'index'>, indexes: PluginIndex[]): boolean {
  const ix = indexes.find((i) => i.name === e.index);
  return ix === undefined || indexState(ix) === 'ok';
}

/** The plugins installed from an index: what keeps it from being removed. */
export function installedFrom(ix: Pick<PluginIndex, 'name'>, installed: InstalledPlugin[]): InstalledPlugin[] {
  return installed.filter((p) => p.kind === 'index' && p.source === ix.name);
}

export type DropInState = 'new' | 'changed' | 'enabled' | 'refused' | 'taken';

/** What the hub does with a drop-in: the states `hearth plugin reload` prints. */
export function dropInState(d: DropIn, installed: InstalledPlugin[]): { state: DropInState; reason?: string } {
  if (d.error) {
    return { state: 'refused', reason: d.error };
  }
  const other = installed.find((p) => p.name === d.name && p.kind !== 'dropin');
  if (other) {
    return { state: 'taken', reason: `A plugin of that name is installed from ${other.source}. Remove it first.` };
  }
  return { state: d.enabled ? (d.changed ? 'changed' : 'enabled') : 'new' };
}

export type RepoParse = { repo: string } | { error: string };

const repoRE = /^github\.com\/([A-Za-z0-9](?:[A-Za-z0-9-]{0,38}))\/([A-Za-z0-9._-]+)$/;
const tagRE = /^[A-Za-z0-9][A-Za-z0-9._+-]*$/;

/** A GitHub repo URL and an optional tag as the hub names them: github.com/owner/repo[@tag]. */
export function parseRepo(url: string, tag: string): RepoParse {
  let s = url.trim().replace(/^https:\/\//, '').replace(/\/+$/, '');
  let t = tag.trim();
  const at = s.indexOf('@');
  if (at >= 0) {
    if (t === '') {
      t = s.slice(at + 1);
    }
    s = s.slice(0, at);
  }
  const m = repoRE.exec(s);
  const name = m?.[2] ?? '';
  if (!m || name === '.' || name === '..' || name.endsWith('.git')) {
    return { error: 'Want a GitHub repo, such as github.com/acme/hearth-lamp.' };
  }
  if (t !== '' && !tagRE.test(t)) {
    return { error: 'That is not a release tag, such as v1.2.0.' };
  }
  return { repo: t === '' ? s : `${s}@${t}` };
}

/** The keys of an add-index form: one per line, blanks dropped. */
export function keysFromText(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((k) => k.trim())
    .filter((k) => k !== '');
}

/** Checks an index location as the hub does: an https URL (no credentials, query or fragment) or an absolute path. */
export function checkIndexLocation(input: string): string | undefined {
  const s = input.trim();
  if (s === '') {
    return 'Give the index’s https URL or its absolute file path.';
  }
  if (s.startsWith('/') || /^[A-Za-z]:[\\/]/.test(s)) {
    return undefined;
  }
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return 'That is neither an https URL nor an absolute file path.';
  }
  if (u.protocol !== 'https:') {
    return 'Only https: plain http could let someone on the way hold back a revocation.';
  }
  if (u.username || u.password || u.search || u.hash) {
    return 'No credentials, query or fragment: the address is shown and audited.';
  }
  return undefined;
}

/** An index's name short enough for a line: official and community as they are, a URL as its host and file, a path as its last two parts. */
export function indexLabel(name: string): string {
  if (name === 'official' || name === 'community') {
    return name;
  }
  try {
    const u = new URL(name);
    const file = u.pathname.split('/').filter(Boolean).pop();
    return file ? `${u.host}/…/${file}` : u.host;
  } catch {
    const parts = name.split('/').filter(Boolean);
    return parts.length > 2 ? `…/${parts.slice(-2).join('/')}` : name;
  }
}
