// What a page's failed read says (Audit, Policy, Runbooks, Panels), and how its table shows it.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { afterEach, test } from 'node:test';
import { ApiError, NetworkError, NotHubError, request } from '../src/api/client.ts';
import { showsCounts } from '../src/components/ui/tablelogic.ts';
import { loadErrorText } from '../src/pageerror.ts';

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
