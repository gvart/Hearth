// The re-auth dialog's password never outlives the dialog in react-query's MutationCache: it is not the
// mutation's variables, and the mutation goes once the dialog unmounts. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { MutationObserver, QueryClient } from '@tanstack/react-query';
import { reauthCheck } from '../src/components/reauthcheck.ts';

const secret = 'hunter2-s3cret';
const tick = () => new Promise((r) => setTimeout(r, 5));

/** Whether any mutation left in the cache still holds the password in its state. */
function cacheHolds(qc) {
  return qc
    .getMutationCache()
    .getAll()
    .some((m) => JSON.stringify(m.state).includes(secret));
}

for (const outcome of ['accepted', 'refused']) {
  test(`the password, ${outcome}, is not kept in the MutationCache once the dialog closes`, async () => {
    const qc = new QueryClient();
    const sent = [];
    const send = () => {
      sent.push(secret);
      return outcome === 'accepted' ? Promise.resolve({ reauth_until: 'x' }) : Promise.reject(new Error('reauth_failed'));
    };
    const observer = new MutationObserver(qc, reauthCheck(send));
    const unsubscribe = observer.subscribe(() => {});
    await observer.mutate().catch(() => {});
    assert.deepEqual(sent, [secret]);
    // While the dialog is open, the mutation holds no copy either: the password is not its variables.
    assert.equal(cacheHolds(qc), false);
    // The dialog unmounts: its observer goes, and so does the mutation.
    unsubscribe();
    await tick();
    assert.equal(qc.getMutationCache().getAll().length, 0);
    qc.clear();
  });
}

test('without these options, react-query keeps the password as the variables (the leak this guards against)', async () => {
  const qc = new QueryClient();
  const observer = new MutationObserver(qc, { mutationFn: () => Promise.resolve({}) });
  const unsubscribe = observer.subscribe(() => {});
  await observer.mutate(secret);
  unsubscribe();
  await tick();
  assert.equal(cacheHolds(qc), true);
  qc.clear();
});

test('ReauthDialog checks the password through reauthCheck and passes it no variables', () => {
  const src = readFileSync(new URL('../src/components/ReauthDialog.tsx', import.meta.url), 'utf8');
  assert.match(src, /useMutation\(\{\s*\.\.\.reauthCheck\(/);
  assert.match(src, /check\.mutate\(\)/);
  assert.doesNotMatch(src, /check\.mutate\(password/);
  // Only a wrong password clears the box; one the cluster could not check is kept for a retry.
  assert.match(src, /if \(reauthErrorText\(err\)\.wrong\) \{\s*setPassword\(''\);/);
});
