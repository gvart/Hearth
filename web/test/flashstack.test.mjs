// The flashbar's stack: what shows on the page open and what stacks. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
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
  // No link, a button, or a link off the app: it shows.
  assert.equal(pointsHere({ type: 'info' }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'info', action: { type: 'button', props: { onClick() {} } } }, '#/approvals'), false);
  assert.equal(pointsHere({ type: 'info', action: link('https://example.invalid/approvals') }, '#/approvals'), false);
});

test('one or two messages show as they are; three stack behind the most pressing one', () => {
  const a = { id: 'a', type: 'info' };
  const b = { id: 'b', type: 'success' };
  const c = { id: 'c', type: 'info' };
  assert.deepEqual(stackFlashes([a, b], false), { shown: [a, b], stacked: [] });
  // The newest shows when nothing failed.
  assert.deepEqual(stackFlashes([a, b, c], false), { shown: [c], stacked: [a, b] });
  // A failure is never stacked away under a notice, even an older one.
  const e = { id: 'e', type: 'error' };
  assert.deepEqual(stackFlashes([e, a, c], false), { shown: [e], stacked: [a, c] });
  const w = { id: 'w', type: 'warning' };
  assert.deepEqual(stackFlashes([a, w, c], false).shown, [w]);
  // Opened, every message shows.
  assert.deepEqual(stackFlashes([a, b, c], true), { shown: [a, b, c], stacked: [] });
});

test('the stack says how many messages of each kind it holds', () => {
  assert.equal(stackSummary([{ type: 'info' }, { type: 'info' }, { type: 'error' }]), '3 messages: 1 error, 2 notices');
  assert.equal(stackSummary([{ type: 'success' }, { type: 'warning' }, { type: 'in-progress' }]), '3 messages: 1 warning, 1 in progress, 1 success');
});
