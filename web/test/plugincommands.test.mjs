// Plugin command dialogs: a risky (dangerous) command asks for the admin password again before it
// runs, from every place the web UI runs one; any command the hub refuses for want of the password
// asks then and runs again. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { needsPassword, passwordNote } from '../src/plugincommands.ts';
import { runWithReauth } from '../src/reauthflow.ts';

test('only a dangerous command asks for the password', () => {
  assert.equal(needsPassword('dangerous'), true);
  for (const cls of ['read', 'safe', undefined]) {
    assert.equal(needsPassword(cls), false, String(cls));
  }
});

test('the dialog says so for a dangerous command only', () => {
  assert.match(passwordNote('dangerous'), /admin password again/);
  assert.match(passwordNote('dangerous'), /5 minutes/);
  for (const cls of ['read', 'safe', undefined]) {
    assert.equal(passwordNote(cls), undefined, String(cls));
  }
});

// The hooks ask only when told the class: every caller (a plugin's page and README buttons, the
// command dialog, a device's plugin panel) sends the class its manifest declares.
test('every plugin command caller sends the command class', () => {
  const callers = {
    'pluginActions.tsx': /run\.mutate\(\s*\{[^}]*class: p\.spec\.class/,
    'PluginCommandDialog.tsx': /run\.mutate\(\{[^}]*class: command\.class/,
    'DevicePlugins.tsx': /run\.mutate\(\{[^}]*class: command\.class/,
  };
  for (const [file, re] of Object.entries(callers)) {
    const src = readFileSync(new URL(`../src/components/${file}`, import.meta.url), 'utf8');
    assert.match(src, re, file);
  }
  // Every command goes through withReauth, which asks first only for a dangerous one.
  for (const file of ['plugins.ts', 'deviceplugins.ts']) {
    const src = readFileSync(new URL(`../src/api/${file}`, import.meta.url), 'utf8');
    assert.match(src, /withReauth\([^;]*, needsPassword\(cls\)\)/, file);
    assert.doesNotMatch(src, /needsPassword\(cls\) \?/, file);
  }
});

const refusal = Object.assign(new Error('enter the admin password again'), { code: 'reauth_required' });
const flowOf = (ask, prompts) => ({
  ask,
  prompt: async () => {
    prompts.push('prompt');
  },
  refused: (err) => err?.code === 'reauth_required',
});

test('a command taken for safe that the hub refuses for the password asks, then runs again', async () => {
  const prompts = [];
  let calls = 0;
  const out = await runWithReauth(async () => {
    calls++;
    if (calls === 1) {
      throw refusal; // the running manifest says dangerous; the client's said safe
    }
    return 'ran';
  }, flowOf(needsPassword('safe'), prompts));
  assert.equal(out, 'ran');
  assert.equal(calls, 2);
  assert.deepEqual(prompts, ['prompt']);
});

test('a safe command the hub runs never asks', async () => {
  const prompts = [];
  assert.equal(await runWithReauth(async () => 'ok', flowOf(needsPassword('safe'), prompts)), 'ok');
  assert.deepEqual(prompts, []);
});

test('a dangerous command asks before it is sent', async () => {
  const order = [];
  const flow = { ...flowOf(needsPassword('dangerous'), order), prompt: async () => order.push('prompt') };
  await runWithReauth(async () => order.push('send'), flow);
  assert.deepEqual(order, ['prompt', 'send']);
});

test('a cancelled prompt sends nothing more, and other errors pass through', async () => {
  let calls = 0;
  const cancelled = new Error('Cancelled: the action needs your password.');
  await assert.rejects(
    runWithReauth(
      async () => {
        calls++;
        throw refusal;
      },
      { ask: false, prompt: () => Promise.reject(cancelled), refused: (e) => e?.code === 'reauth_required' },
    ),
    cancelled,
  );
  assert.equal(calls, 1);
  const prompts = [];
  const other = Object.assign(new Error('denied by policy'), { code: 'forbidden' });
  await assert.rejects(runWithReauth(async () => Promise.reject(other), flowOf(false, prompts)), other);
  assert.deepEqual(prompts, []);
});
