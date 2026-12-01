// Settings → Plugins: tiers, risk, permission diffs, indexes, drop-in states and the repo and index forms.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { pluginTabOfHash, pluginsHash, pageOf } from '../src/nav.ts';
import {
  accessLines,
  checkIndexLocation,
  diffLines,
  dropInState,
  durationSeconds,
  entryInstallable,
  indexState,
  installedFrom,
  keysFromText,
  parseRepo,
  permissionDiff,
  permissionsGrew,
  riskOf,
  sourceLabel,
  tierInfo,
} from '../src/pluginregistry.ts';

const entry = (over = {}) => ({
  name: 'lamp',
  version: '1.0.0',
  runtime: 'wasm',
  http_allow: ['192.168.1.40:80'],
  capabilities: ['discover', 'state'],
  commands: [{ name: 'turn_on', class: 'safe' }],
  memory: 32,
  ...over,
});

test('tiers are named, explained, and anything unknown is custom', () => {
  assert.equal(tierInfo('official').label, 'Official');
  assert.equal(tierInfo('community').label, 'Community');
  assert.equal(tierInfo('custom').tone, 'danger');
  assert.equal(tierInfo('whatever').label, 'Custom');
  assert.equal(tierInfo(undefined).label, 'Custom');
  for (const t of ['official', 'community', 'custom']) {
    assert.ok(tierInfo(t).about.endsWith('.'), `${t}: one line`);
  }
});

test('risk follows what the entry can do', () => {
  assert.equal(riskOf(entry({ http_allow: [] })).level, 'low');
  assert.equal(riskOf(entry()).level, 'medium');
  assert.match(riskOf(entry({ http_allow: ['a:1', 'b:2'] })).words, /2 hosts/);
  assert.equal(riskOf(entry({ runtime: 'exec', http_allow: [] })).level, 'high');
  assert.deepEqual(accessLines(entry({ runtime: 'exec' })).length, 2);
});

test('a newer version that asks for more is a permission change', () => {
  const old = entry();
  assert.equal(permissionsGrew(permissionDiff(old, entry({ version: '1.1.0' }))), false);
  const d = permissionDiff(
    old,
    entry({
      http_allow: ['192.168.1.40:80', 'cloud.example.com:443'],
      capabilities: ['discover', 'state', 'command'],
      commands: [{ name: 'turn_on' }, { name: 'dim' }],
      memory: 64,
    }),
  );
  assert.equal(permissionsGrew(d), true);
  assert.deepEqual(diffLines(d), [
    'New: may make HTTP requests to cloud.example.com:443',
    'New capability: command',
    'New command: dim',
    'More memory: up to 64 MiB, was 32 MiB',
  ]);
  // A command the hub waits for longer is a change too; a shorter one is not.
  const timed = (t) => entry({ commands: [{ name: 'turn_on', class: 'safe', ...(t ? { timeout: t } : {}) }] });
  const longer = permissionDiff(timed(''), timed('11m'));
  assert.equal(permissionsGrew(longer), true);
  assert.deepEqual(diffLines(longer), ['Longer timeout: turn_on may run up to 11 min, was 30 s']);
  assert.deepEqual(diffLines(permissionDiff(timed('2m'), timed('1m30s'))), []);
  assert.deepEqual(diffLines(permissionDiff(timed('2m'), timed('3m'))), ['Longer timeout: turn_on may run up to 3 min, was 2 min']);
  assert.equal(permissionsGrew(permissionDiff(timed('2m'), timed('20s'))), false);
  assert.equal(permissionsGrew(permissionDiff(timed(''), timed('30s'))), false);
  assert.equal(durationSeconds('1m30s'), 90);
  assert.equal(durationSeconds('soon'), undefined);
  // Asking for less is not a change to be warned of.
  assert.equal(permissionsGrew(permissionDiff(old, entry({ http_allow: [], commands: [], capabilities: [] }))), false);
  assert.deepEqual(permissionDiff(old, entry({ http_allow: [] })).removedHosts, ['192.168.1.40:80']);
});

test('an index is usable unless expired or unreadable', () => {
  assert.equal(indexState({}), 'ok');
  assert.equal(indexState({ warning: 'expired' }), 'expired');
  assert.equal(indexState({ error: 'bad signature', warning: 'x' }), 'unreadable');
  assert.equal(indexState({ unpublished: true }), 'unpublished');
  const ixs = [{ name: 'a', warning: 'expired' }, { name: 'b' }];
  assert.equal(entryInstallable({ index: 'a' }, ixs), false);
  assert.equal(entryInstallable({ index: 'b' }, ixs), true);
  assert.equal(entryInstallable({}, ixs), true);
});

