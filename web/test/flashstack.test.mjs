// The flashbar's stack: what shows on the page open and what stacks. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { dismissFlash, flash, flashes } from '../src/components/ui/flashes.ts';
import { pointsHere, stackFlashes, stackSummary } from '../src/components/ui/flashstack.ts';

/** A React element as a flash's action holds it: a link with its href in props. */
const link = (href) => ({ type: 'a', props: { href, children: 'Review' } });

test('a message whose button opens the page open is hidden there, and only there', () => {
  const held = { type: 'info', action: link('#/approvals') };
  assert.equal(pointsHere(held, '#/approvals'), true);
  assert.equal(pointsHere(held, '#/approvals?x=1'), true);
  assert.equal(pointsHere(held, '#/automations'), false);
  assert.equal(pointsHere({ type: 'in-progress', action: link('#/approvals') }, '#/approvals'), true);
  // A failure or a warning stays readable wherever it points.
  assert.equal(pointsHere({ type: 'error', action: link('#/approvals') }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'warning', action: link('#/approvals') }, '#/approvals'), false);
  // A success is the outcome of what someone just did there: it shows.
  assert.equal(pointsHere({ type: 'success', action: link('#/approvals') }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'info', autoDismiss: true, action: link('#/approvals') }, '#/approvals'), false);
  // No link, a button, or a link off the app: it shows.
  assert.equal(pointsHere({ type: 'info' }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'info', action: { type: 'button', props: { onClick() {} } } }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'info', action: link('https://example.invalid/approvals') }, '#/approvals'), false);
});

test('notices pile into the newest one from three messages on; failures, warnings and successes always show', () => {
  const a = { id: 'a', type: 'info' };
  const b = { id: 'b', type: 'in-progress' };
  const c = { id: 'c', type: 'info' };
  // Two messages: nothing stacks.
  assert.deepEqual(stackFlashes([a, c], false), { shown: [a, c], stacked: [] });
  // Three notices: the newest shows, on top of the other two.
  assert.deepEqual(stackFlashes([a, b, c], false), { shown: [c], stacked: [a, b], top: c });
  // A failure or a warning is never stacked away, nor a success (a toast that goes by itself).
  const e = { id: 'e', type: 'error' };
  const w = { id: 'w', type: 'warning' };
  const s = { id: 's', type: 'success', autoDismiss: true };
  assert.deepEqual(stackFlashes([e, a, c], false), { shown: [e, c], stacked: [a], top: c });
  assert.deepEqual(stackFlashes([a, c, s], false), { shown: [c, s], stacked: [a], top: c });
  assert.deepEqual(stackFlashes([e, w, a], false), { shown: [e, w, a], stacked: [] });
  assert.deepEqual(stackFlashes([e, e, e], false).stacked, []);
  // An info toast goes by itself too: it is not a notice that piles up.
  const t = { id: 't', type: 'info', autoDismiss: true };
  assert.deepEqual(stackFlashes([a, t, e], false).stacked, []);
  // Opened, every message shows.
  assert.deepEqual(stackFlashes([a, b, c], true), { shown: [a, b, c], stacked: [] });
});

test('the stack says how many notices it holds', () => {
  assert.equal(stackSummary([{ type: 'info' }, { type: 'info' }, { type: 'error' }]), '2 notices');
  assert.equal(stackSummary([{ type: 'info' }, { type: 'in-progress' }, { type: 'in-progress' }]), '1 notice, 2 in progress');
});

test('a fourth held run pushes out no failure and no other held notice; only old successes make room', () => {
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
  flash({ id: 'err', type: 'error', header: 'Save failed' });
  flash({ id: 'held-1', type: 'info', header: 'Waiting for approval: one' });
  flash({ id: 'held-2', type: 'info', header: 'Waiting for approval: two' });
  flash({ id: 'held-3', type: 'info', header: 'Waiting for approval: three' });
  assert.deepEqual(
    flashes().map((f) => f.id),
    ['err', 'held-1', 'held-2', 'held-3'],
  );
  // Past three, the oldest success and toast go first; the newest message always shows.
  flash({ id: 'ok-old', type: 'success', content: 'Saved' });
  flash({ id: 'toast', type: 'info', content: 'Copied', autoDismiss: true });
  assert.deepEqual(
    flashes().map((f) => f.id),
    ['err', 'held-1', 'held-2', 'held-3', 'toast'],
  );
  flash({ id: 'warn', type: 'warning', header: 'Plain HTTP' });
  assert.deepEqual(
    flashes().map((f) => f.id),
    ['err', 'held-1', 'held-2', 'held-3', 'warn'],
  );
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
});

test('a failure raised again, under its id or with the same words, stays one message', () => {
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
  for (let i = 0; i < 5; i++) {
    flash({ id: 'save-error', type: 'error', header: 'Save failed', content: `try ${String(i)}` });
    flash({ type: 'error', header: 'Cannot reach the hub' });
  }
  assert.deepEqual(
    flashes().map((f) => [f.header, f.content]),
    [
      ['Save failed', 'try 4'],
      ['Cannot reach the hub', undefined],
    ],
  );
  // Other words are another message.
  flash({ type: 'error', header: 'Delete failed' });
  assert.equal(flashes().length, 3);
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
});
