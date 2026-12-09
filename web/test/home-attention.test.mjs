// Home's Needs attention for a hub of the cluster down, a disk or memory nearly full and a channel
// that could not send. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { attentionItems, deviceUsage, failingChannels, health, healthLine } from '../src/home.ts';

const now = Date.parse('2026-12-09T12:00:00Z');
const ago = (ms) => new Date(now - ms).toISOString();
const min = 60_000;
const day = 24 * 60 * min;

function device(id, status, facts = {}) {
  return { id, name: id, hostname: id, status, last_seen: ago(min), facts, labels: {} };
}

const chart = (key, value) => ({ key, points: [[now - 2 * min, 1], [now - min, value]] });
const gib = 1024 ** 3;

test('usage reads the newest disk and memory points of online devices, a disk without a chart from its facts', () => {
  const devices = [
    device('nas', 'online'),
    device('pi', 'online', {
      disks: [
        { device: '/dev/sda1', mountpoint: '/', fstype: 'ext4', total_bytes: 100 * gib, used_bytes: 40 * gib },
        // A snap loop is always full: it never counts.
        { device: '/dev/loop0', mountpoint: '/snap/core/1', fstype: 'squashfs', total_bytes: gib, used_bytes: gib },
        { device: '/dev/sdb1', mountpoint: '/data', fstype: 'ext4', total_bytes: 100 * gib, used_bytes: 93 * gib },
      ],
    }),
    device('old', 'offline', { disks: [{ device: '/dev/sda1', mountpoint: '/', fstype: 'ext4', total_bytes: 10, used_bytes: 10 }] }),
  ];
  const usage = deviceUsage(devices, { nas: [chart('cpu', 5), chart('memory', 91.6), chart('disk', 97.2)], old: [chart('disk', 99)] });
  assert.deepEqual(usage, { nas: { disk: 97, memory: 92 }, pi: { disk: 93, diskMount: '/data' } });
  // The root chart at 40% does not hide a full data volume, which the device page draws red.
  assert.deepEqual(deviceUsage(devices, { pi: [chart('disk', 40)] }).pi, { disk: 93, diskMount: '/data' });
  // A root fuller than every volume is the root.
  assert.deepEqual(deviceUsage(devices, { pi: [chart('disk', 96)] }).pi, { disk: 96 });
  const items = attentionItems({ devices, usage }, now);
  assert.deepEqual(
    items.filter((i) => i.group === 'disk').map((i) => i.detail),
    ['Disk 97% full', '/data 93% full'],
  );
});

test('a disk or memory from 90% needs a look, and that device is no longer counted healthy', () => {
  const devices = [device('nas', 'online'), device('pi', 'online'), device('cam', 'online')];
  const items = attentionItems({ devices, usage: { nas: { disk: 97, memory: 91 }, pi: { disk: 89, memory: 40 }, cam: {} } }, now);
  assert.deepEqual(
    items.map((i) => [i.key, i.group, i.tone, i.title, i.detail]),
    [
      ['disk/nas', 'disk', 'danger', 'nas is running out of disk space', 'Disk 97% full'],
      ['memory/nas', 'memory', 'warn', 'nas is running out of memory', 'Memory 91% in use'],
    ],
  );
  assert.equal(items[0].href, '#/devices/nas');
  const h = health(items, { online: 3, total: 3 });
  assert.equal(h.healthy, 2);
  assert.equal(healthLine(h), '1 disk nearly full · 1 device low on memory · 2 devices healthy');
  // Nothing full: all healthy, as before.
  assert.equal(healthLine(health(attentionItems({ devices, usage: {} }, now), { online: 3, total: 3 })), 'All 3 devices healthy');
});

test('a hub of the cluster that is down or not answering needs a look; one that left does not', () => {
  const cluster = [
    { id: 'hub-a', address: '127.0.0.1:1', roles: ['storage', 'master'], allowed_roles: [], state: 'alive' },
    { id: 'hub-b', address: '127.0.0.1:2', roles: ['storage', 'master'], allowed_roles: [], state: 'dead' },
    { id: 'hub-c', address: '127.0.0.1:3', roles: ['master'], allowed_roles: [], state: 'suspect' },
    { id: 'hub-d', address: '127.0.0.1:4', roles: ['storage'], allowed_roles: [], state: 'left' },
  ];
  const items = attentionItems({ cluster }, now);
  assert.deepEqual(
    items.map((i) => [i.title, i.tone, i.href, i.action]),
    [
      ['Hub hub-b is unreachable', 'danger', '#/cluster', 'Open Cluster'],
      ['Hub hub-c is not answering', 'warn', '#/cluster', 'Open Cluster'],
    ],
  );
  assert.match(items[0].detail, /copy fewer/);
  assert.equal(healthLine(health(items, { online: 1, total: 1 })), '2 hubs down · 1 device healthy');
  // A hub outside a cluster, or alone in one: nothing.
  assert.deepEqual(attentionItems({ cluster: undefined }, now), []);
  assert.deepEqual(attentionItems({ cluster: cluster.slice(0, 1) }, now), []);
});

test('a channel whose last send failed needs a look; a later success, an old failure or a removed channel does not', () => {
  const entry = (target, action, result, at) => ({ id: `${target}${at}`, ts: ago(at), action, target, result, actor_kind: 'web', actor_id: '', class: 'safe', decision: 'allow', detail: {} });
  const entries = [
    entry('phone', 'notify.test', 'error: notify phone: Post "http://127.0.0.1:29999/x": dial tcp 127.0.0.1:29999: connect: connection refused', 5 * min),
    entry('phone', 'automation.notify', 'ok', 60 * min),
    // Fixed since: the newest send went through.
    entry('mail', 'automation.notify', 'ok', 2 * min),
    entry('mail', 'notify.test', 'error: boom', 10 * min),
    // Still running, or the hub stopped: says nothing.
    entry('pager', 'automation.notify', 'started', min),
    entry('pager', 'automation.notify', 'error: timeout', 3 * min),
    // A week old: history.
    entry('old', 'automation.notify', 'error: gone', 8 * day),
    // No longer set up.
    entry('removed', 'notify.test', 'error: boom', min),
  ];
  const channels = ['phone', 'mail', 'pager', 'old'].map((name) => ({ name, type: 'plugin' }));
  const failing = failingChannels(entries, channels, now);
  assert.deepEqual(
    failing.map((c) => [c.channel, c.test, c.error]),
    [
      ['pager', false, 'timeout'],
      ['phone', true, 'notify phone: Post "http://127.0.0.1:29999/x": dial tcp 127.0.0.1:29999: connect: connection refused'],
    ],
  );
  const items = attentionItems({ channels: failing }, now);
  assert.deepEqual(
    items.map((i) => [i.title, i.href]),
    [
      ['Channel pager could not send', '#/notifications'],
      ['Channel phone could not send', '#/notifications'],
    ],
  );
  assert.equal(items[0].detail, 'The last message failed 3 min ago: timeout');
  assert.match(items[1].detail, /^The test message failed 5 min ago: Cannot reach 127\.0\.0\.1:29999/);
  assert.equal(items[1].raw, failing[1].error);
  assert.equal(healthLine(health(items, { online: 0, total: 0 })), '2 channels failing');
});
