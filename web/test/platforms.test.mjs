// The Platforms page's model: links, cards, rows with each connection's health, and the summary. Run
// with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { instanceStatus, platformRows, platformSummary, pluginPlatformCards, rowStatusLabel, statusCommand } from '../src/platforms.ts';

test('platformSummary counts what is connected, what has errors and what is not set up', () => {
  assert.equal(platformSummary([]), 'None connected yet');
  assert.equal(platformSummary([{ status: 'connected' }, { status: 'error' }, { status: 'unreachable' }]), '1 connected · 2 with errors');
  assert.equal(platformSummary([{ status: 'unchecked' }, { status: 'unset' }]), '0 connected · 1 not set up');
  assert.equal(platformSummary([{ status: 'error' }]), '0 connected · 1 with an error');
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

const kube = (over) => ({ name: 'kubernetes', version: '0.1.0', tier: 'official', kinds: ['integration'], protocol: 2, instances: 'many', settings: true, configured: 0, commands: [{ name: 'status', class: 'read' }], ...over });
const at = '2026-12-08T10:00:00Z';

test('a connection is Connected only once its plugin answered a read of it, never from the process alone', () => {
  const runtime = [
    {
      name: 'kubernetes',
      state: 'running',
      devices: [],
      instances: [
        { id: 'lab', health: { status: 'ok', command: 'status', at } },
        { id: 'prod', health: { status: 'error', error: 'plugin command failed: set a credential: the token', command: 'status', at } },
        { id: 'new' },
      ],
    },
  ];
  const rows = platformRows(
    [kube({ configured: 3, instance_hosts: { lab: ['10.0.0.2:6443'], prod: ['10.0.0.9:6443'], new: ['10.0.0.7:6443'] } }), kube({ name: 'talos', configured: 0 })],
    runtime,
  );
  assert.deepEqual(
    rows.map((r) => [r.key, r.status, r.detail, r.removable]),
    [
      ['kubernetes/lab', 'connected', '10.0.0.2:6443', true],
      ['kubernetes/new', 'unchecked', '10.0.0.7:6443', true],
      ['kubernetes/prod', 'error', '10.0.0.9:6443', true],
      ['talos', 'unset', 'Needs its settings', false],
    ],
  );
  assert.equal(rows[2].error, 'plugin command failed: set a credential: the token');
  assert.equal(rows[0].settingsHash, '#/integrations/plugins/kubernetes/lab/settings');
  assert.equal(rowStatusLabel('unset'), 'Not set up');
  assert.equal(rowStatusLabel('error'), 'Error');
  assert.equal(rowStatusLabel('unchecked'), 'Not checked yet');
});

test('instanceStatus puts the process first, then the health of the connection asked for', () => {
  const v = kube({ configured: 1 });
  assert.equal(instanceStatus(v, undefined, 'lab').status, 'unreachable');
  assert.deepEqual(instanceStatus(v, { name: 'kubernetes', state: 'stopped', error: 'exit 1', devices: [] }, 'lab'), { status: 'unreachable', error: 'exit 1' });
  assert.equal(instanceStatus(v, { name: 'kubernetes', state: 'starting', devices: [] }, 'lab').status, 'connecting');
  assert.equal(instanceStatus({ ...v, revoked: 'bad' }, { name: 'kubernetes', state: 'running', devices: [] }).status, 'unreachable');
  // A plugin of protocol 1 has no instances, so no health: it is Connected while it runs.
  assert.equal(instanceStatus(v, { name: 'kubernetes', state: 'running', devices: [] }).status, 'connected');
  // No instance named: the default one.
  const r = { name: 'kubernetes', state: 'running', devices: [], instances: [{ id: 'default', health: { status: 'error', error: 'boom‮', command: 'status', at } }] };
  assert.deepEqual(instanceStatus(v, r), { status: 'error', error: 'boom', at });
  assert.equal(instanceStatus(v, r, 'other').status, 'unchecked');
});

test('a running plugin that declares no read is Running with no status check, never Not checked yet', () => {
  const ntfy = kube({ name: 'ntfy', commands: [] });
  const r = { name: 'ntfy', state: 'running', devices: [], instances: [{ id: 'home' }] };
  assert.equal(instanceStatus(ntfy, r, 'home').status, 'running');
  assert.equal(rowStatusLabel('running'), 'Running · no status check');
  // A failing or stopped plugin still says so; one with a read waits for it.
  assert.equal(instanceStatus(ntfy, { ...r, state: 'stopped', error: 'exit 1' }, 'home').status, 'unreachable');
  assert.equal(instanceStatus(kube({}), r, 'home').status, 'unchecked');
});

test('statusCommand is the command of the first stats view a plugin declares', () => {
  const commands = [
    { name: 'status', class: 'read' },
    { name: 'nodes', class: 'read' },
  ];
  const ui = {
    nav: { label: 'Kubernetes' },
    pages: [{ id: 'overview', title: 'Overview', sections: [{ type: 'table', view: 'nodes' }, { type: 'stats', view: 'status' }] }],
  };
  assert.equal(statusCommand(kube({ ui, commands })), 'status');
  assert.equal(statusCommand(kube({ ui: { nav: { label: 'K' }, pages: [{ id: 'o', title: 'O', sections: [{ type: 'table', view: 'nodes' }] }] }, commands })), undefined);
  assert.equal(statusCommand(kube({})), undefined);
});