test('an index with plugins installed from it is in use', () => {
  const installed = [
    { name: 'lamp', kind: 'index', source: 'https://x/index.json' },
    { name: 'mine', kind: 'repo', source: 'github.com/a/b' },
    { name: 'other', kind: 'index', source: 'https://y/index.json' },
  ];
  assert.deepEqual(
    installedFrom({ name: 'https://x/index.json' }, installed).map((p) => p.name),
    ['lamp'],
  );
  assert.deepEqual(installedFrom({ name: 'https://z/index.json' }, installed), []);
});

test('a drop-in is new, enabled, changed, refused or taken', () => {
  const d = (over = {}) => ({ name: 'relay', dir: '/d/plugins.d/relay', enabled: false, changed: false, ...over });
  assert.equal(dropInState(d(), []).state, 'new');
  assert.equal(dropInState(d({ enabled: true }), []).state, 'enabled');
  assert.equal(dropInState(d({ enabled: true, changed: true }), []).state, 'changed');
  const refused = dropInState(d({ error: 'writable by others' }), []);
  assert.deepEqual(refused, { state: 'refused', reason: 'writable by others' });
  const taken = dropInState(d(), [{ name: 'relay', kind: 'index', source: 'official' }]);
  assert.equal(taken.state, 'taken');
  assert.match(taken.reason ?? '', /official/);
});

test('a repo is named as the hub names it, with an optional tag', () => {
  assert.deepEqual(parseRepo('github.com/acme/hearth-lamp', ''), { repo: 'github.com/acme/hearth-lamp' });
  assert.deepEqual(parseRepo(' https://github.com/acme/hearth-lamp/ ', 'v1.2.0'), {
    repo: 'github.com/acme/hearth-lamp@v1.2.0',
  });
  assert.deepEqual(parseRepo('github.com/acme/hearth-lamp@v2', ''), { repo: 'github.com/acme/hearth-lamp@v2' });
  assert.deepEqual(parseRepo('github.com/acme/hearth-lamp@v2', 'v3'), { repo: 'github.com/acme/hearth-lamp@v3' });
  for (const bad of ['', 'gitlab.com/a/b', 'github.com/acme', 'github.com/acme/x.git', 'github.com/a/b/c', 'github.com/acme/..']) {
    assert.ok('error' in parseRepo(bad, ''), `${bad}: refused`);
  }
  assert.ok('error' in parseRepo('github.com/acme/x', 'v1 2'));
});

test('an index is added by https URL or absolute path, with keys', () => {
  assert.equal(checkIndexLocation('https://plugins.example.com/index.json'), undefined);
  assert.equal(checkIndexLocation('/srv/hearth/index.json'), undefined);
  for (const bad of [
    '',
    'http://plugins.example.com/index.json',
    'plugins.example.com/index.json',
    'https://user:pw@x.example/index.json',
    'https://x.example/index.json?token=1',
    'https://x.example/index.json#frag',
  ]) {
    assert.ok(checkIndexLocation(bad), `${bad}: refused`);
  }
  assert.deepEqual(keysFromText(' abc \n\ndef,ghi\n'), ['abc', 'def', 'ghi']);
});

test('a plugin is labelled by where it came from', () => {
  assert.equal(sourceLabel({ kind: 'index', index: 'official', source: 'official' }), 'official');
  assert.equal(sourceLabel({ kind: 'repo', repo: 'github.com/a/b', tag: 'v1', source: 'github.com/a/b' }), 'github.com/a/b@v1');
  assert.equal(sourceLabel({ kind: 'dropin', source: '/d/plugins.d/x' }), 'Drop-in /d/plugins.d/x');
});

test('the plugin tabs have links, and the bare link is Installed', () => {
  assert.equal(pluginsHash(), '#/settings/plugins');
  assert.equal(pluginsHash('browse'), '#/settings/plugins/browse');
  assert.equal(pluginTabOfHash('#/settings/plugins'), 'installed');
  assert.equal(pluginTabOfHash('#/settings/plugins/dropins'), 'dropins');
  assert.equal(pluginTabOfHash('#/settings/plugins/nope'), 'installed');
  assert.equal(pageOf('#/settings/plugins/sources'), 'plugins');
  assert.equal(pageOf('#/settings/device-plugins'), 'deviceplugins');
});
