// Plugin command dialogs: a risky (dangerous) command asks for the admin password again before it
// runs, from every place the web UI runs one; others never ask. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { needsPassword, passwordNote } from '../src/plugincommands.ts';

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
  for (const file of ['plugins.ts', 'deviceplugins.ts']) {
    const src = readFileSync(new URL(`../src/api/${file}`, import.meta.url), 'utf8');
    assert.match(src, /needsPassword\(cls\) \? withReauth\(/, file);
  }
});
