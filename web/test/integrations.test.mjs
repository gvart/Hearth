// The Integrations page's model: what is on, off, failing or only known on the hub. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { docsURL } from '../src/docs.ts';
import { integrationSummary, integrations, pluginIntegrations } from '../src/integrations.ts';

const by = (list) => Object.fromEntries(list.map((i) => [i.id, i]));

test('with nothing set up, every integration is off or only known on the hub', () => {
  const list = integrations({});
  assert.deepEqual(
    list.map((i) => `${i.id}:${i.state}`),
    [
      'kubernetes:off',
      'proxmox:off',
      'esphome:off',
      'openwrt:off',
      'opnsense:off',
      'unifi:off',
      'talos:off',
      'beszel:off',
      'plugins:off',
      'pihole:host',
      'dhcp:host',
      'netalertx:host',
      'prometheus:host',
      'mqtt:host',
    ],
  );
  assert.equal(integrationSummary(list), '0 on');
  assert.match(by(list).talos.detail, /--talosconfig/);
  assert.equal(new Set(list.map((i) => i.id)).size, list.length);
});

test('what is connected is on, with counts', () => {
  const i = by(
    integrations({
      clusters: [{ state: 'connected' }, { state: 'error' }],
      servers: [{ state: 'connected' }],
      talos: { status: 'ok', nodes: [1, 2, 3] },
      beszel: { status: 'connecting', systems: [] },
      plugins: [{ state: 'running' }, { state: 'stopped' }],
      hosts: [{ sources: ['scan', 'pihole'] }, { sources: ['pihole'] }, { sources: ['scan'] }],
    }),
  );
  assert.deepEqual([i.kubernetes.state, i.kubernetes.detail], ['on', '2 clusters connected, 1 unreachable']);
  assert.deepEqual([i.proxmox.state, i.proxmox.detail], ['on', '1 server connected']);
  assert.deepEqual([i.talos.state, i.talos.detail], ['on', '3 nodes']);
  assert.deepEqual([i.beszel.state, i.beszel.detail], ['on', 'Reading…']);
  assert.deepEqual([i.plugins.state, i.plugins.detail], ['on', '2 plugins, 1 running']);
  assert.deepEqual([i.pihole.state, i.pihole.detail], ['on', '2 hosts learned from it']);
  // No host learned from a source does not mean it is off: the API does not say.
  assert.equal(i.netalertx.state, 'host');
});

test('what is set up but cannot be read is failing, with the reason', () => {
  const list = integrations({
    clusters: [{ state: 'error' }],
    servers: [{ state: 'unavailable' }, { state: 'unavailable' }],
    talos: { status: 'unavailable', error: 'x509: certificate has expired', nodes: [] },
    beszel: { status: 'unavailable', systems: [] },
    plugins: [{ state: 'restarting' }],
  });
  const i = by(list);
  for (const id of ['kubernetes', 'proxmox', 'talos', 'beszel', 'plugins']) {
    assert.equal(i[id].state, 'trouble', id);
  }
  assert.equal(i.talos.detail, 'Cannot be read: x509: certificate has expired');
  assert.equal(i.beszel.detail, 'Cannot be read.');
  assert.equal(integrationSummary(list), '0 on · 5 failing');
});

test('docsURL points into the docs on GitHub', () => {
  assert.equal(docsURL('talos.md'), 'https://github.com/gvart/hearth/blob/main/docs/talos.md');
});

test('hub plugins that provide an integration are cards like the built-in ones', () => {
  const base = { name: 'go-wasm-lamp', label: 'Lamps', hash: '#/integrations/plugins/go-wasm-lamp', settingsHash: '#/integrations/plugins/go-wasm-lamp/-/settings', error: '' };
  const [setUp, waiting, down] = pluginIntegrations(
    [
      { ...base, state: 'connected', setUp: true, line: '3 devices' },
      { ...base, state: 'connected', setUp: false, line: 'Not set up yet' },
      { ...base, state: 'unreachable', setUp: true, line: '0 devices', error: 'not running on this hub' },
    ],
    { 'go-wasm-lamp': 'Lamps you turn on and off.' },
  );
  assert.equal(setUp.id, 'plugin:go-wasm-lamp');
  assert.equal(setUp.name, 'Lamps');
  assert.equal(setUp.gives, 'Lamps you turn on and off.');
  assert.equal(setUp.state, 'on');
  assert.equal(setUp.detail, '3 devices, from the go-wasm-lamp plugin');
  assert.deepEqual(setUp.where, { label: 'Lamps', hash: '#/integrations/plugins/go-wasm-lamp' });
  assert.equal(setUp.setUpHash, '#/integrations/plugins/go-wasm-lamp/-/settings');
  assert.equal(waiting.state, 'off');
  assert.equal(waiting.setUpHash, '#/integrations/plugins/go-wasm-lamp/-/settings');
  assert.equal(down.state, 'trouble');
  assert.match(down.detail, /not running on this hub/);
});
