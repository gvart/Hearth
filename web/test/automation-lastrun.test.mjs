// The newest run per owner, and the reasons a Save is not ready. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { copyId, newestRuns, saveBlockedReason } from '../src/automations/lastrun.ts';
import { indicatorOf } from '../src/runstatus.ts';

test('every status has an icon type, so a table never shows a colour alone', () => {
  assert.equal(indicatorOf('succeeded'), 'success');
  assert.equal(indicatorOf('failed'), 'error');
  assert.equal(indicatorOf('denied'), 'error');
  assert.equal(indicatorOf('running'), 'in-progress');
  assert.equal(indicatorOf('waiting'), 'warning');
  assert.equal(indicatorOf('cancelled'), 'stopped');
  assert.equal(indicatorOf('pending'), 'pending');
  assert.equal(indicatorOf('something new'), 'stopped');
});

test('the newest run of each owner wins, whatever the order', () => {
  const runs = [
    { id: 1, owner: 'a', started_at: '2026-01-01T10:00:00Z', status: 'failed' },
    { id: 2, owner: 'a', started_at: '2026-01-02T10:00:00Z', status: 'succeeded' },
    { id: 3, owner: 'b', started_at: '2026-01-01T09:00:00Z', status: 'failed' },
    { id: 4, owner: '', started_at: '2026-01-03T09:00:00Z', status: 'failed' },
    { id: 5, owner: 'a', started_at: 'not a time', status: 'failed' },
  ];
  const m = newestRuns(runs, (r) => r.owner);
  assert.equal(m.get('a').id, 2);
  assert.equal(m.get('b').id, 3);
  assert.equal(m.size, 2);
});

test('a Save says why it is not ready, in the order of what to fix first', () => {
  const ok = { busy: false, isNew: false, changed: true };
  assert.equal(saveBlockedReason(ok), undefined);
  assert.match(saveBlockedReason({ ...ok, busy: true }), /finish/);
  assert.match(saveBlockedReason({ ...ok, noId: true, missing: 'Pick a channel for step 1' }), /id/);
  assert.equal(saveBlockedReason({ ...ok, missing: 'Pick a channel for step 1' }), 'Pick a channel for step 1');
  assert.equal(saveBlockedReason({ ...ok, changed: false }), 'No changes to save.');
});

test('a copy takes a free id that the hub accepts', () => {
  assert.equal(copyId('offline-alert', []), 'offline-alert-copy');
  assert.equal(copyId('offline-alert', ['offline-alert-copy']), 'offline-alert-copy-2');
  assert.equal(copyId('offline-alert', ['offline-alert-copy', 'offline-alert-copy-2']), 'offline-alert-copy-3');
  const long = 'a'.repeat(64);
  const copy = copyId(long, []);
  assert.ok(copy.length <= 64 && copy.endsWith('-copy'));
});

test('a new file is ready to save as it stands, even before a change', () => {
  assert.equal(saveBlockedReason({ busy: false, isNew: true, changed: false }), undefined);
});
