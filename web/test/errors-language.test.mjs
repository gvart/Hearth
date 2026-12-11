// Error language of round 7 (S1): a cluster that cannot record a plugin's start, one verb for exec,
// refusals in the runbook run log, and a denied step. Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  clusterDownPluginsText,
  errorSummary,
  isClusterDown,
  pluginProblem,
  splitClusterDown,
  stepProblem,
} from '../src/components/pluginErrors.ts';
import { entryActionLabel, outcomeOf, requestLabel, runLogText } from '../src/audit.ts';
import { runStatus, stepStatus } from '../src/runstatus.ts';

const pluginStart =
  'start plugin ntfy: plugin.start refused, nothing was run: its audit entry could not be written (a hub cluster refuses every action while most of its hubs are unreachable): audit plugin.start: append audit plugin.start: apply append_audit: 1 of 2 replicas reachable, 2 needed: cluster unavailable: too few replicas reachable';

test('a cluster that cannot record a write reads as a hub of the cluster down, never as cannot reach', () => {
  assert.ok(isClusterDown(pluginStart));
  assert.ok(isClusterDown('apply append_audit: 1 of 3 replicas reachable, 2 needed'));
  // A platform plugin's own cluster is not the hub cluster.
  assert.ok(!isClusterDown('kubernetes: cluster unavailable'));
  assert.ok(!isClusterDown('cluster_unavailable'));
  assert.ok(!isClusterDown('dial tcp 127.0.0.1:9: connect: connection refused'));
  const want = "Another hub of the cluster can't be reached, so the cluster refused this and nothing was done.";
  assert.equal(errorSummary(pluginStart, 'ntfy'), want);
  assert.equal(pluginProblem(pluginStart, 'ntfy').title, want);
  assert.equal(pluginProblem(pluginStart, 'ntfy').details, pluginStart);
  const step = stepProblem(`notify-1: ${pluginStart}`, 'notify-1');
  assert.equal(step.title, want);
  assert.equal(step.hint, 'See Cluster.');
  // A replica that answers with connection refused is still the cluster's refusal.
  assert.equal(errorSummary('apply: 1 of 2 replicas reachable, 2 needed: dial tcp 10.0.0.2:7444: connect: connection refused'), want);
});

test('refusals, certificates, pins, expired approvals and exit statuses keep their meaning beside cluster words', () => {
  const cases = [
    // A policy denial whose reason quotes the cluster.
    ['automation.exec by automation/x: dangerous action not granted: denied by policy (cluster unavailable)', /^Policy does not let/],
    ['approval expired: denied by policy: too few replicas reachable', /^Nobody decided the approval in time/],
    // A command whose stderr says the cluster words.
    ['device nas-box: exit status 3: cluster unavailable: too few replicas reachable', /^The command on nas-box failed: it exited with code 3\./],
    // A certificate the hub does not trust on the way to a replica.
    ['apply: 1 of 2 replicas reachable, 2 needed: x509: certificate signed by unknown authority', /does not trust the certificate/],
    ['apply: 1 of 2 replicas reachable: pin mismatch for https://10.0.0.2:7444', /does not trust the certificate/],
  ];
  for (const [raw, want] of cases) {
    const p = stepProblem(raw);
    assert.match(p.title, want, raw);
    assert.doesNotMatch(p.title, /cannot reach|can't be reached/i, raw);
    assert.equal(p.details, raw);
  }
  assert.match(errorSummary('apply: 1 of 2 replicas reachable: x509: certificate has expired'), /does not trust the certificate/);
  assert.equal(errorSummary('plugin.start denied by policy: too few replicas reachable'), 'plugin.start denied by policy: too few replicas reachable');
});

test('plugins the cluster keeps from starting are one message, with a count and the hub that is down', () => {
  const failing = [
    { name: 'ntfy', state: 'restarting', error: pluginStart },
    { name: 'pihole', state: 'restarting', error: pluginStart.replaceAll('ntfy', 'pihole') },
    { name: 'k8s', state: 'failed', error: 'x509: certificate signed by unknown authority' },
    { name: 'kubernetes', state: 'failed', error: 'kubernetes: cluster unavailable' },
  ];
  const { cluster, other } = splitClusterDown(failing);
  assert.deepEqual(
    cluster.map((p) => p.name),
    ['ntfy', 'pihole'],
  );
  assert.deepEqual(
    other.map((p) => p.name),
    ['k8s', 'kubernetes'],
  );

  const two = clusterDownPluginsText(['ntfy', 'openai', 'pihole'], [{ id: 'hub-b', word: 'down' }]);
  assert.equal(two.header, '3 plugins cannot start while hub hub-b is down');
  assert.equal(clusterDownPluginsText(['ntfy'], [{ id: 'hub-b', word: 'not answering' }]).header, 'Plugin ntfy cannot start while hub hub-b is not answering');
  assert.equal(
    two.text,
    'The cluster needs that hub to record their start (ntfy, openai and pihole). They start by themselves once it is back, or after removing it on the Cluster page.',
  );
  const one = clusterDownPluginsText(['ntfy'], []);
  assert.equal(one.header, 'Plugin ntfy cannot start while another hub of the cluster is down');
  assert.match(one.text, /^The cluster needs that hub to record its start\. It starts by itself once it is back/);
  const hubs = clusterDownPluginsText(['ntfy', 'openai'], [
    { id: 'hub-b', word: 'down' },
    { id: 'hub-c', word: 'down' },
  ]);
  assert.equal(hubs.header, '2 plugins cannot start while hubs hub-b and hub-c are down');
  assert.match(hubs.text, /those hubs .* once they are back, or after removing them/);
});

test('exec has one verb: Run a command, and an exec that did not run reads as tried', () => {
  assert.equal(requestLabel('automation.exec'), 'Run a command');
  assert.equal(requestLabel('device.exec'), 'Run a command');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'disk-report'), 'Automation ran a command');
  assert.equal(entryActionLabel('device.exec', 'web', '127.0.0.1'), 'Ran a command');
  const allowed = { decision: 'allow', result: 'ok' };
  assert.equal(entryActionLabel('automation.exec', 'automation', 'disk-report', allowed), 'Automation ran a command');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'disk-report', { decision: 'deny' }), 'Automation tried to run a command');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'disk-report', { decision: 'confirm' }), 'Automation asked to run a command');
  assert.equal(entryActionLabel('device.exec', 'web', '127.0.0.1', { decision: 'confirm' }), 'Asked to run a command');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'runbook/backup', { decision: 'deny' }), 'Runbook tried to run a command');
  assert.equal(entryActionLabel('automation.restart', 'automation', 'runbook/backup', allowed), 'Runbook restarted a service');
  assert.equal(entryActionLabel('device.exec', 'web', '127.0.0.1', { decision: 'deny' }), 'Tried to run a command');
  // A read has no request words: a denied read keeps its own label.
  assert.equal(entryActionLabel('device.logs', 'web', '127.0.0.1', { decision: 'deny' }), 'Read logs');
});

