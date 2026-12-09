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
      'plugins:off',
      'dhcp:host',
      'mqtt:host',
    ],
  );
  assert.equal(integrationSummary(list), '0 on');
  assert.equal(new Set(list.map((i) => i.id)).size, list.length);
});

test('what is connected is on, with counts', () => {
  const i = by(
    integrations({
      plugins: [{ state: 'running' }, { state: 'stopped' }],
      hosts: [{ sources: ['scan', 'dhcp'] }, { sources: ['dhcp'] }, { sources: ['scan'] }],
    }),
  );
  assert.deepEqual([i.plugins.state, i.plugins.detail], ['on', '2 installed, 1 running']);
  assert.deepEqual([i.dhcp.state, i.dhcp.detail], ['on', '2 hosts learned from it']);
});

test('Plugins, with none installed, leads to Browse, never to the hub’s plugins directory', () => {
  const none = by(integrations({ plugins: [] })).plugins;
  assert.equal(none.state, 'off');
  assert.equal(none.setUpHash, '#/settings/plugins/browse');
  assert.equal(none.setUpLabel, 'Browse plugins');
  assert.equal(none.detail, 'None installed. Browse the bundled plugins: each installs in a click.');
  assert.equal(by(integrations({ available: 16 })).plugins.detail, 'None installed. Browse 16 plugins that install in a click.');
  const some = by(integrations({ plugins: [{ state: 'running' }, { state: 'running' }, { state: 'running' }], available: 13 })).plugins;
  assert.equal(some.detail, '3 installed, 3 running · 13 more to browse');
  assert.equal(some.setUpHash, undefined);
});

test('what is set up but cannot be read is failing, with the reason', () => {
  const list = integrations({
    plugins: [{ state: 'restarting' }],
  });
  assert.equal(by(list).plugins.state, 'trouble');
  assert.equal(integrationSummary(list), '0 on · 1 failing');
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
