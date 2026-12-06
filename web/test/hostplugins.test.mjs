// Add to <plugin>: which plugins a discovered host is offered, and the form's prefill. Run with
// `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { hostActions } from '../src/adopt.ts';
import {
  addHostOfQuery,
  addHostQuery,
  addToPluginHash,
  hostField,
  hostPlugins,
  hostPrefill,
  instanceName,
  instanceOfHost,
  suggests,
} from '../src/hostplugins.ts';
import { pluginPageOfHash, pluginPageQuery } from '../src/pluginui.ts';

const esphome = {
  name: 'esphome',
  label: 'ESPHome',
  instances: 'many',
  permissions: ['inventory:write', 'memory:128MiB', 'net:setting:address'],
  settings_schema: {
    type: 'object',
    required: ['address'],
    properties: {
      address: { type: 'string', format: 'hostport', default_port: 6053, title: 'Address' },
      encryption_key: { type: 'string', secret: true, title: 'API encryption key' },
      password: { type: 'string', secret: true, title: 'API password' },
      control: { type: 'boolean', default: false },
    },
  },
  suggest: { mdns: ['_esphomelib._tcp'] },
  instance_hosts: {},
};

const pihole = {
  name: 'pihole',
  label: 'Pi-hole',
  instances: 'many',
  permissions: ['net:setting:url'],
  settings_schema: {
    type: 'object',
    required: ['url', 'password'],
    properties: { url: { type: 'string', format: 'url' }, password: { type: 'string', secret: true } },
  },
};

const talos = {
  name: 'talos',
  label: 'Talos',
  instances: 'many',
  permissions: ['net:setting:endpoint', 'net:setting:endpoint_2'],
  settings_schema: {
    type: 'object',
    required: ['endpoint'],
    properties: {
      endpoint_2: { type: 'string', format: 'hostport', default_port: 50000 },
      endpoint: { type: 'string', format: 'hostport', default_port: 50000 },
    },
  },
};

// No field takes a host: never offered.
const hello = {
  name: 'hello',
  label: 'Hello',
  instances: 'many',
  permissions: ['memory:16MiB'],
  settings_schema: { type: 'object', properties: { greeting: { type: 'string' } } },
};

const host = (over) => ({ ip: '192.168.1.50', hostname: '', vendor: '', services: [], ...over });

test('the field a host goes into: the granted hostport or url field, required first', () => {
  assert.equal(hostField(esphome), 'address');
  assert.equal(hostField(pihole), 'url');
  assert.equal(hostField(talos), 'endpoint');
  assert.equal(hostField({ ...talos, settings_schema: { ...talos.settings_schema, required: [] } }), 'endpoint');
  assert.equal(hostField(hello), undefined);
  // A grant of a secret or a plain string field takes no host.
  assert.equal(
    hostField({ permissions: ['net:setting:x'], settings_schema: { type: 'object', properties: { x: { type: 'string' } } } }),
    undefined,
  );
});

test('a host the manifest suggests a plugin for: an mDNS service, or a part of the vendor', () => {
  assert.equal(suggests(esphome, host({ services: ['_esphomelib._tcp', '_http._tcp'] })), true);
  assert.equal(suggests(esphome, host({ services: ['_http._tcp'] })), false);
  assert.equal(suggests({ suggest: { vendors: ['ubiquiti'] } }, host({ vendor: 'Ubiquiti Inc' })), true);
  assert.equal(suggests({ suggest: { vendors: ['ubiquiti'] } }, host({ vendor: '' })), false);
  assert.equal(suggests(pihole, host({ services: ['_esphomelib._tcp'] })), false);
});

