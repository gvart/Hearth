// Names, not ids: automations, runbooks, approvals and configuration files in the audit log, and the
// Devices page's counts and reasons. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { actorLabel, actorNames, actorParts, actorText, entryActorLabel, entryTargetLabel, outcomeOf, requestLabel, targetLabel } from '../src/audit.ts';
import { matchesDeviceFilter, noDeviceFilter } from '../src/devicelist.ts';
import { deviceCounts, devicesSummary, pluginStatusWord, statusFromHash, upgradeBlocked } from '../src/devices.ts';
import { attentionItems, health, healthLine } from '../src/home.ts';
import { overviewKpis } from '../src/homeoverview.ts';

const names = actorNames([{ id: 'check-fail', description: 'Check a dead port' }, { id: 'bare', description: '' }], [{ id: 'drain', description: 'Drain a node', steps: 1 }]);

test('an automation or a runbook reads as its name, its id beside it', () => {
  assert.equal(actorLabel('automation', 'check-fail', names), 'Check a dead port (automation check-fail)');
  assert.equal(actorLabel('automation', 'runbook/drain', names), 'Drain a node (runbook drain)');
  assert.deepEqual(actorParts('automation', 'check-fail', names), { name: 'Check a dead port', id: 'automation check-fail' });
  // No description, or not known: the id, as before.
  assert.equal(actorLabel('automation', 'bare', names), 'Automation bare');
  assert.equal(actorLabel('automation', 'gone', names), 'Automation gone');
  assert.equal(actorLabel('automation', 'check-fail'), 'Automation check-fail');
  assert.equal(actorLabel('automation', 'runbook/drain'), 'Runbook drain');
  assert.equal(actorParts('web', '10.0.0.2', names), undefined);
  assert.equal(actorText('automation', 'check-fail', names), 'Check a dead port (automation check-fail)');
  assert.equal(actorText('web', '10.0.0.2', names), 'admin (web, 10.0.0.2)');
  assert.equal(entryActorLabel('automation', 'check-fail', 'automation.exec', undefined, names), 'Check a dead port (automation check-fail)');
});

test('the hub running its plugins reads as Hearth, not as a hub', () => {
  assert.equal(actorLabel('hub', 'hub/plugins'), 'Hearth (plugin runtime)');
});

test("a decision on an approval names what was held and where, not the approval's id", () => {
  const devices = new Map([['dev1', 'lab-node-2']]);
  const approve = {
    action: 'approval.approve',
    target: 'hizcxapv6dssrfozkgu7tb3bko',
    detail: { action: 'automation.exec', actor: 'automation/check-fail', target: 'dev1' },
  };
  assert.equal(entryTargetLabel(approve, devices), 'Run a command on lab-node-2 (dev1)');
  assert.equal(entryTargetLabel({ ...approve, action: 'approval.deny', detail: { action: 'hub.backup', target: '' } }, devices), 'Download a backup');
  // An entry without the held action in its detail keeps its target.
  assert.equal(entryTargetLabel({ ...approve, detail: undefined }, devices), 'hizcxapv6dssrfozkgu7tb3bko');
  assert.equal(entryTargetLabel({ action: 'device.restart', target: 'dev1' }, devices), 'lab-node-2');
  assert.equal(entryTargetLabel({ action: 'admin.login', target: '' }, devices), '');
});

test('a configuration file reads as the setting it holds, not as its path', () => {
  const none = new Map();
  assert.equal(targetLabel('ai/ai.yaml', none), 'AI settings');
  assert.equal(targetLabel('policy/policy.yaml', none), 'Policy');
  assert.equal(targetLabel('notify/notify.yaml', none), 'Notification channels');
  assert.equal(targetLabel('automation/offline-alert.yaml', none), 'Automation offline-alert');
  assert.equal(targetLabel('runbook/drain.yml', none), 'Runbook drain');
  // Anything else stays as it is.
  assert.equal(targetLabel('pihole/default', none), 'pihole/default');
  assert.equal(targetLabel('automations', none), 'automations');
});

test("a held request its requester stopped waiting for reads Withdrawn, not Denied", () => {
  const withdrawn = outcomeOf({ decision: 'deny', result: 'approval withdrawn by the requester: context canceled' });
  assert.equal(withdrawn.label, 'Withdrawn');
  assert.equal(withdrawn.tone, 'neutral');
  assert.equal(outcomeOf({ decision: 'deny', result: 'approval denied by web/10.0.0.2' }).label, 'Denied');
  // The phrase inside another denial's reason is not a withdrawal.
  assert.equal(outcomeOf({ decision: 'deny', result: 'denied by policy: rule says approval withdrawn by the requester is not enough' }).label, 'Denied');
  assert.equal(outcomeOf({ decision: 'deny', result: 'denied by policy' }).label, 'Denied');
});

test('every request a panel can make has its own words', () => {
  assert.equal(requestLabel('panel.delete'), 'Delete a panel');
  assert.equal(requestLabel('panel.save'), 'Save a panel');
});

