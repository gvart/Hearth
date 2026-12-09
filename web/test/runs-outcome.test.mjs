// A run's outcome and its errors in plain words: refusals keep their meaning (never "cannot
// reach"), the raw text stays as details, a denied step reads as not run. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { refusalProblem, stepProblem } from '../src/components/pluginErrors.ts';
import { runOutcome, runStepLabels } from '../src/automations/runlabels.ts';
import { explainError } from '../src/runbooklabels.ts';

const notGranted = 'exec-1: automation.exec by automation/disk-report: dangerous action not granted to this automation: denied by policy';

test('policy, approval, ceiling and exit errors read as sentences of their own kind', () => {
  const cases = [
    [
      'automation.exec by automation/disk-report: dangerous action not granted to this automation: denied by policy',
      'not-granted',
      'Policy does not let this automation take risky actions on its own, so the step was not run.',
    ],
    ['automation.exec by automation/x: approval denied by web/127.0.0.1: denied by policy', 'approval-denied', 'The approval was denied (by admin), so the step was not run.'],
    ['automation.exec by automation/x: approval expired: denied by policy', 'approval-expired', 'Nobody decided the approval in time, so it expired and the step was not run.'],
    [
      'automation.exec by automation/x: approval withdrawn by the requester: context canceled: denied by policy',
      'approval-withdrawn',
      'The approval was withdrawn before anyone decided, so the step was not run.',
    ],
    [
      "run [\"/bin/ls\"] on device nas-box: beyond the device's capability ceiling: denied by policy",
      'ceiling',
      "nas-box's agent does not allow this, so the step was not run.",
    ],
    ['plugin.command by automation/x: this hub runs no plugin lamps: denied by policy', 'policy', 'Policy refused this step, so it was not run: this hub runs no plugin lamps.'],
    ['run ["/bin/false"] on device nas-box: exit status 1', 'exit', 'The command on nas-box failed: it exited with code 1.'],
  ];
  const who = (a) => (a.startsWith('web/') ? 'admin' : a);
  for (const [raw, kind, title] of cases) {
    const p = refusalProblem(raw, 'automation', who);
    assert.equal(p?.kind, kind, raw);
    assert.equal(p?.title, title, raw);
    assert.equal(p?.details, raw);
  }
  // A runbook is named as such.
  assert.match(refusalProblem('x by automation/runbook/r: dangerous action not granted to this automation: denied by policy', 'runbook').title, /this runbook/);
});

test('a refusal or a failed command never reads as a host that cannot be reached', () => {
  const raws = [
    notGranted,
    'automation.webhook by automation/x: approval denied by web/127.0.0.1: denied by policy',
    'automation.webhook by automation/x: approval expired: denied by policy',
    "webhook https://ntfy.lan/x on device pi: beyond the device's capability ceiling: denied by policy",
    // A command's stderr may name a URL or a refused connection: it is still the command's failure.
    'run ["/usr/bin/curl" "http://nas.lan"] on device pi: exit status 7: curl: (7) Failed to connect to nas.lan port 80: dial tcp 10.0.0.2:80: connect: connection refused',
    'automation.exec by automation/x: the admin password was not entered again: denied by policy',
    'automation.exec by automation/x: approval withdrawn by the requester: context canceled: denied by policy',
    'automation.exec by automation/x: needs approval, but it could not be held: database is locked: denied by policy',
    'webhook https://ntfy.lan/x: certificate pin mismatch: x509: certificate signed by unknown authority',
  ];
  for (const raw of raws) {
    const p = stepProblem(raw, 'exec-1');
    assert.doesNotMatch(p.title, /cannot reach|did not answer|does not resolve/i, raw);
    assert.doesNotMatch(p.title, /automation\.exec|automation\/|denied by policy/, raw);
    assert.equal(p.details, raw.startsWith('exec-1: ') ? raw.slice(8) : raw);
  }
  // A withdrawn or unheld approval and a pin mismatch keep their meaning.
  assert.match(stepProblem(raws[6]).title, /withdrawn/);
  assert.match(stepProblem(raws[7]).title, /could not hold/);
  assert.match(stepProblem(raws[8]).title, /does not trust the certificate of ntfy\.lan/);
  // The stderr of a failed command is its hint.
  assert.match(stepProblem(raws[4]).hint ?? '', /^It wrote: curl: \(7\)/);
  // A command that ran and wrote words of a refusal still failed: it was run.
  for (const said of ['denied by policy', 'approval expired', "beyond the device's capability ceiling"]) {
    const p = refusalProblem(`run ["/opt/check.sh"] on device pi: exit status 2: ${said}`);
    assert.equal(p?.kind, 'exit', said);
    assert.equal(p?.title, 'The command on pi failed: it exited with code 2.');
  }
  // A certificate error keeps its meaning.
  assert.match(stepProblem('Get "https://nas.lan/x": tls: failed to verify certificate: x509: certificate signed by unknown authority').title, /does not trust the certificate/);
});