test('the plugins a host is offered: suggested first, never one without a host field, nor one of one instance', () => {
  const one = { ...pihole, name: 'single', label: 'Single', instances: 'one' };
  const revoked = { ...pihole, name: 'gone', label: 'Gone', revoked: 'withdrawn' };
  const esp = host({ hostname: 'kitchen.local', services: ['_esphomelib._tcp'] });
  const got = hostPlugins(esp, [pihole, hello, talos, esphome, one, revoked]);
  assert.deepEqual(
    got.map((p) => [p.name, p.suggested]),
    [
      ['esphome', true],
      ['pihole', false],
      ['talos', false],
    ],
  );
  // A host nothing suggests a plugin for: offered in the menu only.
  assert.equal(hostPlugins(host(), [esphome]).some((p) => p.suggested), false);
  assert.deepEqual(hostPlugins(host(), [hello]), []);
});

test('a host an instance reaches already opens that instance', () => {
  const added = { ...esphome, instance_hosts: { hall: ['192.168.1.9:6053'], kitchen: ['192.168.1.50:6053'] } };
  const [p] = hostPlugins(host({ services: ['_esphomelib._tcp'] }), [added]);
  assert.equal(p?.instance, 'kitchen');
  assert.equal(instanceOfHost({ a: ['192.168.1.500:80'] }, '192.168.1.50'), undefined);
  assert.equal(instanceOfHost({ v6: ['[fe80::1]:6053'] }, 'FE80::1'), 'v6');
});

test('the row offers Add to <plugin> first when suggested, Install agent and Track in its menu', () => {
  assert.deepEqual(hostActions({ agent_capable: false, state: '' }, true), {
    primary: 'plugin',
    more: ['install', 'track', 'known', 'ignore'],
  });
  assert.deepEqual(hostActions({ agent_capable: true, state: '' }), { primary: 'install', more: ['track', 'known', 'ignore'] });
});

test('the instance name: the hostname as a name takes it, else the IP', () => {
  assert.equal(instanceName(host({ hostname: 'kitchen-sensor.local' })), 'kitchen-sensor');
  assert.equal(instanceName(host({ hostname: 'Living Room ESP' })), 'Living-Room-ESP');
  assert.equal(instanceName(host({ hostname: '' })), '192.168.1.50');
  assert.equal(instanceName(host({ hostname: '???' })), '192.168.1.50');
  assert.equal(instanceName(host({ hostname: 'x'.repeat(80) })).length, 64);
});

test('the prefill: the name and the address in the one field, a bare IP for hostport, never a secret', () => {
  const link = addHostOfQuery(addHostQuery(host({ hostname: 'kitchen.local' })));
  assert.deepEqual(link, { ip: '192.168.1.50', name: 'kitchen' });
  assert.deepEqual(hostPrefill(esphome, link), { instance: 'kitchen', settings: { address: '192.168.1.50' } });
  assert.deepEqual(hostPrefill(pihole, link), { instance: 'kitchen', settings: { url: 'https://192.168.1.50' } });
  assert.deepEqual(hostPrefill(talos, link)?.settings, { endpoint: '192.168.1.50' });
  assert.equal(hostPrefill(hello, link), undefined);
  for (const s of [esphome, pihole]) {
    const keys = Object.keys(hostPrefill(s, link)?.settings ?? {});
    assert.ok(keys.every((k) => !s.settings_schema.properties[k].secret), `${s.name} prefilled a secret`);
  }
});

test('a link carries an address and a name only', () => {
  assert.equal(addHostOfQuery(''), undefined);
  assert.equal(addHostOfQuery('add=evil.example.com'), undefined);
  assert.equal(addHostOfQuery('add=http%3A%2F%2Fx'), undefined);
  assert.deepEqual(addHostOfQuery('add=10.0.0.5&name=..%2Fx'), { ip: '10.0.0.5', name: '10.0.0.5' });
});

test('the Add to <plugin> link opens its Settings, the query apart from the page', () => {
  const hash = addToPluginHash('esphome', host({ hostname: 'kitchen.local' }));
  assert.equal(hash, '#/integrations/plugins/esphome/-/settings?add=192.168.1.50&name=kitchen');
  assert.deepEqual(pluginPageOfHash(hash), { name: 'esphome', instance: undefined, page: 'settings' });
  assert.equal(pluginPageQuery(hash), 'add=192.168.1.50&name=kitchen');
  assert.equal(pluginPageQuery('#/integrations/plugins/esphome'), '');
});
