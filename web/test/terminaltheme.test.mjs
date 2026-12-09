// The web terminal's ANSI palettes: every colour readable on its theme's background. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { backgroundColours, contrast, darkAnsi, lightAnsi, minimumContrast } from '../src/terminaltheme.ts';

// The first --bg in tokens.css is the light theme's, the next the dark one's.
const [lightBg, darkBg] = [...readFileSync(new URL('../src/styles/tokens.css', import.meta.url), 'utf8').matchAll(/--bg:\s*(#[0-9a-f]{6});/gi)].map((m) => m[1]);

test('contrast matches known WCAG ratios', () => {
  assert.equal(contrast('#000000', '#ffffff').toFixed(1), '21.0');
  assert.equal(contrast('#ffffff', '#ffffff'), 1);
});

for (const [theme, palette, bg] of [
  ['light', lightAnsi, lightBg],
  ['dark', darkAnsi, darkBg],
]) {
  test(`every ${theme} ANSI text colour reads at 4.5:1 or more on the ${theme} background`, () => {
    assert.match(bg, /^#/);
    assert.equal(Object.keys(palette).length, 16);
    for (const [name, colour] of Object.entries(palette)) {
      if (backgroundColours[theme].includes(name)) {
        continue;
      }
      const ratio = contrast(colour, bg);
      assert.ok(ratio >= 4.5, `${name} ${colour} on ${bg}: ${ratio.toFixed(2)}:1`);
    }
  });
}

test('the terminal keeps AA contrast for text on any background', () => {
  assert.equal(minimumContrast, 4.5);
  const page = readFileSync(new URL('../src/components/TerminalPage.tsx', import.meta.url), 'utf8');
  assert.match(page, /minimumContrastRatio: minimumContrast/);
});
