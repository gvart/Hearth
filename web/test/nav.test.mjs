// The navigation, the links old docs still use, and the command bar's search. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  addDeviceHash,
  canonicalHash,
  connectPlatformHash,
  deviceHash,
  deviceOfHash,
  deviceTabOfHash,
  devicesHash,
  findCommands,
  navPage,
  pageOf,
  pagesOf,
  planHash,
  planOfHash,
  sectionHash,
  sectionOf,
  sections,
  shownPage,
} from '../src/nav.ts';
import { platformOfHash } from '../src/platforms.ts';

const devices = [
  { id: 'd1', name: 'pi5', hostname: 'pi5.lan', status: 'online' },
  { id: 'd2', name: 'nas', hostname: 'storage.lan', status: 'offline' },
  { id: 'd 3/x', name: 'talos-cp-1', hostname: 'talos-cp-1', status: 'online' },
];

test('every page belongs to one section and has its own link', () => {
  const pages = sections.flatMap((s) => s.pages);
  assert.equal(new Set(pages.map((p) => p.id)).size, pages.length);
  assert.equal(new Set(pages.map((p) => p.hash)).size, pages.length);
  assert.deepEqual(
    sections.map((s) => s.label),
    ['Home', 'Devices', 'Network', 'Platforms', 'Automations', 'Activity', 'Settings'],
  );
});

test('pageOf reads the page from the hash', () => {
  const cases = [
    ['', 'home'],
    ['#/', 'home'],
    ['#/nothing-here', 'home'],
    ['#/devices', 'devices'],
    ['#/devices/d1', 'devices'],
    ['#/add-device', 'devices'],
    ['#/network', 'network'],
    ['#/integrations', 'platforms'],
    ['#/integrations/kubernetes/homelab', 'platforms'],
    ['#/integrations/connect', 'platforms'],
    ['#/integrations/all', 'integrations'],
    ['#/runbooks/run/42', 'runbooks'],
    ['#/automations/edit/x.yaml', 'automations'],
    ['#/approvals', 'approvals'],
    ['#/audit', 'audit'],
    ['#/cluster', 'cluster'],
    ['#/notifications', 'notifications'],
    ['#/settings', 'settings'],
    // The longest link wins: a page under #/settings is not General.
    ['#/settings/access', 'access'],
    ['#/settings/policy', 'policy'],
    ['#/settings/backup', 'backup'],
    ['#/settings/ai', 'ai'],
    ['#/settings/device-plugins', 'deviceplugins'],
    ['#/settings/plugins', 'plugins'],
    // A prefix of a word is not the page: #/settingsx is not Settings.
    ['#/settingsx', 'home'],
  ];
  for (const [hash, page] of cases) {
    assert.equal(pageOf(hash), page, hash);
  }
  for (const p of sections.flatMap((s) => s.pages)) {
    assert.equal(pageOf(p.hash), p.id);
  }
});

test('old links still lead where they meant', () => {
  // Docs, tips and bookmarks name pages where they used to be.
  const cases = [
    ['#/platforms', '#/integrations', 'platforms'],
    ['#/platforms/', '#/integrations', 'platforms'],
    ['#/platforms/connect', '#/integrations/connect', 'platforms'],
    ['#/platforms/kubernetes/c1', '#/integrations/kubernetes/c1', 'platforms'],
    ['#/platforms/proxmox/a%20b', '#/integrations/proxmox/a%20b', 'platforms'],
    ['#/platforms/unifi/u1', '#/integrations/unifi/u1', 'platforms'],
    // Before Platforms, Kubernetes and Proxmox had pages of their own.
    ['#/kubernetes', '#/integrations', 'platforms'],
    ['#/kubernetes/homelab', '#/integrations/kubernetes/homelab', 'platforms'],
    ['#/proxmox', '#/integrations', 'platforms'],
    ['#/proxmox/pve1', '#/integrations/proxmox/pve1', 'platforms'],
    // The overview of integrations was a Settings page.
    ['#/settings/integrations', '#/integrations/all', 'integrations'],
  ];
  for (const [old, now, page] of cases) {
    assert.equal(canonicalHash(old), now, old);
    assert.equal(pageOf(old), page, old);
  }
  // A moved platform link still opens that platform.
  assert.deepEqual(platformOfHash(canonicalHash('#/platforms/kubernetes/c1')), { kind: 'kubernetes', id: 'c1' });
  // Current links, and links that never moved, are left alone.
  for (const hash of ['', '#/', '#/devices/d1', '#/runbooks/plan/x', '#/settings/device-plugins', '#/approve/t', '#/terminal/d1', '#/kubernetesx', '#/platformsx', ...sections.flatMap((s) => s.pages.map((p) => p.hash))]) {
    assert.equal(canonicalHash(hash), undefined, hash);
  }
});

