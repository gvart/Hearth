// Round-2 collections: the selection a filter change clears, and the revoked device state.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { filterClearsSelection } from '../src/components/ui/logic.ts';
import { deviceStatusType, isRevoked, statusRank } from '../src/devicelist.ts';

test('any change of a filter clears the rows chosen, and nothing else does', () => {
  const before = JSON.stringify(['', '{"status":""}', 0]);
  // A property filter chip changed: its value, or a change event of a control that says none.
  assert.equal(filterClearsSelection(before, JSON.stringify(['', '{"status":"online"}', 0]), 2), true);
  assert.equal(filterClearsSelection(before, JSON.stringify(['', '{"status":""}', 1]), 1), true);
  // The text filter changed.
  assert.equal(filterClearsSelection(before, JSON.stringify(['pi', '{"status":""}', 0]), 1), true);
  // Nothing chosen, or the same filters (a re-render, new rows from the hub): nothing to clear.
  assert.equal(filterClearsSelection(before, JSON.stringify(['', '{"status":"online"}', 0]), 0), false);
  assert.equal(filterClearsSelection(before, before, 3), false);
});

test('a revoked device is an error, sorted last, and told apart from offline', () => {
  assert.equal(deviceStatusType('revoked'), 'error');
  assert.equal(deviceStatusType('offline'), 'stopped');
  assert.equal(isRevoked({ status: 'revoked' }), true);
  assert.equal(isRevoked({ status: 'offline' }), false);
  assert.deepEqual(
    ['revoked', 'offline', 'online', 'unknown'].sort((a, b) => statusRank(a) - statusRank(b)),
    ['online', 'unknown', 'offline', 'revoked'],
  );
});
