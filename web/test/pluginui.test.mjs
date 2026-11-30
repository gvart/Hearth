// A hub plugin's schema-driven UI: what it declares becomes a checked view model, and what its
// views answer is plain text. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';
import { parse as parseYAML } from 'yaml';
import {
  actionApplies,
  actionRequest,
  commandLabels,
  deviceFields,
  pluginDeviceEntries,
  pluginLanding,
  pluginNames,
  pluginNavItems,
  statusOf,
  viewBlocked,
  commandInstance,
  deviceRows,
  fill,
  limits,
  minPollMs,
  parseCardData,
  parseStatsData,
  parseTableData,
  parseTextData,
  parseUI,
  plain,
  pluginDeviceHash,
  pluginDeviceOfHash,
  pluginPageHash,
  pluginPageOfHash,
  safeLink,
  show,
} from '../src/pluginui.ts';

const commands = [
  { name: 'turn_on', class: 'safe' },
  { name: 'turn_off', class: 'safe' },
  { name: 'status', class: 'read' },
  { name: 'wipe', class: 'dangerous' },
];

const lampUI = {
  nav: { label: 'Lamps', icon: 'bulb' },
  pages: [
    {
      id: 'lamps',
      title: 'Lamps',
      sections: [
        { type: 'stats', view: 'status', poll: '30s' },
        {
          type: 'table',
          view: 'devices',
          columns: [
            { field: 'name', title: 'Name', link: 'device' },
            { field: 'on', title: 'State', format: 'status' },
          ],
          row_actions: [
            { command: 'turn_on', label: 'Turn on' },
            { command: 'turn_off', label: 'Turn off' },
          ],
        },
      ],
    },
  ],
  device_panels: [{ match: { plugin_device: true }, sections: [{ type: 'card', view: 'device', actions: [{ command: 'turn_on', label: 'On' }] }] }],
};

test('a valid ui becomes pages, sections and panels', () => {
  const ui = parseUI(lampUI, 'go-wasm-lamp', commands);
  assert.deepEqual(ui.problems, []);
  assert.deepEqual(ui.nav, { label: 'Lamps', icon: 'bulb' });
  assert.equal(ui.pages.length, 1);
  const [stats, table] = ui.pages[0].sections;
  assert.deepEqual(stats, { type: 'stats', source: { kind: 'command', command: 'status' }, title: undefined, poll: 30_000 });
  assert.equal(table.type, 'table');
  assert.deepEqual(table.source, { kind: 'inventory', view: 'devices' });
  assert.deepEqual(
    table.columns.map((c) => [c.field, c.format, c.link]),
    [
      ['name', 'text', 'device'],
      ['on', 'status', undefined],
    ],
  );
  assert.deepEqual(
    table.rowActions.map((a) => a.command),
    ['turn_on', 'turn_off'],
  );
  assert.equal(ui.panels.length, 1);
  assert.equal(ui.panels[0].sections[0].type, 'card');
});

test('no ui is no pages, and the plugin keeps its name', () => {
  const ui = parseUI(undefined, 'lamp', commands);
  assert.deepEqual(ui, { nav: { label: 'lamp' }, pages: [], panels: [], problems: [] });
});

test('an unknown component is dropped and reported; chart and logs are known, drawn later', () => {
  const ui = parseUI(
    {
      pages: [
        {
          id: 'p',
          sections: [{ type: 'iframe', src: 'https://evil' }, { type: 'html', view: 'status' }, { type: 'chart', view: 'status' }, { type: 'logs', view: 'status' }, { view: 'status' }],
        },
      ],
      script: 'alert(1)',
    },
    'lamp',
    commands,
  );
  assert.deepEqual(
    ui.pages[0].sections.map((s) => s.type),
    ['later', 'later'],
  );
  assert.ok(ui.problems.some((p) => /iframe is unknown/.test(p)));
  assert.ok(ui.problems.some((p) => /html is unknown/.test(p)));
  assert.ok(ui.problems.some((p) => /\(none\) is unknown/.test(p)));
  assert.ok(ui.problems.some((p) => /script is not a field of ui/.test(p)));
});