test('the run log says a refused step in words; the raw text stays on the step', () => {
  const denied = 'denied: automation.exec by automation/runbook/backup: dangerous action not granted to this automation: denied by policy';
  assert.equal(
    runLogText({ step: 'exec-1', message: denied }),
    '[exec-1] Denied: Policy does not let this runbook take risky actions on its own, so the step was not run.',
  );
  assert.equal(
    runLogText({ message: 'rollback failed: on device nas-box: exit status 1' }),
    'Rollback failed: The command on nas-box failed: it exited with code 1.',
  );
  assert.equal(
    runLogText({ message: 'denied: approval expired: denied by policy' }),
    'Denied: Nobody decided the approval in time, so it expired and the step was not run.',
  );
  assert.equal(
    runLogText({ message: `failed: ${pluginStart}` }),
    "Failed: Another hub of the cluster can't be reached, so the cluster refused this and nothing was done.",
  );
  // An error not known, a step's start and a person's answer read as written.
  assert.equal(runLogText({ message: 'failed: something odd' }), 'failed: something odd');
  assert.equal(runLogText({ step: 'check', message: 'succeeded' }), '[check] succeeded');
  assert.equal(runLogText({ actor: 'web/127.0.0.1', message: 'answered: denied: approval expired' }), 'admin answered: denied: approval expired');
});

test('a denied step says it did not run; a denied run stays Denied', () => {
  assert.equal(stepStatus('denied').label, 'Denied, not run');
  assert.equal(stepStatus('ok').label, 'Done');
  assert.equal(runStatus('denied').label, 'Denied');
});

test('an AI explanation reads as its own outcome: a preview is not the explanation, a failure is Failed', () => {
  const preview = { action: 'ai.explain', decision: 'allow', result: 'ok', detail: { preview: true, plugin: 'openai' } };
  const failed = { action: 'ai.explain', decision: 'allow', result: 'error: plugin command failed: cannot reach 127.0.0.1:9', detail: { preview: false } };
  const answered = { action: 'ai.explain', decision: 'allow', result: 'ok', detail: { preview: false } };
  assert.equal(outcomeOf(preview).label, 'Preview');
  assert.equal(entryActionLabel(preview.action, 'web', '127.0.0.1', preview), 'Previewed what AI would be sent');
  assert.equal(outcomeOf(failed).label, 'Failed');
  assert.equal(entryActionLabel(failed.action, 'web', '127.0.0.1', failed), 'Asked AI to explain a device');
  assert.equal(outcomeOf(answered).label, 'Done');
  // A denied preview is still Denied.
  assert.equal(outcomeOf({ ...preview, decision: 'deny', result: 'denied' }).label, 'Denied');
});
