// Home: the health line, the "Needs attention" inbox and the first steps. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { attentionItems, connectedPlatforms, firstSteps, health, healthLine, platformHealthOf, returningHome, runErrorText } from '../src/home.ts';
import { platformRows, platformSummary, pluginPlatformCards } from '../src/platforms.ts';
import { overviewKpis, recentRuns } from '../src/homeoverview.ts';
import { deviceCounts } from '../src/devices.ts';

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
        { id: 'r4', runbook_id: 'ask', status: 'waiting', awaiting: 'go', started_at: ago(min), updated_at: ago(min), started_by: 'web/127.0.0.1' },
        // Stopped for good by an operator: finished, nothing to look at.
        {
          id: 'r6',
          runbook_id: 'halted',
          status: 'stopped',
          started_at: ago(min * 3),
          updated_at: ago(min * 2),
          finished_at: ago(min * 2),
        },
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
  // Raw errors go behind Show details; the line says it in plain words.
  assert.equal(items[3].title, 'Run failed: Runbook drain');
  assert.equal(items[3].detail, '2 days ago: A step failed.');
  assert.equal(items[3].raw, 'node busy');
  // An approval reads as what it asks to do, on the device's name, asked by whom.
  assert.equal(items[0].title, 'Run a program on pi: waiting for approval');
  assert.equal(items[0].detail, 'Requested by Automation x 5 min ago');
  assert.equal(items[2].detail, 'Started just now by admin');
  assert.equal(items.find((i) => i.key === 'plugin-error/broken').raw, 'no memory');
  const h = health(items, deviceCounts(devices, [], []));
  assert.deepEqual(h, {
    attention: 8,
    updates: 2,
    healthy: 2,
    devices: 3,
    counts: { approval: 1, offline: 1, answer: 1, 'failed-runbook': 1, 'failed-automation': 1, file: 1, plugin: 1, token: 1, update: 2 },
  });
  assert.equal(
    healthLine(h),
    '1 device offline · 1 automation failing · 1 runbook failing · 1 approval waiting · 1 runbook waiting for you · 1 automation file broken · 1 plugin stopped · 1 token expiring · 2 updates · 2 devices healthy',
  );
});

test('the health line counts devices and runs apart, and leaves out what is zero', () => {
  const h = (counts, healthy, devices) => ({
    attention: Object.entries(counts).filter(([g]) => g !== 'update').reduce((n, [, c]) => n + c, 0),
    updates: counts.update ?? 0,
    healthy,
    devices,
    counts,
  });
  assert.equal(healthLine(h({}, 0, 0)), 'No devices yet');
  assert.equal(healthLine(h({}, 41, 41)), 'All 41 devices healthy');
  assert.equal(healthLine(h({}, 1, 1)), '1 device, healthy');
  assert.equal(healthLine(h({ offline: 1, 'failed-automation': 1 }, 1, 2)), '1 device offline · 1 automation failing · 1 device healthy');
  assert.equal(healthLine(h({ offline: 2 }, 0, 2)), '2 devices offline');
  assert.equal(healthLine(h({ update: 1 }, 2, 2)), '1 update · 2 devices healthy');
  assert.equal(healthLine(h({ approval: 2 }, 0, 0)), '2 approvals waiting');
});

test('a source that is not there adds nothing', () => {
  assert.deepEqual(attentionItems({}, now), []);
});

test('first steps wait for what decides them, and go once all are done', () => {
  assert.equal(firstSteps({ devices: 0, channels: 0, platforms: undefined, automations: [] }), undefined);
  assert.equal(firstSteps({ devices: 0, platforms: 0, automations: [] }), undefined, 'channels still loading');
  const fresh = firstSteps({ devices: 0, channels: 0, platforms: 0, automations: [{ id: 'new-device-alerts', problems: [] }] });
  assert.deepEqual(
    fresh.map((s) => [s.id, s.done]),
    [
      ['device', false],
      ['notify', false],
      ['integration', false],
      ['automation', false],
    ],
  );
  const half = firstSteps({ devices: 2, channels: 1, platforms: 0, automations: [] });
  assert.deepEqual(
    half.map((s) => s.done),
    [true, true, false, false],
  );
  assert.deepEqual(firstSteps({ devices: 1, channels: 1, platforms: 1, automations: [{ id: 'mine', problems: [] }] }), []);
});

