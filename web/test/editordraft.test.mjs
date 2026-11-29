// An editor's unsaved text, kept in sessionStorage. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { draftKey, dropDraft, keepDraft, listDrafts, readAnswers, readDraft } from '../src/editordraft.ts';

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

/** A store that lists its keys, as sessionStorage does. */
function listing() {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, v),
    removeItem: (k) => m.delete(k),
    get length() {
      return m.size;
    },
    key: (i) => [...m.keys()][i] ?? null,
  };
}

test("a template's answers are kept until its file is, and are no file to restore", () => {
  const s = memory();
  const key = draftKey('automation', 'new:offline-alert');
  keepDraft(key, { yaml: '', revision: '', answers: { channel: 'phone' } }, s);
  assert.deepEqual(readAnswers(key, s), { channel: 'phone' });
  assert.equal(readDraft(key, '', s), null);
  // Continue writes the file: the answers are in it now.
  keepDraft(key, { yaml: 'id: offline-alert\n', revision: '' }, s);
  assert.equal(readAnswers(key, s), null);
  assert.deepEqual(readDraft(key, '', s), { yaml: 'id: offline-alert\n', revision: '' });
});

test('the list finds the drafts of its kind, with their description', () => {
  const s = listing();
  keepDraft(draftKey('automation', 'new:offline-alert'), { yaml: 'id: a\ndescription: "Tell me"\n', revision: '' }, s);
  keepDraft(draftKey('automation', 'disk'), { yaml: 'id: disk\n', revision: 'r' }, s);
  keepDraft(draftKey('automation', 'new:site-down'), { yaml: '', revision: '', answers: { url: 'x' } }, s);
  keepDraft(draftKey('runbook', 'r.yaml'), { yaml: 'id: r\n', revision: '' }, s);
  s.setItem('unrelated', '1');
  s.setItem(draftKey('automation', 'broken'), '{not json');
  assert.deepEqual(listDrafts('automation', s), [
    { name: 'disk', title: '' },
    { name: 'new:offline-alert', title: 'Tell me' },
    { name: 'new:site-down', title: '' },
  ]);
  assert.deepEqual(
    listDrafts('runbook', s).map((d) => d.name),
    ['r.yaml'],
  );
  assert.deepEqual(listDrafts('automation', memory()), []);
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
