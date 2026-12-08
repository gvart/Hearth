// Runs and approvals you can trust: what policy will decide before a run, the step an approval
// holds, and a held action's detail as words. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { denialReason, heldSteps, preflight } from '../src/runstatus.ts';
import { actionsKey, detailPairs, planLabel, planValue, preflightDue, splitPending } from '../src/automations/session.ts';

test('preflight splits the steps policy denies from those it holds', () => {
  const p = preflight([
    { label: 'Step 1: Ask', decision: undefined },
    { label: 'Step 2: Run a command', decision: 'deny', reason: 'dangerous action not granted to this automation' },
    { label: 'Step 3: Restart', decision: 'confirm' },
    { label: 'Step 4: Notify', decision: 'allow' },
  ]);
  assert.deepEqual(
    p.denied.map((s) => s.label),
    ['Step 2: Run a command'],
  );
  assert.deepEqual(
    p.held.map((s) => s.label),
    ['Step 3: Restart'],
  );
  assert.deepEqual(preflight([]), { denied: [], held: [] });
});

test('a denial reads as words, not as the hub error', () => {
  assert.equal(
    denialReason('run: automation.exec by automation/x: dangerous action not granted to this automation: denied by policy', 'runbook'),
    'policy does not let this runbook take risky actions on its own',
  );
  assert.equal(
    denialReason('dangerous actions by automation are denied by the policy configuration', 'runbook'),
    'policy does not let this runbook take risky actions on its own',
  );
  assert.equal(denialReason(undefined, 'automation'), 'policy does not let this automation take risky actions on its own');
  assert.match(denialReason("exec /bin/x on device pi: beyond the device's capability ceiling", 'runbook'), /capability ceiling/);
  assert.equal(denialReason('automations may not do this: denied by policy', 'automation'), 'automations may not do this');
});

test('an approval holds the step of its run named in its detail', () => {
  const held = heldSteps(
    [
      { id: 'a1', detail: { run: 'r1', step: 'reboot' } },
      { id: 'a2', detail: { run: 'r2', step: 'reboot' } },
      { id: 'a3', detail: { file: 'x.yaml' } },
    ],
    'r1',
  );
  assert.deepEqual([...held], [['reboot', 'a1']]);
});

test('a held command or service is named for what it is', () => {
  assert.equal(planLabel('automation.exec'), 'Command');
  assert.equal(planLabel('automation.restart'), 'Service');
  assert.equal(planLabel('automation.apply'), 'Plan');
  assert.equal(planValue('automation.restart', 'restart systemd:x.service'), 'systemd:x.service');
  assert.equal(planValue('automation.exec', '/usr/bin/df -h'), '/usr/bin/df -h');
});

test('the rest of the detail reads as label and text, never JSON', () => {
  assert.deepEqual(detailPairs({ run: 'abc', step: 'disk', trigger: 'schedule-1', attempt: 2, args: { replicas: 3 }, empty: '' }), [
    { label: 'Run', value: 'abc' },
    { label: 'Step', value: 'disk' },
    { label: 'Trigger', value: 'schedule-1' },
    { label: 'Attempt', value: '2' },
    { label: 'Arguments', value: 'replicas: 3' },
  ]);
});

test('a pending approval whose time ran out is history, not waiting', () => {
  const now = Date.parse('2026-12-08T12:00:00Z');
  const live = { status: 'pending', expires_at: '2026-12-08T12:05:00Z' };
  const lapsed = { status: 'pending', expires_at: '2026-12-08T11:59:59Z' };
  const atNow = { status: 'pending', expires_at: '2026-12-08T12:00:00Z' };
  assert.deepEqual(splitPending([live, lapsed, atNow], now), { waiting: [live], lapsed: [lapsed, atNow] });
});

test('a save checks its actions against policy again only when they changed', () => {
  const a = 'id: x\ntriggers: [{type: schedule, cron: "* * * * *"}]\nactions:\n  - {type: exec, device: pi, command: [/bin/df]}\n';
  assert.equal(preflightDue('x', a), true);
  assert.equal(preflightDue('x', a.replace('id: x', 'id: x\ndescription: d')), false);
  assert.equal(preflightDue('x', a.replace('/bin/df', '/bin/ls')), true);
  assert.equal(preflightDue('y', a), true);
  assert.equal(actionsKey('a: [unclosed'), 'a: [unclosed');
});
