// Every dangerous action of the web UI asks for the admin password again (decision 8 of
// docs/design/iam-policies.md): saving or deleting an automation, saving or deleting a runbook file,
// promoting, demoting or removing a cluster member, and opening a terminal, whose prompt comes before
// its WebSocket opens. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runWithReauth } from '../src/reauthflow.ts';

const src = (path) => readFileSync(new URL(`../src/${path}`, import.meta.url), 'utf8');

/** The body of the exported function name in text: up to the next top-level closing brace. */
function body(text, name) {
  const start = text.indexOf(`export function ${name}(`);
  assert.notEqual(start, -1, `${name} not found`);
  const end = text.indexOf('\n}\n', start);
  return text.slice(start, end);
}

test('each hook of a dangerous action sends its request through withReauth', () => {
  const hooks = {
    'api/automations.ts': { useSaveAutomation: /withReauth\(\(\) => automationsApi\.save\(/ },
    'api/admin.ts': {
      useSaveRunbook: /withReauth\(\(\) => adminApi\.saveRunbook\(/,
      useDeleteRunbook: /withReauth\(\(\) => adminApi\.deleteRunbook\(/,
      useDeleteAutomation: /withReauth\(\(\) => adminApi\.deleteAutomation\(/,
    },
    // Every role change, to either role, and a removal: no branch skips the prompt.
    'api/cluster.ts': { useClusterChange: /mutationFn: [^\n]*=>\s*withReauth\(\(\) => clusterApi\.change\(/ },
  };
  for (const [file, fns] of Object.entries(hooks)) {
    const text = src(file);
    for (const [fn, re] of Object.entries(fns)) {
      const b = body(text, fn);
      assert.match(b, re, `${file} ${fn}`);
      // Asked up front (ask defaults to true), not only on the hub's refusal.
      assert.doesNotMatch(b, /withReauth\([^)]*\),\s*false\)/, `${file} ${fn} asks first`);
    }
  }
});

test('a terminal asks for the password before its WebSocket opens', () => {
  const text = src('components/TerminalPage.tsx');
  // Nothing arms a session on load: not a launch, recorded or not.
  assert.match(text, /useState<Session \| null>\(null\)/);
  // The only place a session is armed is once the password is in (cancelling a held request disarms it).
  const arms = [...text.matchAll(/setSession\((?!null\))/g)];
  assert.equal(arms.length, 1, 'one place arms a session');
  assert.match(text, /withReauth\(\(\) => Promise\.resolve\(\)\)\s*\.then\(\(\) => \{\s*setSession\(\{ record: withRecording/);
  // A launch, recorded or not, goes through start, so through the prompt, and only once the device
  // list says the device may open one; connect goes through start too.
  assert.match(text, /const start = \(withRecording: boolean\) => \{\s*withReauth\(\(\) => Promise\.resolve\(\)\)/);
  assert.match(text, /const connect = \(withRecording: boolean\) => \{[^}]*start\(withRecording\);/);
  assert.match(text, /if \(launch && allowed && listed && !launched\.current\) \{[^}]*if \(!blocked\) \{[^}]*start\(launch\.record\)/);
  // The WebSocket opens only for an armed session.
  assert.match(text, /if \(!el \|\| !armed\) \{\s*return;/);
});

test('a refused terminal says the password is needed for any terminal', () => {
  const text = src('components/TerminalPage.tsx');
  assert.match(text, /'A terminal needs your password again: connect again to enter it\.'/);
  assert.doesNotMatch(text, /Recording a session needs your password/);
});

test('the prompt comes before the action, and a cancelled prompt runs nothing', async () => {
  const calls = [];
  const ok = await runWithReauth(
    async () => {
      calls.push('save');
      return 'saved';
    },
    {
      ask: true,
      prompt: async () => {
        calls.push('prompt');
      },
      refused: () => false,
    },
  );
  assert.equal(ok, 'saved');
  assert.deepEqual(calls, ['prompt', 'save']);

  // Cancelled: the save never goes to the hub, and the editor keeps its draft (the mutation only rejects).
  let ran = false;
  const cancelled = new Error('Cancelled: the action needs your password.');
  await assert.rejects(
    runWithReauth(
      async () => {
        ran = true;
      },
      { ask: true, prompt: () => Promise.reject(cancelled), refused: () => false },
    ),
    cancelled,
  );
  assert.equal(ran, false);
});

test('a stale cached password still gets the prompt when the hub refuses', async () => {
  const calls = [];
  let refusedOnce = false;
  const out = await runWithReauth(
    async () => {
      calls.push('save');
      if (!refusedOnce) {
        refusedOnce = true;
        throw Object.assign(new Error('reauth'), { code: 'reauth_required' });
      }
      return 'saved';
    },
    {
      ask: false,
      prompt: async () => {
        calls.push('prompt');
      },
      refused: (err) => err?.code === 'reauth_required',
    },
  );
  assert.equal(out, 'saved');
  assert.deepEqual(calls, ['save', 'prompt', 'save']);
});