test('a hub plugin platform that is set up counts as connected in the first steps', () => {
  const view = (over) => ({ name: 'pihole', version: '0.1.0', tier: 'official', kinds: ['integration', 'discovery-source'], protocol: 2, instances: 'many', settings: true, configured: 0, commands: [], ...over });
  const runtime = [{ name: 'pihole', state: 'running', devices: [] }];
  // Turned on but not set up yet: the step is still to do.
  const fresh = connectedPlatforms(pluginPlatformCards([view()], runtime));
  assert.equal(fresh, 0);
  assert.equal(firstSteps({ devices: 1, channels: 0, platforms: fresh, automations: [] }).find((s) => s.id === 'integration').done, false);
  // Its URL filled in: done.
  const set = connectedPlatforms(pluginPlatformCards([view({ configured: 1 })], runtime));
  assert.equal(set, 1);
  assert.equal(firstSteps({ devices: 1, channels: 0, platforms: set, automations: [] }).find((s) => s.id === 'integration').done, true);
  // A notifier is no platform.
  assert.equal(connectedPlatforms(pluginPlatformCards([view({ name: 'ntfy', kinds: ['notifier'], configured: 1 })], [])), 0);
  // Still loading: undefined, so the steps never flash.
  assert.equal(connectedPlatforms(undefined), undefined);
});

test('the notify step is done once a channel exists, and sends the viewer to the notify flow and back', () => {
  const none = firstSteps({ devices: 1, channels: 0, platforms: 0, automations: [] }).find((s) => s.id === 'notify');
  assert.equal(none.done, false);
  assert.equal(none.href, '#/integrations/connect?category=notify&return=%23%2F');
  const some = firstSteps({ devices: 1, channels: 2, platforms: 0, automations: [] }).find((s) => s.id === 'notify');
  assert.equal(some.done, true);
  // A link with a query gets "&", one without gets "?".
  assert.equal(returningHome('#/x'), '#/x?return=%23%2F');
});

test('a run error reads in plain words, never as policy ids or Go wrapping', () => {
  for (const [raw, want] of [
    [
      'run: automation.exec by automation/disk-report: dangerous action not granted to this automation: denied by policy',
      'Policy denied a risky step: trust this automation on the Policy page, or have it ask for approval.',
    ],
    ['run: device.restart: denied by policy', 'Policy denied a step.'],
    ['exec on pi: agent not connected', 'The device was not connected.'],
    ['context deadline exceeded', 'A step took too long.'],
    ['exit status 1', 'A step failed.'],
  ]) {
    assert.equal(runErrorText(raw), want, raw);
    assert.doesNotMatch(runErrorText(raw), /automation\.exec|automation\/|:\s*denied by policy/);
  }
});

test('the overview counts devices without the revoked, what Needs attention lists as failing, approvals and erring platforms', () => {
  const src = {
    devices: [device('a', 'online'), device('b', 'online'), device('c', 'offline'), device('d', 'revoked')],
    approvals: [{ id: 'x', status: 'pending', action: 'device.exec', actor_kind: 'web', actor_id: '', created_at: ago(min) }],
    runbookRuns: [
      { id: 'r1', runbook_id: 'rb', status: 'failed', started_at: ago(2 * 60 * min), updated_at: ago(60 * min), finished_at: ago(60 * min) },
      { id: 'r2', runbook_id: 'rb', status: 'failed', started_at: ago(2 * day), updated_at: ago(2 * day), finished_at: ago(2 * day) },
    ],
    // One automation that failed twice is one automation failing.
    automationRuns: [
      { id: 'a1', automation_id: 'au', status: 'failed', started_at: ago(10 * min), finished_at: ago(9 * min), trigger_id: 't', steps: [] },
      { id: 'a0', automation_id: 'au', status: 'failed', started_at: ago(30 * min), finished_at: ago(29 * min), trigger_id: 't', steps: [] },
      { id: 'b1', automation_id: 'ok', status: 'succeeded', started_at: ago(5 * min), finished_at: ago(4 * min), trigger_id: 't', steps: [] },
    ],
    platforms: [
      { name: 'pihole', label: 'Pi-hole', setUp: true, error: true, raw: 'Get "http://127.0.0.1:9/api": dial tcp 127.0.0.1:9: connect: connection refused', href: '#/p/pihole' },
      { name: 'kube', label: 'Kubernetes', setUp: true, error: false, href: '#/p/kube' },
      { name: 'talos', label: 'Talos', setUp: false, error: true, href: '#/p/talos' },
    ],
  };
  const items = attentionItems(src, now);
  const kpis = overviewKpis({ ...src, items });
  const by = Object.fromEntries(kpis.map((k) => [k.id, k]));
  assert.equal(by.devices.value, 2);
  assert.equal(by.devices.detail, '1 offline');
  assert.equal(by.devices.tone, 'attention');
  assert.equal(by.devices.href, '#/devices?status=offline', 'the figure opens the list filtered to what it counts');
  // The figure, the health line and the inbox count the same thing.
  assert.equal(by.runs.value, 2);
  assert.equal(by.runs.detail, '1 automation · 1 runbook');
  assert.equal(items.filter((i) => i.group === 'failed-automation' || i.group === 'failed-runbook').length, by.runs.value);
  assert.match(healthLine(health(items, deviceCounts(src.devices, [], []))), /1 automation failing · 1 runbook failing/);
  assert.equal(by.runs.href, '#/automations');
  assert.equal(by.approvals.value, 1);
  assert.equal(by.approvals.href, '#/approvals');
  assert.equal(by.platforms.value, 1, 'a platform not set up is not counted');
  assert.equal(by.platforms.detail, '1 connected', 'Connected only, as Platforms says it');
  const platform = items.filter((i) => i.group === 'platform');
  assert.equal(platform.length, by.platforms.value, 'Needs attention lists the platforms the figure counts');
  assert.equal(platform[0].title, 'Pi-hole cannot be read');
  assert.equal(platform[0].href, '#/p/pihole');
  assert.match(platform[0].raw, /connection refused/);
  assert.doesNotMatch(platform[0].detail, /dial tcp/);
  assert.match(healthLine(health(items, deviceCounts(src.devices, [], []))), /1 platform with an error/);
  for (const k of kpis) {
    assert.ok(k.href.startsWith('#/'), k.id);
  }
});