test('a view or a button names only commands the plugin declares; a view only a read one', () => {
  const ui = parseUI(
    {
      pages: [
        {
          id: 'p',
          sections: [
            { type: 'card', view: 'wipe' },
            { type: 'card', view: 'nope' },
            { type: 'table', view: 'devices', row_actions: [{ command: 'nope' }, { command: 'wipe', class: 'read' }, 'x'] },
          ],
        },
      ],
    },
    'lamp',
    commands,
  );
  assert.equal(ui.pages[0].sections.length, 1);
  assert.deepEqual(
    ui.pages[0].sections[0].rowActions.map((a) => a.command),
    ['wipe'],
    'the class comes from the manifest: the ui cannot say a command is read',
  );
  assert.ok(ui.problems.some((p) => /wipe is a dangerous command, not a read one/.test(p)));
  assert.ok(ui.problems.some((p) => /nope is neither devices/.test(p)));
  assert.ok(ui.problems.some((p) => /command nope is not one it declares/.test(p)));
});

test('page ids are checked and unique; settings is the form tab, about the README', () => {
  const ui = parseUI({ pages: [{ id: 'a' }, { id: 'a' }, { id: 'Settings!' }, { id: 'settings' }, { id: 'about' }, null] }, 'lamp', commands);
  assert.deepEqual(
    ui.pages.map((p) => p.id),
    ['a'],
  );
  assert.equal(ui.problems.filter((p) => /an id is/.test(p)).length, 5);
});

test('a panel matches only the plugin device for now', () => {
  const ui = parseUI({ device_panels: [{ match: { hostname: 'x' }, sections: [] }, { match: { plugin_device: true, any: 1 } }] }, 'lamp', commands);
  assert.equal(ui.panels.length, 0);
  assert.equal(ui.problems.length, 2);
});

test('an oversize ui draws nothing; so do counts over their limits', () => {
  const huge = parseUI({ pages: [{ id: 'p', title: 'x'.repeat(limits.ui) }] }, 'lamp', commands);
  assert.deepEqual(huge.pages, []);
  assert.match(huge.problems[0], /larger than 64 KiB/);
  const many = parseUI({ pages: Array.from({ length: 40 }, (_, i) => ({ id: `p${String(i)}`, sections: [] })) }, 'lamp', commands);
  assert.equal(many.pages.length, limits.pages);
  const rows = parseTableData({ rows: Array.from({ length: limits.rows + 10 }, (_, i) => ({ id: i })) });
  assert.equal(rows.ok, true);
  assert.equal(rows.value.rows.length, limits.rows);
  assert.equal(rows.value.cut, true);
});

test('a view answer over 1 MiB is refused, not drawn', () => {
  const big = { rows: [{ name: 'x'.repeat(limits.data) }] };
  assert.deepEqual(parseTableData(big), { ok: false, error: 'The plugin answered more than 1 MiB: not shown.' });
  assert.equal(parseCardData({ fields: [{ label: 'x', value: 'y'.repeat(limits.data) }] }).ok, false);
  assert.equal(parseStatsData([{ label: 'x', value: 'y'.repeat(limits.data) }]).ok, false);
  assert.equal(parseTextData('y'.repeat(limits.data + 1)).ok, false);
});

test('a poll is at least 30 s; a bad one does not poll', () => {
  const ui = parseUI({ pages: [{ id: 'p', sections: [{ type: 'stats', view: 'status', poll: '1s' }, { type: 'stats', view: 'status', poll: 'often' }] }] }, 'lamp', commands);
  assert.equal(ui.pages[0].sections[0].poll, minPollMs);
  assert.equal(ui.pages[0].sections[1].poll, undefined);
});

test('hostile strings stay text: no markup, no control characters, no bidi tricks', () => {
  const ui = parseUI({ nav: { label: '<script>alert(1)</script>' }, pages: [{ id: 'p', title: 'a\u202eb\u0000c\nd' }] }, 'lamp', commands);
  assert.equal(ui.nav.label, '<script>alert(1)</script>', 'kept as text: React renders it as text');
  assert.equal(ui.pages[0].title, 'a b c d');
  assert.equal(plain('x'.repeat(200)).length, limits.label);
  assert.equal(show('<img src=x onerror=alert(1)>').text, '<img src=x onerror=alert(1)>');
  assert.equal(show({ a: '<b>' }).text, '{"a":"<b>"}');
});