test('sectionOf finds the section of a page', () => {
  assert.equal(sectionOf('home').id, 'home');
  assert.equal(sectionOf('devices').id, 'devices');
  assert.equal(sectionOf('platforms').id, 'integrations');
  assert.equal(sectionOf('integrations').id, 'integrations');
  assert.equal(sectionOf('panels').id, 'automations');
  assert.equal(sectionOf('audit').id, 'activity');
  assert.equal(sectionOf('approvals').id, 'activity');
  // Activity opens on what happened; Approvals is a page of it.
  assert.equal(sectionHash(sectionOf('approvals')), '#/audit');
  assert.equal(sectionOf('cluster').id, 'settings');
  assert.equal(sectionOf('deviceplugins').id, 'settings');
});

test('Device plugins is listed under Plugins, and marks it open', () => {
  const ids = pagesOf(sectionOf('plugins'), { cluster: true, current: 'deviceplugins' }).map((p) => p.id);
  assert.ok(ids.includes('plugins'));
  assert.ok(!ids.includes('deviceplugins'));
  assert.equal(shownPage('deviceplugins'), 'plugins');
  assert.equal(shownPage('audit'), 'audit');
  assert.equal(navPage('deviceplugins').hash, '#/settings/device-plugins');
});

test('the Cluster page is listed on a cluster member, or while it is open', () => {
  const settings = sectionOf('settings');
  const ids = (opts) => pagesOf(settings, opts).map((p) => p.id);
  assert.ok(!ids({ cluster: false, current: 'settings' }).includes('cluster'));
  assert.ok(ids({ cluster: true, current: 'settings' }).includes('cluster'));
  assert.ok(ids({ cluster: false, current: 'cluster' }).includes('cluster'));
});

test('a device link round-trips its id', () => {
  for (const d of devices) {
    assert.equal(deviceOfHash(deviceHash(d.id)), d.id);
  }
  assert.equal(deviceOfHash('#/'), undefined);
  assert.equal(deviceOfHash('#/devices/'), undefined);
  assert.equal(deviceOfHash('#/devices/%E0%A4%A'), undefined);
});

test('a device link names a tab, and an old link opens Overview', () => {
  const id = 'a/b c';
  assert.equal(deviceHash(id), '#/devices/a%2Fb%20c');
  assert.equal(deviceHash(id, 'settings'), '#/devices/a%2Fb%20c/settings');
  assert.equal(deviceOfHash(deviceHash(id, 'metrics')), id);
  assert.equal(deviceTabOfHash(deviceHash(id, 'metrics')), 'metrics');
  assert.equal(deviceTabOfHash(deviceHash(id)), 'overview');
  assert.equal(deviceTabOfHash('#/devices/abc/nope'), 'overview');
  assert.equal(deviceTabOfHash('#/devices/abc/'), 'overview');
  assert.equal(deviceTabOfHash('#/network'), 'overview');
  assert.equal(pageOf('#/devices/abc/settings'), 'devices');
});

