// The audit log in plain words: who acted, what they did, on what. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { classHint, classLabel } from '../src/actionclass.ts';
import {
  actionLabel,
  actorKinds,
  actorLabel,
  actorSource,
  entryActionLabel,
  entryActorLabel,
  isIdLike,
  outcomeOf,
  startedByLabel,
  targetLabel,
} from '../src/audit.ts';

test('actors read as people know them', () => {
  const cases = [
    ['admin', 'env:HEARTH_ADMIN_PASSWORD', 'admin (password from environment)'],
    ['admin', 'operator', 'admin (configuration files)'],
    ['admin', 'vlad', 'admin on the hub (vlad)'],
    ['web', '127.0.0.1', 'admin'],
    ['automation', 'runbook/pihole-recover', 'Runbook pihole-recover'],
    ['automation', 'restart-on-oom', 'Automation restart-on-oom'],
    ['hub', 'pi5-a1b2c3', 'Hub pi5-a1b2c3'],
    ['token', 'abc123', 'A device enrolling'],
    ['join_token', 'abc123', 'A hub joining'],
    ['approval_link', '10.0.0.4', 'Approval link from 10.0.0.4'],
    ['mcp', 'claude-code', 'AI assistant claude-code'],
    ['guest', 'panel/kitchen', 'Guest of panel kitchen'],
    ['dashboard', 'token/7', 'Dashboard'],
    ['robot', 'r2', 'robot/r2'],
  ];
  for (const [kind, id, want] of cases) {
    assert.equal(actorLabel(kind, id), want, `${kind}/${id}`);
  }
});

test('every actor kind policy knows is offered by the Who filter', () => {
  const kinds = actorKinds.map((k) => k.id).sort();
  assert.deepEqual(kinds, [
    'admin',
    'approval_link',
    'automation',
    'dashboard',
    'guest',
    'hub',
    'join_token',
    'mcp',
    'token',
    'web',
  ]);
});

test('actions read as what happened, and a new one is spelled out from its name', () => {
  assert.equal(actionLabel('network.topology'), 'Viewed the network map');
  assert.equal(actionLabel('admin.login'), 'Signed in');
  assert.equal(actionLabel('cluster.ca.rotate'), 'Started rotating the hub certificates');
  assert.equal(actionLabel('kube.node.drain'), 'Kubernetes node drain');
  assert.equal(actionLabel('unifi.ap.restart'), 'UniFi access point restart');
  assert.equal(actionLabel('runbook.pass_over'), 'Runbook pass over');
  assert.equal(actionLabel('something'), 'Something');
});

test('no two actions policy knows read the same in the What filter', () => {
  const src = readFileSync(new URL('../../internal/policy/policy.go', import.meta.url), 'utf8');
  const actions = [...src.matchAll(/Action = "([a-z_.]+)"/g)].map((m) => m[1]);
  assert.ok(actions.length > 50, 'found the actions');
  const seen = new Map();
  for (const a of actions) {
    const label = actionLabel(a);
    assert.equal(seen.get(label), undefined, `${a} and ${seen.get(label)} both read "${label}"`);
    seen.set(label, a);
  }
});

test('a device id reads as its name; anything else stays as it is', () => {
  const names = new Map([['653801224390ddd5152b', 'lab-mac']]);
  assert.equal(targetLabel('653801224390ddd5152b', names), 'lab-mac');
  assert.equal(targetLabel('devices', names), 'devices');
});

test('the web UI is admin signed in; a sign-in reads as where it came from', () => {
  assert.equal(entryActorLabel('web', '127.0.0.1', 'config.import'), 'admin');
  // Asked before anyone is signed in: a wrong password is no admin.
  assert.equal(entryActorLabel('web', '10.0.0.9', 'admin.login'), 'Web UI from 10.0.0.9');
  assert.equal(entryActorLabel('automation', 'runbook/fix', 'admin.login'), 'Runbook fix');
  assert.equal(actorSource('web', '127.0.0.1'), 'Web UI from 127.0.0.1');
  assert.equal(actorSource('automation', 'fix'), '');
  assert.equal(startedByLabel('web/127.0.0.1'), 'admin');
  assert.equal(startedByLabel('automation/nightly'), 'Automation nightly');
  assert.equal(startedByLabel('mcp/claude-code'), 'AI assistant claude-code');
  assert.equal(startedByLabel('someone'), 'someone');
});

test('a runbook step reads as the runbook’s, not as an automation’s', () => {
  assert.equal(entryActionLabel('automation.restart', 'automation', 'runbook/restart-and-verify'), 'Runbook restarted a service');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'runbook/x'), 'Runbook ran a program');
  assert.equal(entryActionLabel('automation.restart', 'automation', 'offline-alert'), 'Automation restarted a service');
  assert.equal(entryActionLabel('automation.notify', 'automation', 'runbook/x'), 'Sent a notification');
  assert.equal(entryActionLabel('device.restart', 'web', '127.0.0.1'), 'Restarted a service');
});

test('an entry has one outcome', () => {
  const pending = new Set(['ap1']);
  const cases = [
    [{ decision: 'allow', result: 'ok' }, 'Done', 'ok'],
    [{ decision: 'allow', result: '' }, 'Done', 'ok'],
    [{ decision: 'allow', result: 'read allowed' }, 'Done', 'ok'],
    [{ decision: 'allow', result: 'error: exec: not found' }, 'Failed', 'danger'],
    [{ decision: 'allow', result: 'dry-run' }, 'Dry run', 'neutral'],
    [{ decision: 'allow', result: 'started' }, 'No outcome recorded', 'warn'],
    [{ decision: 'deny', result: 'denied by policy' }, 'Denied', 'danger'],
    [{ decision: 'confirm', result: 'pending approval ap1' }, 'Waiting for approval', 'warn'],
    // Decided or expired since: no longer waiting.
    [{ decision: 'confirm', result: 'pending approval ap0' }, 'Held for approval', 'neutral'],
  ];
  for (const [entry, label, tone] of cases) {
    const o = outcomeOf(entry, pending);
    assert.equal(o.label, label, JSON.stringify(entry));
    assert.equal(o.tone, tone, JSON.stringify(entry));
    assert.ok(o.title.length > 0);
  }
});

test('ids, addresses, hashes and files are monospace; names are not', () => {
  for (const id of [
    '192.168.2.0/24,192.168.64.0/24',
    '10.0.0.4',
    'fdbe:303c::1',
    'aa:bb:cc:dd:ee:01',
    'runbook/restart-and-verify.yaml',
    'notify.yaml',
    '5qmjcs5jf4eyimr4ufzz4zdtoh',
    'DNP6J4RC7Q',
    '653801224390ddd5152b',
  ]) {
    assert.equal(isIdLike(id), true, id);
  }
  for (const name of ['admin', 'offline-alert', 'pihole-pi', 'automations', 'restart-and-verify', 'Kitchen display', 'pi5', 'deadbeef']) {
    assert.equal(isIdLike(name), false, name);
  }
});

test('policy classes read as risk, the policy word kept in the hint', () => {
  assert.deepEqual(
    ['read', 'safe', 'dangerous'].map(classLabel),
    ['View only', 'Safe', 'Risky'],
  );
  for (const c of ['read', 'safe', 'dangerous']) {
    assert.ok(classHint(c).includes(`"${c}"`), c);
  }
});