test('only http(s) URLs become links', () => {
  assert.deepEqual(safeLink('https://10.0.0.5:8006/#v1'), { href: 'https://10.0.0.5:8006/#v1', host: '10.0.0.5:8006' });
  assert.deepEqual(safeLink('HTTP://Example.com/a'), { href: 'http://example.com/a', host: 'example.com' });
  for (const bad of [
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    ' javascript:alert(1)',
    'java\nscript:alert(1)',
    '\u0001https://example.com',
    ' https://example.com',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    '//evil.example/x',
    '/relative',
    'https://user:pass@example.com/',
    'https:\\\\evil',
    'file:///etc/passwd',
    42,
    null,
  ]) {
    assert.equal(safeLink(bad), undefined, String(bad));
  }
});

test('values show in their format', () => {
  assert.equal(show(1536, 'bytes').text, '1.5 KiB');
  assert.equal(show(42.25, 'percent').text, '42%');
  assert.equal(show(3725, 'duration').text, '1h 2m');
  assert.deepEqual(show('running', 'status'), { text: 'running', tone: 'ok' });
  assert.deepEqual(show('failed', 'status'), { text: 'failed', tone: 'error' });
  assert.deepEqual(show('whatever', 'status'), { text: 'whatever', tone: 'unknown' });
  assert.equal(show(null).text, '—');
  assert.equal(show(true).text, 'Yes');
  assert.equal(show('abc', 'bytes').text, 'abc', 'a value not of the format is shown as text');
});

test('rows keep their own fields only; __proto__ is just a field', () => {
  const parsed = parseTableData(JSON.parse('{"rows":[{"name":"a","__proto__":{"polluted":1},"bad key":1}],"total":9}'));
  assert.equal(parsed.ok, true);
  const [row] = parsed.value.rows;
  assert.equal(row.name, 'a');
  assert.equal(Object.getPrototypeOf(row), null);
  assert.equal(row.polluted, undefined);
  assert.equal(Object.hasOwn(row, 'bad key'), false);
  assert.equal(parsed.value.total, 9);
  assert.equal({}.polluted, undefined);
});

test('card, stats and text answers', () => {
  assert.deepEqual(parseCardData({ fields: [{ label: 'Uptime', value: 60, format: 'duration' }, 'x', { value: 1, format: 'evil' }] }), {
    ok: true,
    value: [
      { label: 'Uptime', value: 60, format: 'duration' },
      { label: '—', value: 1, format: 'text' },
    ],
  });
  assert.equal(parseCardData([]).ok, false);
  const stats = parseStatsData({ stats: [{ label: 'On', value: 2, status: 'warn' }] });
  assert.deepEqual(stats, { ok: true, value: [{ label: 'On', value: 2, format: 'text', status: 'warn' }] });
  assert.deepEqual(parseTextData({ text: '<b>hi</b>\nthere' }), { ok: true, value: '<b>hi</b>\nthere' });
});

test('the devices and device views come from what the plugin reports', () => {
  const devices = [
    { id: 'desk', name: 'Desk', kind: 'light', entities: [{ id: 'on', name: 'On', kind: 'switch', state: true }, { id: 'power', name: 'Power', unit: 'W', state: 4.5 }, { id: 'at', name: 'At', kind: 'time', state: '2026-01-02T03:04:05Z' }] },
    { id: 'hall', name: '', entities: [{ id: 'name', name: 'Shadow', state: 'x' }] },
  ];
  const rows = deviceRows(devices);
  assert.equal(rows[0].on, 'On');
  assert.equal(rows[0].power, '4.5 W');
  assert.equal(rows[1].name, 'hall', 'an entity cannot shadow the name');
  assert.deepEqual(deviceFields(devices[0]), [
    { label: 'On', value: 'On', format: 'status' },
    { label: 'Power', value: '4.5 W', format: 'text' },
    { label: 'At', value: '2026-01-02T03:04:05Z', format: 'time' },
  ]);
});

test('a row action fills only exact {{row.field}} templates, keeping their type', () => {
  const row = Object.assign(Object.create(null), { id: 'vm1', vmid: 101, name: 'web' });
  assert.deepEqual({ ...fill({ vmid: '{{row.vmid}}', note: 'id {{row.vmid}}', list: ['{{ row.id }}'], gone: '{{row.nope}}' }, row) }, {
    vmid: 101,
    note: 'id {{row.vmid}}',
    list: ['vm1'],
    gone: undefined,
  });
  assert.equal(fill('{{row.constructor}}', row), undefined, 'an inherited key is not a field');
  assert.deepEqual(actionRequest({ command: 'stop', label: 'Stop', args: { vmid: '{{row.vmid}}' } }, row, 'vm1'), {
    command: 'stop',
    args: { vmid: 101 },
    device: 'vm1',
  });
  assert.deepEqual(actionRequest({ command: 'on', label: 'On', args: {} }, undefined, undefined), { command: 'on', args: undefined, device: undefined });
});

