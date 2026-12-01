// The Platforms page's model: links, cards and the summary. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { platformSummary, pluginPlatformCards } from '../src/platforms.ts';

test('platformSummary counts what is connected and what cannot be reached', () => {
  assert.equal(platformSummary([]), 'None connected yet');
  assert.equal(platformSummary([{ state: 'connected' }, { state: 'unreachable' }]), '2 connected · 1 unreachable');
  assert.equal(platformSummary([{ state: 'connecting' }]), '1 connected');
});

test('hub plugins that provide an integration are the platforms', () => {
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
