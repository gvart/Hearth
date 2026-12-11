// Small polish of round 7: the tooltip stays on screen, and a moment is written one way. Run with
// `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { placeTooltip } from '../src/components/ui/TooltipPlace.ts';
import { formatDateTime } from '../src/format.ts';
import { fullDate } from '../src/time.ts';

const viewport = { width: 1440, height: 900 };
const box = (left, top, width, height) => ({ left, top, right: left + width, bottom: top + height });

test('a tooltip sits above its anchor, right edges aligned, inside the viewport', () => {
  const cases = [
    // Room everywhere: above, right-aligned.
    { anchor: box(600, 400, 120, 32), tip: { width: 300, height: 40 }, want: { left: 420, top: 352 } },
    // Near the left edge: moved right to stay 8 px in.
    { anchor: box(10, 400, 60, 32), tip: { width: 300, height: 40 }, want: { left: 8, top: 352 } },
    // Its right edge past the viewport's (the anchor half off screen): moved left.
    { anchor: box(1400, 400, 120, 32), tip: { width: 448, height: 40 }, want: { left: 984, top: 352 } },
    // No room above: below the anchor.
    { anchor: box(600, 10, 120, 32), tip: { width: 300, height: 40 }, want: { left: 420, top: 50 } },
  ];
  for (const { anchor, tip, want } of cases) {
    const got = placeTooltip(anchor, tip, viewport);
    assert.deepEqual(got, want, JSON.stringify(anchor));
    assert.ok(got.left >= 8 && got.left + tip.width <= viewport.width - 8);
  }
});

test('below its anchor, a tooltip still ends inside the viewport', () => {
  const got = placeTooltip(box(600, 20, 120, 870), { width: 300, height: 40 }, viewport);
  assert.ok(got.top + 40 <= viewport.height - 8, String(got.top));
});

test('a moment in full is written one way, and formatDateTime follows it', () => {
  const iso = '2026-12-09T20:21:00Z';
  const want = new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
  assert.equal(fullDate(iso), want);
  assert.equal(fullDate(Date.parse(iso)), want);
  assert.equal(formatDateTime(iso), want);
  for (const none of [null, undefined, '', 'not a time', '0001-01-01T00:00:00Z']) {
    assert.equal(fullDate(none), '—', String(none));
  }
});
