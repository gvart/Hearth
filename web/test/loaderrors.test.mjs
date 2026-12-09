// What a page's failed read says (Audit, Policy, Runbooks, Panels). Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError } from '../src/api/client.ts';
import { loadErrorText } from '../src/pageerror.ts';

const unreachable = 'The hub did not answer. This loads by itself once the hub is back, or press Retry.';

test('a read that never reached the hub is said in words, not the browser text', () => {
  for (const msg of ['Load failed', 'Failed to fetch', 'NetworkError when attempting to fetch resource.']) {
    assert.equal(loadErrorText(new TypeError(msg)), unreachable);
  }
  assert.equal(loadErrorText(undefined), unreachable);
  // A proxy in front of a hub that is down answers without the hub's error body.
  for (const status of [502, 503, 504]) {
    assert.equal(loadErrorText(new ApiError(status, 'unknown', `request failed with status ${String(status)}`)), unreachable);
  }
});

test('an answer from the hub is named by what it said', () => {
  assert.equal(loadErrorText(new ApiError(503, 'store_unavailable', 'the store is unavailable')), 'the store is unavailable');
  assert.equal(loadErrorText(new ApiError(403, 'forbidden', 'policy denies audit.read')), 'policy denies audit.read');
});
