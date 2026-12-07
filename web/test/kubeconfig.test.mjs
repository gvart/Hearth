// Reading a pasted kubeconfig or talosconfig in the browser. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { configKinds, parseKubeconfig, parseTalosconfig } from '../src/kubeconfig.ts';

const kube = (user, cluster = '') => `apiVersion: v1
kind: Config
current-context: lab
clusters:
- name: lab-cluster
  cluster:
    server: https://10.0.0.2:6443
    certificate-authority-data: Q0FEQVRB
${cluster}
- name: other
  cluster:
    server: https://10.9.9.9:6443
contexts:
- name: lab
  context: {cluster: lab-cluster, user: admin}
- name: other
  context: {cluster: other, user: admin}
users:
- name: admin
  user:
${user}
`;

test('a kubeconfig with client data fills the server, CA, certificate and key', () => {
  const r = parseKubeconfig(kube('    client-certificate-data: Q0VSVA==\n    client-key-data: S0VZ'));
  assert.equal(r.ok, true);
  assert.equal(r.context, 'lab');
  assert.deepEqual(r.contexts, ['lab', 'other']);
  assert.deepEqual(r.fields, {
    server: 'https://10.0.0.2:6443',
    ca: 'Q0FEQVRB',
    tls_server_name: '',
    client_cert: 'Q0VSVA==',
    client_key: 'S0VZ',
    token: '',
  });
});

test('a token user works, and another context can be picked', () => {
  const r = parseKubeconfig(kube('    token: abcd1234'), 'other');
  assert.equal(r.ok, true);
  assert.equal(r.context, 'other');
  assert.equal(r.fields.server, 'https://10.9.9.9:6443');
  assert.equal(r.fields.token, 'abcd1234');
  assert.match(r.notes.join(' '), /no CA/);
});

test('an exec or auth-provider kubeconfig gets a clear message', () => {
  const exec = parseKubeconfig(kube('    exec: {command: aws, args: [eks]}'));
  assert.equal(exec.ok, false);
  assert.match(exec.error, /running a command/);
  const prov = parseKubeconfig(kube('    auth-provider: {name: gcp}'));
  assert.equal(prov.ok, false);
  assert.match(prov.error, /auth provider/);
});

test('file paths and a user with no credential are refused', () => {
  const files = parseKubeconfig(kube('    client-certificate: /home/me/crt\n    client-key: /home/me/key'));
  assert.equal(files.ok, false);
  assert.match(files.error, /files on your computer \(client-certificate, client-key\)/);
  const none = parseKubeconfig(kube('    username: me'));
  assert.equal(none.ok, false);
  assert.match(none.error, /no client certificate and key, and no token/);
});

test('what is not a kubeconfig is refused, and the message never quotes the paste', () => {
  for (const text of ['', 'hello', '{{{ not: yaml: [', 'a: 1']) {
    const r = parseKubeconfig(text);
    assert.equal(r.ok, false);
    assert.doesNotMatch(r.error, /hello|not: yaml/);
  }
  const secret = 'token: SUPERSECRETVALUE\n  : [';
  assert.doesNotMatch(JSON.stringify(parseKubeconfig(secret)), /SUPERSECRETVALUE/);
});

test('insecure-skip-tls-verify is noted, not honoured', () => {
  const r = parseKubeconfig(
    `clusters:\n- name: c\n  cluster: {server: "https://h:6443", insecure-skip-tls-verify: true}\nusers:\n- name: u\n  user: {token: abcd}\n`,
  );
  assert.equal(r.ok, true);
  assert.equal(r.fields.ca, '');
  assert.match(r.notes[0], /always checks/);
});

const talos = `context: lab
contexts:
  lab:
    endpoints: [10.0.0.2, 10.0.0.3, 10.0.0.4]
    nodes: [10.0.0.2, 10.0.0.3]
    ca: Q0E=
    crt: Q1JU
    key: S0VZ
  other:
    endpoints: [10.1.0.2]
    ca: Q0E=
    crt: Q1JU
    key: S0VZ
`;

test('a talosconfig fills the endpoints, nodes, CA, certificate and key', () => {
  const r = parseTalosconfig(talos);
  assert.equal(r.ok, true);
  assert.deepEqual(r.fields, {
    endpoint: '10.0.0.2',
    endpoint_2: '10.0.0.3',
    nodes: '10.0.0.2\n10.0.0.3',
    ca: 'Q0E=',
    crt: 'Q1JU',
    key: 'S0VZ',
  });
  assert.match(r.notes[0], /3 endpoints/);
  assert.equal(parseTalosconfig(talos, 'other').fields.endpoint, '10.1.0.2');
});

test('a talosconfig missing its key, or no talosconfig, is refused', () => {
  assert.equal(parseTalosconfig(talos.replaceAll('    key: S0VZ\n', '')).ok, false);
  assert.equal(parseTalosconfig('foo: bar').ok, false);
});

test('the plugins that take a pasted config', () => {
  assert.deepEqual(Object.keys(configKinds), ['kubernetes', 'talos']);
});