test('a platform whose plugin stopped is listed once, as the platform', () => {
  const items = attentionItems(
    {
      plugins: [{ name: 'pihole', version: '1.0.0', error: 'crashed' }],
      platforms: [{ name: 'pihole', label: 'Pi-hole', setUp: true, error: true, raw: 'crashed', href: '#/p/pihole' }],
    },
    now,
  );
  assert.deepEqual(
    items.map((i) => i.key),
    ['platform/pihole'],
  );
});

test('automations and runbooks read by their name, their id beside it', () => {
  const items = attentionItems(
    {
      automations: [{ id: 'check-fail', file: 'check-fail.yaml', description: 'Check a dead port', problems: [] }],
      runbooks: [{ id: 'drain', description: 'Drain a node', steps: 2 }],
      approvals: [{ id: 'p', action: 'automation.exec', target: '', actor_kind: 'automation', actor_id: 'check-fail', created_at: ago(5 * min) }],
      automationRuns: [{ id: 'x', automation_id: 'check-fail', status: 'failed', error: 'exit status 1', started_at: ago(min), finished_at: ago(min) }],
      runbookRuns: [
        { id: 'r', runbook_id: 'drain', status: 'failed', started_at: ago(min), updated_at: ago(min), finished_at: ago(min) },
        { id: 'w', runbook_id: 'drain', status: 'waiting', awaiting: 'go', started_at: ago(min * 2), updated_at: ago(min), started_by: 'web/127.0.0.1' },
      ],
    },
    now,
  );
  const of = (key) => items.find((i) => i.key === key);
  assert.equal(of('approval/p').detail, 'Requested by Check a dead port (automation check-fail) 5 min ago');
  assert.equal(of('automation/x').title, 'Run failed: Check a dead port');
  assert.equal(of('automation/x').detail, 'Automation check-fail · just now: A step failed.');
  assert.equal(of('runbook/r').title, 'Run failed: Drain a node');
  assert.equal(of('runbook-wait/w').title, 'Drain a node is waiting for you');
  assert.match(of('runbook-wait/w').detail, /^Runbook drain · Started/);
});

test('a source not loaded has no figure, never a zero', () => {
  const kpis = overviewKpis({});
  for (const k of kpis) {
    assert.equal(k.value, undefined, k.id);
    assert.equal(k.tone, 'calm', k.id);
  }
  const calm = Object.fromEntries(
    overviewKpis({ devices: [device('a', 'online')], runbookRuns: [], automationRuns: [], approvals: [], platforms: [], items: [] }).map((k) => [k.id, k]),
  );
  assert.equal(calm.devices.detail, 'of 1');
  assert.equal(calm.devices.href, '#/devices');
  assert.equal(calm.runs.value, 0);
  assert.equal(calm.runs.detail, 'No automation or runbook');
});

test('failing runbooks only send the figure to Runbooks', () => {
  const src = { runbookRuns: [{ id: 'r', runbook_id: 'rb', status: 'rollback_failed', started_at: ago(min), updated_at: ago(min) }], automationRuns: [] };
  const kpis = overviewKpis({ ...src, items: attentionItems(src, now) });
  assert.equal(kpis.find((k) => k.id === 'runs').href, '#/runbooks');
});

