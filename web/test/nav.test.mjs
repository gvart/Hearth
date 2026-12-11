// The navigation, the links old docs still use, and the command bar's search. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  addDeviceHash,
  auditDeviceHash,
  auditDeviceOfHash,
  breadcrumbs,
  canonicalHash,
  documentTitle,
  isNewPanelHash,
  isNotifierWizardHash,
  markedPageOfHash,
  sectionOfHash,
  isUnknownHash,
  listedUnderPlatforms,
  runNameKey,
  runOfHash,
  automationNameKey,
  runbookEditHash,
  runbookFileNameKey,
  runbookFileOfHash,
  runbookNameKey,
  runRunbookKey,
  newPanelHash,
  connectPlatformHash,
  deviceFocusOfHash,
  deviceHash,
  deviceOfHash,
  deviceTabOfHash,
  devicesHash,
  emptyCommands,
  findCommands,
  maxRecent,
  parseRecent,
  rememberRecent,
  navPage,
  pageOf,
  pagesOf,
  planHash,
  planOfHash,
  railPages,
  sectionHash,
  sectionOf,
  sections,
  shownPage,
} from '../src/nav.ts';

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
    ['#/platforms/esphome/a%20b', '#/integrations/plugins/esphome', 'platforms'],
    ['#/platforms/unifi/u1', '#/integrations/plugins/unifi/u1', 'platforms'],
    // A plugin's pages before they moved under plugins/.
    ['#/integrations/unifi', '#/integrations/plugins/unifi', 'platforms'],
    ['#/integrations/ntfy/main/topics?x=1', '#/integrations/plugins/ntfy/main/topics?x=1', 'platforms'],
    // Before Platforms, Kubernetes and Proxmox had pages of their own. Kubernetes is the
    // Kubernetes plugin's now: every link to a built-in cluster leads to its page.
    ['#/kubernetes', '#/integrations/plugins/kubernetes', 'platforms'],
    ['#/kubernetes/homelab', '#/integrations/plugins/kubernetes', 'platforms'],
    ['#/platforms/kubernetes/c1', '#/integrations/plugins/kubernetes', 'platforms'],
    ['#/integrations/kubernetes', '#/integrations/plugins/kubernetes', 'platforms'],
    ['#/integrations/kubernetes/homelab', '#/integrations/plugins/kubernetes', 'platforms'],
    // Proxmox VE is the Proxmox plugin's now: its servers' links lead to its page.
    ['#/proxmox', '#/integrations/plugins/proxmox', 'platforms'],
    ['#/proxmox/pve1', '#/integrations/plugins/proxmox', 'platforms'],
    ['#/platforms/proxmox/a%20b', '#/integrations/plugins/proxmox', 'platforms'],
    ['#/integrations/proxmox/s1', '#/integrations/plugins/proxmox', 'platforms'],
    ['#/integrations/esphome/e1', '#/integrations/plugins/esphome', 'platforms'],
    // The overview of integrations was a Settings page.
    ['#/settings/integrations', '#/integrations/all', 'integrations'],
    // The Activity section opens on the audit log.
    ['#/activity', '#/audit', 'audit'],
    ['#/activity/', '#/audit', 'audit'],
  ];
  for (const [old, now, page] of cases) {
    assert.equal(canonicalHash(old), now, old);
    assert.equal(pageOf(old), page, old);
  }
  // Current links, and links that never moved, are left alone.
  for (const hash of ['', '#/', '#/devices/d1', '#/runbooks/plan/x', '#/settings/device-plugins', '#/approve/t', '#/terminal/d1', '#/kubernetesx', '#/platformsx', '#/integrations/plugins/x', '#/integrations/connect?category=notify', ...sections.flatMap((s) => s.pages.map((p) => p.hash))]) {
    assert.equal(canonicalHash(hash), undefined, hash);
  }
});

