// Run now: when an automation can be run by hand, and what a refused run says. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { runNowBlockedReason, runRefusal } from '../src/automations/runnow.ts';

test('a saved automation with a manual trigger can be run now', () => {
  assert.equal(runNowBlockedReason({ saved: true, manual: true }), undefined);
  // Not known yet (a file the editor cannot read): the hub decides.
  assert.equal(runNowBlockedReason({ saved: true, manual: undefined }), undefined);
});

test('run now says why it is off', () => {
  assert.match(runNowBlockedReason({ saved: false, manual: true }), /^Save it first/);
  assert.match(runNowBlockedReason({ saved: true, dirty: true, manual: true }), /^Save your changes first/);
  assert.match(runNowBlockedReason({ saved: true, busy: true, manual: true }), /^Wait/);
  assert.match(runNowBlockedReason({ saved: true, invalid: true, manual: true }), /^Fix its problems/);
  assert.match(runNowBlockedReason({ saved: true, manual: false }), /"Run by hand" trigger/);
});

test('an unsaved automation is blocked before anything else', () => {
  assert.match(runNowBlockedReason({ saved: false, dirty: true, busy: true, manual: false }), /^Save it first/);
});

test("a refusal reads as a sentence, from the hub's message", () => {
  assert.equal(
    runRefusal('it is running already, and its mode starts no other run meanwhile: try again once it finishes'),
    'It is running already, and its mode starts no other run meanwhile: try again once it finishes.',
  );
  assert.equal(runRefusal('denied by policy'), 'Denied by policy.');
  assert.equal(runRefusal('Cancelled: the action needs your password.'), 'Cancelled: the action needs your password.');
  assert.equal(runRefusal(''), 'The run did not start.');
});
