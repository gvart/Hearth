// "Run a plugin command" as pickers: what each picker lists and the arguments form, and that the
// file keeps the keys it always had. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parse } from 'yaml';
import { readAutomation, setField, stepSpecs } from '../src/automations/model.ts';
import {
  argFields,
  argValue,
  automationMayRun,
  commandLabel,
  deviceGroups,
  devicesOf,
  instanceIds,
  pluginLabel,
  setArg,
} from '../src/automations/plugincommand.ts';
import { deviceOptionLabel } from '../src/devices.ts';

test('a command is named by what it does; a plugin by its title, then its name', () => {
  assert.equal(commandLabel({ name: 'turn_on', description: 'Turn the lamp on' }), 'Turn the lamp on');
  assert.equal(commandLabel({ name: 'turn_on', description: 'Turns it on.' }), 'Turns it on');
  assert.equal(commandLabel({ name: 'turn_on' }), 'Turn on');
  assert.equal(commandLabel({ name: 'set-level', description: 'x'.repeat(80) }), 'Set level');
  assert.equal(pluginLabel('go-wasm-lamp', 'Lamps'), 'Lamps (go-wasm-lamp)');
  assert.equal(pluginLabel('go-wasm-lamp'), 'go-wasm-lamp');
  assert.equal(automationMayRun({}), true);
  assert.equal(automationMayRun({ actors: ['web', 'automation'] }), true);
  assert.equal(automationMayRun({ actors: ['web'] }), false);
});

test('the arguments form comes from the schema the manifest declares', () => {
  const fields = argFields({
    type: 'object',
    required: ['level'],
    properties: {
      transition: { type: 'number', title: 'Transition', description: 'Seconds.' },
      level: { type: 'integer' },
      color: { type: 'string', enum: ['warm', 'cold'] },
      flash: { type: 'boolean' },
    },
  });
  assert.deepEqual(
    fields.map((f) => [f.name, f.label, f.type, f.required]),
    [
      ['level', 'Level', 'integer', true],
      ['color', 'Color', 'string', false],
      ['flash', 'Flash', 'boolean', false],
      ['transition', 'Transition', 'number', false],
    ],
  );
  assert.deepEqual(fields[1].enum, ['warm', 'cold']);
  assert.equal(fields[3].hint, 'Seconds.');
  // None declared, or one the form cannot draw: the arguments are written as lines.
  assert.equal(argFields(undefined), undefined);
  assert.equal(argFields({ type: 'object', properties: {} }), undefined);
  assert.equal(argFields({ type: 'object', properties: { rgb: { type: 'array' } } }), undefined);
  assert.equal(argFields({ type: 'string' }), undefined);
});

test('an argument is set in place, added at the end, and removed when emptied', () => {
  const args = [
    ['level', '3'],
    ['color', 'warm'],
  ];
  assert.deepEqual(setArg(args, 'level', '5'), [
    ['level', '5'],
    ['color', 'warm'],
  ]);
  assert.deepEqual(setArg(args, 'flash', 'true'), [...args, ['flash', 'true']]);
  assert.deepEqual(setArg(args, 'level', ' '), [['color', 'warm']]);
  assert.equal(setArg(args, 'nothing', ''), args);
  assert.equal(argValue(args, 'color'), 'warm');
  assert.equal(argValue(args, 'flash'), '');
});

test('devices are grouped by instance only when there are several', () => {
  const one = deviceGroups([
    { id: 'b', name: 'Hall' },
    { id: 'a', name: 'Desk' },
  ]);
  assert.deepEqual(
    one.map((g) => [g.instance, g.devices.map((d) => d.id)]),
    [['', ['a', 'b']]],
  );
  const many = deviceGroups([
    { id: 'x', name: 'Porch', instance: 'garden' },
    { id: 'y', name: 'Desk', instance: 'house' },
    { id: 'z', name: 'Bed', instance: 'house' },
  ]);
  assert.deepEqual(
    many.map((g) => [g.instance, g.devices.map((d) => d.id)]),
    [
      ['garden', ['x']],
      ['house', ['z', 'y']],
    ],
  );
});

