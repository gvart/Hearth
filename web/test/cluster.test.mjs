// The Cluster page's actions and states. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  actionEffect,
  autoRemoval,
  caRefusalMessage,
  clusterRefusal,
  clusterUnavailableText,
  caStepEffect,
  caSteps,
  hubProgress,
  roleCount,
  memberState,
  membersDown,
  offeredActions,
  refusalMessage,
  roleSlots,
  runsAlone,
  safeToStopLine,
  survivesAStop,
  waitingFor,
} from '../src/cluster.ts';

const member = (over) => ({
  id: 'hub-b',
  address: '10.0.0.2:7445',
  roles: ['storage', 'master'],
  allowed_roles: ['node', 'storage', 'master'],
  state: 'alive',
  ...over,
});

test('offeredActions demotes held roles, promotes allowed ones, and removes others', () => {
  assert.deepEqual(
    offeredActions(member({ roles: ['master'] }), 'hub-a').map((o) => [o.action.op, o.action.role, o.disabledReason]),
    [
      ['demote', 'master', undefined],
      ['promote', 'storage', undefined],
      ['remove', undefined, undefined],
    ],
  );
});

test('memberState shows syncing, draining progress and failures', () => {
  assert.deepEqual(memberState(member()), { label: 'Running', tone: 'ok', type: 'success' });
  assert.deepEqual(memberState(member({ state: 'suspect' })), { label: 'Not answering', tone: 'warn', type: 'warning' });
  assert.deepEqual(memberState(member({ syncing: true })), { label: 'Syncing', tone: 'warn', type: 'in-progress' });
  assert.deepEqual(memberState(member({ draining: true, progress: 40 })), { label: 'Draining 40%', tone: 'warn', type: 'in-progress' });
  assert.deepEqual(memberState(member({ state: 'dead', syncing: true })), { label: 'Unreachable', tone: 'bad', type: 'error' });
  assert.deepEqual(memberState(member({ state: 'left' })), { label: 'Left', tone: 'muted', type: 'stopped' });
});

test('survivesAStop counts the members down, not only the roles the hub counts', () => {
  const ha = { node_id: 'hub-a', storage_members: 2, replicas: 2, highly_available: true };
  const a = member({ id: 'hub-a' });
  assert.deepEqual(
    [survivesAStop({ ...ha, members: [a, member()] }).ok, survivesAStop({ ...ha, members: [a, member()] }).title],
    [true, 'Yes, with limits'],
  );
  const down = survivesAStop({ ...ha, members: [a, member({ state: 'dead' })] });
  assert.equal(down.ok, false);
  assert.equal(down.title, 'Not now');
  assert.equal(down.summary, '1 hub down');
  assert.match(down.text, /^Hub hub-b is down: until it is back or removed/);
  // A member that left is gone, not down.
  assert.equal(survivesAStop({ ...ha, members: [a, member(), member({ id: 'hub-c', state: 'left' })] }).ok, true);
  const two = survivesAStop({ ...ha, members: [a, member({ state: 'suspect' }), member({ id: 'hub-c', state: 'dead' })] });
  assert.match(two.text, /^Hub hub-b is not answering and hub hub-c is down: until they are back/);
  assert.equal(two.summary, '2 hubs down or not answering');
  assert.equal(survivesAStop({ ...ha, members: [a, member({ state: 'suspect' })] }).summary, '1 hub not answering');
  const notYet = survivesAStop({ node_id: 'hub-a', members: [a], storage_members: 1, replicas: 1, highly_available: false });
  assert.deepEqual([notYet.ok, notYet.title], [false, 'Not yet']);
  assert.deepEqual(membersDown([a, member({ state: 'left' }), member({ id: 'x', state: 'dead' })]).map((m) => m.id), ['x']);
});

