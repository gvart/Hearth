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
  entryRun,
  entryWho,
  isIdLike,
  outcomeOf,
  outcomeStatus,
  pluginEntryWords,
  runLabel,
  runLogText,
  startedByLabel,
  targetLabel,
} from '../src/audit.ts';

test('actors read as people know them', () => {
  const cases = [
    ['admin', 'env:HEARTH_ADMIN_PASSWORD', 'admin (password from environment)'],
    ['admin', 'operator', 'admin (configuration files)'],
    ['admin', 'vlad', 'admin'],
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
  assert.equal(actionLabel('runbook.pass_over'), 'Passed over a runbook step');
  assert.equal(actionLabel('runbook.dry_run'), 'Runbook dry run');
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

test('the Who column names who, then how and from where, in one shape', () => {
  assert.equal(entryActorLabel('web', '127.0.0.1', 'config.import'), 'admin (web, 127.0.0.1)');
  assert.equal(entryActorLabel('web', '', 'config.import'), 'admin (web)');
  assert.equal(entryActorLabel('admin', 'v.gladis', 'config.import'), 'admin (CLI on the hub)');
  assert.equal(entryActorLabel('admin', 'env:HEARTH_ADMIN_PASSWORD', 'admin.login'), 'admin (password from environment)');
  assert.equal(entryActorLabel('admin', 'operator', 'config.import'), 'admin (configuration files)');
  // Asked before anyone is signed in: a wrong password is no admin.
  assert.equal(entryActorLabel('web', '10.0.0.9', 'admin.login'), 'Not signed in (web, 10.0.0.9)');
  assert.equal(entryActorLabel('automation', 'runbook/fix', 'admin.login'), 'Runbook fix');
  // A sign-in that succeeded took the admin password: the web UI's one user signed in.
  const login = { actor_kind: 'web', actor_id: '127.0.0.1', action: 'admin.login', decision: 'allow', result: 'ok' };
  assert.equal(entryActorLabel('web', '127.0.0.1', 'admin.login', login), 'admin (web, 127.0.0.1)');
  assert.deepEqual(entryWho(login), { label: 'admin (web, 127.0.0.1)', raw: 'web/127.0.0.1' });
  // A wrong password, a refusal, or one with no outcome yet is no admin.
  for (const e of [
    { ...login, result: 'error: wrong password' },
    { ...login, decision: 'deny', result: 'denied by policy' },
    { ...login, result: 'started' },
  ]) {
    assert.equal(entryActorLabel('web', '127.0.0.1', 'admin.login', e), 'Not signed in (web, 127.0.0.1)', JSON.stringify(e));
  }
});

test('a failed sign-in keeps its address in the row and in the detail', () => {
  // The row's cell and the entry's detail both draw entryWho (AuditPage.tsx): where it came from
  // is what matters on a failed sign-in or a refusal, so neither may lose it.
  for (const e of [
    { actor_kind: 'web', actor_id: '10.0.0.9', action: 'admin.login', decision: 'allow', result: 'error: wrong password' },
    { actor_kind: 'web', actor_id: '10.0.0.9', action: 'admin.login', decision: 'deny', result: 'denied by policy' },
    { actor_kind: 'web', actor_id: '10.0.0.9', action: 'device.exec', decision: 'deny', result: 'denied by policy' },
  ]) {
    const who = entryWho(e);
    assert.ok(who.label.includes('10.0.0.9'), `cell: ${who.label}`);
    assert.equal(who.raw, 'web/10.0.0.9');
  }
  const page = readFileSync(new URL('../src/components/AuditPage.tsx', import.meta.url), 'utf8');
  assert.equal(page.match(/entryWho\(e, actors\)/g)?.length, 3, 'the cell (label and title) and the detail draw entryWho');
  assert.match(page, /\{who\.label\} <span className="mono muted">\(\{who\.raw\}\)<\/span>/);
});

test('where the web UI and the CLI acted from', () => {
  assert.equal(actorSource('web', '127.0.0.1'), 'Web UI from 127.0.0.1');
  assert.equal(actorSource('automation', 'fix'), '');
  assert.equal(startedByLabel('web/127.0.0.1'), 'admin');
  assert.equal(startedByLabel('automation/nightly'), 'Automation nightly');
  assert.equal(startedByLabel('mcp/claude-code'), 'AI assistant claude-code');
  assert.equal(startedByLabel('someone'), 'someone');
});

test('a runbook step reads as the runbook’s, not as an automation’s', () => {
  assert.equal(entryActionLabel('automation.restart', 'automation', 'runbook/restart-and-verify'), 'Runbook restarted a service');
  assert.equal(entryActionLabel('automation.exec', 'automation', 'runbook/x'), 'Runbook ran a command');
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
    [{ decision: 'allow', result: 'dry-run' }, 'Test', 'neutral'],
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

test('the CLI on the hub reads as admin, with where in the detail', () => {
  assert.equal(actorLabel('admin', 'v.gladis'), 'admin');
  assert.equal(actorSource('admin', 'v.gladis'), 'CLI on the hub');
  assert.equal(actorSource('admin', 'env:HEARTH_ADMIN_PASSWORD'), '');
  assert.equal(actorSource('admin', 'operator'), '');
});

test('a run log line names who acted as people know them', () => {
  assert.equal(runLogText({ actor: 'web/127.0.0.1', message: 'started the run' }), 'admin started the run');
  assert.equal(runLogText({ step: 'confirm', actor: 'web/127.0.0.1', message: 'answered: yes' }), '[confirm] admin answered: yes');
  assert.equal(runLogText({ step: 'check', message: 'succeeded' }), '[check] succeeded');
  assert.equal(runLogText({ message: 'the run succeeded' }), 'the run succeeded');
  assert.equal(runLogText({ actor: 'mcp/claude-code', message: 'retried the step' }), 'AI assistant claude-code retried the step');
});

test('entries on a runbook run link to the run', () => {
  assert.equal(entryRun({ action: 'runbook.answer', target: 'bfn3ngovvj2d', detail: {} }), 'bfn3ngovvj2d');
  assert.equal(entryRun({ action: 'runbook.retry', target: 'r1' }), 'r1');
  assert.equal(entryRun({ action: 'runbook.rollback', target: 'r1' }), 'r1');
  assert.equal(entryRun({ action: 'runbook.pass_over', target: 'r1' }), 'r1');
  const start = { action: 'runbook.start', target: 'restart-and-verify', decision: 'allow', result: 'ok' };
  assert.equal(entryRun({ ...start, detail: { run: 'r2' } }), 'r2');
  assert.equal(entryRun({ ...start, detail: {} }), undefined);
  // A start refused, held or failed made no run: nothing to link to.
  assert.equal(entryRun({ ...start, decision: 'deny', detail: { run: 'r2' } }), undefined);
  assert.equal(entryRun({ ...start, decision: 'confirm', detail: { run: 'r2' } }), undefined);
  assert.equal(entryRun({ ...start, result: 'error: save run: boom', detail: { run: 'r2' } }), undefined);
  assert.equal(entryRun({ action: 'device.restart', target: 'pihole-pi', detail: { run: 'r3' } }), undefined);
  assert.equal(runLabel('bfn3ngovvj2d6ldet7yoe2op7'), 'Run bfn3ngov…');
  assert.equal(runLabel('r1'), 'Run r1');
});

test('plugin actions read in plain words, not as action names', () => {
  assert.equal(actionLabel('plugin.registry.install'), 'Installed a plugin');
  assert.equal(actionLabel('plugin.instance.create'), 'Set up a plugin connection');
  assert.equal(actionLabel('plugin.host.call'), 'Plugin network request');
  assert.equal(actionLabel('plugin.command.safe'), 'Ran a plugin command');
  assert.equal(actorLabel('hub', 'hub/plugins'), 'Hearth (plugin runtime)');
  assert.equal(actorLabel('hub', 'node-1'), 'Hub node-1');
});

test('a plugin entry reads as its page does: Turned on, on Desk (Lamps)', () => {
  const names = {
    label: (p) => (p === 'go-wasm-lamp' ? 'Lamps' : undefined),
    command: (p, c) => ({ turn_on: 'Turn on', status: 'Status', blink: 'Blink twice' })[c],
    device: (p, id) => (id === 'desk' ? 'Desk' : undefined),
  };
  const cmd = (action, command, device) => ({
    action,
    target: `go-wasm-lamp/${command}`,
    detail: { plugin: 'go-wasm-lamp', command, device },
  });
  assert.deepEqual(pluginEntryWords(cmd('plugin.command.safe', 'turn_on', 'desk'), names), { what: 'Turned on', on: 'Desk (Lamps)' });
  assert.deepEqual(pluginEntryWords(cmd('plugin.command.read', 'status', ''), names), { what: 'Read Status', on: 'Lamps' });
  assert.deepEqual(pluginEntryWords(cmd('plugin.command.safe', 'blink', 'hall'), names), { what: 'Ran Blink twice', on: 'hall (Lamps)' });
  assert.deepEqual(pluginEntryWords(cmd('plugin.command.safe', 'gone', 'desk'), names), { on: 'Desk (Lamps)' });
  assert.deepEqual(
    pluginEntryWords({ action: 'plugin.host.call', target: 'go-wasm-lamp/http', detail: { plugin: 'go-wasm-lamp', function: 'http', host: '127.0.0.1:18090' } }, names),
    { on: 'Lamps: 127.0.0.1:18090' },
  );
  assert.deepEqual(pluginEntryWords({ action: 'plugin.instance.create', target: 'go-wasm-lamp/default', detail: { plugin: 'go-wasm-lamp' } }, names), { on: 'Lamps' });
  assert.deepEqual(pluginEntryWords({ action: 'plugin.registry.install', target: 'go-wasm-lamp' }, names), { on: 'Lamps' });
  // A plugin the hub no longer has, and any other entry, keep the generic words.
  assert.equal(pluginEntryWords({ action: 'plugin.registry.remove', target: 'old-plugin' }, names), undefined);
  assert.equal(pluginEntryWords({ action: 'device.restart', target: 'nas' }, names), undefined);
});

test('an outcome tone is shown as a status with a word', () => {
  assert.equal(outcomeStatus('ok'), 'success');
  assert.equal(outcomeStatus('warn'), 'warning');
  assert.equal(outcomeStatus('danger'), 'error');
  assert.equal(outcomeStatus('neutral'), 'stopped');
});

test('an approval request reads as what it asks to do, and who asked in one vocabulary', async () => {
  const { requestLabel, actorText } = await import('../src/audit.ts');
  assert.equal(requestLabel('automation.exec'), 'Run a command');
  assert.equal(requestLabel('device.restart'), 'Restart a service');
  assert.equal(requestLabel('network.topology'), 'Viewed the network map');
  assert.equal(actorText('web', '127.0.0.1'), 'admin (web, 127.0.0.1)');
  assert.equal(actorText('automation', 'runbook/disk-check'), 'Runbook disk-check');
  assert.equal(actorText('automation', 'disk-report'), 'Automation disk-report');
});

// Every action policy knows (internal/policy/policy.go) reads as a sentence in the log and its What
// filter, and every one that may be held for approval reads as a request: none falls back to its
// name spelled out ("Panel link create").
test('every policy action has a label, and every holdable one a request', async () => {
  const { hasRequestName, isNamedAction } = await import('../src/audit.ts');
  const policy = readFileSync(new URL('../../internal/policy/policy.go', import.meta.url), 'utf8');
  const consts = new Map([...policy.matchAll(/^\s*(\w+)\s+Action = "([\w.]+)"/gm)].map((m) => [m[1], m[2]]));
  assert.ok(consts.size > 80, `read ${String(consts.size)} actions from policy.go`);
  for (const action of consts.values()) {
    assert.ok(isNamedAction(action), `${action} has no label in audit.ts`);
  }
  const rules = [...policy.matchAll(/^\s*(\w+):\s*{class: (\w+),([^\n]*)}/gm)];
  assert.ok(rules.length > 80, `read ${String(rules.length)} rules from policy.go`);
  for (const [, name, cls, rest] of rules) {
    const action = consts.get(name);
    if (!action || cls === 'Read' || /\bfixed: true/.test(rest)) {
      continue;
    }
    assert.ok(hasRequestName(action), `${action} has no request label in audit.ts`);
  }
});

test('audit rows say why in a sentence, the raw chain kept for the detail', async () => {
  const { resultText } = await import('../src/audit.ts');
  const names = { label: (p) => (p === 'ntfy' ? 'ntfy' : p === 'pihole' ? 'Pi-hole' : undefined) };
  const cases = [
    [
      'error: notify phone (plugin ntfy): plugin command failed: cannot reach 127.0.0.1:27996: sdk: http: http POST http://127.0.0.1:27996/phone: dial tcp 127.0.0.1:27996: connect: connection refused',
      undefined,
      'Cannot reach 127.0.0.1:27996: nothing answers there.',
    ],
    ['error: plugin command failed: Get "https://pi.hole/api": 401 Unauthorized', { plugin: 'pihole' }, 'Pi-hole was refused: the credential is wrong or expired.'],
    ['error: webhook: Post "https://hooks.example/x": x509: certificate signed by unknown authority', undefined, 'The hub does not trust the certificate of hooks.example.'],
    // An error that names no host keeps its own words: the exit status is the point.
    ['error: exec /usr/bin/false on device nas-box: exit status 1', undefined, 'exec /usr/bin/false on device nas-box: exit status 1'],
    ['denied by policy', undefined, 'denied by policy'],
  ];
  for (const [result, detail, want] of cases) {
    assert.equal(resultText({ result, detail }, names), want, result);
  }
});