test('an instance is picked for a plugin of several, and narrows its devices', () => {
  const devices = [
    { id: 'x', name: 'Porch', instance: 'garden' },
    { id: 'y', name: 'Desk', instance: 'house' },
  ];
  assert.deepEqual(instanceIds({ instances: [{ id: 'house' }, { id: 'attic' }], devices }), ['attic', 'garden', 'house']);
  assert.deepEqual(instanceIds({ devices: [{ id: 'a', name: 'A' }] }), []);
  assert.deepEqual(instanceIds(undefined), []);
  assert.deepEqual(devicesOf(devices, 'house').map((d) => d.id), ['y']);
  assert.deepEqual(devicesOf(devices, '').map((d) => d.id), ['x', 'y']);
});

test('the pickers write the keys the file always had', () => {
  const source = `id: lamp
triggers:
  - type: manual
actions:
  - type: plugin_command
`;
  const spec = stepSpecs.actions.plugin_command;
  const field = (k) => spec.fields.find((f) => f.key === k);
  const at = { section: 'actions', index: 0 };
  let text = setField(source, at, field('plugin'), 'go-wasm-lamp');
  text = setField(text, at, field('command'), 'turn_on');
  text = setField(text, at, field('device'), 'lamp-desk');
  text = setField(text, at, field('args'), setArg(setArg([], 'level', '3'), 'color', 'warm'));
  assert.deepEqual(parse(text).actions[0], {
    type: 'plugin_command',
    plugin: 'go-wasm-lamp',
    command: 'turn_on',
    device: 'lamp-desk',
    args: { level: 3, color: 'warm' },
  });
  // Read back, the form shows what it wrote.
  const block = readAutomation(text).model.blocks.actions[0];
  assert.deepEqual(block.values.args, [
    ['level', '3'],
    ['color', 'warm'],
  ]);
  // The last argument cleared: the args key goes.
  const cleared = setField(text, at, field('args'), undefined);
  assert.equal('args' in parse(cleared).actions[0], false);
});

test('arguments are JSON values: a number stays a number, text that looks like one is left alone', () => {
  const spec = stepSpecs.actions.plugin_command;
  const args = spec.fields.find((f) => f.key === 'args');
  const at = { section: 'actions', index: 0 };
  const source = `id: lamp
triggers:
  - type: manual
actions:
  - type: plugin_command
    plugin: p
    command: c
    args:
      level: 3   # percent
      on: true
      name: desk
`;
  const values = readAutomation(source).model.blocks.actions[0].values.args;
  assert.deepEqual(values, [
    ['level', '3'],
    ['on', 'true'],
    ['name', 'desk'],
  ]);
  // Another argument changed: the others stay exactly as written.
  const written = setField(source, at, args, setArg(values, 'name', 'hall'));
  assert.equal(written, source.replace('name: desk', 'name: hall'));
  // Text the form would turn into a number is not the form's to show.
  const quoted = source.replace('level: 3', 'level: "3"');
  assert.equal(readAutomation(quoted).model.blocks.actions[0].values.args, undefined);
});

test('a device in a picker reads its name and state; its hostname only tells two apart', () => {
  const pi = { id: 'd1', name: 'pihole-pi', hostname: 'DNP6J4RC7Q', status: 'online' };
  const nas = { id: 'd2', name: 'nas', hostname: 'nas', status: 'offline' };
  assert.equal(deviceOptionLabel(pi, [pi, nas]), 'pihole-pi · online');
  assert.equal(deviceOptionLabel(nas, [pi, nas]), 'nas · offline');
  const twin = { id: 'd3', name: 'pihole-pi', hostname: 'pi5', status: 'unknown' };
  assert.equal(deviceOptionLabel(pi, [pi, twin]), 'pihole-pi (DNP6J4RC7Q) · online');
  assert.equal(deviceOptionLabel(twin, [pi, twin]), 'pihole-pi (pi5)');
});
