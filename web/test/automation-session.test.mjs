// What the automation editor derives around a save: the id from the name, and when a save has
// nothing more to say than "Saved". Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { idFromName, savedQuietly } from '../src/automations/session.ts';

test('the id is the name as the hub takes ids', () => {
  const cases = [
    ['Tell me when a device goes offline.', 'tell-me-when-a-device-goes-offline'],
    ['  NAS: disk > 90%!  ', 'nas-disk-90'],
    ['Café crème', 'cafe-creme'],
    ['keep_snake_case', 'keep_snake_case'],
    ['---', ''],
    ['', ''],
  ];
  for (const [name, id] of cases) {
    assert.equal(idFromName(name), id, name);
  }
  const long = idFromName('a'.repeat(63) + ' b');
  assert.ok(long.length <= 64 && !long.endsWith('-'), long);
  for (const [name] of cases) {
    const id = idFromName(name);
    assert.ok(id === '' || /^[a-z0-9][a-z0-9_-]{0,63}$/.test(id), id);
  }
});

test('a save says only "Saved" when the hub runs it and every hub has it', () => {
  const base = { file: 'a.yaml', hub: 'hub', leader: true };
  assert.equal(savedQuietly({ ...base, cluster: false }), true);
  assert.equal(savedQuietly({ ...base, cluster: true, stored: true }), true);
  assert.equal(savedQuietly({ ...base, cluster: true }), false);
  assert.equal(savedQuietly({ ...base, cluster: false, warning: 'heads up' }), false);
});
