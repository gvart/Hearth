// The Devices table's logic: statuses, filters, bulk upgrade targets. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  automationMentions,
  remainingIds,
  stopsBulkRun,
  deviceFilterActive,
  deviceFilterText,
  deviceStatusType,
  filterChoices,
  matchesDeviceFilter,
  noDeviceFilter,
  statusRank,
  upgradeTargets,
  widgetsToAdd,
} from '../src/devicelist.ts';

test('a status is drawn as a state, never only a colour', () => {
  assert.equal(deviceStatusType('online'), 'success');
  assert.equal(deviceStatusType('offline'), 'stopped');
  assert.equal(deviceStatusType('unknown'), 'pending');
  assert.deepEqual(['offline', 'online', 'unknown'].sort((a, b) => statusRank(a) - statusRank(b)), ['online', 'unknown', 'offline']);
});

test('the text filter reaches the name, the address and the labels', () => {
  const d = { id: 'abc', name: 'nas', hostname: 'nas.lan', os: 'linux', labels: { room: 'attic' } };
  const text = deviceFilterText(d, '10.0.0.7').toLowerCase();
  for (const word of ['nas', '10.0.0.7', 'room=attic', 'linux', 'abc']) {
    assert.ok(text.includes(word), word);
  }
});

test('property filters combine, and an empty one means any', () => {
  const pi = { status: 'online', os: 'linux', labels: { room: 'attic', role: 'dns' } };
  assert.ok(matchesDeviceFilter(pi, 'agent', noDeviceFilter));
  assert.ok(!deviceFilterActive(noDeviceFilter));
  const cases = [
    [{ status: 'offline' }, false],
    [{ status: 'online', os: 'linux' }, true],
    [{ os: 'windows' }, false],
    [{ source: 'protocol' }, false],
    [{ source: 'agent' }, true],
    [{ label: 'room=attic' }, true],
    [{ label: 'room=cellar' }, false],
    [{ label: 'role' }, true],
    [{ label: 'zone=a' }, false],
  ];
  for (const [f, want] of cases) {
    const filter = { ...noDeviceFilter, ...f };
    assert.ok(deviceFilterActive(filter));
    assert.equal(matchesDeviceFilter(pi, 'agent', filter), want, JSON.stringify(f));
  }
});

test('the filter choices are the distinct systems and labels, sorted', () => {
  const got = filterChoices([
    { os: 'linux', labels: { b: '1' } },
    { os: 'darwin', labels: { a: '2', b: '1' } },
    { os: '', labels: {} },
  ]);
  assert.deepEqual(got, { os: ['darwin', 'linux'], labels: ['a=2', 'b=1'] });
});

test('a bulk upgrade reaches online agents that upgrade themselves, and names the rest', () => {
  const old = { upgrade_available: true, remote_upgrade: true };
  const rows = [
    { id: 'a', status: 'online', agent_version: old },
    { id: 'b', status: 'offline', agent_version: old },
    { id: 'c', status: 'online', agent_version: { upgrade_available: false, remote_upgrade: true } },
    { id: 'd', status: 'online', agent_version: { upgrade_available: true, remote_upgrade: false } },
    { id: 'e', status: 'online' },
  ];
  const { upgradable, skipped } = upgradeTargets(rows);
  assert.deepEqual(upgradable.map((r) => r.id), ['a']);
  assert.deepEqual(skipped.map((r) => r.id), ['b', 'c', 'd', 'e']);
});

test('adding devices to a panel skips those it shows already', () => {
  assert.deepEqual(widgetsToAdd([{ entity: 'a' }], ['a', 'b']), [{ kind: 'device', entity: 'b', actions: [] }]);
  assert.deepEqual(widgetsToAdd([], []), []);
});

test('an automation names a device by its ID or its whole name', () => {
  const nas = { id: 'abc123', name: 'nas', hostname: 'nas.lan' };
  assert.ok(automationMentions('when:\n  device: nas\n', nas));
  assert.ok(automationMentions('target: "abc123"', nas));
  assert.ok(automationMentions('device: nas.lan', nas));
  assert.ok(!automationMentions('device: nas-backup', nas));
  assert.ok(!automationMentions('device: pi-hole', { id: 'x', name: 'pi', hostname: '' }));
  assert.ok(!automationMentions('device: anything', { id: '', name: '', hostname: '' }));
});

test("a bulk run stops when the password is cancelled or refused, and a retry skips what went through", () => {
  assert.ok(stopsBulkRun("reauth_cancelled"));
  assert.ok(stopsBulkRun("reauth_failed"));
  assert.ok(!stopsBulkRun("denied"));
  assert.ok(!stopsBulkRun(undefined));
  assert.deepEqual(remainingIds(["a", "b", "c"], new Set(["b"])), ["a", "c"]);
});
