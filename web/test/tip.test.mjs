// An Info link's aria-controls names only what is on the page. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { helpPanelId, tipControls } from '../src/components/ui/helpcontext.ts';

test('an Info link controls the help panel while it shows that tip, its box while open, else nothing', () => {
  assert.equal(tipControls({ panelShowsIt: true, boxOpen: false, boxId: 'b' }), helpPanelId);
  assert.equal(tipControls({ panelShowsIt: false, boxOpen: true, boxId: 'b' }), 'b');
  assert.equal(tipControls({ panelShowsIt: false, boxOpen: false, boxId: 'b' }), undefined);
});
