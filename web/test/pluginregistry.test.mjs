// Settings → Plugins: search, what a plugin may do, and installed or update. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  accessLines,
  accessSummary,
  browseState,
  commandTitle,
  compareVersions,
  matches,
  mayReach,
  pluginLabel,
  reachesNetwork,
  riskOf,
  riskReasons,
  settingReach,
} from '../src/pluginregistry.ts';

const entry = (over = {}) => ({
  name: 'go-wasm-lamp',
  version: '1.0.0',
  description: 'A lamp over HTTP',
  author: 'Hearth',
  runtime: 'wasm',
  sha256: 'a'.repeat(64),
  digest: 'b'.repeat(64),
  memory: 32,
  capabilities: ['discover', 'state', 'command'],
  commands: [{ name: 'turn_on', class: 'safe' }],
  http_allow: ['192.168.1.40:80'],
  ...over,
});

test('matches searches the name, description and author', () => {
  assert.equal(matches(entry(), ''), true);
  assert.equal(matches(entry(), 'LAMP'), true);
  assert.equal(matches(entry(), 'over http'), true);
  assert.equal(matches(entry(), 'hearth'), true);
  assert.equal(matches(entry(), 'thermostat'), false);
});

test('a plugin is named by its ui label, by its name when it has none', () => {
  assert.equal(pluginLabel(entry({ name: 'pihole', label: 'Pi-hole' })), 'Pi-hole');
  assert.equal(pluginLabel(entry({ name: 'pihole' })), 'pihole');
  assert.equal(pluginLabel(entry({ name: 'pihole', label: '  ' })), 'pihole');
  // Searching finds it by either.
  assert.equal(matches(entry({ name: 'pihole', label: 'Pi-hole' }), 'pi-hole'), true);
  assert.equal(matches(entry({ name: 'pihole', label: 'Pi-hole' }), 'pihole'), true);
});

test('accessLines lists every host the plugin may reach, or none', () => {
  assert.deepEqual(accessLines(entry()), [
    'Make HTTP requests to 192.168.1.40:80',
    'Use up to 32 MiB of memory',
    'Report devices and their entities to the hub',
  ]);
  assert.deepEqual(accessLines(entry({ http_allow: [], capabilities: ['command'], memory: 64 })), [
    'Reach nothing outside its sandbox: no network, no files',
    'Use up to 64 MiB of memory',
  ]);
  assert.equal(accessSummary(entry({ http_allow: ['a:80', 'b:443'] })), 'Network: a:80, b:443');
  assert.equal(accessSummary(entry({ http_allow: [] })), 'No network');
});

test('compareVersions orders semantic versions as the hub does', () => {
  const cases = [
    ['1.0.0', '1.0.0', 0],
    ['v1.0.0', '1.0.0', 0],
    ['1.0.1', '1.0.0', 1],
    ['1.10.0', '1.9.0', 1],
    ['1.0.0-rc.1', '1.0.0', -1],
    ['1.0.0-rc.10', '1.0.0-rc.9', 1],
    ['0.9.0', '1.0.0', -1],
  ];
  for (const [a, b, want] of cases) {
    assert.equal(compareVersions(a, b), want, `${a} vs ${b}`);
  }
});

test('browseState offers an install, an update, or nothing, never a downgrade', () => {
  const installed = (version) => [{ ...entry({ version }), source: 's', installed_at: '', installed_by: '' }];
  assert.equal(browseState(entry(), []), 'install');
  assert.equal(browseState(entry({ version: '1.1.0' }), installed('1.0.0')), 'update');
  assert.equal(browseState(entry(), installed('1.0.0')), 'installed');
  assert.equal(browseState(entry({ version: '0.9.0' }), installed('1.0.0')), 'installed');
});

// The lamp of manifest 2: no host of its own, the relay URL an admin sets, a hub rating of medium.
const lamp = entry({
  http_allow: [],
  permissions: ['inventory:write', 'net:setting:relay', 'command:turn_on'],
  settings_schema: { type: 'object', properties: { relay: { type: 'string', format: 'url', title: 'Relay URL' } } },
  risk: { level: 'medium', reasons: ['holds secrets: password', 'reaches the host you set in relay'] },
});

test('a host granted by a setting is disclosed everywhere, never as no network', () => {
  assert.deepEqual(settingReach(lamp), ['Relay URL']);
  assert.equal(reachesNetwork(lamp), true);
  assert.equal(accessLines(lamp)[0], 'Make HTTP requests to the address you set as Relay URL, once you set it up');
  assert.ok(!accessLines(lamp).some((l) => /no network/i.test(l)));
  assert.equal(accessSummary(lamp), 'Network: the address set as Relay URL');
  assert.equal(mayReach(lamp), 'The address you set as Relay URL, none set yet');
  assert.equal(mayReach(lamp, ['127.0.0.1:18090']), 'The address you set as Relay URL (now 127.0.0.1:18090)');
  assert.match(riskOf(lamp).words, /May reach the address you set as Relay URL/);
  assert.doesNotMatch(riskOf(lamp).words, /No network/);
  // A field without a title is named by its key.
  assert.deepEqual(settingReach(entry({ permissions: ['net:setting:url'] })), ['url']);
});

