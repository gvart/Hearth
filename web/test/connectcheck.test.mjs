// The Connect wizard's honest result, its notifier flow and its error summary; the Notifications
// list's last test. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkConnection, instanceForChannel, notificationsHash, problemLines, wizardEnd } from '../src/connect.ts';
import { rowStatusLabel } from '../src/platforms.ts';
import { recordTest, testResults, testWords } from '../src/notifytests.ts';
import { calmChange } from '../src/installcalm.ts';

const ui = { nav: { label: 'Pi-hole' }, pages: [{ id: 'o', title: 'Overview', sections: [{ type: 'stats', view: 'summary' }] }] };
const view = { name: 'pihole', version: '0.1.0', tier: 'official', kinds: ['integration'], protocol: 2, instances: 'many', settings: true, configured: 1, commands: [{ name: 'summary', class: 'read' }], ui };
const at = '2026-12-08T10:00:00Z';

/** A fake hub: runtimes is the runtime each read of it answers in turn (the last one repeats). */
function hub({ runtimes, readAllowed = true, read = async () => ({}), v = view, hang = false }) {
  let i = 0;
  let clock = 0;
  const reads = [];
  return {
    reads,
    deps: {
      view: async () => v,
      runtime: async () => runtimes[Math.min(i++, runtimes.length - 1)],
      readAllowed: () => readAllowed,
      read: async (command, instance) => {
        reads.push([command, instance]);
        return read(reads.length);
      },
      retryable: (err) => err.code === 'unavailable',
      sleep: async (ms) => {
        clock += ms;
      },
      within: (p) => (hang ? Promise.resolve(undefined) : p),
      now: () => clock,
    },
  };
}

const running = (health) => ({ name: 'pihole', state: 'running', devices: [], instances: [{ id: 'home', ...(health ? { health } : {}) }] });

test('a connection whose first read fails is an error, with the reason the hub kept, never "connected"', async () => {
  const h = hub({
    runtimes: [running(), running({ status: 'error', error: 'cannot reach 127.0.0.1:1: connection refused', command: 'summary', at })],
    read: async () => {
      throw Object.assign(new Error('plugin command failed'), { code: 'plugin_error' });
    },
  });
  const r = await checkConnection('home', h.deps);
  assert.equal(r.status, 'error');
  assert.match(r.error, /connection refused/);
  assert.deepEqual(h.reads, [['summary', 'home']]);
});

test('a read answered with an error in its data is an error too: the verdict is the hub health, not the call', async () => {
  const h = hub({ runtimes: [running(), running({ status: 'error', error: 'pi-hole: 401', command: 'summary', at })] });
  assert.equal((await checkConnection('home', h.deps)).status, 'error');
});

test('a connection that answers is connected', async () => {
  const h = hub({ runtimes: [running(), running({ status: 'ok', command: 'summary', at })] });
  assert.deepEqual(await checkConnection('home', h.deps), { status: 'connected', error: '' });
});

test('it waits for the plugin to run with the new connection, and retries while it is unavailable', async () => {
  let n = 0;
  const h = hub({
    runtimes: [
      { name: 'pihole', state: 'restarting', devices: [] },
      { name: 'pihole', state: 'running', devices: [], instances: [] },
      running(),
      running(),
      running({ status: 'ok', command: 'summary', at }),
    ],
    read: async () => {
      n++;
      if (n === 1) {
        throw Object.assign(new Error('not running'), { code: 'unavailable' });
      }
      return {};
    },
  });
  assert.equal((await checkConnection('home', h.deps)).status, 'connected');
  assert.equal(h.reads.length, 2);
});

test('no read is run when policy does not allow reads outright, or the plugin has no status read', async () => {
  const held = hub({ runtimes: [running()], readAllowed: false });
  assert.equal((await checkConnection('home', held.deps)).status, 'unchecked');
  assert.equal(held.reads.length, 0);
  const none = hub({ runtimes: [running()], v: { ...view, ui: { nav: { label: 'P' }, pages: [] } } });
  assert.equal((await checkConnection('home', none.deps)).status, 'unchecked');
  assert.equal(none.reads.length, 0);
});