test('offeredActions: the same three actions, each it cannot take with its reason', () => {
  const view = (m, self = 'hub-a') => offeredActions(m, self).map((o) => [o.action.label, o.disabledReason ?? '']);
  assert.deepEqual(view(member()), [
    ['Demote from master', ''],
    ['Demote from storage', ''],
    ['Remove', ''],
  ]);
  // A dead member keeps Remove: that is how it leaves for good. Its role changes say why not.
  const dead = view(member({ state: 'dead' }));
  // Not answering counts as not up too: no role change until it answers.
  assert.match(view(member({ state: 'suspect' }))[0][1], /hub-b is not answering/);
  assert.deepEqual(view(member({ state: 'suspect' }))[2], ['Remove', '']);
  assert.match(dead[0][1], /hub-b is unreachable/);
  assert.match(dead[1][1], /hub-b is unreachable/);
  assert.deepEqual(dead[2], ['Remove', '']);
  // A role its --allow-roles forbids is offered disabled, naming the flag.
  const storageOnly = view(member({ roles: ['storage'], allowed_roles: ['storage'] }));
  assert.deepEqual(storageOnly[0], ['Promote to master', 'Its --allow-roles does not include master.']);
  // The hub showing the page cannot remove itself.
  assert.match(view(member({ id: 'hub-a' }))[2][1], /remove it from another hub/);
  assert.match(view(member({ state: 'left' }))[0][1], /left the cluster/);
});

test('autoRemoval says roughly when a member down is removed', () => {
  const now = Date.parse('2026-11-22T12:00:00Z');
  const at = (when) => member({ state: 'dead', auto_remove_at: when });
  assert.equal(autoRemoval(member({ state: 'dead' }), now), undefined);
  assert.equal(autoRemoval(at('2026-11-23T11:40:00Z'), now), 'Removed automatically in ~24h');
  assert.equal(autoRemoval(at('2026-11-22T12:10:00Z'), now), 'Removed automatically in ~10m');
  assert.equal(autoRemoval(at('2026-11-22T11:00:00Z'), now), 'Removed automatically soon');
});

test('actionEffect names the member and what happens', () => {
  for (const { action: a } of offeredActions(member({ roles: [] }), 'hub-a').concat(offeredActions(member(), 'hub-a'))) {
    const text = actionEffect(a, 'hub-b');
    assert.ok(text.includes('hub-b'), text);
  }
  assert.match(actionEffect({ op: 'demote', role: 'master', label: '' }, 'hub-b'), /CA key/);
  assert.match(actionEffect({ op: 'promote', role: 'storage', label: '' }, 'hub-b'), /Syncing/);
});

test('refusalMessage words denials and keeps the hub reason otherwise', () => {
  assert.match(refusalMessage('forbidden', 'denied by policy'), /policy/);
  assert.match(refusalMessage('isolated', 'x'), /no other member/);
  assert.equal(refusalMessage('last_master', 'the last master cannot be demoted'), 'the last master cannot be demoted');
});

const newFP = 'b'.repeat(64);
const rotation = (over) => ({
  new_ca_fp: newFP,
  old_ca_fp: 'a'.repeat(64),
  stage: 'started',
  active: true,
  started_at: '2026-11-21T10:00:00Z',
  updated_at: '2026-11-21T10:00:00Z',
  owner: 'hub-a',
  owner_alive: true,
  ...over,
});
const hub = (over) => ({
  id: 'hub-a',
  master: true,
  serving: 'a'.repeat(16),
  next: 'b'.repeat(16),
  has_next_cert: true,
  has_next_key: true,
  ...over,
});

test('hubProgress says what a member still lacks for the stage', () => {
  const rot = rotation();
  assert.deepEqual(hubProgress(hub(), rot), { ready: true, label: 'ready', tone: 'ok' });
  assert.equal(hubProgress(hub({ next: undefined }), rot).label, 'fetching the new CA');
  assert.equal(hubProgress(hub({ has_next_cert: false }), rot).label, 'fetching its certificate');
  assert.equal(hubProgress(hub({ has_next_key: false }), rot).label, 'fetching the key');
  // A storage-only member never holds the key.
  assert.equal(hubProgress(hub({ master: false, has_next_key: false }), rot).ready, true);
  assert.deepEqual(hubProgress(hub({ error: 'dead' }), rot), { ready: false, label: 'dead', tone: 'bad' });
  assert.equal(hubProgress(hub({ error: 'it says nothing of the hub CA yet' }), rot).label, 'no answer yet');
  assert.equal(hubProgress(hub(), rotation({ stage: 'cutover' })).label, 'cutting over');
  assert.equal(hubProgress(hub({ cut_over: true }), rotation({ stage: 'cutover' })).ready, true);
});

