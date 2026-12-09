// The Integrations page: what the hub reads besides its own agents, as far as
// the API the UI already has can tell. Kept apart from the components so
// node --test can check it (web/test/integrations.test.mjs).

import { pluginsHash } from './nav.ts';

/**
 * on: in use. off: not set up. trouble: set up but failing. host: set up with a
 * hub flag the API does not report, so the UI cannot tell.
 */
export type IntegrationState = 'on' | 'off' | 'trouble' | 'host';

export const stateWord: Record<IntegrationState, string> = {
  on: 'On',
  off: 'Off',
  trouble: 'Failing',
  host: 'Set on the hub',
};

export interface Integration {
  id: string;
  name: string;
  /** What Hearth gets from it. */
  gives: string;
  state: IntegrationState;
  /** What is known now: counts when on, the error when failing, how to turn it on when off. */
  detail: string;
  /** Where in the UI its data shows. */
  where?: { label: string; hash: string };
  /** The page of the docs that sets it up, under docs/. */
  docs: string;
  /** Where it is set up in the UI instead of the docs: a plugin's settings. */
  setUpHash?: string;
  /** The words of the setUpHash link, when not "Set it up". */
  setUpLabel?: string;
}

/**
 * The integrations hub plugins provide, as cards like the built-in ones: on once set up and running,
 * off until it is set up, failing when it does not run.
 */
export function pluginIntegrations(
  cards: { name: string; label: string; state: 'connected' | 'connecting' | 'unreachable'; setUp: boolean; line: string; error: string; hash: string; settingsHash: string }[],
  descriptions: Record<string, string | undefined>,
): Integration[] {
  return cards.map((c) => ({
    id: `plugin:${c.name}`,
    name: c.label,
    gives: descriptions[c.name] || `What the ${c.name} plugin reports.`,
    state: c.state === 'unreachable' ? 'trouble' : !c.setUp ? 'off' : 'on',
    detail: c.state === 'unreachable' ? `Not running: ${c.error || 'unknown why'}` : !c.setUp ? 'Installed as a plugin. Fill in its settings to connect it.' : `${c.line}, from the ${c.name} plugin`,
    where: { label: c.label, hash: c.hash },
    docs: 'plugins.md',
    // Its own settings, not the docs: that is where it is set up and changed.
    setUpHash: c.settingsHash,
  }));
}

export interface IntegrationInputs {
  plugins?: { state: string }[];
  hosts?: { sources: string[] }[];
  /** How many plugins Browse offers that are not installed (the registry's available list), when known. */
  available?: number;
}

function count(n: number, one: string, many = `${one}s`): string {
  return `${String(n)} ${n === 1 ? one : many}`;
}

/** A source of network hosts: on when any host was learned from it; otherwise the UI cannot tell. */
function learned(hosts: { sources: string[] }[] | undefined, source: string, flag: string): Pick<Integration, 'state' | 'detail'> {
  const n = (hosts ?? []).filter((h) => h.sources.includes(source)).length;
  return n > 0
    ? { state: 'on', detail: `${count(n, 'host')} learned from it` }
    : { state: 'host', detail: `No host learned from it. It is turned on with ${flag}.` };
}

/** Every integration, in the order the page lists them. */
export function integrations(x: IntegrationInputs): Integration[] {
  const running = (x.plugins ?? []).filter((p) => p.state === 'running').length;
  const more = x.available ? ` · ${String(x.available)} more to browse` : '';
  return [
    {
      id: 'plugins',
      name: 'Plugins',
      gives: 'Devices, entities and commands from programs the hub runs.',
      ...(x.plugins && x.plugins.length > 0
        ? {
            state: running === 0 ? ('trouble' as const) : ('on' as const),
            detail: `${String(x.plugins.length)} installed, ${String(running)} running${more}`,
          }
        : {
            state: 'off' as const,
            detail: x.available
              ? `None installed. Browse ${count(x.available, 'plugin')} that install in a click.`
              : 'None installed. Browse the bundled plugins: each installs in a click.',
            // Off, it is set up on Browse, not in the docs.
            setUpHash: pluginsHash('browse'),
            setUpLabel: 'Browse plugins',
          }),
      where: { label: 'Devices', hash: '#/devices' },
      docs: 'plugins.md',
    },
    {
      id: 'dhcp',
      name: 'DHCP leases',
      gives: 'Hosts from a DHCP server’s lease files, on VLANs a scan cannot reach.',
      ...learned(x.hosts, 'dhcp', '--dhcp-leases'),
      where: { label: 'Devices', hash: '#/devices' },
      docs: 'pihole.md',
    },
    {
      id: 'mqtt',
      name: 'MQTT broker',
      gives: 'A broker in the hub for microcontrollers and sensors, with per-client topics.',
      state: 'host',
      detail: 'Turned on with --mqtt-listen.',
      docs: 'mqtt.md',
    },
  ];
}

/** The line under the page's title. */
export function integrationSummary(list: Integration[]): string {
  const on = list.filter((i) => i.state === 'on').length;
  const bad = list.filter((i) => i.state === 'trouble').length;
  return `${String(on)} on${bad > 0 ? ` · ${String(bad)} failing` : ''}`;
}
