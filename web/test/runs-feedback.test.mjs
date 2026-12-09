// Run and approval feedback: step and AI errors in words, runs held for approval, and flashes that
// belong to one page. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/api/client.ts';
import { heldRunLabel, heldRunRequest, heldRuns } from '../src/automations/runlabels.ts';
import { aiProblem, stepProblem } from '../src/components/pluginErrors.ts';
import { dismissFlash, dropScopedFlashes, flash, flashes } from '../src/components/ui/flashes.ts';

test('a step that cannot reach a host reads as a sentence, with the raw error as details', () => {
  const raw = 'check: probe: check TCP connect to 127.0.0.1:28997 failed: dial tcp 127.0.0.1:28997: connect: connection refused';
  const p = stepProblem(raw, 'check');
  assert.equal(p.title, 'Cannot reach 127.0.0.1:28997: nothing answers there.');
  assert.ok(p.hint);
  assert.equal(p.details, raw.slice('check: '.length));
  // A webhook's URL that does not resolve.
  const w = stepProblem('Post "http://nas.lan/hook": dial tcp: lookup nas.lan: no such host');
  assert.equal(w.title, 'The name nas.lan does not resolve.');
  // A refusal or an untrusted certificate reads as a sentence, without a plugin's "in its settings" hint.
  const refused = stepProblem('hook: webhook https://ntfy.lan/x: 401 Unauthorized', 'hook');
  assert.equal(refused.title, 'The hub was refused: the credential is wrong or expired.');
  assert.equal(refused.hint, undefined);
  const cert = stepProblem('Get "https://nas.lan/health": tls: failed to verify certificate: x509: certificate signed by unknown authority');
  assert.equal(cert.title, 'The hub does not trust the certificate of nas.lan.');
  assert.equal(cert.hint, undefined);
  // A 403 is the server's refusal of the step's request.
  const forbidden = stepProblem('hook: webhook https://ntfy.lan/x: 403 Forbidden', 'hook');
  assert.equal(forbidden.title, 'ntfy.lan refused the request (403).');
  assert.equal(forbidden.hint, undefined);
});

test('other step errors keep their own words, only without the step id', () => {
  const cases = [
    ['ls: denied by policy: no rule allows device.exec', 'ls', 'denied by policy: no rule allows device.exec'],
    ['ls: approval expired', 'ls', 'approval expired'],
    ['ls: context canceled', 'ls', 'context canceled'],
    ['ls: exit status 2', 'ls', 'exit status 2'],
    ['restart: beyond the device ceiling: restart is not allowed on lab-node-2', 'restart', 'beyond the device ceiling: restart is not allowed on lab-node-2'],
    // A timeout or a certificate word without a host the hub dialled is not a network problem.
    ['ls: timed out waiting for the agent', 'ls', 'timed out waiting for the agent'],
    // Another step's id is not stripped.
    ['other: exit status 1', 'ls', 'other: exit status 1'],
  ];
  for (const [raw, step, title] of cases) {
    const p = stepProblem(raw, step);
    assert.equal(p.title, title, raw);
    assert.equal(p.details, title);
    assert.equal(p.hint, undefined);
  }
});

test("the model's failures read as a sentence; the hub's own refusals as they are", () => {
  const down = aiProblem(
    new ApiError(502, 'ai_unavailable', 'plugin command failed: the provider is unavailable: sdk: http: http POST 127.0.0.1:11434: dial tcp 127.0.0.1:11434: connect: connection refused'),
  );
  assert.equal(down.title, 'Cannot reach 127.0.0.1:11434: nothing answers there.');
  assert.match(down.details, /dial tcp/);
  assert.equal(aiProblem(new ApiError(502, 'ai_error', 'plugin command failed: api: 401 Unauthorized')).title, 'The model was refused: the credential is wrong or expired.');
  const off = aiProblem(new ApiError(409, 'ai_off', 'AI is off'));
  assert.equal(off.title, 'AI is off');
  assert.equal(aiProblem(new ApiError(403, 'forbidden', 'denied by policy: forbidden')).title, 'denied by policy: forbidden');
});

