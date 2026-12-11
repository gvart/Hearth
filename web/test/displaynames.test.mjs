// Names, not ids: what the trail and the pickers call automations and runbooks, how the web UI's user
// reads, and the plugin access rating told apart from an action's class. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { webActorLabel } from '../src/actor.ts';
import { classHint, classLabel } from '../src/actionclass.ts';
import { displayNames } from '../src/displaynames.ts';
import { accessHint, riskReasons } from '../src/pluginregistry.ts';

test('a name replaces an id only where it is known and unique, else both are shown', () => {
  const names = displayNames([
    { id: 'disk-report', description: 'Disk report' },
    { id: 'a', description: 'Backup' },
    { id: 'b', description: 'Backup ' },
    { id: 'bare', description: '' },
    { id: 'none' },
  ]);
  assert.deepEqual(Object.fromEntries(names), {
    'disk-report': 'Disk report',
    a: 'Backup (a)',
    b: 'Backup (b)',
    bare: 'bare',
    none: 'none',
  });
});

test('a name that is another one\'s id, or a grant\'s, is shown with its own id', () => {
  // One with no name shows its id: another named that id would read the same.
  assert.deepEqual(Object.fromEntries(displayNames([{ id: 'backup' }, { id: 'nightly', description: 'backup' }])), {
    backup: 'backup',
    nightly: 'backup (nightly)',
  });
  // A grant whose automation is gone is shown by its id.
  assert.deepEqual(Object.fromEntries(displayNames([{ id: 'nightly', description: 'old-job' }], ['old-job', 'nightly'])), {
    nightly: 'old-job (nightly)',
  });
  // Its own id as its name is no clash.
  assert.deepEqual(Object.fromEntries(displayNames([{ id: 'hello', description: 'hello' }], ['hello'])), { hello: 'hello' });
  // Every label differs from every other label and every other id shown.
  const items = [{ id: 'a', description: 'b' }, { id: 'b', description: 'a' }, { id: 'c', description: 'x' }, { id: 'd', description: 'x' }];
  const labels = [...displayNames(items, ['gone']).values(), 'gone'];
  assert.equal(new Set(labels).size, labels.length);
});

test('the web UI user reads as the audit log names them', () => {
  assert.equal(webActorLabel('10.0.0.2'), 'admin (web, 10.0.0.2)');
  assert.equal(webActorLabel(''), 'admin (web)');
  assert.equal(webActorLabel('10.0.0.2', 'Not signed in'), 'Not signed in (web, 10.0.0.2)');
});

test('an action class has one name, and plugin access says it is not one', () => {
  assert.equal(classLabel('dangerous'), 'Risky');
  assert.match(classHint('dangerous'), /^Risky: /);
  const hint = accessHint('High access');
  assert.match(hint, /^High access: the most this plugin can/);
  assert.match(hint, /View only, Safe or Risky/);
  assert.equal(
    riskReasons({ risk: { level: 'high', reasons: ['dangerous commands: wipe', 'safe commands: on'] } }),
    'Why: Risky commands: wipe; Safe commands: on',
  );
});

test('Home names a request from the web UI as the audit log does', async () => {
  const { attentionItems } = await import('../src/home.ts');
  const now = Date.parse('2026-12-01T12:00:00Z');
  const items = attentionItems(
    { approvals: [{ id: 'p', status: 'pending', action: 'device.exec', actor_kind: 'web', actor_id: '10.0.0.2', created_at: new Date(now - 60_000).toISOString() }] },
    now,
  );
  assert.match(items[0].detail, /^Requested by admin \(web, 10\.0\.0\.2\) /);
});