test('waitingFor names the members a finish waits for', () => {
  const st = { node_id: 'hub-a', rotation: rotation(), hubs: [hub(), hub({ id: 'hub-c', error: 'dead' })] };
  assert.deepEqual(waitingFor(st), ['hub-c (dead)']);
  assert.deepEqual(waitingFor({ ...st, rotation: rotation({ active: false, stage: 'finished' }) }), []);
});

test('caSteps offers a start, or a finish and an abort before the cutover', () => {
  assert.deepEqual(caSteps(undefined), ['rotate']);
  assert.deepEqual(caSteps({ node_id: 'a', hubs: [] }), ['rotate']);
  assert.deepEqual(caSteps({ node_id: 'a', hubs: [], rotation: rotation({ active: false, stage: 'aborted' }) }), [
    'rotate',
  ]);
  assert.deepEqual(caSteps({ node_id: 'a', hubs: [], rotation: rotation() }), ['finish', 'abort']);
  assert.deepEqual(caSteps({ node_id: 'a', hubs: [], rotation: rotation({ stage: 'cutover' }) }), ['finish']);
});

test('caStepEffect states the consequences', () => {
  assert.match(caStepEffect('rotate').join(' '), /Every member must be up/);
  assert.match(caStepEffect('finish').join(' '), /down stops the finish/);
  assert.match(caStepEffect('finish').join(' '), /ca\.crt/);
  assert.match(caStepEffect('abort').join(' '), /enroll again/);
});

test('caRefusalMessage names the owner and keeps the hub reason otherwise', () => {
  const msg = caRefusalMessage('rotation_owner', 'another master drives it', rotation({ owner_url: 'https://hub-a:7443' }));
  assert.match(msg, /hub-a owns this rotation/);
  assert.match(msg, /https:\/\/hub-a:7443/);
  assert.equal(caRefusalMessage('rotation_failed', 'these members are down: hub-c', rotation()), 'these members are down: hub-c');
  assert.match(caRefusalMessage('isolated', 'x', undefined), /no other member/);
});

test('roleSlots: held roles can be demoted, allowed ones promoted, forbidden ones neither', () => {
  const view = (m) => roleSlots(m).map((s) => [s.role, s.state, s.action?.op, s.action?.role]);
  assert.deepEqual(view(member({})), [
    ['master', 'held', 'demote', 'master'],
    ['storage', 'held', 'demote', 'storage'],
  ]);
  assert.deepEqual(view(member({ roles: ['storage'] })), [
    ['master', 'open', 'promote', 'master'],
    ['storage', 'held', 'demote', 'storage'],
  ]);
  assert.deepEqual(view(member({ roles: ['storage'], allowed_roles: ['storage'] })), [
    ['master', 'off', undefined, undefined],
    ['storage', 'held', 'demote', 'storage'],
  ]);
  assert.deepEqual(view(member({ roles: ['node'], allowed_roles: [] })), [
    ['master', 'off', undefined, undefined],
    ['storage', 'off', undefined, undefined],
  ]);
});

test('roleSlots says what a storage member is doing while it syncs or drains', () => {
  const storage = (over) => roleSlots(member(over)).find((s) => s.role === 'storage').text;
  assert.equal(storage({}), 'Keeps a share of the records.');
  assert.equal(storage({ syncing: true }), 'Copying its share of the records.');
  assert.equal(storage({ draining: true, progress: 40 }), 'Handing its records to the other hubs.');
});

test('roleCount counts the members up in a role, and names those down', () => {
  assert.deepEqual(roleCount([member({}), member({ id: 'c', roles: ['storage'] }), member({ id: 'd', roles: ['master'] })], 'master'), { up: 2, down: [] });
  assert.deepEqual(roleCount([], 'master'), { up: 0, down: [] });
  const ms = [member({ id: 'a' }), member({ id: 'b', state: 'dead' }), member({ id: 'c', state: 'left' })];
  assert.deepEqual(roleCount(ms, 'master'), { up: 1, down: ['b (down)'] });
  assert.deepEqual(roleCount(ms, 'storage'), { up: 1, down: ['b (down)'] });
});