test("a run's error loses its step id and keeps the raw text for Show details", () => {
  const p = stepProblem(notGranted, 'exec-1');
  assert.equal(p.title, 'Policy does not let this automation take risky actions on its own, so the step was not run.');
  assert.equal(p.hint, 'Trust the automation on the Policy page, or have policy ask for approval.');
  assert.equal(p.details, notGranted.slice('exec-1: '.length));
});

test('a run by hand ends with a message of its outcome', () => {
  const steps = [{ id: 'manual-1' }, { id: 'exec-1', error: 'x' }];
  const ok = runOutcome({ status: 'succeeded', steps: [] }, 'Disk report');
  assert.deepEqual([ok.type, ok.header, ok.problem, ok.policy], ['success', 'Run finished: Disk report', undefined, false]);

  const denied = runOutcome({ status: 'denied', error: notGranted, steps }, 'Disk report');
  assert.equal(denied.type, 'error');
  assert.equal(denied.header, 'Disk report was denied');
  assert.match(denied.problem.title, /may not|does not let this automation take risky actions/);
  assert.equal(denied.policy, true);

  // An approver's no is not the risky-actions sentence, and Policy is not the fix.
  const byPerson = runOutcome({ status: 'denied', error: 'exec-1: automation.exec by automation/x: approval denied by web/127.0.0.1: denied by policy', steps }, 'Disk report');
  assert.match(byPerson.problem.title, /^The approval was denied \(by .+\), so the step was not run\.$/);
  assert.doesNotMatch(byPerson.problem.title, /web\/127/);
  assert.equal(byPerson.policy, false);
  const expired = runOutcome({ status: 'denied', error: 'exec-1: automation.exec by automation/x: approval expired: denied by policy', steps }, 'Disk report');
  assert.match(expired.problem.title, /expired/);
  assert.equal(expired.policy, false);

  const failed = runOutcome({ status: 'failed', error: 'exec-1: run ["/bin/false"] on device nas-box: exit status 1', steps }, 'Disk report');
  assert.deepEqual([failed.type, failed.header, failed.problem.title], ['error', 'Run failed: Disk report', 'The command on nas-box failed: it exited with code 1.']);
  // Never "<name> failed".
  assert.doesNotMatch(failed.header, /Disk report failed/);

  assert.equal(runOutcome({ status: 'unknown', steps: [] }, 'x').type, 'warning');
  assert.equal(runOutcome({ status: 'cancelled', steps: [] }, 'x').header, 'Run stopped: x');
});

test('a step policy denied reads as not run, not as done', () => {
  const steps = [
    { id: 'manual-1', type: 'manual', status: 'fired' },
    { id: 'exec-1', type: 'exec', status: 'denied' },
    { id: 'kick', type: 'restart', status: 'denied' },
  ];
  const written = { triggers: [{ id: '', type: 'manual', values: {} }], actions: [{ id: '', type: 'exec', values: {} }, { id: 'kick', type: 'restart', values: { service: 'docker:web' } }] };
  assert.deepEqual(
    runStepLabels(steps, written).map((s) => [s.label, s.status?.label]),
    [
      ['Started by hand', undefined],
      ['Run a command', 'Denied, not run'],
      ['Restart docker:web', 'Denied, not run'],
    ],
  );
});

test('a runbook step leads with the same sentence, the raw error as the detail', () => {
  const raw = 'automation.exec by automation/runbook/fix: dangerous action not granted to this automation: denied by policy';
  const e = explainError(raw);
  assert.match(e.lead, /^Policy does not let this runbook take risky actions on its own, so the step was not run\. Add runbook\/fix to dangerous_automations in the policy/);
  assert.equal(e.detail, raw);
  assert.equal(explainError('run ["/bin/false"] on device pi: exit status 3').lead, 'The command on pi failed: it exited with code 3.');
});