const approval = (over) => ({
  id: 'ap1',
  created_at: '2026-12-09T10:00:05Z',
  expires_at: '2026-12-09T11:00:05Z',
  actor_kind: 'automation',
  actor_id: 'list-files',
  action: 'device.exec',
  target: 'dev1',
  target_name: 'lab-node-2',
  detail: { run: 'r1', step: 'ls', trigger: 'by-hand' },
  ...over,
});

test("an automation's runs held for approval come from its pending approvals", () => {
  const pending = [
    approval({}),
    approval({ id: 'ap2', created_at: '2026-12-09T10:05:00Z', detail: { run: 'r2', step: 'ls' } }),
    // Another automation, a person's request, a request without a run.
    approval({ id: 'ap3', actor_id: 'other', detail: { run: 'r3', step: 'ls' } }),
    approval({ id: 'ap4', actor_kind: 'web', actor_id: '127.0.0.1', detail: { run: 'r4' } }),
    approval({ id: 'ap5', detail: { step: 'ls' } }),
  ];
  const now = Date.parse('2026-12-09T10:10:00Z');
  const held = heldRuns(pending, 'list-files', new Set(), now);
  assert.deepEqual(
    held.map((h) => [h.run, h.step, h.approval]),
    [
      ['r2', 'ls', 'ap2'],
      ['r1', 'ls', 'ap1'],
    ],
  );
  assert.equal(held[1].what, 'Run a program (lab-node-2)');
  assert.equal(heldRunLabel(held[1]), 'Step ls: Run a program (lab-node-2)');
  assert.equal(heldRunLabel({ step: '', what: 'Run a command' }), 'Run a command');
  // A run already recorded has finished: it is not shown twice.
  assert.deepEqual(
    heldRuns(pending, 'list-files', new Set(['r2']), now).map((h) => h.run),
    ['r1'],
  );
  // An expired request no longer holds its run, though the hub has not closed it yet.
  assert.deepEqual(
    heldRuns(pending, 'list-files', new Set(), Date.parse('2026-12-09T11:00:05Z')).map((h) => h.run),
    [],
  );
  assert.deepEqual(
    heldRuns([approval({ expires_at: '2026-12-09T10:09:59Z' }), approval({ id: 'ap2', detail: { run: 'r2', step: 'ls' } })], 'list-files', new Set(), now).map((h) => h.run),
    ['r2'],
  );
});

test('a run by hand that policy holds itself is found by its request', () => {
  const pending = [approval({ id: 'run', actor_kind: 'web', action: 'automation.run', target: 'list-files', detail: { run: 'r9' } })];
  const asked = Date.parse('2026-12-09T10:00:06Z');
  assert.equal(heldRunRequest(pending, 'list-files', asked)?.id, 'run');
  assert.equal(heldRunRequest(pending, 'other', asked), undefined);
  // Within the clock skew of the click it is still this request; older, it is another one (another session's).
  assert.equal(heldRunRequest(pending, 'list-files', Date.parse('2026-12-09T10:00:10Z'))?.id, 'run');
  assert.equal(heldRunRequest(pending, 'list-files', Date.parse('2026-12-09T10:00:11Z')), undefined);
});

test('a flash scoped to a page goes when another page opens; others stay', () => {
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
  flash({ id: 'a', type: 'success', header: 'Run started: A', scope: '#/automations/edit/a' });
  flash({ id: 'kept', type: 'error', header: 'Could not save' });
  flash({ id: 'p', type: 'in-progress', header: 'Starting' });
  // The same page, with a query: nothing goes.
  dropScopedFlashes('#/automations/edit/a?tab=runs');
  assert.deepEqual(
    flashes().map((f) => f.id),
    ['a', 'kept', 'p'],
  );
  dropScopedFlashes('#/automations/edit/b');
  assert.deepEqual(
    flashes().map((f) => f.id),
    ['kept', 'p'],
  );
  // A scope of the home page matches an empty hash.
  flash({ id: 'home', type: 'success', scope: '#/' });
  dropScopedFlashes('');
  assert.ok(flashes().some((f) => f.id === 'home'));
  dropScopedFlashes('#/devices');
  assert.ok(!flashes().some((f) => f.id === 'home'));
});
