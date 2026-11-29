// Stylesheets read design tokens and hold no literal of their own. Run with `npm test` in web/.
// See src/styles/README.md.

import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { test } from 'node:test';

const src = new URL('../src/', import.meta.url);
const read = (rel) => readFileSync(new URL(rel, src), 'utf8');
const strip = (css) => css.replace(/\/\*[\s\S]*?\*\//g, '');

const tokens = strip(read('styles/tokens.css'));
const sheets = ['index.css'].concat(
  readdirSync(new URL('components/', src), { recursive: true })
    .filter((f) => f.endsWith('.css'))
    .map((f) => `components/${f}`),
);

/** Every declaration of a stylesheet, as [property, value]. */
function declarations(css) {
  return [...strip(css).matchAll(/([\w-]+)\s*:\s*([^;{}]+);/g)].map((m) => [m[1].toLowerCase(), m[2].replace(/\s+/g, ' ').trim()]);
}

const defined = new Set([...tokens.matchAll(/--([\w-]+)\s*:/g)].map((m) => m[1]));

test('tokens.css defines light and dark with the same colours, dark the same twice', () => {
  const block = (sel) => {
    const at = tokens.indexOf(sel);
    assert.ok(at >= 0, `tokens.css has ${sel}`);
    return tokens.slice(at).split('}')[0];
  };
  const decls = (b) => [...b.matchAll(/--([\w-]+)\s*:\s*([^;]+);/g)].map((m) => `${m[1]}: ${m[2].trim()}`).sort();
  const names = (b) => decls(b).map((d) => d.split(':')[0]);
  const light = block(':root {');
  assert.ok(names(light).includes('bg') && names(light).includes('accent'));
  // The system's dark and the dark picked by hand are one theme written twice: they must not drift.
  const systemDark = block(":root:not([data-theme='light'])");
  const pickedDark = block(":root[data-theme='dark']");
  assert.deepEqual(names(systemDark), names(light));
  assert.deepEqual(decls(pickedDark), decls(systemDark));
  assert.match(tokens, /@media \(prefers-color-scheme: dark\)\s*{\s*:root:not\(\[data-theme='light'\]\)/);
});

test('the fonts are the system\'s: nothing to download', () => {
  assert.doesNotMatch(tokens, /@font-face|url\(/);
});

for (const sheet of sheets) {
  test(`${sheet} holds no colour of its own`, () => {
    for (const [prop, value] of declarations(read(sheet))) {
      assert.doesNotMatch(value, /#[0-9a-f]{3,8}\b|\brgba?\(|\bhsla?\(|color-mix\(/i, `${prop}: ${value}`);
    }
  });

  test(`${sheet} reads only tokens that exist`, () => {
    for (const [prop, value] of declarations(read(sheet))) {
      assert.ok(!prop.startsWith('--'), `${prop} is declared outside tokens.css`);
      for (const m of value.matchAll(/var\(--([\w-]+)/g)) {
        assert.ok(defined.has(m[1]), `${prop}: ${value} reads --${m[1]}, which tokens.css does not define`);
      }
    }
  });

  test(`${sheet} takes spacing, type, corners, lines and timing from tokens`, () => {
    const scaled = /^(gap|row-gap|column-gap|padding|margin|font-size|font-weight|border-radius|border|outline|transition|animation)/;
    for (const [prop, value] of declarations(read(sheet))) {
      if (!scaled.test(prop)) {
        continue;
      }
      assert.doesNotMatch(value, /(?<![\w.(-])-?\d*\.?\d+(px|rem|em|ms|s)\b/, `${prop}: ${value}`);
      if (prop === 'font-weight') {
        assert.doesNotMatch(value, /^\d+$/, `${prop}: ${value}`);
      }
    }
  });
}
