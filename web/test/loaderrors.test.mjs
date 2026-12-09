// What a page's failed read says (Audit, Policy, Runbooks, Panels), and how its table shows it.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { afterEach, test } from 'node:test';
import { ApiError, NetworkError, NotHubError, request } from '../src/api/client.ts';
import { showsCounts } from '../src/components/ui/tablelogic.ts';
import { isClusterUnavailable, loadErrorText, reauthErrorText } from '../src/pageerror.ts';

test('a cluster that cannot serve a read says so in words, never as a wrong password', async () => {
  const err = await failureOf(
    () => new Response(JSON.stringify({ error: 'no cluster leader is reachable right now; try again shortly', code: 'cluster_unavailable' }), { status: 503 }),
  );
  assert.ok(isClusterUnavailable(err));
  assert.equal(loadErrorText(err), "Another hub of the cluster can't be reached, so this can't be read right now. See Cluster.");
  const re = reauthErrorText(err);
  assert.equal(re.wrong, false);
  assert.equal(re.text, "Another hub of the cluster can't be reached, so your password can't be checked right now. Try again once it is back.");
  assert.equal(re.raw, 'no cluster leader is reachable right now; try again shortly');
  assert.doesNotMatch(re.text, /wrong/i);
});

test('reauthErrorText: only reauth_failed is a wrong password', () => {
  assert.deepEqual(reauthErrorText(new ApiError(401, 'reauth_failed', 'password does not match')), { text: 'Wrong password.', wrong: true });
  const other = reauthErrorText(new ApiError(429, 'rate_limited', 'too many tries'));
  assert.deepEqual([other.wrong, other.text, other.raw], [false, 'too many tries', undefined]);
  assert.equal(isClusterUnavailable(new ApiError(503, 'store_unavailable', 'x')), false);
});

const unreachable = 'The hub did not answer. This loads again by itself once the hub is back.';
const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

/** What request() throws when fetch does what `answer` does. */
async function failureOf(answer) {
  globalThis.fetch = async () => answer();
  try {
    await request('GET', '/audit');
  } catch (err) {
    return err;
  }
  assert.fail('request did not fail');
}

test('a fetch that never got an answer is a NetworkError, said in words, not the browser text', async () => {
  for (const msg of ['Load failed', 'Failed to fetch', 'NetworkError when attempting to fetch resource.']) {
    const err = await failureOf(() => {
      throw new TypeError(msg);
    });
    assert.ok(err instanceof NetworkError);
    assert.equal(loadErrorText(err), unreachable);
  }
});

test('a proxy in front of a hub that is down (502-504, no hub body) reads as the hub not answering', async () => {
  for (const status of [502, 503, 504]) {
    const err = await failureOf(() => new Response('<html>Bad gateway</html>', { status, headers: { 'Content-Type': 'text/html' } }));
    assert.ok(err instanceof ApiError);
    assert.equal(loadErrorText(err), unreachable);
  }
});

test('a 200 page that is not the hub JSON (a sign-in proxy) says so', async () => {
  const err = await failureOf(() => new Response('<!doctype html><title>Sign in</title>', { status: 200, headers: { 'Content-Type': 'text/html' } }));
  assert.ok(err instanceof NotHubError);
  assert.equal(loadErrorText(err), "The hub answered with a page that isn't Hearth's (a sign-in proxy?): sign in again or reload.");
});

test('an empty success is still no error', async () => {
  globalThis.fetch = async () => new Response('', { status: 200 });
  assert.equal(await request('POST', '/x'), null);
});

test('an answer from the hub is named by what it said', async () => {
  const err = await failureOf(() => Response.json({ error: 'policy denies audit.read', code: 'forbidden' }, { status: 403 }));
  assert.equal(loadErrorText(err), 'policy denies audit.read');
  assert.equal(loadErrorText(new ApiError(503, 'store_unavailable', 'the store is unavailable')), 'the store is unavailable');
});

test('any other error keeps its message', () => {
  assert.equal(loadErrorText(new TypeError('x is not a function')), 'x is not a function');
  assert.equal(loadErrorText(undefined), 'Something went wrong.');
});

test('a table that failed to read hides its counter and pager, unless rows were read before', () => {
  assert.equal(showsCounts(0, true), false);
  assert.equal(showsCounts(9, true), true);
  assert.equal(showsCounts(0, false), true);
  assert.equal(showsCounts(9, false), true);
});
