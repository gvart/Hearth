// What the shell says while the hub does not answer, and how often it tries again. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/api/client.ts';
import { hubDownText, retryDelayMs } from '../src/hubdown.ts';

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
