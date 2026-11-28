// What Settings → Plugins shows of a plugin index: which plugins match a search,
// what each may do once installed, and whether one is installed or has an update.
// Kept apart from the components so node --test can check it (web/test/pluginregistry.test.mjs).

import type { InstalledPlugin, RegistryEntry, RegistrySettings } from './api/pluginregistry.ts';

/** Whether an entry's name, description or author holds the search text. */
export function matches(e: RegistryEntry, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (q === '') {
    return true;
  }
  return [e.name, e.description ?? '', e.author ?? ''].some((s) => s.toLowerCase().includes(q));
}

/** What installing an entry grants, line by line, as the install dialog lists it. */
export function accessLines(e: RegistryEntry, added: string[] = []): string[] {
  const lines =
    e.http_allow.length > 0
      ? e.http_allow.map((h) =>
          added.includes(h)
            ? `Make HTTP requests to ${h} (added by you: the index does not grant it)`
            : `Make HTTP requests to ${h}`,
        )
      : ['Reach nothing outside its sandbox: no network, no files'];
  lines.push(`Use up to ${String(e.memory)} MiB of memory`);
  if (e.capabilities.includes('discover')) {
    lines.push('Report devices and their entities to the hub');
  }
  return lines;
}

/** A short summary of an entry's host access, for a table cell. */
export function accessSummary(e: RegistryEntry): string {
  return e.http_allow.length > 0 ? `HTTP: ${e.http_allow.join(', ')}` : 'No network';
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
