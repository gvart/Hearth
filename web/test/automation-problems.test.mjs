// The hub's problems placed on the visual editor's steps and fields. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readAutomation } from '../src/automations/model.ts';
import { friendly, placeProblems, stepKey } from '../src/automations/problems.ts';

const file = `id: offline-alert
description: Tell me when a device goes offline.
triggers:
  - type: device
    to: offline
actions:
  - type: notify
    channel: phone
    title: "{{ .Trigger.Name }} is offline"
    message: "{{ .Trigger.Hostname }} stopped reporting"
`;

const model = () => {
  const r = readAutomation(file);
  assert.ok(r.ok);
  return r.model;
};

test('a missing channel lands on the channel field, in words without the CLI flag or step id', () => {
  const placed = placeProblems(model(), [
    { line: 8, message: 'action notify-1: no notification channel "phone" on this hub (see hearth hub --notify-config)' },
    { line: 1, message: 'an automation needs at least one action' },
  ]);
  assert.deepEqual(placed.general, []);
  assert.deepEqual(placed.steps[stepKey('actions', 0)], [
    { field: 'channel', message: 'There is no channel called "phone" on this hub. Pick one, or add a new channel.' },
  ]);
  const all = JSON.stringify(placed);
  assert.doesNotMatch(all, /--notify-config|notify-1|Line \d/);
});

test('a problem on the step\'s own line goes on the field it names, else on the step', () => {
  const placed = placeProblems(model(), [
    { line: 7, message: 'action notify-1: message is required' },
    { line: 7, message: 'action notify-1: no notification channel "x" on this hub (see hearth hub --notify-config)' },
    { line: 7, message: 'action notify-1: something odd' },
  ]);
  assert.deepEqual(placed.steps[stepKey('actions', 0)], [
    { field: 'message', message: 'Message is required.' },
    { field: 'channel', message: 'There is no channel called "x" on this hub. Pick one, or add a new channel.' },
    { message: 'Something odd.' },
  ]);
});

test('a bad id goes to the id; what has no place is kept, never dropped', () => {
  const placed = placeProblems(model(), [
    { line: 1, message: 'id "Bad" must be 1 to 64 lowercase letters' },
    { line: 0, message: 'automation id "offline-alert" is already used by other.yaml' },
    { line: 1, message: 'an automation needs at least one trigger' },
    { line: 40, message: 'something else entirely' },
  ]);
  assert.equal(placed.about.length, 2);
  assert.ok(placed.about.every((p) => p.field === 'id'));
  // The form shows a trigger, so "needs a trigger" is about a broken one, whose own problem says why.
  assert.deepEqual(placed.general, ['Something else entirely.']);
});

test('an empty list the form agrees is empty is said', () => {
  const r = readAutomation('id: a\ntriggers:\n  - type: manual\n');
  assert.ok(r.ok);
  const placed = placeProblems(r.model, [{ line: 1, message: 'an automation needs at least one action' }]);
  assert.deepEqual(placed.general, ['An automation needs at least one action.']);
});

test('friendly words end in a full stop and lose the step id', () => {
  assert.equal(friendly('trigger device-1: to must be online or offline'), 'To must be online or offline.');
  assert.equal(friendly('Already fine.'), 'Already fine.');
});
