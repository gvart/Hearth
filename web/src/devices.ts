// What the Devices page shows of a device's metrics and disks. Kept apart from
// the components so node --test can check it (web/test/devices.test.mjs).

import type { Ceiling, Disk, MetricChart, NetworkHost } from './api/client.ts';

export type MeterTone = 'ok' | 'warn' | 'bad';

/** The share of a disk in use, in whole percent; undefined when the agent does not report it. */
export function diskUse(d: Pick<Disk, 'total_bytes' | 'used_bytes'>): number | undefined {
  if (!d.used_bytes || !d.total_bytes) {
    return undefined;
  }
  return Math.min(100, Math.round((d.used_bytes / d.total_bytes) * 100));
}

/** How full is too full: a warning from 85%, a problem from 95%. */
export function meterTone(percent: number): MeterTone {
  return percent >= 95 ? 'bad' : percent >= 85 ? 'warn' : 'ok';
}

/** The newest value of one chart of a device, such as its cpu; undefined without data. */
export function latest(charts: MetricChart[] | undefined, key: string): number | undefined {
  const points = charts?.find((c) => c.key === key)?.points;
  return points?.[points.length - 1]?.[1];
}

/** The cards of the device page its agent keeps off: they are turned on in its Capabilities card. */
export interface NotAllowed {
  logs: boolean;
  docker: boolean;
  netEdges: boolean;
}

/**
 * The parts of the device page its agent keeps off. An agent too old to report
 * its ceiling allows none of them.
 */
export function notAllowed(device: { facts: { ceiling?: Ceiling } }): NotAllowed {
  const c = device.facts.ceiling;
  return {
    logs: (c?.logs ?? []).length === 0,
    docker: !c?.docker && !c?.docker_read,
    netEdges: !c?.net_edges,
  };
}

export type DevicesView = 'blocks' | 'table';

const viewKey = 'hearth.devices.view';

/** The view of the device list this browser chose, or the table. */
export function storedView(): DevicesView {
  try {
    return localStorage.getItem(viewKey) === 'blocks' ? 'blocks' : 'table';
  } catch {
    return 'table';
  }
}

export function rememberView(view: DevicesView): void {
  try {
    localStorage.setItem(viewKey, view);
  } catch {
    // Private mode: the choice lasts for this page only.
  }
}

/**
 * The device name suggested for a discovered host: its hostname without
 * .local, reduced to what the hub accepts (1 to 63 letters, digits, ., - or _,
 * starting with a letter or digit). Empty when it has no hostname: the device
 * then takes its own.
 */
export function suggestedName(h: Pick<NetworkHost, 'hostname'>): string {
  return h.hostname
    .replace(/\.local\.?$/i, '')
    .replace(/[^A-Za-z0-9._-]+/g, '-')
    .replace(/^[^A-Za-z0-9]+/, '')
    .slice(0, 63);
}

export interface DeviceCounts {
  /** Every device that can come back: the hub's (not revoked), plugins' and adopted hosts. */
  total: number;
  online: number;
  /** Exactly the rows the Devices list shows filtered to Offline (#/devices?status=offline). */
  offline: number;
}

/**
 * How many devices there are, are online and are offline: the one count for the Devices header and
 * Home's figure. A row's status is the one the Status filter reads: the hub's word for its own
 * devices, what a plugin's device counts as (pluginDeviceStatus `as`) for the others. A revoked
 * device can never come back and is not counted. Adopted hosts count in the total and online; they
 * are listed in their own table, which the Status filter does not reach, so not in offline.
 */
export function deviceCounts(
  agents: readonly { status: string }[],
  fromPlugins: readonly { as?: 'online' | 'offline' }[],
  adopted: readonly { online: boolean }[],
): DeviceCounts {
  const statuses = [...agents.map((d) => d.status), ...fromPlugins.map((p) => p.as ?? '')].filter((s) => s !== 'revoked');
  return {
    total: statuses.length + adopted.length,
    online: statuses.filter((s) => s === 'online').length + adopted.filter((h) => h.online).length,
    offline: statuses.filter((s) => s === 'offline').length,
  };
}