test('safeToStopLine: green when safe, the reasons when not, nothing from an older hub', () => {
  assert.equal(safeToStopLine({ node_id: 'a' }), undefined);
  const ok = safeToStopLine({ node_id: 'a', safe_to_stop: { safe: true } });
  assert.equal(ok.ok, true);
  assert.equal(ok.title, 'Safe to stop this hub');
  const no = safeToStopLine({
    node_id: 'a',
    safe_to_stop: {
      safe: false,
      reasons: [
        { kind: 'no_other_master', message: 'no other master is live' },
        { kind: 'replica_behind', member: 'b', buckets: 3, message: 'replica b is down' },
        { kind: 'only_copy', buckets: 21, message: 'this hub holds the only copy' },
        { kind: 'something_new', message: 'a reason this UI does not know yet' },
      ],
    },
  });
  assert.equal(no.ok, false);
  assert.deepEqual(no.reasons, [
    'No other hub serves this page and the agents. Add a hub, or promote one to master.',
    'Hub b is down or behind, so this hub holds the only up-to-date copy of some records.',
    'Some records are stored only on this hub (21 groups). Add a hub that stores data.',
    'a reason this UI does not know yet',
  ]);
});

test('runsAlone: one hub with nothing under way gets the calm card', () => {
  assert.equal(runsAlone([member({})], false), true);
  assert.equal(runsAlone([], false), false);
  assert.equal(runsAlone([member({}), member({ id: 'hub-c' })], false), false);
  assert.equal(runsAlone([member({})], true), false, 'a CA rotation stays in view');
  assert.equal(runsAlone([member({ draining: true, progress: 10 })], false), false);
  assert.equal(runsAlone([member({ syncing: true })], false), false);
});

test('survivesAStop never says Yes while this hub is not safe to stop', () => {
  const ha = { node_id: 'hub-a', storage_members: 2, replicas: 2, highly_available: true };
  const up = [member({ id: 'hub-a' }), member()];
  const behind = { safe: false, reasons: [{ kind: 'replica_behind', member: 'hub-b', buckets: 3, message: 'replica hub-b is behind' }] };
  const syncing = survivesAStop({ ...ha, members: up, safe_to_stop: behind });
  assert.deepEqual([syncing.ok, syncing.title, syncing.syncing], [false, 'Syncing', true]);
  const lone = survivesAStop({ ...ha, members: up, safe_to_stop: { safe: false, reasons: [{ kind: 'no_other_master', message: '' }] } });
  assert.deepEqual([lone.ok, lone.title], [false, 'Not yet']);
  assert.equal(survivesAStop({ ...ha, members: up, safe_to_stop: { safe: true } }).title, 'Yes, with limits');
  assert.equal(survivesAStop({ ...ha, members: [...up, member({ id: 'hub-c' })], safe_to_stop: { safe: true } }).title, 'Yes');
  // A member down still says so first.
  assert.equal(survivesAStop({ ...ha, members: [up[0], member({ state: 'dead' })], safe_to_stop: behind }).title, 'Not now');
});