test('findCommands finds pages and devices by every word', () => {
  const find = (q, cluster = true) => findCommands(q, { devices, cluster }).map((c) => `${c.kind}: ${c.label}`);
  assert.deepEqual(find(''), []);
  assert.deepEqual(find('   '), []);
  assert.deepEqual(find('net'), ['Go to: Network']);
  assert.deepEqual(find('plat'), ['Go to: Platforms', 'Go to: All integrations', 'Run: Connect a platform']);
  assert.deepEqual(find('home'), ['Go to: Home']);
  assert.deepEqual(find('devices'), ['Go to: Devices']);
  assert.deepEqual(find('PI5'), ['Device: pi5']);
  assert.deepEqual(find('storage'), ['Device: nas']);
  assert.deepEqual(find('talos cp'), ['Device: talos-cp-1']);
  assert.deepEqual(find('automations run'), ['Go to: Runbooks']);
  assert.deepEqual(find('zzz'), []);
  // General is found as Settings: its own name says nothing in a list of results.
  assert.deepEqual(find('general'), ['Go to: Settings']);
  assert.deepEqual(find('integr'), ['Go to: All integrations']);
  assert.deepEqual(find('cluster'), ['Go to: Cluster']);
  assert.deepEqual(find('cluster', false), []);
});

test('a result links to its page or device, and names where it is', () => {
  const [page] = findCommands('audit', { devices, cluster: true });
  assert.deepEqual(page, { kind: 'Go to', label: 'Audit log', hint: 'Activity', hash: '#/audit' });
  const [device] = findCommands('nas', { devices, cluster: true });
  assert.deepEqual(device, { kind: 'Device', label: 'nas', hint: 'offline', hash: '#/devices/d2' });
  assert.ok(findCommands('a', { devices, cluster: true }).length <= 8);
});

test('findCommands finds platforms and runbooks, after pages and devices', () => {
  const src = {
    devices,
    cluster: true,
    platforms: [{ name: 'homelab', kind: 'Kubernetes cluster', hash: '#/integrations/kubernetes/c1' }],
    runbooks: [{ id: 'upgrade-talos-node', description: 'One node at a time' }, { id: 'rotate-backups' }],
  };
  assert.deepEqual(findCommands('homelab', src), [
    { kind: 'Platform', label: 'homelab', hint: 'Kubernetes cluster', hash: '#/integrations/kubernetes/c1' },
  ]);
  assert.deepEqual(
    findCommands('talos', src).map((c) => `${c.kind}: ${c.label}`),
    ['Device: talos-cp-1', 'Runbook: upgrade-talos-node'],
  );
  // A runbook opens at its plan: the command bar never starts a run.
  const [backups] = findCommands('rotate', src);
  assert.deepEqual(backups, { kind: 'Runbook', label: 'rotate-backups', hint: 'Plan and start', hash: '#/runbooks/plan/rotate-backups' });
  assert.equal(planOfHash(planHash('a b/c')), 'a b/c');
  assert.equal(planOfHash('#/runbooks/plan/'), undefined);
  assert.equal(planOfHash('#/runbooks'), undefined);
  assert.equal(pageOf(planHash('x')), 'runbooks');
});

test('findCommands offers what the UI itself can run', () => {
  const run = (q, extra = {}) =>
    findCommands(q, { devices: [], cluster: false, ...extra }).filter((c) => c.kind === 'Run');
  assert.deepEqual(run('add'), [{ kind: 'Run', label: 'Add a device', hint: 'Enrollment command', hash: addDeviceHash }]);
  assert.deepEqual(run('connect')[0].hash, connectPlatformHash);
  assert.equal(pageOf(addDeviceHash), 'devices');
  assert.equal(pageOf(connectPlatformHash), 'platforms');
  assert.equal(pageOf(devicesHash), 'devices');
  // The other theme is offered, and only when the theme in use is known.
  assert.deepEqual(run('theme'), []);
  assert.deepEqual(run('theme', { theme: 'light' }), [
    { kind: 'Run', label: 'Switch to the dark theme', hint: 'This browser', theme: 'dark' },
  ]);
  assert.equal(run('theme', { theme: 'dark' })[0].theme, 'light');
  // A runbook can be written in the UI only on a hub that keeps its configuration in the store.
  assert.deepEqual(run('new runbook'), []);
  assert.equal(run('new runbook', { editable: true })[0].hash, '#/runbooks/new');
});
