import type { Device, DeviceStatus } from './api/client.ts';
import { fullDate } from './time.ts';

const statusLabels: Record<DeviceStatus, string> = {
  online: 'Online',
  offline: 'Offline',
  unknown: 'Never connected',
  revoked: 'Revoked',
};

export function statusLabel(s: DeviceStatus): string {
  return statusLabels[s];
}

/** The address a person would type to reach the device: the first routable IPv4, else IPv6. */
export function primaryIP(d: Device): string | undefined {
  const ips = (d.facts.interfaces ?? []).flatMap((i) => i.ips).map((ip) => ip.replace(/\/\d+$/, ''));
  const usable = ips.filter((ip) => !isLoopback(ip) && !ip.startsWith('169.254.') && !ip.toLowerCase().startsWith('fe80:'));
  return usable.find((ip) => !ip.includes(':')) ?? usable[0];
}

function isLoopback(ip: string) {
  return ip.startsWith('127.') || ip === '::1';
}

export function osArch(d: Device): string {
  const os = d.os || d.facts.os;
  const arch = d.arch || d.facts.arch;
  return [os, arch].filter(Boolean).join(' / ') || '—';
}

export function displayName(d: Device): string {
  return d.name || d.hostname || d.id;
}

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ['day', 86_400],
  ['hour', 3_600],
  ['minute', 60],
  ['second', 1],
];

const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto', style: 'narrow' });

/** "5 min ago"-style time relative to now. */
export function relativeTime(iso: string, now: number): string {
  const t = Date.parse(iso);
  if (Number.isNaN(t) || t <= 0) {
    return '—';
  }
  const secs = Math.round((t - now) / 1000);
  if (Math.abs(secs) < 10) {
    return 'just now';
  }
  for (const [unit, size] of units) {
    if (Math.abs(secs) >= size) {
      return rtf.format(Math.trunc(secs / size), unit);
    }
  }
  return rtf.format(secs, 'second');
}

/**
 * How long an online device has been up, from its boot time: "45s", "12m 5s",
 * "4h 12m", "3d 4h". Offline and never-connected devices have no live uptime.
 */
export function formatUptime(d: Pick<Device, 'status' | 'boot_time'>, now: number): string {
  const boot = d.boot_time ? Date.parse(d.boot_time) : NaN;
  if (d.status !== 'online' || Number.isNaN(boot)) {
    return '—';
  }
  const secs = Math.max(0, Math.floor((now - boot) / 1000));
  const [days, hours, mins] = [Math.floor(secs / 86_400), Math.floor(secs / 3_600) % 24, Math.floor(secs / 60) % 60];
  if (days > 0) {
    return `${String(days)}d ${String(hours)}h`;
  }
  if (hours > 0) {
    return `${String(hours)}h ${String(mins)}m`;
  }
  if (mins > 0) {
    return `${String(mins)}m ${String(secs % 60)}s`;
  }
  return `${String(secs)}s`;
}

export function formatBytes(n: number | undefined): string {
  if (!n) {
    return '—';
  }
  const steps = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < steps.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${steps[i] ?? ''}`;
}

/** A moment in full, as everywhere in the UI: see time.ts. */
export function formatDateTime(iso: string | null): string {
  return fullDate(iso);
}

/** The time left until iso, "1 h 58 min", "4 min 12 s" or "42 s", or "expired". */
export function timeLeft(iso: string, now: number): string {
  const secs = Math.floor((Date.parse(iso) - now) / 1000);
  if (Number.isNaN(secs) || secs <= 0) {
    return 'expired';
  }
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  if (h > 0) {
    return m > 0 ? `${String(h)} h ${String(m)} min` : `${String(h)} h`;
  }
  return m > 0 ? `${String(m)} min ${String(secs % 60)} s` : `${String(secs)} s`;
}