test('a link to no page is told apart from Home', () => {
  for (const hash of ['', '#', '#/']) {
    assert.equal(isUnknownHash(hash), false, hash);
  }
  for (const hash of ['#/nothing-here', '#/settingsx', '#/activityx']) {
    assert.equal(isUnknownHash(hash), true, hash);
  }
  // A Settings page of one link has nothing under it: #/settings/cluster is not General.
  for (const hash of ['#/settings/cluster', '#/settings/nope', '#/settings/access/x', '#/settings/ai/1', '#/settings/device-plugins/x']) {
    assert.equal(isUnknownHash(hash), true, hash);
    assert.equal(breadcrumbs(hash).length, 0, hash);
  }
  // Plugins has tabs, and a query belongs to its page.
  for (const hash of ['#/settings/plugins/browse', '#/settings/plugins/nope', '#/settings?x=1', '#/settings/', '#/settings/access?focus=1']) {
    assert.equal(isUnknownHash(hash), false, hash);
  }
  // Every page, and the links that moved, are pages.
  for (const hash of ['#/activity', '#/platforms', '#/add-device', '#/devices/d1', ...sections.flatMap((s) => s.pages.map((p) => p.hash))]) {
    assert.equal(isUnknownHash(hash), false, hash);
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
  // The Configuration tab's link is named as the tab is.
  assert.equal(deviceHash(id, 'settings'), '#/devices/a%2Fb%20c/configuration');
  assert.equal(deviceTabOfHash(deviceHash(id, 'settings')), 'settings');
  assert.equal(deviceOfHash(deviceHash(id, 'metrics')), id);
  assert.equal(deviceTabOfHash(deviceHash(id, 'metrics')), 'metrics');
  assert.equal(deviceTabOfHash(deviceHash(id)), 'overview');
  assert.equal(deviceTabOfHash('#/devices/abc/nope'), 'overview');
  assert.equal(deviceTabOfHash('#/devices/abc/'), 'overview');
  assert.equal(deviceTabOfHash('#/network'), 'overview');
  assert.equal(pageOf('#/devices/abc/settings'), 'devices');
});

test('a device link may bring a row of its tab into view', () => {
  const id = 'a/b c';
  const link = deviceHash(id, 'settings', 'shell');
  assert.equal(link, '#/devices/a%2Fb%20c/configuration?focus=shell');
  assert.equal(deviceOfHash(link), id);
  assert.equal(deviceTabOfHash(link), 'settings');
  assert.equal(deviceFocusOfHash(link), 'shell');
  assert.equal(pageOf(link), 'devices');
  assert.equal(deviceOfHash('#/devices/abc?focus=shell'), 'abc');
  assert.equal(deviceFocusOfHash(deviceHash(id, 'settings')), undefined);
  assert.equal(deviceFocusOfHash('#/devices/abc/configuration?focus='), undefined);
  assert.equal(deviceFocusOfHash('#/network?focus=shell'), undefined);
});

test('findCommands finds pages and devices by every word', () => {
  const find = (q, cluster = true) => findCommands(q, { devices, cluster }).map((c) => `${c.kind}: ${c.label}`);
  assert.deepEqual(find(''), []);
  assert.deepEqual(find('   '), []);
  assert.deepEqual(find('net'), ['Go to: Network', 'Run: Scan my network']);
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
  assert.ok(findCommands('a', { devices, cluster: true }).length <= 10);
});

test('findCommands finds platforms and runbooks, after pages and devices', () => {
  const src = {
    devices,
    cluster: true,
    pluginPages: [{ label: 'Kubernetes', hash: '#/integrations/plugins/kubernetes' }],
    runbooks: [{ id: 'upgrade-talos-node', description: 'One node at a time' }, { id: 'rotate-backups' }],
  };
  assert.deepEqual(findCommands('kubernetes', src), [
    { kind: 'Platform', label: 'Kubernetes', hint: 'Plugin', hash: '#/integrations/plugins/kubernetes' },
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
  assert.deepEqual(run('add'), [{ kind: 'Run', label: 'Add a device', hint: 'Install command', hash: addDeviceHash }]);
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

test('findCommands finds automations, notification channels and a network scan', () => {
  const src = {
    devices,
    cluster: false,
    automations: [
      { id: 'offline-alert', description: 'Tell me when a device goes offline' },
      { id: '', description: 'a file without an id' },
    ],
    channels: [{ name: 'phone', type: 'plugin', plugin: 'ntfy', instance: 'phone' }],
  };
  assert.deepEqual(findCommands('offline', src), [
    {
      kind: 'Automation',
      label: 'offline-alert',
      hint: 'Tell me when a device goes offline',
      hash: '#/automations/edit/offline-alert',
    },
  ]);
  assert.deepEqual(findCommands('phone', src), [
    { kind: 'Channel', label: 'phone', hint: 'ntfy · phone channel', hash: '#/notifications' },
  ]);
  assert.deepEqual(findCommands('scan', src), [
    { kind: 'Run', label: 'Scan my network', hint: 'Network', hash: '#/network', run: 'scan' },
  ]);
  assert.deepEqual(
    findCommands('new aut', src).map((c) => c.label),
    ['New automation'],
  );
});

test('a long list of one kind leaves room for the others', () => {
  const many = Array.from({ length: 12 }, (_, i) => ({ id: `d${String(i)}`, name: `node-${String(i)}`, hostname: '', status: 'online' }));
  const got = findCommands('n', { devices: many, cluster: false, automations: [{ id: 'nightly', description: '' }] });
  assert.equal(got.filter((c) => c.kind === 'Device').length, 4);
  assert.ok(got.some((c) => c.kind === 'Automation'));
  assert.ok(got.some((c) => c.label === 'Scan my network'));
});

test('an empty bar offers the places opened last, else what the UI can run', () => {
  assert.deepEqual(
    emptyCommands([], { theme: 'light' }).map((c) => c.label),
    ['Add a device', 'Scan my network', 'New automation', 'Connect a platform'],
  );
  const pi = { kind: 'Device', label: 'pi5', hint: 'online', hash: '#/devices/d1' };
  const audit = { kind: 'Go to', label: 'Audit log', hint: 'Activity', hash: '#/audit' };
  let recent = rememberRecent([], pi);
  recent = rememberRecent(recent, audit);
  recent = rememberRecent(recent, pi);
  assert.deepEqual(recent, [pi, audit]);
  assert.deepEqual(emptyCommands(recent, {}), [pi, audit]);
  // A theme switch and a scan are not places.
  assert.deepEqual(rememberRecent(recent, { kind: 'Run', label: 'x', hint: '', theme: 'dark' }), recent);
  assert.deepEqual(
    rememberRecent(recent, { kind: 'Run', label: 'Scan my network', hint: '', hash: '#/network', run: 'scan' }),
    recent,
  );
  for (let i = 0; i < 10; i++) {
    recent = rememberRecent(recent, { kind: 'Device', label: `d${String(i)}`, hint: '', hash: `#/devices/d${String(i)}` });
  }
  assert.equal(recent.length, maxRecent);
  assert.deepEqual(parseRecent(JSON.stringify(recent)), recent);
  assert.deepEqual(parseRecent(null), []);
  assert.deepEqual(parseRecent('{'), []);
  assert.deepEqual(parseRecent('[{"kind":"Go to","label":"x","hint":"","hash":"javascript:alert(1)"}]'), []);
});

test('findCommands finds hub plugins’ pages and devices by name', () => {
  const src = {
    devices: [],
    cluster: false,
    pluginPages: [{ label: 'Lamps', hash: '#/integrations/plugins/go-wasm-lamp' }],
    pluginDevices: [{ name: 'Desk', plugin: 'Lamps', hash: '#/devices/plugin/go-wasm-lamp/desk' }],
  };
  assert.deepEqual(
    findCommands('lamps', src).map((c) => `${c.kind}: ${c.label}: ${c.hint}: ${c.hash}`),
    ['Device: Desk: From Lamps: #/devices/plugin/go-wasm-lamp/desk', 'Platform: Lamps: Plugin: #/integrations/plugins/go-wasm-lamp'],
  );
  assert.deepEqual(
    findCommands('desk', src).map((c) => c.hash),
    ['#/devices/plugin/go-wasm-lamp/desk'],
  );
});

const trail = (hash, names) => breadcrumbs(hash, names).map((c) => c.label).join(' > ');

test("a section's entry is not listed again under it", () => {
  const listed = (id) => railPages(sectionOf(id), pagesOf(sectionOf(id), { cluster: true, current: id })).map((p) => p.label);
  // The Automations entry is the Automations page: not "Automations > Automations".
  assert.deepEqual(listed('automations'), ['Runbooks', 'Panels']);
  // A first page named otherwise stays listed: the Activity entry opens on the audit log.
  assert.deepEqual(listed('audit'), ['Audit log', 'Approvals']);
  assert.equal(listed('settings')[0], 'General');
  for (const s of sections) {
    const pages = railPages(s, pagesOf(s, { cluster: true, current: 'home' }));
    assert.ok(!pages.some((p) => p.label === s.label), s.id);
  }
});

test('Notifications is configuration: a page of Settings, at the link it always had', () => {
  assert.equal(sectionOf('notifications').id, 'settings');
  assert.equal(navPage('notifications').hash, '#/notifications');
  assert.ok(!sectionOf('audit').pages.some((p) => p.id === 'notifications'));
});

test('the browser tab names the open page', () => {
  const title = (hash, names) => documentTitle(breadcrumbs(hash, names), isUnknownHash(hash));
  assert.equal(title('#/'), 'Hearth');
  assert.equal(title('#/devices'), 'Devices · Hearth');
  assert.equal(title('#/devices/d1', { d1: 'nas-sim' }), 'nas-sim · Devices · Hearth');
  assert.equal(title('#/devices/d1/logs', { d1: 'nas-sim' }), 'nas-sim · Devices · Hearth');
  assert.equal(title('#/automations'), 'Automations · Hearth');
  assert.equal(title('#/runbooks'), 'Runbooks · Automations · Hearth');
  assert.equal(title('#/settings/access'), 'Access & tokens · Settings · Hearth');
  assert.equal(title('#/notifications'), 'Notifications · Settings · Hearth');
  assert.equal(title('#/nowhere'), 'Page not found · Hearth');
  assert.equal(title('#/settings/cluster'), 'Page not found · Hearth');
});

test('breadcrumbs mirror the navigation, with the app as root and the open page last', () => {
  assert.equal(trail('#/'), '');
  assert.equal(trail('#/nowhere'), '');
  assert.equal(trail('#/devices'), 'Hearth > Devices');
  assert.equal(trail('#/settings/policy'), 'Hearth > Settings > Policy');
  assert.equal(trail('#/settings'), 'Hearth > Settings > General');
  assert.equal(trail('#/audit'), 'Hearth > Activity > Audit log');
  assert.equal(trail('#/notifications'), 'Hearth > Settings > Notifications');
  assert.equal(trail('#/automations'), 'Hearth > Automations');
  assert.equal(trail('#/settings/device-plugins'), 'Hearth > Settings > Plugins > Device plugins');
  assert.equal(trail('#/integrations/all'), 'Hearth > Platforms > All integrations');
  assert.equal(trail('#/settings/plugins/browse'), 'Hearth > Settings > Plugins');
});

test('breadcrumbs name what is open inside a page, and only the last has no link', () => {
  assert.equal(trail('#/devices/abc%2F1/logs', { 'abc/1': 'nas' }), 'Hearth > Devices > nas');
  assert.equal(trail('#/devices/abc'), 'Hearth > Devices > abc');
  assert.equal(trail('#/devices/plugin/lamps/lamp-1', { 'lamp-1': 'Desk lamp' }), 'Hearth > Devices > Desk lamp');
  assert.equal(trail('#/automations/new'), 'Hearth > Automations > New');
  assert.equal(trail('#/automations/edit/offline'), 'Hearth > Automations > offline');
  assert.equal(trail('#/runbooks/plan/restart'), 'Hearth > Automations > Runbooks > restart');
  assert.equal(trail('#/integrations/plugins/kubernetes', { kubernetes: 'Kubernetes' }), 'Hearth > Platforms > Kubernetes');
  const crumbs = breadcrumbs('#/devices/abc');
  assert.deepEqual(crumbs.map((c) => c.hash), ['#/', '#/devices', undefined]);
  assert.equal(breadcrumbs('#/settings/policy').at(-1).hash, undefined);
  assert.equal(breadcrumbs('#/old/../x').length, 0);
});

test('the command bar finds every New, Add and Connect action', () => {
  const src = { devices: [], cluster: true, editable: true };
  const labels = (q) => findCommands(q, src).filter((c) => c.kind === 'Run').map((c) => c.label);
  assert.ok(labels('connect').includes('Connect a platform'));
  assert.ok(labels('channel').includes('New channel'));
  assert.ok(labels('new').includes('New automation'));
  assert.ok(labels('hub').includes('Add a hub'));
  assert.ok(!findCommands('hub', { devices: [], cluster: false }).some((c) => c.label === 'Add a hub'));
});

test('New channel opens the connect wizard on notifications', () => {
  const channel = findCommands('channel', { devices: [] }).find((c) => c.label === 'New channel');
  assert.equal(channel.hash, `${connectPlatformHash}?category=notify`);
  assert.equal(connectPlatformHash, '#/integrations/connect');
});

test('a device page links to the audit log filtered to the device', () => {
  const link = auditDeviceHash('d 1/x');
  assert.equal(link, '#/audit?device=d%201%2Fx');
  assert.equal(pageOf(link), 'audit');
  assert.equal(isUnknownHash(link), false);
  assert.equal(auditDeviceOfHash(link), 'd 1/x');
  assert.equal(auditDeviceOfHash('#/audit'), '');
  assert.equal(auditDeviceOfHash('#/approvals?device=x'), '');
  assert.equal(pageOf('#/notifications?x=1'), 'notifications');
});

test('New panel is a page of its own: a reload keeps it, and the trail names it', () => {
  assert.equal(newPanelHash, '#/panels/new');
  assert.ok(isNewPanelHash('#/panels/new'));
  assert.ok(isNewPanelHash('#/panels/new/'));
  assert.ok(!isNewPanelHash('#/panels'));
  assert.ok(!isNewPanelHash('#/panels/newer'));
  assert.equal(pageOf(newPanelHash), 'panels');
  assert.ok(!isUnknownHash(newPanelHash));
  assert.equal(trail(newPanelHash), 'Hearth > Automations > Panels > New');
  const [run] = findCommands('new panel', { devices: [], cluster: false });
  assert.equal(run?.hash, newPanelHash);
});

test('Platforms lists integrations and plugins with pages, not notifiers or AI models', () => {
  const listed = (kinds, pages = 0, open = false) => listedUnderPlatforms({ kinds, pages, open });
  assert.ok(listed(['integration']));
  assert.ok(listed(['integration', 'discovery-source']));
  assert.ok(listed(['notifier'], 1), 'a plugin with pages of its own is on the Platforms page too');
  assert.ok(!listed(['notifier']));
  assert.ok(!listed(['llm']));
  assert.ok(!listed([]));
  assert.ok(listed(['llm'], 0, true), 'its page stays listed while it is open');
});

test('a runbook run is named Run in the breadcrumbs, never its id or a lowercase word', () => {
  assert.equal(trail('#/runbooks/run/42'), 'Hearth > Automations > Runbooks > Run');
});

test('a link under a page that draws nothing there is no page, not the page above it', () => {
  for (const hash of [
    '#/automations/offline-alert',
    '#/automations/edit',
    '#/automations/edit/a/b',
    '#/automations/new/t/x',
    '#/runbooks/restart',
    '#/runbooks/run',
    '#/panels/abc',
    '#/panels/new/x',
    '#/integrations/connect/x',
    '#/integrations/plugins',
    '#/integrations/all/x',
    '#/audit/x',
    '#/approvals/x',
    '#/network/x',
    '#/notifications/x',
    '#/cluster/x',
  ]) {
    assert.equal(isUnknownHash(hash), true, hash);
    assert.equal(trail(hash), '', hash);
  }
  for (const hash of [
    '#/automations/',
    '#/automations/new',
    '#/automations/new/offline-alert',
    '#/automations/new?channel=c',
    '#/automations/edit/offline%2Falert',
    '#/runbooks/new',
    '#/runbooks/new/maintenance-window',
    '#/runbooks/edit/x.yaml',
    '#/runbooks/plan/x',
    '#/runbooks/run/r1',
    '#/panels/new',
    '#/integrations/connect?category=notify',
    '#/integrations/plugins/ntfy',
    '#/integrations/plugins/ntfy/main/topics',
    '#/audit?device=x',
    '#/devices/d1/logs',
    '#/devices/plugin/lamps/l1',
  ]) {
    assert.equal(isUnknownHash(hash), false, hash);
  }
});

test("a runbook run's crumb says when it started, once known", () => {
  assert.equal(runOfHash('#/runbooks/run/r%201'), 'r 1');
  assert.equal(runOfHash('#/runbooks/run/r1?x=1'), 'r1');
  assert.equal(runOfHash('#/runbooks/plan/r1'), '');
  assert.equal(runOfHash('#/runbooks/run/r1/x'), '');
  assert.equal(trail('#/runbooks/run/r1'), 'Hearth > Automations > Runbooks > Run');
  assert.equal(trail('#/runbooks/run/r1', { [runNameKey('r1')]: 'Run of 9 Dec 2026, 14:32' }), 'Hearth > Automations > Runbooks > Run of 9 Dec 2026, 14:32');
});

test('crumbs name automations and runbooks, and a run its runbook, once known', () => {
  assert.equal(trail('#/automations/edit/disk-report', { [automationNameKey('disk-report')]: 'Disk report' }), 'Hearth > Automations > Disk report');
  // A device or a plugin with the same id is not taken for the automation.
  assert.equal(trail('#/automations/edit/pihole', { pihole: 'Pi-hole' }), 'Hearth > Automations > pihole');
  assert.equal(trail('#/runbooks/plan/restart', { [runbookNameKey('restart')]: 'Restart the NAS' }), 'Hearth > Automations > Runbooks > Restart the NAS');
  assert.equal(
    trail('#/runbooks/edit/restart', { [runbookFileNameKey('restart.yaml')]: 'Restart the NAS' }),
    'Hearth > Automations > Runbooks > Restart the NAS',
  );
  const names = { [runNameKey('r1')]: 'Run of 9 Dec 2026, 14:32', [runRunbookKey('r1')]: 'restart', [runbookNameKey('restart')]: 'Restart the NAS' };
  assert.equal(trail('#/runbooks/run/r1', names), 'Hearth > Automations > Runbooks > Restart the NAS > Run of 9 Dec 2026, 14:32');
  assert.equal(breadcrumbs('#/runbooks/run/r1', names).at(-2).hash, '#/runbooks/plan/restart', 'the runbook crumb opens its plan');
  // A runbook not known by name is named by its id.
  assert.equal(trail('#/runbooks/run/r1', { [runRunbookKey('r1')]: 'restart' }), 'Hearth > Automations > Runbooks > restart > Run');
});

test('the runbook editor link names the runbook without .yaml, and old links still open it', () => {
  assert.equal(runbookEditHash('maintenance-window.yaml'), '#/runbooks/edit/maintenance-window');
  assert.equal(runbookEditHash('old.yml'), '#/runbooks/edit/old.yml');
  // Without .yaml, foo.yml.yaml would read as foo.yml: it keeps its whole name.
  assert.equal(runbookEditHash('foo.yml.yaml'), '#/runbooks/edit/foo.yml.yaml');
  assert.equal(runbookFileOfHash('#/runbooks/edit/foo.yml.yaml'), 'foo.yml.yaml');
  assert.equal(canonicalHash('#/runbooks/edit/foo.yml.yaml'), undefined);
  assert.equal(canonicalHash('#/runbooks/edit/foo.yaml.yaml'), undefined);
  assert.equal(runbookFileOfHash('#/runbooks/edit/maintenance-window'), 'maintenance-window.yaml');
  assert.equal(runbookFileOfHash('#/runbooks/edit/old.yml'), 'old.yml');
  assert.equal(runbookFileOfHash('#/runbooks/edit/maintenance-window.yaml'), 'maintenance-window.yaml');
  assert.equal(runbookFileOfHash('#/runbooks/edit/a%20b'), 'a b.yaml');
  assert.equal(runbookFileOfHash('#/runbooks/edit/'), undefined);
  assert.equal(runbookFileOfHash('#/runbooks/plan/x'), undefined);
  for (const file of ['maintenance-window.yaml', 'old.yml', 'a b.yaml', 'foo.yml.yaml', 'foo.yaml.yaml']) {
    assert.equal(runbookFileOfHash(runbookEditHash(file)), file, file);
  }
  assert.equal(canonicalHash('#/runbooks/edit/maintenance-window.yaml'), '#/runbooks/edit/maintenance-window');
  assert.equal(canonicalHash('#/runbooks/edit/x.yaml?y=1'), '#/runbooks/edit/x?y=1');
  assert.equal(canonicalHash('#/runbooks/edit/maintenance-window'), undefined);
  assert.equal(canonicalHash('#/runbooks/edit/old.yml'), undefined);
  assert.equal(pageOf('#/runbooks/edit/x.yaml'), 'runbooks');
  assert.equal(isUnknownHash('#/runbooks/edit/x'), false);
  assert.equal(trail('#/runbooks/edit/x.yaml'), 'Hearth > Automations > Runbooks > x');
});

test('an old link to a device\'s Configuration tab (/settings) opens it at /configuration', () => {
  const cases = [
    ['#/devices/abc/settings', '#/devices/abc/configuration'],
    ['#/devices/a%2Fb/settings?focus=shell', '#/devices/a%2Fb/configuration?focus=shell'],
    // With a trailing slash too.
    ['#/devices/abc/settings/', '#/devices/abc/configuration'],
    ['#/devices/abc/settings/?focus=shell', '#/devices/abc/configuration?focus=shell'],
  ];
  for (const [old, now] of cases) {
    assert.equal(canonicalHash(old), now, old);
    assert.equal(pageOf(old), 'devices', old);
    assert.equal(deviceTabOfHash(now), 'settings', now);
    assert.equal(isUnknownHash(old), false, old);
  }
  assert.equal(deviceFocusOfHash(canonicalHash('#/devices/abc/settings?focus=shell')), 'shell');
  // Bookmarks that were never rewritten still open the tab.
  assert.equal(deviceTabOfHash('#/devices/abc/settings'), 'settings');
  // Current links, and a plugin's device called settings, are left alone.
  for (const hash of ['#/devices/abc/configuration', '#/devices/abc', '#/devices/plugin/lamps/settings', '#/devices/abc/settings/x', '#/settings']) {
    assert.equal(canonicalHash(hash), undefined, hash);
  }
  assert.equal(trail('#/devices/abc/configuration', { abc: 'nas' }), 'Hearth > Devices > nas');
});

test('the notifier wizard sits under Settings, Notifications, though Platforms draws it', () => {
  const notify = `${connectPlatformHash}?category=notify`;
  for (const hash of [notify, `${notify}&return=${encodeURIComponent('#/automations/edit/x')}`, '#/platforms/connect?category=notify']) {
    assert.equal(isNotifierWizardHash(hash), true, hash);
    // Platforms still draws the wizard.
    assert.equal(pageOf(hash), 'platforms', hash);
    assert.equal(markedPageOfHash(hash), 'notifications', hash);
    assert.equal(sectionOfHash(hash).id, 'settings', hash);
    assert.equal(trail(hash), 'Hearth > Settings > Notifications > New channel', hash);
  }
  const crumbs = breadcrumbs(notify);
  assert.deepEqual(crumbs.map((c) => c.hash), ['#/', '#/settings', '#/notifications', undefined]);
  assert.equal(documentTitle(crumbs), 'New channel · Notifications · Settings · Hearth');
  // Connect a platform stays a Platforms page.
  for (const hash of [connectPlatformHash, `${connectPlatformHash}?category=ai`, '#/notifications']) {
    assert.equal(isNotifierWizardHash(hash), false, hash);
  }
  assert.equal(markedPageOfHash(connectPlatformHash), 'platforms');
  assert.equal(sectionOfHash(connectPlatformHash).id, 'integrations');
  assert.equal(trail(connectPlatformHash), 'Hearth > Platforms > Connect');
  // The marked page is shownPage's elsewhere, and none for a link to no page.
  assert.equal(markedPageOfHash('#/settings/device-plugins'), 'plugins');
  assert.equal(markedPageOfHash('#/devices/abc'), 'devices');
  assert.equal(markedPageOfHash('#/nowhere'), undefined);
  assert.equal(markedPageOfHash('#/settings/cluster'), undefined);
  assert.equal(sectionOfHash('#/settings/cluster').id, 'settings');
});
