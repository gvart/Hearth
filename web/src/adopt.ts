// Adopting a host without an agent as a device (docs/discovery.md, "Adopting a
// host"). Kept apart from the components so node --test can check it
// (web/test/adopt.test.mjs).

import type { NetworkHost } from './api/client.ts';

/** The longest name a host may be adopted under, in characters, as the hub checks it. */
export const maxAdoptName = 63;

/** What a discovered host is called before it is adopted: its hostname, else its vendor, else its IP. */
export function hostName(h: Pick<NetworkHost, 'hostname' | 'vendor' | 'ip'>): string {
  return h.hostname.replace(/\.local$/, '') || h.vendor || h.ip;
}

/** The name the adopt prompt starts with: the host's name, cut to what the hub accepts. */
export function adoptPrefill(h: Pick<NetworkHost, 'hostname' | 'vendor' | 'ip'>): string {
  // Code points, as the hub counts them.
  return Array.from(hostName(h)).slice(0, maxAdoptName).join('');
}

/** Whether the hub takes name: 1 to 63 characters once trimmed, none of them a control character. */
export function validAdoptName(name: string): boolean {
  const n = Array.from(name.trim());
  return n.length > 0 && n.length <= maxAdoptName && !n.some((c) => /\p{Cc}/u.test(c));
}

/**
 * What can be done with a discovered host. "Track" is the UI's word for what the API and the CLI
 * call adopt: list it with your devices, online while scans find it, with no agent.
 */
export type HostAction = 'install' | 'track' | 'plugin' | 'known' | 'ignore' | 'unmark';

export interface HostActionLabel {
  label: string;
  hint: string;
}

export const hostActionLabels: Record<HostAction, HostActionLabel> = {
  install: { label: 'Install agent', hint: 'Run one command on it: Hearth can then see and control it' },
  track: { label: 'Track', hint: 'List it with your devices and watch it answer scans; installs nothing' },
  // A row names the plugin: Add to ESPHome.
  plugin: { label: 'Add to plugin', hint: 'Set it up as a connection of the plugin, its address filled in' },
  known: { label: 'Mark as known', hint: 'It is yours: no more new-device alerts for it' },
  ignore: { label: 'Ignore', hint: 'Not worth hearing about: no more new-device alerts for it' },
  unmark: { label: 'Alert me about it again', hint: 'A new-device alert when it comes back after an hour away' },
};

/** The one line under a list of discovered hosts that says what its two main actions mean. */
export const hostActionsLegend =
  'Install agent puts Hearth on a computer, so you can see and control it. Track lists a printer, TV or router with your devices and watches it answer scans.';

/**
 * A discovered host's actions: the one shown on its row, and the rest, in its overflow menu.
 * A host an installed plugin's manifest suggests itself for (suggested) offers Add to <plugin>
 * first, as an ESPHome device does; else a host that looks able to run an agent offers Install agent
 * first, anything else Track. Install agent and Track that are not the row's action are always in the
 * menu (whether a host can run an agent is a guess).
 */
export function hostActions(
  h: Pick<NetworkHost, 'agent_capable' | 'state'>,
  suggested = false,
): { primary: HostAction; more: HostAction[] } {
  const primary: HostAction = suggested ? 'plugin' : h.agent_capable ? 'install' : 'track';
  const more: HostAction[] = (['install', 'track'] as const).filter((a) => a !== primary);
  more.push(...(h.state === '' ? (['known', 'ignore'] as const) : (['unmark'] as const)));
  return { primary, more };
}

/** The adopted hosts, by name. */
export function adoptedHosts(hosts: NetworkHost[]): NetworkHost[] {
  return hosts.filter((h) => h.state === 'adopted' && h.device_id === '').sort((a, b) => a.name.localeCompare(b.name));
}
