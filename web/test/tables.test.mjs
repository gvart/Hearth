// Round-2 collections: the selection a filter change clears, and the revoked device state.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createElement } from 'react';
import { filterClearsSelection } from '../src/components/ui/logic.ts';
import { fieldIds } from '../src/components/ui/fieldids.ts';
import { isActionColumn, pagerText, tabsOverflow } from '../src/components/ui/tablelogic.ts';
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

test('the pager says how many rows there are while a filter matches none', () => {
  assert.equal(pagerText(1, 10, 0, 4), '0 of 4');
  assert.equal(pagerText(1, 10, 0, 0), '0 of 0');
  assert.equal(pagerText(1, 10, 3, 4), '1 to 3 of 3');
  assert.equal(pagerText(2, 10, 42, 42), '11 to 20 of 42');
});

test('an action column is one whose header is only for a screen reader, or one that says so', () => {
  assert.equal(isActionColumn({ header: createElement('span', { className: 'sr-only' }, 'Actions') }), true);
  assert.equal(isActionColumn({ header: createElement('span', { className: 'sr-only' }, 'Decide') }), true);
  assert.equal(isActionColumn({ header: 'Name' }), false);
  assert.equal(isActionColumn({ header: createElement('span', { className: 'mono' }, 'IP') }), false);
  assert.equal(isActionColumn({ header: 'Run', actions: true }), true);
  assert.equal(isActionColumn({ header: createElement('span', { className: 'sr-only' }, 'Select'), actions: false }), false);
});

test('tabs that overflow say on which side there is more', () => {
  assert.deepEqual(tabsOverflow(0, 390, 390), { start: false, end: false });
  assert.deepEqual(tabsOverflow(0, 390, 600), { start: false, end: true });
  assert.deepEqual(tabsOverflow(100, 390, 600), { start: true, end: true });
  assert.deepEqual(tabsOverflow(210, 390, 600), { start: true, end: false });
});

test('a form field describes its control by the description, the error and the constraint, in that order', () => {
  assert.deepEqual(fieldIds('f', { hint: false, error: false, constraint: false }), {
    hint: undefined,
    error: undefined,
    constraint: undefined,
    describedBy: undefined,
  });
  const all = fieldIds('f', { hint: true, error: true, constraint: true });
  assert.equal(all.describedBy, 'f-description f-error f-constraint');
  assert.equal(fieldIds('f', { hint: true, error: false, constraint: true }).describedBy, 'f-description f-constraint');
});
