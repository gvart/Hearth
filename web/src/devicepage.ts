// What a device's page shows first and what it keeps behind "Show all", and how it words the
// errors an agent sends back. Kept apart from the components so node --test can check it
// (web/test/devicepage.test.mjs).

import type { Disk, NetInterface } from './api/client.ts';

/** File systems that are not storage anyone fills: kept behind "Show all". */
const virtualFS = new Set(['devfs', 'tmpfs', 'devtmpfs', 'overlay', 'squashfs', 'autofs', 'proc', 'sysfs', 'nullfs']);

/**
 * The disks worth a glance: real file systems outside the system's own volumes (macOS
 * /System/Volumes, snap loops, /boot). The root is always one. The rest stays behind Show all.
 */
export function mainDisks(disks: Disk[]): { shown: Disk[]; hidden: number } {
  const shown = disks.filter(
    (d) =>
      d.mountpoint === '/' ||
      !(
        virtualFS.has(d.fstype) ||
        d.mountpoint.startsWith('/System/Volumes/') ||
        d.mountpoint.startsWith('/snap/') ||
        d.mountpoint.startsWith('/boot') ||
        d.mountpoint.startsWith('/run') ||
        d.mountpoint.startsWith('/dev') ||
        d.mountpoint.startsWith('/sys') ||
        d.mountpoint.startsWith('/proc')
      ),
  );
  return { shown, hidden: disks.length - shown.length };
}

/** Whether an address is the device talking to itself, or link-local. */
function local(ip: string): boolean {
  return ip.startsWith('127.') || ip === '::1' || ip.startsWith('::1/') || ip.toLowerCase().startsWith('fe80:') || ip.startsWith('169.254.');
}

/** The addresses someone could reach the device at: not loopback, not link-local. */
export function reachable(ips: string[]): string[] {
  return ips.filter((ip) => !local(ip));
}

/**
 * The interfaces with an address someone could reach the device at, each with those addresses
 * only; the rest stays behind Show all.
 */
export function mainInterfaces(ifaces: NetInterface[]): { shown: NetInterface[]; hidden: number } {
  const shown = ifaces.filter((i) => reachable(i.ips).length > 0).map((i) => ({ ...i, ips: reachable(i.ips) }));
  return { shown, hidden: ifaces.length - shown.length };
}

/** A failure in plain words: one line, how to fix it, and the agent's own text behind "Details". */
export interface Problem {
  title: string;
  hint?: string;
  details: string;
}

/** Why the agent could not read the containers, from its error. */
export function dockerProblem(message: string): Problem {
  const m = message.toLowerCase();
  if (m.includes('no docker or podman socket')) {
    return {
      title: 'No Docker or Podman found on this device.',
      hint: 'Install Docker or Podman, or start the agent with --docker-socket set to the engine’s socket.',
      details: message,
    };
  }
  if (m.includes('permission denied')) {
    return {
      title: 'The agent is not allowed to talk to Docker.',
      hint: 'Add the agent’s user to the docker group (sudo usermod -aG docker <user>), then restart the agent.',
      details: message,
    };
  }
  if (m.includes('connection refused') || m.includes('is the docker daemon running') || m.includes('no such file')) {
    return {
      title: 'Docker is not running on this device.',
      hint: 'Start Docker or Podman, then refresh.',
      details: message,
    };
  }
  if (m.includes('not connected') || m.includes('timeout') || m.includes('deadline')) {
    return { title: 'The device did not answer in time.', hint: 'Check that it is online, then refresh.', details: message };
  }
  return { title: 'Could not read the containers.', details: message };
}