test('routes of plugin pages and plugin devices round trip', () => {
  assert.equal(pluginPageHash('go-wasm-lamp', 'default', 'lamps'), '#/integrations/plugins/go-wasm-lamp/default/lamps');
  assert.deepEqual(pluginPageOfHash('#/integrations/plugins/go-wasm-lamp/default/lamps'), { name: 'go-wasm-lamp', instance: 'default', page: 'lamps' });
  assert.deepEqual(pluginPageOfHash('#/integrations/plugins/x'), { name: 'x', instance: undefined, page: undefined });
  assert.equal(pluginPageOfHash('#/integrations/plugins/'), undefined);
  assert.equal(pluginPageHash('x', undefined, 'p'), '#/integrations/plugins/x/-/p');
  assert.deepEqual(pluginPageOfHash('#/integrations/plugins/x/-/p'), { name: 'x', instance: undefined, page: 'p' });
  assert.equal(pluginPageOfHash('#/integrations/kubernetes/a'), undefined);
  assert.equal(pluginPageOfHash('#/integrations/plugins/%E0%A4%A'), undefined);
  assert.equal(pluginDeviceHash('lamp', 'a/b'), '#/devices/plugin/lamp/a%2Fb');
  assert.deepEqual(pluginDeviceOfHash('#/devices/plugin/lamp/a%2Fb'), { name: 'lamp', device: 'a/b' });
  assert.equal(pluginDeviceOfHash('#/devices/plugin/lamp'), undefined);
});

test('no component sets inner HTML', () => {
  const walk = (dir) =>
    readdirSync(dir).flatMap((f) => {
      const p = join(dir, f);
      return statSync(p).isDirectory() ? walk(p) : /\.(tsx?|jsx?)$/.test(f) ? [p] : [];
    });
  const src = new URL('../src', import.meta.url).pathname;
  for (const f of walk(src)) {
    assert.doesNotMatch(readFileSync(f, 'utf8'), /dangerouslySetInnerHTML|\.innerHTML\s*=|outerHTML\s*=|insertAdjacentHTML/, f);
  }
});

test('the go-wasm-lamp example draws a page, a table with row actions and a device panel from its manifest alone', () => {
  const man = parseYAML(readFileSync(new URL('../../examples/plugins/go-wasm-lamp/hearth-plugin.yaml', import.meta.url), 'utf8'));
  const ui = parseUI(man.ui, man.name, man.commands);
  assert.deepEqual(ui.problems, []);
  const table = ui.pages[0].sections.find((s) => s.type === 'table');
  assert.deepEqual(table.source, { kind: 'inventory', view: 'devices' });
  assert.ok(table.rowActions.length > 0);
  assert.equal(ui.panels.length, 1);
});

test('the Proxmox plugin offers each guest only the actions its state allows, naming the guest it saw', () => {
  const man = parseYAML(readFileSync(new URL('../../plugins/proxmox/hearth-plugin.yaml', import.meta.url), 'utf8'));
  const ui = parseUI(man.ui, man.name, man.commands);
  assert.deepEqual(ui.problems, []);
  const table = ui.pages.find((p) => p.id === 'guests').sections.find((s) => s.type === 'table');
  assert.deepEqual(table.source, { kind: 'command', command: 'guests' });
  const row = (status) => Object.assign(Object.create(null), { id: 'qemu-100', vmid: 100, kind: 'qemu', name: 'web', status });
  const offered = (status) => table.rowActions.filter((a) => actionApplies(a, row(status))).map((a) => a.command);
  assert.deepEqual(offered('running'), ['stop', 'reboot']);
  assert.deepEqual(offered('stopped'), ['start']);
  assert.deepEqual(offered('unknown'), []);
  // The VMID goes as a number, with the kind and name the guest must still have when the action runs.
  const stop = table.rowActions.find((a) => a.command === 'stop');
  assert.deepEqual(actionRequest(stop, row('running'), undefined), {
    command: 'stop',
    args: { vmid: 100, kind: 'qemu', name: 'web' },
    device: undefined,
  });
});

