// Round-3 collections: when a table shows its tools, and the one state of a plugin's device.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { showsTools } from '../src/components/ui/logic.ts';
import { pluginDeviceStatus } from '../src/plugindevicestatus.ts';
import { pluginCannotAct } from '../src/pluginactionguard.ts';
import { actionApplies } from '../src/pluginui.ts';

test('an empty table shows its empty state alone, unless a filter emptied it', () => {
  const cases = [
    { count: 3, loading: false, filtering: false, want: true },
    { count: 0, loading: false, filtering: false, want: false },
    // Loading: the tools stay, so a table that fills does not jump.
    { count: 0, loading: true, filtering: false, want: true },
    // A filter set that matches nothing: the filter stays to be cleared.
    { count: 0, loading: false, filtering: true, want: true },
    // Filters on the hub (the audit log): the rows given may be empty because of them.
    { count: 0, loading: false, filtering: false, remote: true, want: true },
  ];
  for (const c of cases) {
    assert.equal(showsTools(c.count, c), c.want, JSON.stringify(c));
  }
});

const running = { state: 'running', instances: [] };
const dev = (entities, instance) => ({ id: 'd', name: 'd', instance, entities });

test('a plugin device has one state, from what the plugin says, never online without it', () => {
  const longErr = `pi-hole summary: cannot reach 127.0.0.1:1: ${'x'.repeat(600)}`;
  const cases = [
    {
      name: 'status online',
      device: dev([{ id: 'status', kind: 'status', state: 'online' }, { id: 'error', kind: 'text', state: '' }]),
      want: { type: 'success', label: 'Online', as: 'online' },
    },
    {
      name: 'status offline with an error',
      device: dev([{ id: 'status', kind: 'status', state: 'offline' }, { id: 'error', kind: 'text', state: 'dial tcp: refused' }]),
      want: { type: 'error', label: 'Offline', error: 'dial tcp: refused', as: 'offline' },
    },
    {
      name: 'status ok but an error',
      device: dev([{ id: 'status', kind: 'status', state: 'ok' }, { id: 'error', kind: 'text', state: 'boom' }]),
      want: { type: 'error', label: 'Error', error: 'boom', as: 'offline' },
    },
    {
      name: 'switched off',
      device: dev([{ id: 'status', kind: 'status', state: 'idle' }]),
      want: { type: 'stopped', label: 'Idle', as: 'offline', error: undefined },
    },
    {
      name: 'kubernetes ready',
      device: dev([{ id: 'ready', kind: 'binary_sensor', state: true }]),
      want: { type: 'success', label: 'Ready', as: 'online', error: undefined },
    },
    {
      name: 'kubernetes not ready',
      device: dev([{ id: 'ready', kind: 'binary_sensor', state: false }]),
      want: { type: 'error', label: 'Not ready', as: 'offline', error: undefined },
    },
    {
      name: 'nothing says (hello)',
      device: dev([{ id: 'greeting', kind: 'text', state: 'Hello, world!' }]),
      want: { type: 'info', label: 'No status' },
    },
    {
      name: 'plugin stopped',
      device: dev([{ id: 'greeting', kind: 'text', state: 'hi' }]),
      plugin: { state: 'stopped' },
      want: { type: 'stopped', label: 'Plugin stopped', as: 'offline' },
    },
    // A stopped plugin or a failed read leaves the device's last status stale: it does not count.
    {
      name: 'status ok but the plugin stopped',
      device: dev([{ id: 'status', kind: 'status', state: 'ok' }]),
      plugin: { state: 'stopped' },
      want: { type: 'stopped', label: 'Plugin stopped', as: 'offline' },
    },
    {
      name: 'status ok but the instance read failed',
      device: dev([{ id: 'status', kind: 'status', state: 'ok' }], 'home'),
      plugin: { state: 'running', instances: [{ id: 'home', health: { status: 'error', error: 'unreachable', command: 'x', at: '' } }] },
      want: { type: 'error', label: 'Error', error: 'unreachable', as: 'offline' },
    },
    {
      name: 'ready but the plugin restarting',
      device: dev([{ id: 'ready', kind: 'binary_sensor', state: true }]),
      plugin: { state: 'restarting' },
      want: { type: 'stopped', label: 'Plugin stopped', as: 'offline' },
    },
    {
      name: 'instance read failed',
      device: dev([], 'home'),
      plugin: { state: 'running', instances: [{ id: 'home', health: { status: 'error', error: 'refused', command: 'x', at: '' } }] },
      want: { type: 'error', label: 'Error', error: 'refused', as: 'offline' },
    },
  ];
  for (const c of cases) {
    // Compared as JSON: a key left undefined is no key.
    assert.deepEqual(JSON.parse(JSON.stringify(pluginDeviceStatus(c.device, c.plugin ?? running))), JSON.parse(JSON.stringify(c.want)), c.name);
  }
  // A long error is clipped; the cell clips it further and shows the whole on hover.
  const st = pluginDeviceStatus(dev([{ id: 'error', kind: 'text', state: longErr }]), running);
  assert.equal(st.type, 'error');
  assert.ok(st.error.length <= 500);
});

test('a command is off only when the plugin cannot act, never because of what its row or device says of itself', () => {
  const running = { state: 'running', instances: [{ id: 'lab', health: { status: 'ok' } }] };
  // A stopped Proxmox guest: Start shows (its when) and stays enabled; the command goes to Proxmox, not the guest.
  const start = { command: 'start', label: 'Start', args: {}, when: { field: 'status', is: 'stopped' } };
  const guest = { id: 'vm-101', name: 'web', status: 'stopped' };
  assert.equal(actionApplies(start, guest), true);
  assert.equal(pluginCannotAct(running, 'lab', 'Proxmox'), undefined);
  // A plug that reports off: its device status reads stopped, and Turn on is still sendable.
  const plug = { id: 'plug', name: 'plug', entities: [{ id: 'status', kind: 'status', state: 'off' }], instance: 'lab' };
  assert.equal(pluginDeviceStatus(plug, running).type, 'stopped');
  assert.equal(pluginCannotAct(running, plug.instance, 'Shelly'), undefined);
  // The plugin not running: every command is off, and says why.
  assert.match(pluginCannotAct({ state: 'stopped' }, 'lab', 'Proxmox'), /Proxmox is stopped/);
  assert.match(pluginCannotAct(undefined, 'lab', 'Proxmox'), /Proxmox's state isn't known yet/);
  assert.match(pluginCannotAct({}, 'lab', 'Proxmox'), /Proxmox is not running/);
  // Its connection failing (the last read of that instance): off for that connection only.
  const failing = { state: 'running', instances: [{ id: 'home', health: { status: 'error', error: 'dial tcp' } }, { id: 'lab', health: { status: 'ok' } }] };
  assert.match(pluginCannotAct(failing, 'home', 'Pi-hole'), /Pi-hole cannot reach home/);
  assert.equal(pluginCannotAct(failing, 'lab', 'Pi-hole'), undefined);
});