test("the Devices header counts every row the page lists, plugins' devices too", () => {
  const on = { status: 'online' };
  const off = { status: 'offline' };
  assert.equal(devicesSummary([], []), 'No devices yet');
  assert.equal(devicesSummary([on, off, off], [], [{ as: 'offline' }]), '1 of 4 online · 1 from plugins');
  assert.equal(devicesSummary([on], [{ online: true }], [{ as: 'online' }, {}]), '3 of 4 online · 2 from plugins · 1 without an agent');
  assert.equal(devicesSummary([], [], [{ as: 'online' }]), '1 of 1 online · 1 from plugins');
});

test("a plugin's device it cannot reach is Unreachable, so Offline means an agent that is off", () => {
  assert.equal(pluginStatusWord({ type: 'error', label: 'Offline' }), 'Unreachable');
  assert.equal(pluginStatusWord({ type: 'error', label: 'Error' }), 'Error');
  assert.equal(pluginStatusWord({ type: 'stopped', label: 'Offline' }), 'Offline');
  assert.equal(pluginStatusWord({ type: 'success', label: 'Online' }), 'Online');
});

test('Upgrade says why it cannot run, in words', () => {
  const v = (over) => ({ agent: 'v0.4.0', hub: 'v0.5.0', upgrade_available: true, remote_upgrade: true, ...over });
  assert.equal(upgradeBlocked([{ status: 'online', agent_version: v() }]), undefined);
  assert.equal(
    upgradeBlocked([{ status: 'online', agent_version: v({ hub: 'dev', upgrade_available: false }) }]),
    'Nothing to upgrade to: this hub runs a development build (dev), not a release',
  );
  assert.match(upgradeBlocked([{ status: 'online', agent_version: v({ hub: 'v0.5.0-snapshot', upgrade_available: false }) }]), /development build/);
  assert.equal(
    upgradeBlocked([{ status: 'online', agent_version: v({ agent: 'v0.5.0', upgrade_available: false }) }]),
    "Nothing to upgrade: the chosen agents already run v0.5.0, the hub's version",
  );
  assert.equal(upgradeBlocked([{ status: 'offline', agent_version: v() }]), 'The chosen devices are offline: an agent upgrades only while it is connected');
  assert.match(upgradeBlocked([{ status: 'online', agent_version: v({ remote_upgrade: false }) }]), /can't upgrade themselves/);
  assert.equal(upgradeBlocked([{ status: 'online' }]), 'Nothing to upgrade: the chosen devices run no Hearth agent');
  // A release candidate is a release.
  assert.equal(upgradeBlocked([{ status: 'online', agent_version: v({ hub: 'v0.5.0-rc.1' }) }]), undefined);
});

test("Home's device figure and Devices count the same rows, and offline is what the Offline filter lists", () => {
  const agent = (id, status) => ({ id, name: id, hostname: id, status, os: 'linux', labels: {}, last_seen: new Date(0).toISOString() });
  const agents = [agent('a', 'online'), agent('b', 'offline'), agent('c', 'unknown'), agent('d', 'revoked'), agent('e', 'offline')];
  const plugin = (key, as, word) => ({ key, name: key, word, label: 'Pi-hole', href: `#/p/${key}`, as });
  const pluginDevices = [plugin('ph1', 'offline', 'Unreachable'), plugin('ph2', 'online', 'Online'), plugin('ph3', undefined, 'No status')];
  const adopted = [{ online: true }, { online: false }];
  // What #/devices?status=offline lists: the table's rows (the hub's and plugins'), as DevicesPage filters them.
  const filter = { ...noDeviceFilter, status: statusFromHash('#/devices?status=offline') };
  const listed =
    agents.filter((d) => matchesDeviceFilter(d, 'agent', filter)).length + pluginDevices.filter((p) => filter.status === p.as).length;

  const counts = deviceCounts(agents, pluginDevices, adopted);
  assert.deepEqual(counts, { total: 9, online: 3, offline: 3 });
  assert.equal(counts.offline, listed);

  const devices = Object.fromEntries(overviewKpis({ devices: agents, pluginDevices, adopted }).map((k) => [k.id, k])).devices;
  assert.equal(devices.value, counts.online);
  assert.equal(devices.detail, `${String(listed)} offline`);
  assert.equal(devices.href, '#/devices?status=offline');
  assert.equal(devicesSummary(agents, adopted, pluginDevices), '3 of 9 online · 3 from plugins · 2 without an agent');

  // Needs attention lists each of them, and the health line says the same number.
  const items = attentionItems({ devices: agents, pluginDevices }, Date.now());
  const offline = items.filter((i) => i.group === 'offline');
  assert.equal(offline.length, listed);
  assert.equal(offline.find((i) => i.key === 'offline/plugin/ph1').title, 'ph1 is unreachable');
  assert.match(healthLine(health(items, counts)), /^3 devices offline · 3 devices healthy$/);
});

test('a Devices link may ask for a status filter', () => {
  assert.equal(statusFromHash('#/devices?status=offline'), 'offline');
  assert.equal(statusFromHash('#/devices'), '');
  assert.equal(statusFromHash('#/devices?status=nonsense'), '');
});
