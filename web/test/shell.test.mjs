// What the shell says while the hub does not answer, and how often it tries again. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/api/client.ts';
import { hubDownText, recheckSession, retryDelayMs, watchSession } from '../src/hubdown.ts';

const unreachable = { header: 'Cannot reach the hub', detail: 'Retrying…' };

test('a request that never reached the hub is said in words, not the browser text', () => {
  for (const msg of ['Load failed', 'Failed to fetch', 'NetworkError when attempting to fetch resource.']) {
    const text = hubDownText(new TypeError(msg));
    assert.deepEqual(text, unreachable);
  }
  // A proxy in front of a hub that is down answers without the hub's error body.
  assert.deepEqual(hubDownText(new ApiError(502, 'unknown', 'request failed with status 502')), unreachable);
  assert.deepEqual(hubDownText(new ApiError(504, 'unknown', 'request failed with status 504')), unreachable);
});

test('an answer from the hub is named by what it said', () => {
  assert.deepEqual(hubDownText(new ApiError(503, 'store_unavailable', 'the store is unavailable')), {
    header: 'The hub answered with an error',
    detail: 'the store is unavailable. Retrying…',
  });
});

test('retries back off from 2 s to 30 s', () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 9].map(retryDelayMs), [2000, 2000, 4000, 8000, 16000, 30000, 30000]);
});

test('the event stream reconnects on that backoff, from the 2 s it always waited first', () => {
  // useDeviceEvents waits retryDelayMs(n) after its nth failure in a row; an open resets n.
  const waits = Array.from({ length: 10 }, (_, i) => retryDelayMs(i + 1));
  assert.equal(waits[0], 2000);
  // Ten failures in a row span over 3 minutes, where a fixed 2 s gave 20 s.
  assert.equal(
    waits.reduce((a, b) => a + b, 0),
    210_000,
  );
});

test('the stream reconnects at once only when the session is read again after failing', () => {
  const run = (actions) => {
    let down = false;
    const recovered = [];
    for (const a of actions) {
      const next = watchSession(down, a);
      down = next.down;
      recovered.push(next.recovered);
    }
    return recovered;
  };
  // The hub went away and came back: the success after the failures is the news.
  assert.deepEqual(run(['fetch', 'error', 'fetch', 'error', 'fetch', 'success']), [false, false, false, false, false, true]);
  // A recheck that succeeds with nothing failed before (a stream broken by a proxy) is not.
  assert.deepEqual(run(['fetch', 'success', 'fetch', 'success']), [false, false, false, false]);
  // Once back, a later success is no news either.
  assert.deepEqual(run(['error', 'success', 'success']), [false, true, false]);
});

test('a broken stream rechecks the session only when nothing is already retrying it', () => {
  assert.equal(recheckSession({ status: 'success', fetchStatus: 'idle' }), true);
  assert.equal(recheckSession(undefined), true);
  assert.equal(recheckSession({ status: 'error', fetchStatus: 'idle' }), false);
  assert.equal(recheckSession({ status: 'error', fetchStatus: 'fetching' }), false);
  // A session with no data being read again is pending, and fetching.
  assert.equal(recheckSession({ status: 'pending', fetchStatus: 'fetching' }), false);
  assert.equal(recheckSession({ status: 'success', fetchStatus: 'fetching' }), false);
});
