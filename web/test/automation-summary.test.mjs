// The one-line summaries of the visual editor's collapsed step cards. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readAutomation, stepSpecs } from '../src/automations/model.ts';
import { firstMissing, listWords, missingFields, stepSummary } from '../src/automations/summary.ts';

const file = `id: summaries
triggers:
  - type: device
    device: pi5
    to: offline
  - type: http
    url: https://nas.lan
    from: pi4
  - type: schedule
    cron: "0 3 * * *"
  - type: manual
  - type: device
actions:
  - type: log
    message: |
      hello
      from Hearth
  - type: notify
    channel: phone
    title: Pi down
  - type: exec
    device: pi5
    command: [systemctl, restart, x]
  - type: webhook
    description: tell the NAS
  - type: plugin_command
    plugin: kubernetes
    command: scale_workload
    args:
      kind: Deployment
      namespace: web
      name: shop
      replicas: 3
`;

const model = readAutomation(file);

test('the file reads', () => {
  assert.equal(model.ok, true);
});

test('each step is one line in plain words', () => {
  const t = model.model.blocks.triggers.map(stepSummary);
  assert.deepEqual(t, [
    'pi5 goes offline',
    'https://nas.lan fails from pi4',
    'On the schedule 0 3 * * *',
    'Starts only when run by hand',
    'Not set up yet',
  ]);
  const a = model.model.blocks.actions.map((b) => stepSummary(b));
  assert.deepEqual(a, ['hello from Hearth', 'To phone: Pi down', 'systemctl restart x on pi5', 'tell the NAS', 'kubernetes scale_workload']);
});

test('every step type has a summary or a fallback, never an empty line', () => {
  for (const section of ['triggers', 'actions']) {
    for (const [type, spec] of Object.entries(stepSpecs[section])) {
      const block = { kind: 'step', index: 0, type, spec, id: '', description: '', values: {}, extras: [] };
      assert.ok(stepSummary(block).length > 0, type);
    }
  }
});

test('long values are cut to one line', () => {
  const spec = stepSpecs.actions.log;
  const s = stepSummary({ kind: 'step', index: 0, type: 'log', spec, id: '', description: '', values: { message: 'x'.repeat(300) }, extras: [] });
  assert.ok(s.length <= 90 && s.endsWith('…'));
});

test('missing required fields are named', () => {
  const empty = model.model.blocks.triggers[4];
  assert.deepEqual(missingFields(empty), ['Goes']);
  assert.deepEqual(missingFields(model.model.blocks.triggers[0]), []);
  assert.equal(listWords(['A']), 'A');
  assert.equal(listWords(['A', 'B', 'C']), 'A, B and C');
});

test('the first incomplete step is named, for a Save that is off', () => {
  assert.equal(firstMissing(model.model), 'Fill in Goes for trigger 5');
  const noChannel = readAutomation(
    'id: x\ntriggers:\n  - type: manual\nactions:\n  - type: log\n    message: hi\n  - type: notify\n    message: down\n',
  );
  assert.equal(firstMissing(noChannel.model), 'Pick a channel for action 2');
  const done = readAutomation('id: x\ntriggers:\n  - type: manual\nactions:\n  - type: log\n    message: hi\n');
  assert.equal(firstMissing(done.model), undefined);
});

test('a plugin command reads in the words of its pickers, and as written when the plugin is not known', () => {
  const spec = stepSpecs.actions.plugin_command;
  const step = (values) => ({ kind: 'step', index: 0, type: 'plugin_command', spec, id: '', description: '', values, extras: [] });
  const plugins = [
    {
      name: 'go-wasm-lamp',
      title: 'Lamps',
      commands: [{ name: 'turn_on', description: 'Turn the lamp on.' }, { name: 'status' }],
      devices: [{ id: 'porch', name: 'Porch' }],
    },
  ];
  const lamp = { plugin: 'go-wasm-lamp', command: 'turn_on', device: 'porch' };
  assert.equal(stepSummary(step(lamp), plugins), 'Lamps: Turn the lamp on · Porch');
  assert.equal(stepSummary(step({ ...lamp, device: '' }), plugins), 'Lamps: Turn the lamp on');
  assert.equal(stepSummary(step({ ...lamp, command: 'status' }), plugins), 'Lamps: Status · Porch');
  // A command the plugin does not declare, a device it does not report and a template read as written.
  assert.equal(stepSummary(step({ ...lamp, command: 'blink' }), plugins), 'Lamps: blink · Porch');
  assert.equal(stepSummary(step({ ...lamp, device: 'attic' }), plugins), 'Lamps: Turn the lamp on · attic');
  assert.equal(stepSummary(step({ ...lamp, device: '{{ .Trigger.Target }}' }), plugins), 'Lamps: Turn the lamp on · {{ .Trigger.Target }}');
  // No title: the plugin's own name. Not installed, or not loaded yet: the ids.
  assert.equal(stepSummary(step(lamp), [{ ...plugins[0], title: undefined }]), 'go-wasm-lamp: Turn the lamp on · Porch');
  assert.equal(stepSummary(step(lamp), []), 'go-wasm-lamp turn_on on porch');
  assert.equal(stepSummary(step(lamp)), 'go-wasm-lamp turn_on on porch');
});
