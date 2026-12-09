// Home's Needs attention for a hub of the cluster down, a disk nearly full and a channel that could
// not send, and how Home reads them. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { attentionItems, channelSendQueries, channelSendsKey, deviceUsage, failingChannels, health, healthLine } from '../src/home.ts';

const now = Date.parse('2026-12-09T12:00:00Z');
const ago = (ms) => new Date(now - ms).toISOString();
const min = 60_000;
const day = 24 * 60 * min;

function device(id, status, facts = {}) {
  return { id, name: id, hostname: id, status, last_seen: ago(min), facts, labels: {} };
}

const gib = 1024 ** 3;
const disk = (mountpoint, fstype, usedGib, totalGib = 100) => ({
  device: `/dev/${mountpoint}`,
  mountpoint,
  fstype,
  total_bytes: totalGib * gib,
  used_bytes: usedGib * gib,
});

test('usage is the fullest volume that matters of each online device, from its facts', () => {
  const devices = [
    device('nas', 'online', { disks: [disk('/', 'ext4', 97)] }),
    device('pi', 'online', {
      disks: [
        disk('/', 'ext4', 40),
        // A snap loop is always full: it never counts.
        disk('/snap/core/1', 'squashfs', 1, 1),
        disk('/data', 'ext4', 93),
      ],
    }),
    device('cam', 'online'),
    // Offline: its figures are old.
    device('old', 'offline', { disks: [disk('/', 'ext4', 100)] }),
  ];
  const usage = deviceUsage(devices);
  assert.deepEqual(usage, { nas: { disk: 97 }, pi: { disk: 93, diskMount: '/data' }, cam: {} });
  const items = attentionItems({ devices, usage }, now).filter((i) => i.group === 'disk');
  assert.deepEqual(
    items.map((i) => [i.key, i.tone, i.title, i.detail, i.href]),
    [
      ['disk/nas', 'danger', 'nas is running out of disk space', 'Disk 97% full', '#/devices/nas'],
      ['disk/pi', 'warn', 'pi is running out of disk space', '/data 93% full', '#/devices/pi'],
    ],
  );
});

test('read-only images and macOS disk images at 100% are never "running out"', () => {
  const devices = [
    device('box', 'online', {
      disks: [
        disk('/', 'ext4', 30),
        disk('/media/cdrom', 'iso9660', 4, 4),
        disk('/media/dvd', 'udf', 8, 8),
        disk('/lib/modules', 'erofs', 1, 1),
        disk('/rom', 'cramfs', 1, 1),
        disk('/rootfs', 'squashfs', 2, 2),
      ],
    }),
    device('mac', 'online', {
      disks: [disk('/', 'apfs', 20), disk('/Volumes/Installer', 'hfs', 2, 2), disk('/Volumes/Backup', 'apfs', 95)],
    }),
  ];
  // A full external volume on a Mac still counts; a full mounted image does not.
  assert.deepEqual(deviceUsage(devices), { box: { disk: 30 }, mac: { disk: 95, diskMount: '/Volumes/Backup' } });
});

test('a full disk takes the device off the healthy count', () => {
  const devices = [device('nas', 'online'), device('pi', 'online'), device('cam', 'online')];
  const items = attentionItems({ devices, usage: { nas: { disk: 97 }, pi: { disk: 89 }, cam: {} } }, now);
  assert.deepEqual(
    items.map((i) => i.key),
    ['disk/nas'],
  );
  const h = health(items, { online: 3, total: 3 });
  assert.equal(h.healthy, 2);
  assert.equal(healthLine(h), '1 disk nearly full · 2 devices healthy');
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
  const entry = (target, action, result, at, actor = ['web', '127.0.0.1']) => ({
    id: `${target}${at}`,
    ts: ago(at),
    action,
    target,
    result,
    actor_kind: actor[0],
    actor_id: actor[1],
    class: 'safe',
    decision: 'allow',
    detail: {},
  });
  const byAuto = ['automation', 'offline-alert'];
  const entries = [
    entry('phone', 'notify.test', 'error: notify phone: Post "http://127.0.0.1:29999/x": dial tcp 127.0.0.1:29999: connect: connection refused', 5 * min),
    entry('phone', 'automation.notify', 'ok', 60 * min, byAuto),
    // Fixed since: the newest send went through.
    entry('mail', 'automation.notify', 'ok', 2 * min, byAuto),
    entry('mail', 'notify.test', 'error: boom', 10 * min),
    // Still running, or the hub stopped: says nothing.
    entry('pager', 'automation.notify', 'started', min, byAuto),
    entry('pager', 'automation.notify', 'error: render message: template: x:1: unexpected "}"', 3 * min, byAuto),
    // A week old: history.
    entry('old', 'automation.notify', 'error: gone', 8 * day, byAuto),
    // No longer set up.
    entry('removed', 'notify.test', 'error: boom', min),
  ];
  const channels = ['phone', 'mail', 'pager', 'old'].map((name) => ({ name, type: 'plugin' }));
  const failing = failingChannels(entries, channels, now);
  assert.deepEqual(
    failing.map((c) => [c.channel, c.test, c.automation, c.error]),
    [
      ['pager', false, 'offline-alert', 'render message: template: x:1: unexpected "}"'],
      ['phone', true, undefined, 'notify phone: Post "http://127.0.0.1:29999/x": dial tcp 127.0.0.1:29999: connect: connection refused'],
    ],
  );
  const automations = [
    { id: 'offline-alert', file: 'offline-alert.yaml', description: 'Tell me when a device goes offline', mode: 'single', triggers: 1, actions: 1, manual: false, problems: [] },
  ];
  const items = attentionItems({ channels: failing, automations }, now);
  // An automation's message: a neutral title (its template or its run may be what failed), the
  // automation to open, the error behind Show details.
  assert.deepEqual(
    items.map((i) => [i.title, i.detail, i.href, i.action, i.raw]),
    [
      ['Last message to pager failed', 'Sent by Tell me when a device goes offline 3 min ago', '#/automations/edit/offline-alert', 'Open automation', failing[0].error],
      ['Channel phone could not send', items[1].detail, '#/notifications', 'Open', failing[1].error],
    ],
  );
  // A test from the UI: as before.
  assert.match(items[1].detail, /^The test message failed 5 min ago: Cannot reach 127\.0\.0\.1:29999/);
  assert.equal(healthLine(health(items, { online: 0, total: 0 })), '2 channels failing');
});

test('Home reads the channel sends on mount and on focus only: no polling', () => {
  const read = async (action) => ({ action });
  const queries = channelSendQueries(read, true);
  assert.deepEqual(
    queries.map((q) => q.queryKey),
    [
      [...channelSendsKey, 'notify.test'],
      [...channelSendsKey, 'automation.notify'],
    ],
  );
  for (const q of queries) {
    assert.equal('refetchInterval' in q, false);
    assert.equal(q.enabled, true);
  }
  // Without a channel, nothing is read.
  assert.ok(channelSendQueries(read, false).every((q) => q.enabled === false));
});
