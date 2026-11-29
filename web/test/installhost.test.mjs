// Whether the Add device dialog warns that its install command works on the hub machine only.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { installReach, isLoopbackHost, originAt } from '../src/installhost.ts';

test('loopback names are this machine only', () => {
  for (const h of ['localhost', 'LOCALHOST.', 'hub.localhost', '127.0.0.1', '127.1.2.3', '[::1]', '::1']) {
    assert.equal(isLoopbackHost(h), true, h);
  }
  for (const h of ['192.168.2.124', 'hearth.local', 'hub.lan', '[fd00::10]', '128.0.0.1', 'localhost.example.com']) {
    assert.equal(isLoopbackHost(h), false, h);
  }
});

test('the command reaches other devices unless it names a loopback address', () => {
  assert.deepEqual(installReach('192.168.2.124', undefined), { kind: 'ok' });
  assert.deepEqual(installReach('hub.lan', 'http://192.168.2.124:7080'), { kind: 'ok' });
  // Open at 127.0.0.1, the hub wrote the command for its address on the network.
  assert.deepEqual(installReach('127.0.0.1', 'http://192.168.2.124:7080'), { kind: 'rewritten', host: '192.168.2.124' });
  assert.deepEqual(installReach('localhost', 'https://[fd00::10]:7443'), { kind: 'rewritten', host: 'fd00::10' });
  // A hub whose certificate names loopback only: the command works on the hub machine only.
  assert.deepEqual(installReach('127.0.0.1', undefined), { kind: 'local' });
  assert.deepEqual(installReach('[::1]', ''), { kind: 'local' });
});

test('this page at another address keeps its scheme and port', () => {
  assert.equal(originAt({ protocol: 'http:', port: '17080' }, '192.168.2.124'), 'http://192.168.2.124:17080');
  assert.equal(originAt({ protocol: 'https:', port: '' }, 'fd00::10'), 'https://[fd00::10]');
});
