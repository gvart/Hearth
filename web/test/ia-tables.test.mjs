// Round-6 collections: an empty table's headers offer no sorting, and property filters fold into
// one Filters button on a phone. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { createElement } from 'react';
import { collapsesFilters, sortsColumn } from '../src/components/ui/tablefold.ts';

test('an empty table offers no sorting: there is nothing to put in order', () => {
  assert.equal(sortsColumn({ sortingField: 'name' }, 3), true);
  assert.equal(sortsColumn({ sortingField: () => 1 }, 1), true);
  assert.equal(sortsColumn({ sortingField: 'name' }, 0), false);
  assert.equal(sortsColumn({}, 3), false);
});

test('property filters fold into Filters on a phone, unless the page folds its own', () => {
  const controls = createElement('select');
  assert.equal(collapsesFilters({ controls }), true);
  assert.equal(collapsesFilters({ controls, remote: false }), true);
  // The audit log's filters run on the hub, and the page folds them into its own sheet.
  assert.equal(collapsesFilters({ controls, remote: true }), false);
  // Nothing to fold.
  assert.equal(collapsesFilters(undefined), false);
  assert.equal(collapsesFilters({ controls: null }), false);
  assert.equal(collapsesFilters({ controls: false }), false);
});

test('the Filters button shows on a phone only, and the filters row hides there', () => {
  const css = readFileSync(new URL('../src/components/ui/table.css', import.meta.url), 'utf8');
  const phone = css.slice(css.indexOf('@media (max-width: 600px)'));
  assert.match(css, /\.ui-table-filter\.ui-table-filters-open \{\n {2}display: none;/);
  assert.match(phone, /\.ui-table-tools-main > \.ui-table-filters\.is-folding \{\n {4}display: none;/);
  assert.match(phone, /\.ui-table-filter\.ui-table-filters-open \{\n {4}display: inline-flex;/);
  // Only filters that fold hide: the audit log's own (remote) stay in the row with its own Filters.
  const table = readFileSync(new URL('../src/components/ui/Table.tsx', import.meta.url), 'utf8');
  assert.match(table, /filterBox\(propertyFilter\.controls, folds\)/);
  assert.doesNotMatch(phone, /\.ui-table-tools-main > \.ui-table-filters \{/);
});
