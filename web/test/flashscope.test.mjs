// Flash scope: which messages go and which only hide once another page opens. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { dismissFlash, flash, flashes, inScope, pageOpened, redirectGrace, samePage } from '../src/components/ui/flashes.ts';

const clear = () => {
  for (const f of flashes()) {
    dismissFlash(f.id);
  }
};
const ids = () => flashes().map((f) => f.id);

test('a message is in scope on the pages it names, a query ignored; unscoped, everywhere', () => {
  const run = { scope: ['#/automations/edit/disk', '#/automations', '#/approvals'] };
  assert.equal(inScope(run, '#/automations/edit/disk?tab=runs'), true);
  assert.equal(inScope(run, '#/automations'), true);
  assert.equal(inScope(run, '#/approvals'), true);
  assert.equal(inScope(run, '#/automations/edit/other'), false);
  assert.equal(inScope(run, '#/devices'), false);
  assert.equal(inScope({ scope: '#/' }, ''), true);
  assert.equal(inScope({}, '#/devices'), true);
});

test('"saved" toasts go once another page opens, unless raised just before (a redirect)', () => {
  clear();
  const t0 = 1_000_000;
  flash({ id: 'saved', type: 'success', content: 'Automation saved', autoDismiss: true }, t0);
  // The editor moves to the saved file's address at once: the toast goes along.
  pageOpened('#/automations/edit/new-one', t0 + 200);
  assert.deepEqual(ids(), ['saved']);
  // The next page later: it goes.
  pageOpened('#/devices', t0 + redirectGrace + 1);
  assert.deepEqual(ids(), []);
});

test('a failure, a warning or a held notice is never dropped by a page change', () => {
  clear();
  flash({ id: 'err', type: 'error', header: 'Could not duplicate' });
  flash({ id: 'warn', type: 'warning', header: 'Plain HTTP' });
  flash({ id: 'held', type: 'info', header: 'Waiting for approval: disk' });
  flash({ id: 'going', type: 'in-progress', header: 'Running disk' });
  pageOpened('#/devices', Date.now() + 60_000);
  assert.deepEqual(ids(), ['err', 'warn', 'held', 'going']);
  clear();
});

test("a run's failure hides on unrelated pages and shows again on its automation and Automations", () => {
  clear();
  const scope = ['#/automations/edit/disk', '#/automations', '#/approvals'];
  flash({ id: 'run-automation-disk', type: 'error', header: 'Run failed: disk', scope });
  for (const page of ['#/devices', '#/settings/policy', '#/']) {
    pageOpened(page, Date.now() + 60_000);
    assert.deepEqual(ids(), ['run-automation-disk'], page);
    assert.equal(inScope(flashes()[0], page), false, page);
  }
  for (const page of ['#/automations', '#/automations/edit/disk', '#/approvals']) {
    pageOpened(page, Date.now() + 60_000);
    assert.equal(inScope(flashes()[0], page), true, page);
  }
  // Only the viewer removes it.
  dismissFlash('run-automation-disk');
  assert.deepEqual(ids(), []);
});

test("a run's success goes off its pages and stays on them", () => {
  clear();
  const scope = ['#/automations/edit/disk', '#/automations'];
  flash({ id: 'ok', type: 'success', header: 'Run finished: disk', autoDismiss: true, scope }, 0);
  pageOpened('#/automations', 1);
  assert.deepEqual(ids(), ['ok']);
  // A scoped success has no redirect grace: it is about its pages only.
  pageOpened('#/devices', 2);
  assert.deepEqual(ids(), []);
});

test('the scoped flashes of the FOLLOWUPS hide off their page but are not lost', () => {
  clear();
  flash({ id: 'notify-test-home', type: 'error', header: 'The test to home was not sent', scope: '#/notifications' });
  flash({ id: 'preflight-automation', type: 'warning', header: 'Policy refuses a step', scope: '#/automations/edit/x' });
  flash({ id: 'connect-result', type: 'info', content: 'Set up, not read yet', scope: '#/integrations/pihole' });
  pageOpened('#/devices', Date.now() + 60_000);
  assert.equal(flashes().length, 3);
  assert.deepEqual(
    flashes().filter((f) => inScope(f, '#/devices')),
    [],
  );
  assert.deepEqual(
    flashes()
      .filter((f) => inScope(f, '#/notifications'))
      .map((f) => f.id),
    ['notify-test-home'],
  );
  clear();
});

test('a scope ending in /* names that page and the pages under it, no other', () => {
  const f = { scope: '#/integrations/plugins/pihole/home/*' };
  assert.equal(inScope(f, '#/integrations/plugins/pihole/home'), true);
  assert.equal(inScope(f, '#/integrations/plugins/pihole/home/settings?edit=home'), true);
  assert.equal(inScope(f, '#/integrations/plugins/pihole/homelab'), false);
  assert.equal(inScope(f, '#/integrations/plugins/pihole'), false);
});

test('a query alone opens no other page', () => {
  assert.equal(samePage('#/automations/edit/a', '#/automations/edit/a?tab=runs'), true);
  assert.equal(samePage('', '#/'), true);
  assert.equal(samePage('#/automations/edit/a', '#/automations/edit/b'), false);
});
