// Runs and approvals you can trust: what policy will decide before a run, the step an approval
// holds, and a held action's detail as words. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { denialReason, heldSteps, preflight } from '../src/runstatus.ts';
import { actionsKey, detailPairs, planLabel, planValue, preflightDue, splitPending } from '../src/automations/session.ts';
import { approvalFacts, approvalState, approvalTarget, approvalTargetParts, approvalTitle, closedByText } from '../src/approvals.ts';
import { timeLeft } from '../src/format.ts';

test('an approval reads as withdrawn when its requester stopped waiting, old rows too', () => {
  const now = Date.parse('2026-12-08T12:00:00Z');
  const exp = '2026-12-08T14:00:00Z';
  assert.equal(approvalState({ status: 'withdrawn', expires_at: exp, decided_at: '2026-12-08T10:00:14Z', decided_by: 'web/10.0.0.2' }, now), 'withdrawn');
  // A hub before the withdrawn status closed it as expired by "timeout", long before its expiry.
  assert.equal(approvalState({ status: 'expired', expires_at: exp, decided_at: '2026-12-08T12:00:14Z', decided_by: 'timeout' }, now), 'withdrawn');
  // A real expiry is closed at or after its expiry.
  assert.equal(approvalState({ status: 'expired', expires_at: exp, decided_at: '2026-12-08T14:00:00.300Z', decided_by: 'timeout' }, now), 'expired');
  assert.equal(approvalState({ status: 'expired', expires_at: exp, decided_by: 'timeout' }, now), 'expired');
  // Closed early by someone else (a demoted master): still expired.
  assert.equal(approvalState({ status: 'expired', expires_at: exp, decided_at: '2026-12-08T12:00:00Z', decided_by: 'master demoted' }, now), 'expired');
  assert.equal(approvalState({ status: 'pending', expires_at: '2026-12-08T11:59:59Z' }, now), 'expired');
  assert.equal(approvalState({ status: 'pending', expires_at: exp }, now), 'pending');
  assert.equal(approvalState({ status: 'denied', expires_at: exp, decided_at: '2026-12-08T11:00:00Z', decided_by: 'web/10.0.0.2' }, now), 'denied');
});

test('who closed a request reads in words', () => {
  assert.equal(closedByText('withdrawn', 'automation/disk-report'), 'The requester withdrew it');
  assert.equal(closedByText('expired', 'timeout'), 'No one: it expired');
  assert.equal(closedByText('denied', 'web/10.0.0.2'), 'admin (web, 10.0.0.2)');
  assert.equal(closedByText('denied', 'approval_link/10.0.0.4'), 'Approval link from 10.0.0.4');
  assert.equal(closedByText('approved', undefined), '—');
});

test('a request names its target by name when the hub sends one', () => {
  const dev = { action: 'device.revoke', target: '0f926dee926d13e938ec', target_name: 'old-laptop' };
  assert.equal(approvalTarget(dev), 'old-laptop');
  assert.equal(approvalTitle(dev), 'Revoke a device (old-laptop)');
  // An approval link's view has no name: the id stays.
  assert.equal(approvalTarget({ target: '0f926dee926d13e938ec' }), '0f926dee926d13e938ec');
  assert.equal(approvalTitle({ action: 'config.import', target: '' }), 'Change the configuration');
});

test('a held request shows labelled facts, not policy keys', () => {
  assert.deepEqual(approvalFacts({ documents: ['policy', 'notify'] }), [{ label: 'Documents', value: 'policy, notify' }]);
  assert.deepEqual(
    approvalFacts({ run: 'r1', step: 'restart', phase: 'forward', attempt: 1, started_by: 'web/127.0.0.1' }),
    [
      { label: 'Run', value: 'r1' },
      { label: 'Step', value: 'restart' },
      { label: 'Run started by', value: 'admin (web, 127.0.0.1)' },
    ],
  );
  assert.deepEqual(approvalFacts({ phase: 'rollback', attempt: 2 }), [
    { label: 'Phase', value: 'Rolling back' },
    { label: 'Attempt', value: '2' },
  ]);
  // Keys without words still show, as words: nothing the approver should see is hidden.
  assert.deepEqual(approvalFacts({ allow_shell: true, empty: '' }), [{ label: 'Allow shell', value: 'true' }]);
  // A nested value is JSON in code type: a ", " or ": " inside it cannot pass for a separator.
  assert.deepEqual(approvalFacts({ env: { A: 'x, B: y' }, hosts: ['a', 'b'] }), [
    { label: 'Env', value: '{"A":"x, B: y"}', mono: true },
    { label: 'Hosts', value: 'a, b' },
  ]);
  assert.deepEqual(approvalFacts({ steps: [{ id: 's1' }] }), [{ label: 'Steps', value: '[{"id":"s1"}]', mono: true }]);
});

test('an approver reads the target by name and by id: names are not unique', () => {
  assert.deepEqual(approvalTargetParts({ target: '0f926dee', target_name: 'old-laptop' }), { name: 'old-laptop', id: '0f926dee' });
  assert.deepEqual(approvalTargetParts({ target: 'pi', target_name: 'pi' }), { name: 'pi' });
  // An approval link's view has no name.
  assert.deepEqual(approvalTargetParts({ target: '0f926dee' }), { name: '0f926dee' });
});

test('time left reads in hours and minutes', () => {
  const now = Date.parse('2026-12-08T12:00:00Z');
  const at = (s) => new Date(now + s * 1000).toISOString();
  assert.equal(timeLeft(at(7071), now), '1 h 57 min');
  assert.equal(timeLeft(at(7200), now), '2 h');
  assert.equal(timeLeft(at(252), now), '4 min 12 s');
  assert.equal(timeLeft(at(42), now), '42 s');
  assert.equal(timeLeft(at(0), now), 'expired');
  assert.equal(timeLeft('nonsense', now), 'expired');
});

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
