// A hub plugin instance's settings form, drawn from its schema: the checks next to each field,
// write-only secrets, and the body a save sends. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { applyFields, constraintOf, exampleOf, isLongField, formBody, formFields, instanceBody, initialForm, pinLines, plainHTTPFields, reopenSecret, serverFieldError, validate, visible } from '../src/pluginsettingsform.ts';

const schema = {
  type: 'object',
  required: ['url', 'token'],
  properties: {
    url: { type: 'string', format: 'url', title: 'Server URL' },
    token: { type: 'string', secret: true, title: 'API token' },
    tls: { type: 'string', enum: ['system', 'fingerprint'], default: 'system' },
    fingerprint: { type: 'string', title: 'Certificate SHA-256', visible_if: { tls: 'fingerprint' } },
    port: { type: 'integer' },
    addr: { type: 'string', format: 'hostport' },
    lamps: { type: 'array', items: { type: 'string' } },
    dim: { type: 'boolean', default: true },
  },
};

test('required fields come first, then the rest by name', () => {
  assert.deepEqual(
    formFields(schema).map((f) => f.name),
    ['url', 'token', 'addr', 'dim', 'fingerprint', 'lamps', 'port', 'tls'],
  );
  assert.deepEqual(formFields(undefined), []);
});

test('a new instance starts from the defaults; a secret never holds a value', () => {
  const s = initialForm(schema, undefined, undefined);
  assert.equal(s.values.tls, 'system');
  assert.equal(s.values.dim, true);
  assert.equal(s.values.url, '');
  assert.deepEqual(s.secrets.token, { set: false, mode: 'keep', value: '' });
  assert.equal(Object.hasOwn(s.values, 'token'), false);
  const stored = initialForm(schema, { url: 'https://h', lamps: ['a', 'b'] }, { token: 'set' });
  assert.equal(stored.values.lamps, 'a\nb');
  assert.equal(stored.secrets.token.set, true);
});

test('each field says what is wrong with it', () => {
  const s = initialForm(schema, undefined, undefined);
  s.values.url = 'https://admin:pw@10.0.0.5';
  s.values.port = '8.5';
  s.values.addr = 'nohost';
  assert.deepEqual(validate(schema, s), {
    url: 'A URL may not carry a login: put it in a secret field.',
    token: 'Required.',
    port: 'Enter a whole number.',
    addr: 'Enter a host and port, such as 10.0.0.5:8080.',
  });
  s.values.url = 'javascript:alert(1)';
  assert.match(validate(schema, s).url, /http\(s\) URL/);
});

test('a hostport field with a default port takes a host without one, as the hub grants it', () => {
  const esp = { type: 'object', properties: { address: { type: 'string', format: 'hostport', default_port: 6053 } } };
  const s = initialForm(esp, undefined, undefined);
  for (const ok of ['192.168.1.50', '192.168.1.50:7000', 'fe80::1', '[fe80::1]', '[fe80::1]:6053']) {
    s.values.address = ok;
    assert.deepEqual(validate(esp, s), {}, ok);
  }
  for (const bad of ['192.168.1.50:0', 'a b']) {
    s.values.address = bad;
    assert.equal(validate(esp, s).address, 'Enter a host and port, such as 10.0.0.5:8080.', bad);
  }
  // Without a default port, the port is required.
  s.values.address = '192.168.1.50';
  assert.ok(validate({ ...esp, properties: { address: { type: 'string', format: 'hostport' } } }, s).address);
});

test('a secret already set satisfies required; a short one or a cleared required one does not', () => {
  const s = initialForm(schema, { url: 'https://10.0.0.5:8006' }, { token: 'set' });
  assert.deepEqual(validate(schema, s), {});
  s.secrets.token = { set: true, mode: 'replace', value: 'abc' };
  assert.equal(validate(schema, s).token, 'A secret is at least 4 characters.');
  s.secrets.token = { set: true, mode: 'clear', value: '' };
  assert.match(validate(schema, s).token, /replace it instead/);
});

test('a hidden field is neither checked nor sent', () => {
  const s = initialForm(schema, { url: 'https://h' }, { token: 'set' });
  s.values.fingerprint = 'stale';
  const fp = formFields(schema).find((f) => f.name === 'fingerprint');
  assert.equal(visible(fp, s), false);
  assert.equal(Object.hasOwn(formBody(schema, s).settings, 'fingerprint'), false);
  s.values.tls = 'fingerprint';
  assert.equal(visible(fp, s), true);
  assert.equal(formBody(schema, s).settings.fingerprint, 'stale');
});

test('a save sends typed settings, a secret only when replaced, and clears only what was set', () => {
  const s = initialForm(schema, { url: 'https://h' }, { token: 'set' });
  s.values.port = '8006';
  s.values.lamps = 'Desk\n\n Hall ';
  assert.deepEqual(formBody(schema, s), {
    settings: { url: 'https://h', dim: true, lamps: ['Desk', 'Hall'], port: 8006, tls: 'system' },
    clear_secrets: [],
  });
  s.secrets.token = { set: true, mode: 'replace', value: 'n3w-token' };
  assert.equal(formBody(schema, s).settings.token, 'n3w-token');
  s.secrets.token = { set: true, mode: 'clear', value: '' };
  assert.deepEqual(formBody(schema, s).clear_secrets, ['token']);
  s.secrets.token = { set: false, mode: 'clear', value: '' };
  assert.deepEqual(formBody(schema, s).clear_secrets, [], 'nothing to clear');
});

