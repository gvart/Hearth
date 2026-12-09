// Round-6 information architecture: every token is managed on Settings, Access & tokens; Panels
// links there. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { tips } from '../src/tips.ts';

const read = (f) => readFileSync(new URL(`../src/components/${f}`, import.meta.url), 'utf8');

test('dashboard tokens sit beside the MCP tokens on Access & tokens', () => {
  const settings = read('SettingsPage.tsx');
  const access = settings.slice(settings.indexOf("section === 'access' ?"), settings.indexOf("section === 'ai' ?"));
  assert.match(access, /<McpTokens \/>\s*<DashboardTokens \/>/);
  // Panels no longer draws them: it links to Access & tokens.
  const panels = read('PanelsPage.tsx');
  assert.doesNotMatch(panels, /DashboardTokens/);
  assert.match(panels, /href=\{navPage\('access'\)\.hash\}/);
  assert.match(tips.access.lines.join(' '), /dashboard token/i);
});

test('a dashboard token keeps its own create and revoke: the same hooks, the revoke typed to confirm', () => {
  const tokens = read('DashboardTokens.tsx');
  for (const hook of ['useCreateDashboardToken', 'useRevokeDashboardToken', 'useDashboardTokens']) {
    assert.match(tokens, new RegExp(`${hook}\\(`), hook);
  }
  assert.match(tokens, /typeToConfirm=\{revoking\.name\}/);
});

test('Backup has an Info link and says what the archive holds', () => {
  assert.ok(tips.backup, 'a backup tip');
  assert.equal(tips.backup.docs, 'backup.md');
  const settings = read('SettingsPage.tsx');
  assert.match(settings, /info=\{section\}/);
});