test('a view backed by a read command runs only when policy allows reads outright', () => {
  assert.equal(viewBlocked('allow'), undefined);
  assert.equal(viewBlocked(undefined), undefined, 'not known yet: loading, not refused');
  assert.match(viewBlocked('deny') ?? '', /does not allow/);
  assert.match(viewBlocked('confirm') ?? '', /approval/);
});

test('a command never goes to a guessed instance', () => {
  // Protocol 1: no instance at all.
  assert.deepEqual(commandInstance({ protocol: 1, instances: 'one', page: 'default', onDevice: true }), {});
  // One instance: it is the only one.
  assert.deepEqual(commandInstance({ protocol: 2, instances: 'one', page: 'default', onDevice: true }), { instance: 'default' });
  // Many: a device's own instance wins over the page's pick.
  assert.deepEqual(commandInstance({ protocol: 2, instances: 'many', page: 'a', onDevice: true, deviceInstance: 'b' }), { instance: 'b' });
  // Many, device of unknown instance: refused, even with a connection picked on the page
  // (two connections may each report a VM "100").
  assert.ok(commandInstance({ protocol: 2, instances: 'many', page: 'a', onDevice: true }).blocked);
  assert.equal(commandInstance({ protocol: 2, instances: 'many', page: 'a', onDevice: true }).instance, undefined);
  // Many, not on a device: the connection picked, or nothing.
  assert.deepEqual(commandInstance({ protocol: 2, instances: 'many', page: 'a', onDevice: false }), { instance: 'a' });
  assert.ok(commandInstance({ protocol: 2, instances: 'many', onDevice: false }).blocked);
});

test('a device row carries its instance only from the hub, never from an entity', () => {
  const rows = deviceRows([
    { id: '100', name: 'vm', instance: 'pve-b', entities: [] },
    { id: '100', name: 'vm', entities: [{ id: 'instance', name: 'Fake', state: 'pve-a' }] },
  ]);
  assert.equal(rows[0].instance, 'pve-b');
  assert.equal(rows[1].instance, undefined, 'an entity cannot claim an instance');
});

test('filled args have no prototype and drop prototype keys', () => {
  const args = JSON.parse('{"__proto__": {"polluted": true}, "constructor": 1, "ok": "{{row.id}}"}');
  const row = Object.assign(Object.create(null), { id: 'x' });
  const out = fill(args, row);
  assert.equal(Object.getPrototypeOf(out), null);
  assert.deepEqual(Object.keys(out), ['ok']);
  assert.equal(out.ok, 'x');
  assert.equal({}.polluted, undefined);
});

test('an action shows only where its when holds: Turn on on a lamp that is off', () => {
  const ui = parseUI(
    {
      pages: [
        {
          id: 'p',
          sections: [
            {
              type: 'table',
              view: 'devices',
              row_actions: [
                { command: 'turn_on', label: 'Turn on', when: { field: 'on', is: false } },
                { command: 'turn_off', label: 'Turn off', when: { field: 'on', not: 'off' } },
                { command: 'status', label: 'Status', when: { field: 'on' } },
                { command: 'wipe', label: 'Wipe', when: { field: '__proto__!', is: 1 } },
              ],
            },
          ],
        },
      ],
    },
    'lamp',
    commands,
  );
  const [on, off, status, wipe] = ui.pages[0].sections[0].rowActions;
  assert.deepEqual(on.when, { field: 'on', is: false });
  assert.deepEqual(off.when, { field: 'on', not: 'off' });
  assert.equal(status.when, undefined, 'neither is nor not: ignored, always shown');
  assert.equal(wipe.when, undefined, 'a bad field: ignored');
  assert.equal(ui.problems.filter((p) => p.includes('when')).length, 2);
  // Rows as the devices view makes them: a switch reads On or Off.
  const [lit, dark] = deviceRows([
    { id: 'desk', name: 'Desk', entities: [{ id: 'on', name: 'State', kind: 'switch', state: true }] },
    { id: 'hall', name: 'Hall', entities: [{ id: 'on', name: 'State', kind: 'switch', state: false }] },
  ]);
  assert.equal(actionApplies(on, dark), true);
  assert.equal(actionApplies(on, lit), false);
  assert.equal(actionApplies(off, lit), true);
  assert.equal(actionApplies(off, dark), false);
  // Without a row, or a row without the field, nothing is hidden.
  assert.equal(actionApplies(on, undefined), true);
  assert.equal(actionApplies(on, { id: 'x' }), true);
  // Case aside, and yes/no/true/false are on/off.
  assert.equal(actionApplies({ when: { field: 's', is: 'Running' } }, { s: 'running' }), true);
  assert.equal(actionApplies({ when: { field: 's', is: true } }, { s: 'Yes' }), true);
  assert.equal(actionApplies({ when: { field: 'n', is: 3 } }, { n: 3 }), true);
});

