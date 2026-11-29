// An editor's unsaved text, kept in sessionStorage. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { draftKey, dropDraft, keepDraft, readDraft } from '../src/editordraft.ts';

function memory() {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, v),
    removeItem: (k) => m.delete(k),
  };
}

test('a kept draft is offered back with the revision it started from, until dropped', () => {
  const s = memory();
  const key = draftKey('automation', 'offline-alert');
  assert.ok(keepDraft(key, { yaml: 'id: a\n', revision: 'r1' }, s));
  assert.deepEqual(readDraft(key, 'id: b\n', s), { yaml: 'id: a\n', revision: 'r1' });
  dropDraft(key, s);
  assert.equal(readDraft(key, 'id: b\n', s), null);
});

test('a draft equal to what the editor opens with is nothing to restore', () => {
  const s = memory();
  const key = draftKey('runbook', 'x.yaml');
  keepDraft(key, { yaml: 'id: x\n', revision: '' }, s);
  assert.equal(readDraft(key, 'id: x\n', s), null);
});

test('each editor has its own draft', () => {
  assert.notEqual(draftKey('automation', 'a'), draftKey('runbook', 'a'));
  assert.notEqual(draftKey('automation', 'a'), draftKey('automation', 'b'));
});

test('a broken or missing store keeps and returns nothing, without throwing', () => {
  const broken = {
    getItem: () => '{not json',
    setItem: () => {
      throw new Error('full');
    },
    removeItem: () => {
      throw new Error('denied');
    },
  };
  assert.equal(keepDraft('k', { yaml: 'a', revision: '' }, broken), false);
  assert.equal(readDraft('k', '', broken), null);
  dropDraft('k', broken);
});