test('clusterUnavailableText names the hub down and what was done', () => {
  const up = member({ id: 'hub-a' });
  const nothing = clusterUnavailableText([up, member({ state: 'dead' })], { label: 'Pi-hole', installed: false, setUp: false });
  assert.equal(nothing.header, 'Hub hub-b is unreachable');
  assert.match(nothing.text, /^The cluster cannot install plugins right now\. Nothing was installed\./);
  const installed = clusterUnavailableText([up, member({ state: 'suspect' })], { label: 'Pi-hole', installed: true, setUp: false });
  assert.equal(installed.header, 'Hub hub-b is not answering');
  assert.match(installed.text, /Pi-hole is installed; its settings were not saved\./);
  const channel = clusterUnavailableText(undefined, { label: 'ntfy', installed: true, setUp: true });
  assert.equal(channel.header, 'Another hub of the cluster cannot be reached');
  assert.match(channel.text, /the channel was not created/);
  const two = clusterUnavailableText([up, member({ state: 'dead' }), member({ id: 'hub-c', state: 'dead' })], { label: 'x', installed: false, setUp: false });
  assert.equal(two.header, 'Hubs hub-b and hub-c are unreachable');
  const isolated = clusterUnavailableText([up, member({ state: 'dead' })], { label: 'x', installed: false, setUp: false }, 'isolated');
  assert.equal(isolated.header, 'This hub is cut off from the cluster');
  assert.equal(clusterUnavailableText(undefined, { label: 'x', installed: false, setUp: false }, 'isolated').header, 'This hub is cut off from the cluster');
  assert.match(isolated.text, /^This hub has reached no other hub of the cluster for a while.*Nothing was installed\./);
});

test('clusterRefusal: a hub down, or this hub cut off; never another denial', () => {
  assert.equal(clusterRefusal(503, 'cluster_unavailable', {}), 'unavailable');
  assert.equal(clusterRefusal(403, 'forbidden', { by: 'floor:isolated' }), 'isolated');
  assert.equal(clusterRefusal(403, 'forbidden', { by: 'policy' }), undefined);
  assert.equal(clusterRefusal(403, 'forbidden', undefined), undefined);
  assert.equal(clusterRefusal(503, 'unavailable', {}), undefined);
});

test('safeToStopLine: a hub that is up and behind is syncing, one that is down is down', () => {
  const reasons = [{ kind: 'replica_behind', member: 'hub-b', buckets: 3, message: 'replica hub-b is behind' }];
  const line = (state) =>
    safeToStopLine({ node_id: 'hub-a', members: [member({ id: 'hub-a' }), member({ state })], safe_to_stop: { safe: false, reasons } }).reasons[0];
  assert.match(line('alive'), /^Hub hub-b is still syncing:/);
  assert.match(line('dead'), /^Hub hub-b is down, so/);
  assert.match(line('suspect'), /^Hub hub-b is not answering, so/);
});

test('survivesAStop with 2 hubs says what the one left does alone (#587)', () => {
  const ha = { node_id: 'hub-a', storage_members: 2, replicas: 2, highly_available: true };
  const a = member({ id: 'hub-a' });
  const two = survivesAStop({ ...ha, members: [a, member()], safe_to_stop: { safe: true, alone: true } });
  assert.deepEqual([two.ok, two.limited, two.title], [true, true, 'Yes, with limits']);
  assert.match(two.text, /keeps sign-in, re-auth, the audit log, plugin pages and safe actions/);
  assert.match(two.text, /After 60 s alone it refuses risky actions/);
  assert.match(two.text, /runbook runs also wait/);
  assert.match(two.text, /Run 3 hubs/);
  // A hub that left, or an agent host, is not one of the hubs.
  const three = survivesAStop({ ...ha, members: [a, member(), member({ id: 'hub-c' })] });
  assert.deepEqual([three.ok, three.limited, three.title], [true, undefined, 'Yes']);
  const left = survivesAStop({ ...ha, members: [a, member(), member({ id: 'hub-c', state: 'left' })] });
  assert.equal(left.title, 'Yes, with limits');
  const agent = survivesAStop({ ...ha, members: [a, member(), member({ id: 'pi', roles: ['node'] })] });
  assert.equal(agent.title, 'Yes, with limits');
});

test('safeToStopLine says the other hub runs alone once this one stops (#587)', () => {
  const alone = safeToStopLine({ node_id: 'a', safe_to_stop: { safe: true, alone: true } });
  assert.equal(alone.ok, true);
  assert.equal(alone.reasons.length, 2);
  assert.match(alone.reasons[1], /^Once it stops, the other hub runs alone: it keeps sign-in, re-auth/);
  assert.match(alone.reasons[1], /until the other hub is back\.$/);
  assert.equal(safeToStopLine({ node_id: 'a', safe_to_stop: { safe: true } }).reasons.length, 1);
});
