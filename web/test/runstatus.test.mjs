// One set of words for runs and steps, and an automation run's steps as people say them.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { pillOfTone, runStatus } from '../src/runstatus.ts';
import { runStepLabels } from '../src/automations/runlabels.ts';

test('every status the hub records has a word, and the words match the activity log', () => {
  const run = {
    // internal/automation/runtime.go
    succeeded: 'Done',
    skipped: 'Skipped',
    failed: 'Failed',
    denied: 'Denied',
    cancelled: 'Stopped',
    // internal/automation/runbook_state.go
    running: 'Running',
    waiting: 'Waiting for you',
    unknown: 'Outcome unknown',
    stopped: 'Stopped',
    rolling_back: 'Rolling back',
    rollback_failed: 'Rollback failed',
    rolled_back: 'Rolled back',
    // step statuses
    fired: 'Started it',
    ok: 'Done',
    not_met: 'Not met',
    pending: 'Not run',
  };
  for (const [status, label] of Object.entries(run)) {
    assert.equal(runStatus(status).label, label, status);
  }
  assert.equal(runStatus('something_new').label, 'something new');
  assert.equal(pillOfTone(runStatus('failed').tone), 'pill-bad');
  assert.equal(pillOfTone(runStatus('succeeded').tone), 'pill-ok');
});

test('steps without an id are matched by position, as the hub names them (type-N)', () => {
  // internal/automation/load.go: an id-less step is "<type>-<its position in the list>".
  const steps = [
    { id: 'manual-1', type: 'manual', status: 'fired' },
    { id: 'notify-1', type: 'notify', status: 'ok' },
    { id: 'restart-2', type: 'restart', status: 'ok' },
  ];
  const written = {
    triggers: [{ id: '', type: 'manual', values: {} }],
    actions: [
      { id: '', type: 'notify', values: { channel: 'phone' } },
      { id: '', type: 'restart', values: { service: 'docker:jellyfin' } },
    ],
  };
  const got = runStepLabels(steps, written);
  assert.deepEqual(
    got.map((s) => s.label),
    ['Started by hand', 'Sent to phone', 'Restarted docker:jellyfin'],
  );
  assert.equal(got[1].status, undefined);
});

test('a step that failed says so; an action with its own id is matched by it', () => {
  const steps = [
    { id: 'up', type: 'http', status: 'fired' },
    { id: 'kick', type: 'restart', status: 'failed' },
    { id: 'log-2', type: 'log', status: 'cancelled' },
  ];
  const actions = [
    { id: 'kick', type: 'restart', values: { service: 'docker:grafana' } },
    { id: '', type: 'log', values: {} },
  ];
  const got = runStepLabels(steps, { triggers: [{ id: 'up', type: 'http', values: { url: 'http://grafana.lan' } }], actions });
  assert.deepEqual(
    got.map((s) => [s.label, s.status?.label]),
    [
      ['http://grafana.lan stopped answering', undefined],
      ['Restarted docker:grafana', 'Failed'],
      ['Wrote a log line', 'Stopped'],
    ],
  );
});

test('an unknown step type uses the label it is given', () => {
  const got = runStepLabels([{ id: 'x-1', type: 'kube_drain', status: 'ok' }], { triggers: [], actions: [] }, (t) => (t === 'kube_drain' ? 'Drain a node' : t));
  assert.equal(got[0].label, 'Drain a node');
});

test('the trigger as written says what happened', () => {
  const steps = [
    { id: 'device-1', type: 'device', status: 'fired' },
    { id: 'notify-1', type: 'notify', status: 'ok' },
  ];
  const written = {
    triggers: [{ id: '', type: 'device', values: { to: 'offline' } }],
    actions: [{ id: '', type: 'notify', values: { channel: 'phone' } }],
  };
  assert.deepEqual(
    runStepLabels(steps, written).map((s) => s.label),
    ['A device went offline', 'Sent to phone'],
  );
  written.triggers[0].values.device = 'nas-pi';
  assert.equal(runStepLabels(steps, written)[0].label, 'nas-pi went offline');
  const metric = runStepLabels([{ id: 'm', type: 'metric', status: 'fired' }], {
    triggers: [{ id: 'm', type: 'metric', values: { metric: 'disk', device: 'nas', above: '90' } }],
    actions: [],
  });
  assert.equal(metric[0].label, 'Disk on nas above 90');
});

test('a plugin command step reads as the audit log names it, and by its type when the plugin is not known', () => {
  const names = {
    label: (p) => (p === 'go-wasm-lamp' ? 'Lamps' : undefined),
    command: (_, c) => ({ turn_on: 'Turn on', blink: 'Blink twice' })[c],
    device: (_, id) => ({ porch: 'Porch' })[id],
  };
  const steps = [
    { id: 'manual-1', type: 'manual', status: 'fired' },
    { id: 'plugin_command-1', type: 'plugin_command', status: 'ok' },
    { id: 'plugin_command-2', type: 'plugin_command', status: 'ok' },
    { id: 'plugin_command-3', type: 'plugin_command', status: 'ok' },
    { id: 'plugin_command-4', type: 'plugin_command', status: 'failed' },
  ];
  const written = {
    triggers: [{ id: '', type: 'manual', values: {} }],
    actions: [
      { id: '', type: 'plugin_command', values: { plugin: 'go-wasm-lamp', command: 'turn_on', device: 'porch' } },
      { id: '', type: 'plugin_command', values: { plugin: 'go-wasm-lamp', command: 'blink' } },
      { id: '', type: 'plugin_command', values: { plugin: 'go-wasm-lamp', command: 'gone', device: 'attic' } },
      { id: '', type: 'plugin_command', values: { plugin: 'old-plugin', command: 'turn_on', device: 'porch' } },
    ],
  };
  const typeLabel = (t) => (t === 'plugin_command' ? 'Run a plugin command' : t);
  assert.deepEqual(
    runStepLabels(steps, written, typeLabel, names).map((s) => [s.label, s.status?.label]),
    [
      ['Started by hand', undefined],
      ['Turned on Porch (Lamps)', undefined],
      ['Ran Blink twice (Lamps)', undefined],
      ['Ran gone on attic (Lamps)', undefined],
      ['Run a plugin command', 'Failed'],
    ],
  );
  // Without the hub's plugins: the type, as before.
  assert.equal(runStepLabels(steps, written, typeLabel)[1].label, 'Run a plugin command');
});