test('a plugin that never comes up is unchecked after the timeout; one that stopped is an error', async () => {
  const slow = hub({ runtimes: [{ name: 'pihole', state: 'starting', devices: [] }] });
  assert.equal((await checkConnection('home', slow.deps, 2000)).status, 'unchecked');
  assert.equal(slow.reads.length, 0);
  const dead = hub({ runtimes: [{ name: 'pihole', state: 'stopped', error: 'exit status 1', devices: [] }] });
  assert.deepEqual(await checkConnection('home', dead.deps), { status: 'error', error: 'exit status 1' });
});

test('a read that hangs ends the check as unchecked, not the wizard', async () => {
  const h = hub({ runtimes: [running()], hang: true });
  assert.equal((await checkConnection('home', h.deps)).status, 'unchecked');
});

test('one status vocabulary: Not set up, Checking, Connected, Error', () => {
  assert.equal(rowStatusLabel('connecting'), 'Checking');
  assert.equal(rowStatusLabel('unreachable'), 'Error');
  assert.equal(rowStatusLabel('connected'), 'Connected');
  assert.equal(rowStatusLabel('unset'), 'Not set up');
});

test('the notifier flow ends on Notifications unless its link names a page; the platform flow goes back', () => {
  assert.equal(wizardEnd({ purpose: 'notify' }, '#/integrations'), notificationsHash);
  assert.equal(wizardEnd({ purpose: 'notify' }, undefined), notificationsHash);
  assert.equal(wizardEnd({ purpose: 'notify', back: '#/' }, '#/integrations'), '#/');
  assert.equal(wizardEnd({}, '#/devices'), '#/devices');
  assert.equal(wizardEnd({}, undefined), '#/integrations');
});

test('a new notifier connection takes the channel name, made unique', () => {
  assert.equal(instanceForChannel('phone', []), 'phone');
  assert.equal(instanceForChannel('phone', ['phone', 'phone-2']), 'phone-3');
  assert.equal(instanceForChannel('x'.repeat(64), []).length, 60);
});

test('the error summary lists every problem, a missing field as "<field> is required."', () => {
  const titles = { email: 'Email', password: 'Password', url: 'URL' };
  assert.deepEqual(problemLines({ email: 'Required.', password: 'Required.', url: 'Use http:// or https://.' }, (n) => titles[n], [undefined, 'One of: token.']), [
    'One of: token.',
    'Email is required.',
    'Password is required.',
    'URL: Use http:// or https://.',
  ]);
  assert.deepEqual(problemLines({}, (n) => n), []);
});

test('a channel test result is kept per channel and said in words', () => {
  recordTest('phone', { ok: false, at: 1_000, reason: 'Cannot reach x.' });
  assert.equal(testResults().phone.reason, 'Cannot reach x.');
  assert.equal(testWords(testResults().phone, 31_000), 'Failed just now');
  assert.equal(testWords({ ok: true, at: 0 }, 5 * 60_000), 'Sent 5 min ago');
  assert.equal(testWords({ ok: true, at: 0 }, 2 * 3_600_000), 'Sent 2 h ago');
});

test('the install dialog is calm only for an official sandboxed change exactly as its release asks', () => {
  const plain = { mode: 'install', dropin: false, downgrade: false, tier: 'official', exec: false, added: [], overrideArgs: false, permissionsGrew: false };
  assert.equal(calmChange(plain), true, 'plain official install');
  assert.equal(calmChange({ ...plain, mode: 'update' }), true, 'plain official update');
  assert.equal(calmChange({ ...plain, added: ['192.168.1.5:80'] }), false, 'install with a host added');
  assert.equal(calmChange({ ...plain, overrideArgs: true }), false, 'install with start arguments');
  assert.equal(calmChange({ ...plain, mode: 'update', overrideArgs: true }), false, 'update with start arguments');
  assert.equal(calmChange({ ...plain, mode: 'update', added: ['nas:443'] }), false, 'update with a host added');
  assert.equal(calmChange({ ...plain, mode: 'update', permissionsGrew: true }), false, 'update with more permissions');
  assert.equal(calmChange({ ...plain, tier: 'community' }), false);
  assert.equal(calmChange({ ...plain, tier: undefined }), false, 'not reviewed yet');
  assert.equal(calmChange({ ...plain, exec: true }), false);
  assert.equal(calmChange({ ...plain, downgrade: true }), false);
  assert.equal(calmChange({ ...plain, dropin: true }), false);
  assert.equal(calmChange({ ...plain, mode: 'settings' }), false);
});
