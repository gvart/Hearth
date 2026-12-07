// The pure logic behind the shared primitives: table filter, sort and paging, remembered
// preferences, typed confirmation, wizard steps. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  compareValues,
  confirmMatches,
  counterText,
  filterRows,
  nextSort,
  pageCount,
  paginate,
  parsePrefs,
  rangeText,
  sortRows,
  stepAfter,
} from '../src/components/ui/logic.ts';

const rows = [
  { name: 'nas', os: 'linux', seen: 30 },
  { name: 'pi-4', os: 'linux', seen: 5 },
  { name: 'laptop', os: 'darwin', seen: undefined },
  { name: 'Pi-5', os: 'linux', seen: 12 },
];
const text = (r) => `${r.name} ${r.os}`;
const value = (r, id) => r[id];
const names = (rs) => rs.map((r) => r.name);

test('the text filter needs every word, in any case', () => {
  assert.equal(filterRows(rows, '', text).length, 4);
  assert.deepEqual(names(filterRows(rows, 'NAS', text)), ['nas']);
  assert.deepEqual(names(filterRows(rows, 'pi linux', text)), ['pi-4', 'Pi-5']);
  assert.deepEqual(filterRows(rows, 'nothing', text), []);
});

test('sorting is stable, reads numbers as numbers and puts rows with no value last either way', () => {
  assert.deepEqual(names(sortRows(rows, { id: 'seen', desc: false }, value)), ['pi-4', 'Pi-5', 'nas', 'laptop']);
  assert.deepEqual(names(sortRows(rows, { id: 'seen', desc: true }, value)), ['nas', 'Pi-5', 'pi-4', 'laptop']);
  assert.deepEqual(names(sortRows(rows, { id: 'os', desc: false }, value)), ['laptop', 'nas', 'pi-4', 'Pi-5']);
  assert.deepEqual(sortRows(rows, undefined, value), rows);
  assert.ok(compareValues('host2', 'host10') < 0);
});

test('a press on a header sorts ascending, then descending, and a new column starts ascending', () => {
  assert.deepEqual(nextSort(undefined, 'a'), { id: 'a', desc: false });
  assert.deepEqual(nextSort({ id: 'a', desc: false }, 'a'), { id: 'a', desc: true });
  assert.deepEqual(nextSort({ id: 'a', desc: true }, 'a'), { id: 'a', desc: false });
  assert.deepEqual(nextSort({ id: 'a', desc: true }, 'b'), { id: 'b', desc: false });
});

test('pagination always has a page, and a page past the end is the last', () => {
  assert.equal(pageCount(0, 10), 1);
  assert.equal(pageCount(21, 10), 3);
  const many = Array.from({ length: 25 }, (_, i) => i);
  assert.deepEqual(paginate(many, 1, 10), many.slice(0, 10));
  assert.deepEqual(paginate(many, 3, 10), many.slice(20));
  assert.deepEqual(paginate(many, 9, 10), many.slice(20));
  assert.deepEqual(paginate([], 1, 10), []);
});

test('the counter and the range say what is shown of what there is', () => {
  assert.equal(counterText(12, 12), '(12)');
  assert.equal(counterText(3, 12), '(3/12)');
  assert.equal(rangeText(1, 10, 42), '1 to 10 of 42');
  assert.equal(rangeText(5, 10, 42), '41 to 42 of 42');
  assert.equal(rangeText(1, 10, 0), '0 of 0');
});

test('stored preferences are read back, and anything malformed falls back', () => {
  const fb = { pageSize: 25, density: 'comfortable' };
  const sizes = [10, 25, 50];
  assert.deepEqual(parsePrefs(null, sizes, fb), fb);
  assert.deepEqual(parsePrefs('not json', sizes, fb), fb);
  assert.deepEqual(parsePrefs('{"pageSize":50,"density":"compact","visible":["a"]}', sizes, fb), {
    pageSize: 50,
    density: 'compact',
    visible: ['a'],
  });
  assert.deepEqual(parsePrefs('{"pageSize":7,"density":"huge","visible":[1]}', sizes, fb), { ...fb, visible: undefined });
});

test('a typed confirmation is the word in any case, and nothing else', () => {
  assert.ok(confirmMatches('confirm', 'confirm'));
  assert.ok(confirmMatches('  CONFIRM ', 'confirm'));
  assert.ok(confirmMatches('Confirm'));
  assert.ok(!confirmMatches('confirmed'));
  assert.ok(!confirmMatches(''));
});

test('a wizard stays inside its steps', () => {
  assert.equal(stepAfter(0, 3, -1), 0);
  assert.equal(stepAfter(0, 3, 1), 1);
  assert.equal(stepAfter(2, 3, 1), 2);
});
