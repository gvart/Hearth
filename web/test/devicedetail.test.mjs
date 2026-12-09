// A device that is not online: since when its page says so, and why its terminal cannot connect.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { shortWhen, terminalBlocked } from '../src/devicedetail.ts';

test('a time today reads as the time only, another day with its date', () => {
  // Local dates, so the day does not depend on the time zone the test runs in.
  const now = new Date(2026, 11, 9, 18, 0).getTime();
  const today = new Date(2026, 11, 9, 16, 20);
  const yesterday = new Date(2026, 11, 8, 16, 20);
  assert.equal(shortWhen(today.toISOString(), now), today.toLocaleString(undefined, { hour: '2-digit', minute: '2-digit' }));
  const other = shortWhen(yesterday.toISOString(), now);
  assert.equal(
    other,
    yesterday.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }),
  );
  assert.notEqual(other, shortWhen(today.toISOString(), now));
});

test('no time, or not a time, reads as nothing', () => {
  const now = Date.now();
  for (const iso of [undefined, null, '', 'soon', '0001-01-01T00:00:00Z', new Date(0).toISOString()]) {
    assert.equal(shortWhen(iso, now), '', String(iso));
  }
});

test('a terminal is blocked only on a device the hub does not hear from', () => {
  assert.equal(terminalBlocked({ status: 'online' }, 'nas'), '');
  // Not loaded yet: no reason to give, Connect stays as it was.
  assert.equal(terminalBlocked(undefined, 'nas'), '');
  assert.match(terminalBlocked({ status: 'offline' }, 'pi-garage'), /^pi-garage is offline/);
  assert.match(terminalBlocked({ status: 'unknown' }, 'pi'), /never connected/);
  assert.match(terminalBlocked({ status: 'revoked' }, 'old'), /revoked/);
});
