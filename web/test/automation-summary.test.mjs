// The one-line summaries of the visual editor's collapsed step cards. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readAutomation, stepSpecs } from '../src/automations/model.ts';
import { listWords, missingFields, stepSummary } from '../src/automations/summary.ts';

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
  - type: kube_scale
    cluster: lab
    kind: deployment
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
    'When you run it from the UI, the CLI or MCP',
    'Not set up yet',
  ]);
  const a = model.model.blocks.actions.map(stepSummary);
  assert.deepEqual(a, ['hello from Hearth', 'To phone: Pi down', 'systemctl restart x on pi5', 'tell the NAS', 'deployment web/shop to 3']);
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