test("the hub's refusal lands next to its field", () => {
  assert.deepEqual(serverFieldError('plugin lamp instance a: invalid plugin instance: url: want an http(s) URL', schema), {
    field: 'url',
    message: 'Want an http(s) URL.',
  });
  assert.deepEqual(serverFieldError('plugin lamp instance a: invalid plugin instance: token is required', schema), { field: 'token', message: 'Required.' });
  assert.deepEqual(serverFieldError('plugin lamp instance a: invalid plugin instance: the plugin runs one instance, and has it', schema), {
    message: 'the plugin runs one instance, and has it',
  });
  assert.deepEqual(serverFieldError('denied by policy', schema), { message: 'denied by policy' });
});

test('a stored secret the save would not keep is named by its title, to be typed again', () => {
  const pre = 'plugin ntfy instance a: invalid plugin instance: ';
  assert.deepEqual(serverFieldError(`${pre}token is required: the instance reaches another host, so enter it again`, schema), {
    field: 'token',
    message: 'Enter API token again: the server changed.',
    reenter: true,
  });
  assert.deepEqual(serverFieldError(`${pre}token is required: the certificate pin of 10.0.0.5:8006 changed, so enter it again`, schema), {
    field: 'token',
    message: 'Enter API token again: the certificate pin of 10.0.0.5:8006 changed.',
    reenter: true,
  });
  assert.deepEqual(serverFieldError(`${pre}token is required: tls, fingerprint changed, so enter it again`, schema), {
    field: 'token',
    message: 'Enter API token again: tls, Certificate SHA-256 changed.',
    reenter: true,
  });
  // Another reason after "is required" keeps it, never a sentence starting with ":".
  assert.deepEqual(serverFieldError(`${pre}url is required: something else`, schema), { field: 'url', message: 'Required: something else.' });
});

test('reopenSecret drops the stored mark and opens the box, and leaves a field that is no secret', () => {
  const state = initialForm(schema, { url: 'https://a' }, { token: 'set' });
  assert.equal(state.secrets.token.set, true);
  const open = reopenSecret(state, 'token');
  assert.deepEqual(open.secrets.token, { set: false, mode: 'replace', value: '' });
  assert.equal(open.values.url, 'https://a');
  // Required again with nothing typed: the form says so before the hub does.
  assert.equal(validate(schema, open).token, 'Required.');
  assert.equal(reopenSecret(state, 'url'), state);
});

test('a URL setting of plain http:// is named for the review: its secrets cross unencrypted', () => {
  const tg = {
    type: 'object',
    properties: {
      api_url: { type: 'string', format: 'url', title: 'Bot API URL' },
      url: { type: 'string', format: 'url', title: 'Server URL' },
      name: { type: 'string', title: 'Name' },
    },
  };
  assert.deepEqual(plainHTTPFields({ api_url: 'HTTP://botapi.lan:8081', url: 'https://ntfy.sh', name: 'http://x' }, tg), ['Bot API URL']);
  assert.deepEqual(plainHTTPFields({ url: 'https://ntfy.sh' }, tg), []);
  assert.deepEqual(plainHTTPFields({ other: 'http://x' }, undefined), []);
});

test('pinLines says which certificate a save trusts, and when that changes', () => {
  const fp = Array(32).fill('AB').join(':');
  assert.deepEqual(pinLines({}), []);
  assert.deepEqual(pinLines({ pins: { '192.168.1.1:443': fp }, pins_changed: [] }), [
    `Trusts the certificate of 192.168.1.1:443 with the SHA-256 ${fp}, instead of a CA`,
  ]);
  assert.deepEqual(pinLines({ pins: { '192.168.1.1:443': fp }, pins_changed: ['192.168.1.1:443'] }), [
    `Trusts the certificate of 192.168.1.1:443 with the SHA-256 ${fp}, instead of a CA`,
    'Certificate pin changed for 192.168.1.1:443',
  ]);
  assert.deepEqual(pinLines({ pins: {}, pins_changed: ['192.168.1.1:443'] }), [
    "Certificate pin removed for 192.168.1.1:443: it is checked against the system's CAs again",
  ]);
});

test('an edit names its instance, so its review plans that instance', () => {
  const s = initialForm(schema, { url: 'https://10.0.0.6:8006' }, { token: 'set' });
  const b = instanceBody('homelab', schema, s);
  assert.equal(b.instance, 'homelab');
  assert.deepEqual({ settings: b.settings, clear_secrets: b.clear_secrets }, formBody(schema, s));
});

test('a pasted config fills plain fields and secrets, and leaves the rest', () => {
  const sch = { type: 'object', required: ['server'], properties: { server: { type: 'string', format: 'url' }, ca: { type: 'string', max_length: 16384 }, token: { type: 'string', secret: true, max_length: 16384 } } };
  const state = applyFields(sch, initialForm(sch, { ca: 'keep-me' }, {}), { server: 'https://h:6443', token: 'abcd1234', ca: '', nope: 'x' });
  assert.equal(state.values.server, 'https://h:6443');
  assert.equal(state.values.ca, 'keep-me');
  assert.deepEqual(state.secrets.token, { set: false, mode: 'replace', value: 'abcd1234' });
  assert.deepEqual(formBody(sch, state).settings, { server: 'https://h:6443', ca: 'keep-me', token: 'abcd1234' });
  assert.equal(isLongField(sch.properties.ca), true);
  assert.equal(isLongField(sch.properties.server), false);
});

test('the placeholder example comes from the hint, and the rule is stated up front', () => {
  assert.equal(exampleOf('The server, such as https://10.0.0.2:6443.'), 'https://10.0.0.2:6443');
  assert.equal(exampleOf('No example here'), undefined);
  const f = (field) => ({ name: 'x', label: 'X', field, required: false });
  assert.match(constraintOf(f({ type: 'string', format: 'hostport', default_port: 50000 })), /50000/);
  assert.match(constraintOf(f({ type: 'string', format: 'url' })), /https/);
  assert.equal(constraintOf(f({ type: 'string' })), undefined);
});
