// Add to <plugin>: which installed hub plugins a host network discovery found can be added to, and
// the instance form's prefill for it (docs/discovery.md, "Adding a host to a plugin"). A plugin can
// take a host when a settings field of format hostport or url grants its address
// (net:setting:<field>) and it runs many instances; it suggests itself for a host when its manifest's
// suggest block matches the host's mDNS services or vendor. Kept apart from the components so
// node --test can check it (web/test/hostplugins.test.mjs).

import type { NetworkHost } from './api/client.ts';
import type { SettingsSchema } from './pluginsettingsform.ts';
import { pluginPageHash } from './pluginui.ts';

/** What of an installed plugin (its view) the action reads. */
export interface HostPluginEntry {
  name: string;
  /** What the UI calls it, such as ESPHome. */
  label: string;
  instances?: string;
  revoked?: string;
  permissions?: string[];
  settings_schema?: SettingsSchema;
  suggest?: { mdns?: string[]; vendors?: string[] };
  /** The host:port each instance reaches, by instance. */
  instance_hosts?: Record<string, string[]>;
}

type Host = Pick<NetworkHost, 'ip' | 'hostname' | 'vendor' | 'services'>;

/**
 * The settings field a host's address goes into: of the fields a net:setting grant names that are
 * hostport or url strings and not secret, the first the schema requires, else the first by name.
 * Talos's endpoint, not its optional endpoint_2.
 */
export function hostField(e: Pick<HostPluginEntry, 'permissions' | 'settings_schema'>): string | undefined {
  const schema = e.settings_schema;
  if (!schema) {
    return undefined;
  }
  const granted = (e.permissions ?? [])
    .filter((a) => a.startsWith('net:setting:'))
    .map((a) => a.slice('net:setting:'.length))
    .filter((f) => {
      const p = schema.properties[f];
      return p !== undefined && p.type === 'string' && !p.secret && (p.format === 'hostport' || p.format === 'url');
    });
  const required = (schema.required ?? []).filter((f) => granted.includes(f));
  return required[0] ?? [...granted].sort()[0];
}

/** Whether a plugin can take a discovered host: a field takes its address, and it runs many instances. */
export function takesHost(e: HostPluginEntry): boolean {
  return !e.revoked && e.instances === 'many' && hostField(e) !== undefined;
}

/** Whether a plugin's manifest suggests it for a host: one of its mDNS services, or its vendor. */
export function suggests(e: Pick<HostPluginEntry, 'suggest'>, h: Pick<Host, 'services' | 'vendor'>): boolean {
  const s = e.suggest;
  if (!s) {
    return false;
  }
  const vendor = h.vendor.toLowerCase();
  return (
    (s.mdns ?? []).some((m) => h.services.includes(m)) ||
    (vendor !== '' && (s.vendors ?? []).some((v) => vendor.includes(v.toLowerCase())))
  );
}

/** A plugin a host can be added to, as its row offers it. */
export interface HostPlugin {
  name: string;
  label: string;
  /** Its manifest suggests it for this host: the row's own action. */
  suggested: boolean;
  /** The instance that reaches the host already: the row opens it rather than adding another. */
  instance?: string;
}

/** The host part of a granted host:port ([v6]:port included), lower case. */
function hostOf(hostport: string): string {
  const m = /^\[([^\]]+)\]:\d+$/.exec(hostport) ?? /^([^:]+):\d+$/.exec(hostport);
  return (m?.[1] ?? hostport).toLowerCase();
}

/** The instance of a plugin that reaches the host already, if any. */
export function instanceOfHost(hosts: Record<string, string[]> | undefined, ip: string): string | undefined {
  const want = ip.toLowerCase();
  return Object.keys(hosts ?? {})
    .sort()
    .find((i) => (hosts?.[i] ?? []).some((h) => hostOf(h) === want));
}

/**
 * The installed plugins a discovered host can be added to: those whose manifest suggests them for
 * it first, then by label. A plugin with no field that takes a host is never offered.
 */
export function hostPlugins(h: Host, installed: HostPluginEntry[]): HostPlugin[] {
  return installed
    .filter(takesHost)
    .map((e) => {
      const p: HostPlugin = { name: e.name, label: e.label, suggested: suggests(e, h) };
      const instance = instanceOfHost(e.instance_hosts, h.ip);
      return instance ? { ...p, instance } : p;
    })
    .sort((a, b) => Number(b.suggested) - Number(a.suggested) || a.label.localeCompare(b.label));
}

const idRE = /^[A-Za-z0-9._-]{1,64}$/;

/** The name an instance for a host starts with: its hostname as an instance name takes it, else its IP. */
export function instanceName(h: Pick<Host, 'hostname' | 'ip'>): string {
  const n = h.hostname
    .replace(/\.local\.?$/, '')
    .replace(/[^A-Za-z0-9._-]+/g, '-')
    .replace(/^[-.]+|[-.]+$/g, '')
    .slice(0, 64);
  return idRE.test(n) ? n : h.ip;
}

/** A host's address as a field's value: the bare IP for a hostport (its default port applies), an https URL for a url. */
export function hostValue(field: { format?: string }, ip: string): string {
  if (field.format === 'url') {
    return `https://${ip.includes(':') ? `[${ip}]` : ip}`;
  }
  return ip;
}

/** The query of an Add to <plugin> link: the host's IP and the instance name. */
export function addHostQuery(h: Pick<Host, 'hostname' | 'ip'>): string {
  return new URLSearchParams({ add: h.ip, name: instanceName(h) }).toString();
}

/** The host an Add to <plugin> link carries: undefined when it carries none, or not an address. */
export function addHostOfQuery(query: string): { ip: string; name: string } | undefined {
  const q = new URLSearchParams(query);
  const ip = q.get('add') ?? '';
  // An address only: a link cannot put anything else into the form.
  if (!/^[0-9a-fA-F.:]{2,45}$/.test(ip)) {
    return undefined;
  }
  const name = q.get('name') ?? '';
  return { ip, name: idRE.test(name) ? name : ip };
}

/** The instance form's prefill for a host: its name, and the address in the one field that takes it. Never a secret. */
export interface HostPrefill {
  instance: string;
  settings: Record<string, string>;
}

export function hostPrefill(
  e: Pick<HostPluginEntry, 'permissions' | 'settings_schema'>,
  link: { ip: string; name: string },
): HostPrefill | undefined {
  const field = hostField(e);
  const f = field ? e.settings_schema?.properties[field] : undefined;
  if (!field || !f) {
    return undefined;
  }
  return { instance: link.name, settings: { [field]: hostValue(f, link.ip) } };
}

/** The link that opens a plugin's Settings with a new connection for the host, prefilled. */
export function addToPluginHash(name: string, h: Pick<Host, 'hostname' | 'ip'>): string {
  return `${pluginPageHash(name, undefined, 'settings')}?${addHostQuery(h)}`;
}
