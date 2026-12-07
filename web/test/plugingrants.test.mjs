// The trust disclosure of a plugin's install and update reviews: every permission atom it is
// granted, in words. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { accessLines, diffLines, grantLine, permissionDiff, permissionsGrew } from '../src/pluginregistry.ts';

// Every atom the hub makes (internal/plugins/atoms.go), as the registry API sends them.
const every = [
  'command:stop:dangerous',
  'devices:read',
  'events:device.offline',
  'events:device.online',
  'http_response:8MiB',
  'inventory:write',
  'kind:integration',
  'kv:256KiB',
  'memory:64MiB',
  'metrics:write',
  'net:api.example.com:443',
  'net:pin:cert',
  'net:setting:url',
  'notify:send',
];

const pve = (over = {}) => ({
  name: 'pve',
  version: '1.0.0',
  runtime: 'wasm',
  sha256: 'a'.repeat(64),
  digest: 'b'.repeat(64),
  memory: 64,
  capabilities: ['discover', 'state', 'command'],
  commands: [{ name: 'stop', class: 'dangerous' }],
  http_allow: ['api.example.com:443'],
  args: [],
  tier: 'community',
  kind: 'index',
  permissions: every,
  settings_schema: {
    type: 'object',
    properties: { url: { type: 'string', format: 'url', title: 'Server URL' }, cert: { type: 'string', title: 'Certificate SHA-256' } },
  },
  ...over,
});

test('the install review says every grant: metrics, devices, notify, events, kv and kinds too', () => {
  const lines = accessLines(pve());
  for (const want of [
    'Make HTTP requests to api.example.com:443',
    'Make HTTP requests to the address you set as Server URL, once you set it up',
    'Use up to 64 MiB of memory',
    'Read HTTP answers of up to 8 MiB, instead of 1 MiB',
    'Report devices and their entities to the hub',
    'Push metric samples to the hub, charted on its devices’ pages',
    'Read your Hearth devices: names, kinds, addresses, facts and whether each is online',
    'Send notifications through your channels',
    'Be told of hub events: device.offline, device.online',
    'Keep up to 256 KiB of data on the hub, for each connection',
    'Be asked by the hub as an integration plugin',
  ]) {
    assert.ok(lines.includes(want), `missing ${want} in ${JSON.stringify(lines, null, 1)}`);
  }
  assert.ok(lines.some((l) => l.startsWith('Trust the certificate whose SHA-256 you set as Certificate SHA-256')));
  // One line for the events, none twice; commands are listed apart, by class.
  assert.equal(new Set(lines).size, lines.length);
  assert.ok(!lines.some((l) => l.includes('command')));
});

test('an atom the UI has no words for is shown as it is, never dropped', () => {
  const lines = accessLines(pve({ permissions: [...every, 'gpio:write'] }));
  assert.ok(lines.includes('gpio:write'));
  assert.equal(grantLine('gpio:write'), 'gpio:write');
});

test('a program says its grants besides having no sandbox', () => {
  const lines = accessLines(pve({ runtime: 'exec', permissions: ['runtime:exec', 'metrics:write', 'notify:send', 'inventory:write'] }));
  assert.equal(lines.length, 5);
  assert.ok(lines.includes('Push metric samples to the hub, charted on its devices’ pages'));
  assert.ok(lines.includes('Report devices and their entities to the hub'));
});

test('grants in words', () => {
  assert.equal(grantLine('kind:llm'), 'Answer the AI features as a model (kind llm), with HTTP requests of up to 1 MiB');
  assert.equal(grantLine('command:stop:dangerous'), 'Offer the command stop, decided by policy as dangerous');
  assert.equal(grantLine('command:stop:actors:automation,mcp'), 'Let automation, mcp run its command stop');
  assert.equal(
    grantLine('net:setting:address', { settings_schema: { type: 'object', properties: { address: { type: 'string', format: 'hostport', title: 'Address' } } } }),
    'Open TCP or TLS connections to the address you set as Address',
  );
});

test('an update that adds metrics, a larger kv or a dangerous class says so: permissions changed', () => {
  const old = pve({ permissions: ['memory:64MiB', 'net:api.example.com:443', 'kv:64KiB', 'command:stop:safe'], commands: [{ name: 'stop', class: 'safe' }] });
  const next = pve({ memory: 128 });
  // As the hub's review answers it: the atoms that grew.
  const grown = ['command:stop:dangerous', 'devices:read', 'kv:256KiB', 'memory:128MiB', 'metrics:write', 'net:pin:cert'];
  const d = permissionDiff(old, next, grown);
  assert.equal(permissionsGrew(d), true);
  assert.deepEqual(diffLines(d), [
    'New: offer the command stop, decided by policy as dangerous',
    'New: read your Hearth devices: names, kinds, addresses, facts and whether each is online',
    'New: keep up to 256 KiB of data on the hub, for each connection',
    'New: push metric samples to the hub, charted on its devices’ pages',
    'New: trust the certificate whose SHA-256 you set as Certificate SHA-256, instead of a CA',
    'More memory: up to 128 MiB, was 64 MiB',
  ]);
  // Only metrics grew, and nothing else changed: still a change to review.
  const metricsOnly = permissionDiff(pve({ permissions: every.filter((a) => a !== 'metrics:write') }), pve(), ['metrics:write']);
  assert.equal(permissionsGrew(metricsOnly), true);
  assert.deepEqual(diffLines(metricsOnly), ['New: push metric samples to the hub, charted on its devices’ pages']);
  // A new static host or command is said once, by its own line.
  const host = permissionDiff(pve({ http_allow: [], commands: [] }), pve(), ['net:api.example.com:443', 'command:stop:dangerous']);
  assert.deepEqual(diffLines(host), ['New: may make HTTP requests to api.example.com:443', 'New command: stop']);
  assert.equal(permissionsGrew(permissionDiff(pve(), pve(), [])), false);
});
