// The Platforms page's model: links, cards and the summary. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { platformCards, platformHash, platformOfHash, platformSummary, pluginPlatformCards } from '../src/platforms.ts';

const clusters = [
  { id: 'c1', name: 'homelab', server: 'https://10.0.0.10:6443', state: 'connected', error: '', nodes: 3, pods: 41 },
  { id: 'c2', name: 'edge', server: 'https://10.0.9.1:6443', state: 'error', error: 'dial tcp: timeout', nodes: 0, pods: 0 },
];
const devices = [
  { id: 'e1', name: 'kitchen', address: '192.168.1.40:6053', state: 'connected', error: '', entities: 5, control: false },
  { id: 'e2', name: 'attic', address: '192.168.1.42:6053', state: 'connecting', error: '', entities: 0, control: false },
];

test('platformHash and platformOfHash round-trip, and refuse anything else', () => {
  assert.equal(platformHash('kubernetes', 'c1'), '#/integrations/kubernetes/c1');
  assert.deepEqual(platformOfHash(platformHash('esphome', 'a b/c')), { kind: 'esphome', id: 'a b/c' });
  for (const hash of ['', '#/integrations', '#/integrations/', '#/integrations/talos/x', '#/integrations/all', '#/integrations/connect', '#/integrations/esphome/', '#/integrations/esphome/a/b', '#/integrations/esphome/%E0%A4%A', '#/kubernetes/c1']) {
    assert.equal(platformOfHash(hash), undefined, hash);
  }
});

test('platformCards lists every platform, the unreachable first', () => {
  const cards = platformCards(clusters, devices);
  assert.deepEqual(
    cards.map((c) => `${c.kind}:${c.name}:${c.state}`),
    ['kubernetes:edge:unreachable', 'esphome:attic:connecting', 'kubernetes:homelab:connected', 'esphome:kitchen:connected'],
  );
  const homelab = cards.find((c) => c.name === 'homelab');
  assert.equal(homelab.line, '3 nodes · 41 pods');
  assert.equal(homelab.address, 'https://10.0.0.10:6443');
  assert.equal(homelab.hash, '#/integrations/kubernetes/c1');
  assert.equal(cards.find((c) => c.name === 'kitchen').line, '5 entities · read-only');
  assert.equal(cards[0].error, 'dial tcp: timeout');
});

test('platformSummary counts what is connected and what cannot be reached', () => {
  assert.equal(platformSummary([]), 'None connected yet');
  assert.equal(platformSummary(platformCards(clusters, devices)), '4 connected · 1 unreachable');
  assert.equal(platformSummary(platformCards([], devices)), '2 connected');
});

test('an ESPHome device is a platform card, read-only unless calls are allowed', () => {
  const cards = platformCards([], [
    { id: 'e1', name: 'kitchen', address: '192.168.1.40:6053', state: 'connected', error: '', entities: 5, control: false },
    { id: 'e2', name: 'porch', address: '192.168.1.41:6053', state: 'unavailable', error: 'the device rejected the encryption key', entities: 0, control: true },
  ]);
  assert.deepEqual(
    cards.map((c) => [c.name, c.state, c.line, c.hash]),
    [
      ['porch', 'unreachable', '0 entities · calls allowed', '#/integrations/esphome/e2'],
      ['kitchen', 'connected', '5 entities · read-only', '#/integrations/esphome/e1'],
    ],
  );
  assert.deepEqual(platformOfHash('#/integrations/esphome/e1'), { kind: 'esphome', id: 'e1' });
  // OpenWrt routers are the OpenWrt plugin's now: no built-in platform page.
  assert.equal(platformOfHash('#/integrations/openwrt/o1'), undefined);
  // Nor OPNsense firewalls, the OPNsense plugin's.
  assert.equal(platformOfHash('#/integrations/opnsense/f1'), undefined);
  // Nor Proxmox VE servers, the Proxmox plugin's.
  assert.equal(platformOfHash('#/integrations/proxmox/s1'), undefined);
});

test('a UniFi controller is a platform card counting its devices and clients', () => {
  const cards = platformCards([], [], [
    { id: 'u1', name: 'home', url: 'https://192.168.1.1:443', state: 'connected', error: '', devices: 4, clients: 1 },
  ]);
  assert.deepEqual(
    cards.map((c) => [c.name, c.state, c.line, c.hash]),
    [['home', 'connected', '4 devices · 1 client', '#/integrations/unifi/u1']],
  );
  assert.deepEqual(platformOfHash('#/integrations/unifi/u1'), { kind: 'unifi', id: 'u1' });
});

test('hub plugins that provide an integration are listed next to the built-in platforms', () => {
  const view = (over) => ({ name: 'go-wasm-lamp', version: '0.1.0', tier: 'custom', kinds: ['integration'], protocol: 2, instances: 'one', settings: true, configured: 1, commands: [], ...over });
  const runtime = [{ name: 'go-wasm-lamp', state: 'running', devices: [{ id: 'a' }, { id: 'b' }] }];
  const cards = pluginPlatformCards(
    [
      view({ ui: { nav: { label: 'Lamps' } } }),
      view({ name: 'notifier', kinds: ['notifier'] }),
      view({ name: 'fresh', configured: 0 }),
      view({ name: 'paged', kinds: [], ui: { pages: [{ id: 'p' }] } }),
    ],
    runtime,
  );
  assert.deepEqual(
    cards.map((c) => [c.label, c.state, c.line]),
    [
      ['fresh', 'unreachable', 'Not set up yet'],
      ['Lamps', 'connected', '2 devices'],
      ['paged', 'unreachable', '0 devices'],
    ],
  );
  assert.equal(cards[1].hash, '#/integrations/plugins/go-wasm-lamp');
  assert.equal(cards[0].settingsHash, '#/integrations/plugins/fresh/-/settings');
});
