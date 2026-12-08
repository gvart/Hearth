// The logic of the Devices table: how a status is drawn, what the filters match, and which devices
// a bulk upgrade reaches. Kept apart from the components so node --test can check it
// (web/test/devicelist.test.mjs).

/**
 * The state of a device as the status indicator draws it: a shape and a word, never colour alone.
 * The one mapping of the app: Devices, a device's page and Home draw offline the same way (stopped).
 * Revoked is an error: the device can never connect again.
 */
export function deviceStatusType(status: string): 'success' | 'stopped' | 'pending' | 'error' {
  return status === 'online' ? 'success' : status === 'offline' ? 'stopped' : status === 'revoked' ? 'error' : 'pending';
}

/** The sort rank of a status: online first, then never connected, then offline, then revoked. */
export function statusRank(status: string): number {
  return status === 'online' ? 0 : status === 'unknown' ? 1 : status === 'revoked' ? 3 : 2;
}

/** Whether a device was revoked: it cannot connect again, so nothing on it can be changed or opened. */
export function isRevoked(d: { status: string }): boolean {
  return d.status === 'revoked';
}

/** The text the devices filter searches: name, hostname, id, addresses, system and labels. */
export function deviceFilterText(
  d: { id: string; name: string; hostname: string; os: string; labels: Record<string, string> },
  addresses: string,
): string {
  const labels = Object.entries(d.labels).map(([k, v]) => `${k}=${v}`);
  return [d.name, d.hostname, d.id, addresses, d.os, ...labels].join(' ');
}

/** What the devices page's property filters hold: an empty string is "any". */
export interface DeviceFilter {
  status: string;
  os: string;
  source: string;
  label: string;
}

export const noDeviceFilter: DeviceFilter = { status: '', os: '', source: '', label: '' };

export function deviceFilterActive(f: DeviceFilter): boolean {
  return f.status !== '' || f.os !== '' || f.source !== '' || f.label !== '';
}

/** Where a device comes from: an agent, or a Device Protocol device (no agent). */
export type DeviceSource = 'agent' | 'protocol';

export function matchesDeviceFilter(
  d: { status: string; os: string; labels: Record<string, string> },
  source: DeviceSource,
  f: DeviceFilter,
): boolean {
  if (f.status && d.status !== f.status) {
    return false;
  }
  if (f.os && d.os !== f.os) {
    return false;
  }
  if (f.source && source !== f.source) {
    return false;
  }
  if (f.label) {
    const [k = '', ...rest] = f.label.split('=');
    const v = rest.join('=');
    const have = d.labels[k];
    if (have === undefined || (v !== '' && have !== v)) {
      return false;
    }
  }
  return true;
}

/** The distinct operating systems and `key=value` labels of the devices, for the filters' choices. */
export function filterChoices(devices: { os: string; labels: Record<string, string> }[]): { os: string[]; labels: string[] } {
  const os = new Set<string>();
  const labels = new Set<string>();
  for (const d of devices) {
    if (d.os) {
      os.add(d.os);
    }
    for (const [k, v] of Object.entries(d.labels)) {
      labels.add(`${k}=${v}`);
    }
  }
  return { os: [...os].sort(), labels: [...labels].sort() };
}

/**
 * The devices a bulk upgrade reaches: online, with an agent behind the hub that upgrades itself when
 * asked. The rest are skipped, and the dialog says so.
 */
export function upgradeTargets<
  T extends { status: string; agent_version?: { upgrade_available: boolean; remote_upgrade: boolean } },
>(rows: T[]): { upgradable: T[]; skipped: T[] } {
  const upgradable = rows.filter(
    (d) => d.status === 'online' && d.agent_version?.upgrade_available === true && d.agent_version.remote_upgrade,
  );
  return { upgradable, skipped: rows.filter((d) => !upgradable.includes(d)) };
}

/** The widgets a panel gets for devices: those it does not already show, in a read-only widget each. */
export function widgetsToAdd(existing: { entity: string }[], ids: string[]): { kind: 'device'; entity: string; actions: [] }[] {
  const have = new Set(existing.map((w) => w.entity));
  return ids.filter((id) => !have.has(id)).map((id) => ({ kind: 'device', entity: id, actions: [] }));
}

/** An error that ends a bulk run at once: the password was refused or not given, so the rest would only ask again. */
export function stopsBulkRun(code: string | undefined): boolean {
  return code === 'reauth_cancelled' || code === 'reauth_failed';
}

/** What a retry after a partial failure covers: the devices not done yet, never those that went through. */
export function remainingIds(ids: string[], done: ReadonlySet<string>): string[] {
  return ids.filter((id) => !done.has(id));
}

/**
 * Whether an automation's file names a device: by its ID, or by its name as a whole word (not inside
 * a longer name, so "pi" does not match "pi-hole").
 */
export function automationMentions(yaml: string, device: { id: string; name: string; hostname: string }): boolean {
  if (device.id !== '' && yaml.includes(device.id)) {
    return true;
  }
  return [device.name, device.hostname].some((n) => {
    if (n === '') {
      return false;
    }
    const escaped = n.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    return new RegExp(`(^|[^A-Za-z0-9._-])${escaped}($|[^A-Za-z0-9._-])`, 'm').test(yaml);
  });
}