// Telegram: a fixed host, and a Bot API server an admin may set instead.
const telegram = entry({
  http_allow: ['api.telegram.org:443'],
  permissions: ['net:setting:api_url', 'notify:send'],
  settings_schema: { type: 'object', properties: { api_url: { type: 'string', format: 'url', title: 'Bot API URL' } } },
  risk: { level: 'medium', reasons: ['reaches internet hosts: api.telegram.org:443', 'reaches the host you set in api_url'] },
});

test('a fixed host and a set address are both disclosed, by name', () => {
  assert.deepEqual(accessLines(telegram).slice(0, 2), [
    'Make HTTP requests to api.telegram.org:443',
    'Make HTTP requests to the address you set as Bot API URL, once you set it up',
  ]);
  assert.equal(accessSummary(telegram), 'Network: api.telegram.org:443, the address set as Bot API URL');
  assert.equal(riskOf(telegram).words, 'Sandboxed. May reach api.telegram.org:443 and the address you set as Bot API URL over HTTP; no files.');
  assert.match(mayReach(telegram), /api\.telegram\.org:443; the address you set as Bot API URL, none set yet/i);
  // Many hosts are counted, not listed, in the words.
  assert.match(riskOf(entry({ http_allow: ['a:1', 'b:2', 'c:3'] })).words, /May reach 3 hosts it names over HTTP/);
});

// ESPHome: a host:port an admin sets, reached over a raw connection (its native API), not HTTP.
const esphome = entry({
  http_allow: [],
  permissions: ['inventory:write', 'net:setting:address'],
  settings_schema: { type: 'object', properties: { address: { type: 'string', format: 'hostport', title: 'Address' } } },
  risk: { level: 'medium', reasons: ['reaches the host you set in address'] },
});

// Talos: two host:port endpoints, reached over TLS the hub does (tls.dial), never HTTP.
const talos = entry({
  http_allow: [],
  permissions: ['inventory:write', 'net:setting:endpoint', 'net:setting:endpoint_2'],
  settings_schema: {
    type: 'object',
    properties: {
      endpoint: { type: 'string', format: 'hostport', default_port: 50000, title: 'Endpoint' },
      endpoint_2: { type: 'string', format: 'hostport', default_port: 50000, title: 'Second endpoint' },
      crt: { type: 'string', secret: true, max_length: 16384, title: 'Client certificate' },
    },
  },
  risk: { level: 'medium', reasons: ['reaches the host you set in endpoint'] },
});

test('the Talos endpoints are disclosed as TCP or TLS', () => {
  assert.deepEqual(settingReach(talos, 'tcp'), ['Endpoint', 'Second endpoint']);
  assert.equal(accessLines(talos)[0], 'Open TCP or TLS connections to the address you set as Endpoint and Second endpoint, once you set it up');
  assert.equal(riskOf(talos).words, 'Sandboxed. May reach the address you set as Endpoint and Second endpoint over TCP or TLS; no files.');
});

test('a host:port setting is disclosed as TCP or TLS, a URL one as HTTP', () => {
  assert.deepEqual(settingReach(esphome), ['Address']);
  assert.deepEqual(settingReach(esphome, 'tcp'), ['Address']);
  assert.deepEqual(settingReach(esphome, 'http'), []);
  assert.deepEqual(settingReach(lamp, 'http'), ['Relay URL']);
  assert.deepEqual(settingReach(lamp, 'tcp'), []);
  assert.equal(accessLines(esphome)[0], 'Open TCP or TLS connections to the address you set as Address, once you set it up');
  assert.ok(!accessLines(esphome).some((l) => /HTTP/.test(l)));
  assert.equal(riskOf(esphome).words, 'Sandboxed. May reach the address you set as Address over TCP or TLS; no files.');
  assert.equal(accessSummary(esphome), 'Network: the address set as Address');
  // Both kinds at once say each.
  const both = entry({
    http_allow: ['api.example.com:443'],
    permissions: ['net:setting:address'],
    settings_schema: esphome.settings_schema,
  });
  assert.equal(
    riskOf(both).words,
    'Sandboxed. May reach api.example.com:443 over HTTP and the address you set as Address over TCP or TLS; no files.',
  );
});

test('the risk level is the hub’s; the UI computes one only for an entry without it', () => {
  assert.equal(riskOf(lamp).level, 'medium');
  assert.equal(riskOf(lamp).label, 'Medium access');
  assert.equal(riskOf(entry({ http_allow: [], risk: { level: 'high', reasons: ['x'] } })).level, 'high');
  assert.equal(riskOf(entry({ http_allow: [] })).level, 'low');
  assert.equal(riskReasons(lamp), 'Why: holds secrets: password; reaches the host you set in relay');
  assert.equal(riskReasons(entry()), undefined);
});

test('sandbox words are true: WASM is sandboxed, a program never is', () => {
  const exec = riskOf(entry({ runtime: 'exec', http_allow: [] }));
  assert.match(exec.words, /^Not sandboxed/);
  assert.match(riskOf(lamp).words, /^Sandboxed\./);
  assert.equal(accessSummary(entry({ runtime: 'exec' })), 'A program: no sandbox');
  assert.match(mayReach(entry({ runtime: 'exec' })), /not sandboxed/);
});

test('a command reads as words, not as its id', () => {
  assert.equal(commandTitle('turn_on'), 'Turn on');
  assert.equal(commandTitle('guest.stop'), 'Guest stop');
  assert.equal(commandTitle('status'), 'Status');
});
