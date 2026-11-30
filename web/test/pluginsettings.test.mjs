// Settings → Plugins: install-time settings (hosts, args) and version picks. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  accessLines,
  argsFromText,
  buildSettings,
  changeKind,
  checkHost,
  normalHost,
  sameSettings,
} from '../src/pluginregistry.ts';

test('checkHost takes host:port as the hub does, and refuses wildcards', () => {
  const ok = [
    ['192.168.1.50:80', '192.168.1.50:80'],
    [' Relay.LAN:8080 ', 'relay.lan:8080'],
    ['relay:443', 'relay:443'],
    ['[2001:db8::1]:443', '[2001:db8::1]:443'],
  ];
  for (const [input, host] of ok) {
    assert.deepEqual(checkHost(input), { host }, input);
  }
  for (const bad of [
    '*:80',
    '*.lan:80',
    'relay.*:80',
    'relay',
    'relay:0',
    'relay:70000',
    'http://relay:80',
    're lay:80',
    '-relay:80',
    ':80',
    '',
  ]) {
    assert.ok('error' in checkHost(bad), bad);
  }
  assert.match(checkHost('*.lan:80').error, /wildcard/);
  assert.equal(normalHost('Relay.LAN:80'), 'relay.lan:80');
  assert.equal(normalHost('not a host'), 'not a host');
});

test('buildSettings sends only what the operator changed', () => {
  assert.deepEqual(
    buildSettings({
      dropped: [],
      added: [],
      overrideArgs: false,
      argsText: 'ignored',
    }),
    {},
  );
  assert.deepEqual(
    buildSettings({
      dropped: ['192.0.2.1:80'],
      added: ['relay.lan:80'],
      overrideArgs: true,
      argsText: '--relay\n\n192.168.1.50\n',
    }),
    {
      args: ['--relay', '192.168.1.50'],
      add_hosts: ['relay.lan:80'],
      drop_hosts: ['192.0.2.1:80'],
    },
  );
  // Overriding with nothing runs it with no args.
  assert.deepEqual(buildSettings({ dropped: [], added: [], overrideArgs: true, argsText: '' }), { args: [] });
  assert.deepEqual(argsFromText('a b\n  \nc'), ['a b', 'c']);
});

test('sameSettings ignores host order, not args', () => {
  assert.equal(sameSettings({}, {}), true);
  assert.equal(sameSettings({ add_hosts: ['a:1', 'b:2'] }, { add_hosts: ['b:2', 'a:1'] }), true);
  assert.equal(sameSettings({ add_hosts: ['a:1'] }, {}), false);
  assert.equal(sameSettings({ args: [] }, {}), false);
  assert.equal(sameSettings({ args: ['x'] }, { args: ['x'] }), true);
  assert.equal(sameSettings({ drop_hosts: ['a:1'] }, { add_hosts: ['a:1'] }), false);
});

test('changeKind labels a downgrade as one', () => {
  assert.equal(changeKind(undefined, '1.0.0'), 'install');
  assert.equal(changeKind('1.0.0', '1.1.0'), 'update');
  assert.equal(changeKind('1.1.0', '1.0.0'), 'downgrade');
  assert.equal(changeKind('1.0.0', 'v1.0.0'), 'installed');
});

test('accessLines marks every host the operator added', () => {
  const e = {
    name: 'relay',
    version: '1.0.0',
    runtime: 'wasm',
    sha256: 'a'.repeat(64),
    digest: 'b'.repeat(64),
    memory: 64,
    capabilities: ['command'],
    commands: [],
    http_allow: ['192.0.2.1:80', 'relay.lan:80'],
    args: [],
  };
  assert.deepEqual(accessLines(e, ['relay.lan:80']), [
    'Make HTTP requests to 192.0.2.1:80',
    'Make HTTP requests to relay.lan:80 (added by you: the index does not grant it)',
    'Use up to 64 MiB of memory',
  ]);
});

test('accessLines names a larger http answer cap', () => {
  const e = {
    name: 'unifi',
    version: '0.1.0',
    runtime: 'wasm',
    sha256: 'a'.repeat(64),
    digest: 'b'.repeat(64),
    memory: 64,
    capabilities: [],
    commands: [],
    http_allow: ['192.0.2.1:443'],
    args: [],
    permissions: ['http_response:8MiB'],
  };
  assert.deepEqual(accessLines(e), [
    'Make HTTP requests to 192.0.2.1:443',
    'Use up to 64 MiB of memory',
    'Read HTTP answers of up to 8 MiB, instead of 1 MiB',
  ]);
});

test('accessLines says in words which certificate an admin may pin', () => {
  const e = {
    name: 'openwrt',
    version: '0.1.0',
    runtime: 'wasm',
    sha256: 'a'.repeat(64),
    digest: 'b'.repeat(64),
    memory: 32,
    capabilities: [],
    commands: [],
    http_allow: [],
    args: [],
    permissions: ['net:setting:url', 'net:pin:fingerprint'],
    settings_schema: {
      type: 'object',
      properties: { url: { type: 'string', format: 'url', title: 'Router URL' }, fingerprint: { type: 'string', title: 'Certificate fingerprint' } },
    },
  };
  assert.deepEqual(accessLines(e), [
    'Make HTTP requests to the address you set as Router URL, once you set it up',
    'Trust the certificate whose SHA-256 you set as Certificate fingerprint for that address, instead of a CA: the hub checks it, the plugin cannot',
    'Use up to 32 MiB of memory',
  ]);
});