test('the go-wasm-lamp example shows one switch per lamp, the one that applies', () => {
  const man = parseYAML(readFileSync(new URL('../../examples/plugins/go-wasm-lamp/hearth-plugin.yaml', import.meta.url), 'utf8'));
  const ui = parseUI(man.ui, man.name, man.commands);
  const table = ui.pages[0].sections.find((s) => s.type === 'table');
  const [off] = deviceRows([{ id: 'desk', name: 'Desk', entities: [{ id: 'on', name: 'State', kind: 'switch', state: false }] }]);
  assert.deepEqual(
    table.rowActions.filter((a) => actionApplies(a, off)).map((a) => a.label),
    ['Turn on'],
  );
  const card = ui.panels[0].sections[0];
  const [lit] = deviceRows([{ id: 'desk', name: 'Desk', entities: [{ id: 'on', name: 'State', kind: 'switch', state: true }] }]);
  assert.deepEqual(
    card.actions.filter((a) => actionApplies(a, lit)).map((a) => a.label),
    ['Turn off'],
  );
});

test('off is a state of its own, not unknown', () => {
  assert.equal(statusOf('Off'), 'off');
  assert.equal(statusOf('idle'), 'off');
  assert.deepEqual(show('Off', 'status'), { text: 'Off', tone: 'off' });
  assert.equal(statusOf('whatever'), 'unknown');
});

test('a command is called by its ui label, else by its name in words', () => {
  const ui = parseUI(lampUI, 'go-wasm-lamp', commands);
  const labels = commandLabels(ui, commands);
  assert.equal(labels.turn_on, 'Turn on');
  assert.equal(labels.status, 'Status');
  assert.equal(labels.wipe, 'Wipe');
});

test('plugins with a page are listed under Platforms by their ui label, with where to go next', () => {
  const views = [
    { name: 'go-wasm-lamp', ui: lampUI, commands, settings: true, configured: 0 },
    { name: 'bare', commands: [], settings: false, configured: 0 },
    { name: 'form-only', commands: [], settings: true, configured: 1 },
  ];
  assert.deepEqual(pluginNavItems(views), [
    { name: 'form-only', label: 'form-only', icon: undefined, hash: '#/integrations/plugins/form-only' },
    { name: 'go-wasm-lamp', label: 'Lamps', icon: 'bulb', hash: '#/integrations/plugins/go-wasm-lamp' },
  ]);
  assert.deepEqual(pluginLanding(views[0]), { label: 'Lamps', action: 'Set up Lamps', hash: '#/integrations/plugins/go-wasm-lamp', setUp: false });
  assert.equal(pluginLanding({ ...views[0], configured: 1 }).action, 'Open Lamps');
  assert.equal(pluginLanding(views[1]), undefined);
  assert.equal(pluginLanding(undefined), undefined);
  const runtime = [{ name: 'go-wasm-lamp', devices: [{ id: 'desk', name: 'Desk', entities: [] }] }];
  assert.deepEqual(pluginDeviceEntries(views, runtime), [{ name: 'Desk', plugin: 'Lamps', hash: '#/devices/plugin/go-wasm-lamp/desk' }]);
  const names = pluginNames(views, runtime);
  assert.equal(names.label('go-wasm-lamp'), 'Lamps');
  assert.equal(names.label('gone'), undefined);
  assert.equal(names.command('go-wasm-lamp', 'turn_on'), 'Turn on');
  assert.equal(names.device('go-wasm-lamp', 'desk'), 'Desk');
  assert.equal(names.device('go-wasm-lamp', 'nope'), undefined);
});

test('a large number has a short form for a narrow tile; the full value stays the text', () => {
  assert.deepEqual(show(152834, 'number'), { text: (152834).toLocaleString(), compact: '152.8K' });
  assert.deepEqual(show(18342, 'number'), { text: (18342).toLocaleString(), compact: '18.3K' });
  assert.equal(show(9999, 'number').compact, undefined);
  assert.equal(show(-2500000, 'number').compact, '-2.5M');
  // Only numbers: a text value is never shortened.
  assert.equal(show('152834', 'number').compact, undefined);
});
