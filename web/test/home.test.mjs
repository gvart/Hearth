// Home: the health line, the "Needs attention" inbox and the first steps. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { attentionItems, firstSteps, health, healthLine } from '../src/home.ts';

const now = Date.parse('2026-11-29T12:00:00Z');
const ago = (ms) => new Date(now - ms).toISOString();
const min = 60_000;
const day = 24 * 60 * min;

function device(id, status, extra = {}) {
  return { id, name: id, hostname: id, status, last_seen: ago(3 * 60 * min), ...extra };
}

test('the inbox lists what needs a look, then updates, and the health line counts the same items', () => {
  const devices = [
    device('pi', 'online'),
    device('nas', 'offline'),
    device('old', 'online', {
      agent_version: { agent: 'v0.0.1', hub: 'v0.0.2', upgrade_available: true, remote_upgrade: true },
    }),
  ];
  const items = attentionItems(
    {
      devices,
      approvals: [
        {
          id: 'a1',
          action: 'device.exec',
          target: 'pi',
          actor_kind: 'automation',
          actor_id: 'x',
          created_at: ago(min * 5),
        },
      ],
      runbookRuns: [
        {
          id: 'r1',
          runbook_id: 'drain',
          status: 'failed',
          started_at: ago(2 * day),
          updated_at: ago(2 * day),
          finished_at: ago(2 * day),
          error: 'node busy',
        },
        {
          id: 'r2',
          runbook_id: 'patch',
          status: 'failed',
          started_at: ago(2 * day),
          updated_at: ago(2 * day),
          finished_at: ago(2 * day),
        },
        // A later success clears the failure before it.
        {
          id: 'r3',
          runbook_id: 'patch',
          status: 'succeeded',
          started_at: ago(day),
          updated_at: ago(day),
          finished_at: ago(day),
        },
        { id: 'r4', runbook_id: 'ask', status: 'waiting', awaiting: 'go', started_at: ago(min), updated_at: ago(min) },
        // Too old to be news.
        {
          id: 'r5',
          runbook_id: 'ancient',
          status: 'failed',
          started_at: ago(30 * day),
          updated_at: ago(30 * day),
          finished_at: ago(30 * day),
        },
      ],
      automationRuns: [
        {
          id: 'x1',
          automation_id: 'revive',
          status: 'failed',
          error: 'denied',
          started_at: ago(10 * min),
          finished_at: ago(10 * min),
        },
        { id: 'x2', automation_id: 'revive', status: 'ok', started_at: ago(20 * min), finished_at: ago(20 * min) },
        { id: 'x3', automation_id: 'quiet', status: 'ok', started_at: ago(min), finished_at: ago(min) },
      ],
      automations: [{ id: '', file: 'bad.yaml', problems: [{ line: 3, message: 'unknown trigger' }] }],
      plugins: [
        { name: 'speedtest', version: '1.0.0', update: { version: '1.1.0' } },
        { name: 'broken', version: '1.0.0', error: 'no memory' },
      ],
      dashboardTokens: [
        { id: 't1', name: 'homepage', status: 'active', expires_at: new Date(now + 2 * day).toISOString() },
        { id: 't2', name: 'far', status: 'active', expires_at: new Date(now + 60 * day).toISOString() },
        { id: 't3', name: 'never', status: 'active', expires_at: null },
      ],
    },
    now,
  );
  assert.deepEqual(
    items.map((i) => i.key),
    [
      'approval/a1',
      'offline/nas',
      'runbook-wait/r4',
      'runbook/r1',
      'automation/x1',
      'automation-file/bad.yaml',
      'plugin-error/broken',
      'dashboard-token/t1',
      'upgrade/old',
      'plugin-update/speedtest',
    ],
  );
  assert.equal(items[1].href, '#/devices/nas');
  assert.match(items[1].detail, /3 h ago/);
  assert.match(items[3].detail, /node busy/);
  const h = health(items, devices);
  assert.deepEqual(h, { attention: 8, updates: 2, healthy: 2, devices: 3 });
  assert.equal(healthLine(h), '8 need attention · 2 updates · 2 healthy');
});

test('the health line leaves out what is zero', () => {
  assert.equal(healthLine({ attention: 0, updates: 0, healthy: 0, devices: 0 }), 'No devices yet');
  assert.equal(healthLine({ attention: 0, updates: 0, healthy: 41, devices: 41 }), 'All 41 devices healthy');
  assert.equal(healthLine({ attention: 0, updates: 0, healthy: 1, devices: 1 }), '1 device, healthy');
  assert.equal(healthLine({ attention: 1, updates: 0, healthy: 3, devices: 4 }), '1 needs attention · 3 healthy');
  assert.equal(healthLine({ attention: 0, updates: 1, healthy: 2, devices: 2 }), '1 update · 2 healthy');
});

test('a source that is not there adds nothing', () => {
  assert.deepEqual(attentionItems({}, now), []);
});

test('first steps wait for what decides them, and go once all are done', () => {
  assert.equal(firstSteps({ devices: 0, platforms: undefined, automations: [] }), undefined);
  const fresh = firstSteps({ devices: 0, platforms: 0, automations: [{ id: 'new-device-alerts', problems: [] }] });
  assert.deepEqual(
    fresh.map((s) => [s.id, s.done]),
    [
      ['device', false],
      ['integration', false],
      ['automation', false],
    ],
  );
  const half = firstSteps({ devices: 2, platforms: 0, automations: [] });
  assert.deepEqual(
    half.map((s) => s.done),
    [true, false, false],
  );
  assert.deepEqual(firstSteps({ devices: 1, platforms: 1, automations: [{ id: 'mine', problems: [] }] }), []);
});