/**
 * The Devices page's subtitle: how many devices are online (deviceCounts), and how many of them
 * come from plugins or run no agent, so the count reads against the rows.
 */
export function devicesSummary(
  agents: { status: string }[],
  adopted: { online: boolean }[],
  fromPlugins: { as?: 'online' | 'offline' }[] = [],
): string {
  const { total, online } = deviceCounts(agents, fromPlugins, adopted);
  if (total === 0) {
    return 'No devices yet';
  }
  return [
    `${String(online)} of ${String(total)} online`,
    fromPlugins.length > 0 ? `${String(fromPlugins.length)} from plugins` : '',
    adopted.length > 0 ? `${String(adopted.length)} without an agent` : '',
  ]
    .filter(Boolean)
    .join(' · ');
}

/**
 * Why Upgrade does nothing for the devices chosen, in words; undefined when one of them can be
 * upgraded from here (online, an older release than the hub's, and it upgrades itself).
 */
export function upgradeBlocked(
  devices: { status: string; agent_version?: { hub: string; upgrade_available: boolean; remote_upgrade: boolean } }[],
): string | undefined {
  if (devices.some((d) => d.status === 'online' && d.agent_version?.upgrade_available && d.agent_version.remote_upgrade)) {
    return undefined;
  }
  const agents = devices.filter((d) => d.agent_version);
  if (agents.length === 0) {
    return 'Nothing to upgrade: the chosen devices run no Hearth agent';
  }
  const hub = agents[0]?.agent_version?.hub ?? '';
  // The hub offers its own release to agents (internal/hub/tokens.go releaseVersion): a dev or snapshot build has none.
  if (!isRelease(hub)) {
    return `Nothing to upgrade to: this hub runs ${hub ? `a development build (${hub})` : 'a development build'}, not a release`;
  }
  const behind = agents.filter((d) => d.agent_version?.upgrade_available);
  if (behind.length === 0) {
    return `Nothing to upgrade: the chosen agents already run ${hub}, the hub's version`;
  }
  if (!behind.some((d) => d.status === 'online')) {
    return 'The chosen devices are offline: an agent upgrades only while it is connected';
  }
  return "The chosen agents can't upgrade themselves: open a device for the command that upgrades it";
}

/** Whether a version names a release, as the hub reads it: v1.2.3 or v1.2.3-rc.1, not a snapshot. */
function isRelease(v: string): boolean {
  return /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$/.test(v) && !v.endsWith('-snapshot');
}

/**
 * The word for a plugin's device in the Devices list. A device the plugin cannot reach is
 * Unreachable, an error, so that Offline means one thing on the page: an agent that is off (grey).
 */
export function pluginStatusWord(s: { type: string; label: string }): string {
  return s.type === 'error' && s.label.toLowerCase() === 'offline' ? 'Unreachable' : s.label;
}

/** The Status filter a Devices link asks for (#/devices?status=offline), if it is one the page offers. */
export function statusFromHash(hash: string): string {
  const q = hash.indexOf('?');
  const status = q < 0 ? '' : (new URLSearchParams(hash.slice(q + 1)).get('status') ?? '');
  return ['online', 'offline', 'unknown', 'revoked'].includes(status) ? status : '';
}

/**
 * A device as a picker lists it: its name and whether it is online. Its hostname is added only when
 * another device has the same name, so it tells them apart; otherwise it says nothing more.
 */
export function deviceOptionLabel(
  d: { id: string; name: string; hostname: string; status: string },
  all: { id: string; name: string }[],
): string {
  const shared = all.some((o) => o.id !== d.id && o.name === d.name);
  const where = shared && d.hostname && d.hostname !== d.name ? ` (${d.hostname})` : '';
  const state = d.status === 'online' ? ' · online' : d.status === 'offline' ? ' · offline' : '';
  return `${d.name}${where}${state}`;
}