test('recent runs are the newest first, across automations and runbooks, by name where they have one', () => {
  const runs = recentRuns(
    {
      runbookRuns: [{ id: 'r1', runbook_id: 'check-nas', status: 'succeeded', started_at: ago(30 * min) }],
      automationRuns: [
        { id: 'a1', automation_id: 'nightly', status: 'failed', started_at: ago(10 * min) },
        { id: 'a0', status: 'failed', started_at: ago(min) },
      ],
      automations: [{ id: 'nightly', description: 'Nightly backup' }],
    },
    5,
  );
  assert.deepEqual(
    runs.map((r) => [r.kind, r.name, r.id, r.href]),
    [
      ['Automation', 'Nightly backup', 'nightly', '#/automations/edit/nightly'],
      ['Runbook', 'check-nas', undefined, '#/runbooks/run/r1'],
    ],
  );
});

test('Home counts platforms with errors as Platforms does, from the same rows', () => {
  const view = (name, over = {}) => ({ name, version: '1.0.0', tier: 'official', kinds: ['integration'], protocol: 2, instances: 'many', settings: true, configured: 1, commands: [{ name: 'status', class: 'read' }], ...over });
  const at = '2026-12-08T10:00:00Z';
  const views = [
    view('pihole'),
    view('stopped'),
    view('crashed'),
    view('gone'),
    view('revoked', { revoked: 'bad release' }),
    view('kube', { configured: 2 }),
    view('fine'),
    view('fresh', { configured: 0 }),
  ];
  const runtime = [
    { name: 'pihole', state: 'running', devices: [], instances: [{ id: 'default', health: { status: 'error', error: 'connection refused', command: 'status', at } }] },
    // Stopped with no error text: Platforms says Error, as it does not run.
    { name: 'stopped', state: 'stopped', devices: [] },
    { name: 'crashed', state: 'stopped', error: 'exit status 1', devices: [] },
    { name: 'revoked', state: 'running', devices: [] },
    {
      name: 'kube',
      state: 'running',
      devices: [],
      instances: [
        { id: 'lab', health: { status: 'ok', command: 'status', at } },
        { id: 'prod', health: { status: 'error', error: 'token expired', command: 'status', at } },
      ],
    },
    { name: 'fine', state: 'running', devices: [], instances: [{ id: 'default', health: { status: 'ok', command: 'status', at } }] },
  ];
  const rows = platformRows(views, runtime);
  const platforms = platformHealthOf(rows);
  const kpi = overviewKpis({ platforms }).find((k) => k.id === 'platforms');
  const bad = rows.filter((r) => r.status === 'error' || r.status === 'unreachable').length;
  assert.equal(bad, 6);
  assert.match(platformSummary(rows), /6 with errors/);
  assert.equal(kpi.value, bad, 'the figure is what Platforms counts');
  assert.equal(kpi.detail, `${String(rows.filter((r) => r.status === 'connected').length)} connected`);
  assert.match(platformSummary(rows), new RegExp(`^${kpi.detail} · `), 'the same "N connected" as Platforms');
  const items = attentionItems({ platforms }, Date.parse(at));
  assert.deepEqual(
    items.filter((i) => i.group === 'platform').map((i) => i.key).sort(),
    ['platform/crashed', 'platform/gone', 'platform/kube', 'platform/pihole', 'platform/revoked', 'platform/stopped'],
    'Needs attention lists each plugin in error once',
  );
  const kube = platforms.find((p) => p.name === 'kube');
  assert.equal(kube.raw, 'token expired');
  assert.equal(kube.href, '#/integrations/plugins/kube/prod');
});


test("Home's platform figures match Platforms' summary with every row status", () => {
  const view = (name, over = {}) => ({ name, version: '1.0.0', tier: 'official', kinds: ['integration'], protocol: 2, instances: 'many', settings: true, configured: 1, commands: [{ name: 'status', class: 'read' }], ...over });
  const at = '2026-12-08T10:00:00Z';
  const views = [view('ok'), view('err'), view('down'), view('starting'), view('unchecked'), view('unset', { configured: 0 })];
  const runtime = [
    { name: 'ok', state: 'running', devices: [], instances: [{ id: 'default', health: { status: 'ok', command: 'status', at } }] },
    { name: 'err', state: 'running', devices: [], instances: [{ id: 'default', health: { status: 'error', error: 'refused', command: 'status', at } }] },
    { name: 'down', state: 'stopped', error: 'exit status 1', devices: [] },
    { name: 'starting', state: 'starting', devices: [] },
    { name: 'unchecked', state: 'running', devices: [], instances: [{ id: 'default' }] },
  ];
  const rows = platformRows(views, runtime);
  assert.deepEqual(
    rows.map((r) => r.status).sort(),
    ['connected', 'connecting', 'error', 'unchecked', 'unreachable', 'unset'],
  );
  const kpi = overviewKpis({ platforms: platformHealthOf(rows) }).find((k) => k.id === 'platforms');
  assert.equal(platformSummary(rows), '1 connected · 2 with errors · 1 not set up');
  assert.equal(kpi.value, 2);
  assert.equal(kpi.detail, '1 connected');
});
