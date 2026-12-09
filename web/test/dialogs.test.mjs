// Dialogs and page messages: the word a typed confirmation asks for, and toast() as a flashbar
// message. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { confirmButtonVariant, focusStartsOnCancel, wordToType } from '../src/components/confirmword.ts';
import { dismissFlash, flash, flashes } from '../src/components/ui/flashes.ts';
import { toast } from '../src/components/ui/toasts.ts';

test('the confirm button follows the class unless a variant is asked; the focus stays on Cancel for a dangerous class', () => {
  assert.equal(confirmButtonVariant('dangerous'), 'danger');
  assert.equal(confirmButtonVariant('safe'), 'primary');
  assert.equal(confirmButtonVariant('dangerous', 'primary'), 'primary');
  assert.equal(confirmButtonVariant('safe', 'danger'), 'danger');
  // A dangerous save drawn as primary still starts on Cancel.
  assert.equal(focusStartsOnCancel(undefined, 'dangerous'), true);
  assert.equal(focusStartsOnCancel(undefined, 'safe'), false);
  assert.equal(focusStartsOnCancel(undefined, 'safe', true), true);
  // With a word to type, the focus goes to its box instead.
  assert.equal(focusStartsOnCancel('hub-b', 'dangerous'), false);
});

test('a typed confirmation asks for the name given, else "confirm"', () => {
  const cases = [
    [undefined, undefined],
    [false, undefined],
    [true, 'confirm'],
    ['nas-sim', 'nas-sim'],
    // An empty name never skips the typed check.
    ['', 'confirm'],
    ['   ', 'confirm'],
  ];
  for (const [prop, want] of cases) {
    assert.equal(wordToType(prop), want, `typeToConfirm=${JSON.stringify(prop)}`);
  }
});

test('toast() shows a success message in the flashbar, in place of the last one', () => {
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
  const failed = flash({ type: 'error', header: 'Save failed' });
  toast('Saved');
  toast('Saved again');
  const shown = flashes();
  assert.deepEqual(
    shown.map((f) => [f.type, f.content ?? f.header]),
    [
      ['error', 'Save failed'],
      ['success', 'Saved again'],
    ],
  );
  // A toast goes by itself (Flashbar times it) and has its ×; an error flash waits for the viewer.
  assert.equal(shown[1].autoDismiss, true);
  assert.notEqual(shown[1].dismissible, false);
  assert.notEqual(shown[0].autoDismiss, true);
  dismissFlash(shown[1].id);
  assert.deepEqual(
    flashes().map((f) => f.id),
    [failed],
  );
  // A toast after its own was dismissed still shows.
  toast('Saved once more');
  assert.equal(flashes().length, 2);
});
