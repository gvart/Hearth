// The create flows: the wizard keeps its open step by title, the Connect wizard's grouped settings
// and the credential they need, and the channel picker's wait for a returned channel. Run with
// `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { channelReturnStep, credentialProblem, fieldGroups, firstInvalid, groupOf, stepIndex } from '../src/createflow.ts';

test('the open step is found by its title, whatever drops out before it', () => {
  const before = ['Choose a platform', 'Review access', 'Set up Kubernetes', 'Review and connect'];
  const after = ['Choose a platform', 'Set up Kubernetes', 'Review and connect'];
  // On the review (index 3) when the install is done and Review access drops out.
  assert.equal(stepIndex(after, 'Review and connect', 3), 2);
  assert.equal(stepIndex(before, 'Review and connect', 3), 3);
  assert.equal(stepIndex(after, 'Set up Kubernetes', 2), 1);
});

test('a step that is gone leaves the user at the nearest one, never the first', () => {
  const titles = ['Choose a platform', 'Set up Kubernetes', 'Review and connect'];
  assert.equal(stepIndex(titles, 'Review access', 1), 1);
  assert.equal(stepIndex(titles, 'Gone', 7), 2);
  assert.equal(stepIndex(titles, 'Gone', -1), 0);
  assert.equal(stepIndex([], 'Gone', 3), 0);
});

test('the review submits only when no step still needs something', () => {
  const table = [
    { name: 'all complete', reasons: [undefined, undefined, undefined], want: -1 },
    { name: 'settings emptied after the review was reached', reasons: [undefined, 'Authentication: set a token.', undefined], want: 1 },
    { name: 'the first of two', reasons: ['Pick at least one role.', 'Give the panel a name.', undefined], want: 0 },
    { name: 'an empty reason is no reason', reasons: ['', undefined], want: -1 },
    { name: 'no steps', reasons: [], want: -1 },
  ];
  for (const c of table) {
    assert.equal(firstInvalid(c.reasons), c.want, c.name);
  }
});

const kube = fieldGroups.kubernetes;
const labels = { token: 'Token', client_cert: 'Client certificate', client_key: 'Client key' };
const label = (n) => labels[n] ?? n;
const has = (...names) => (n) => names.includes(n);

test('Kubernetes groups: server and CA, the credentials, then the TLS server name', () => {
  assert.equal(groupOf(kube, 'server'), 'connection');
  assert.equal(groupOf(kube, 'ca'), 'connection');
  assert.equal(groupOf(kube, 'token'), 'authentication');
  assert.equal(groupOf(kube, 'client_key'), 'authentication');
  assert.equal(groupOf(kube, 'tls_server_name'), 'additional');
  assert.equal(groupOf(kube, 'something_new'), 'connection');
});

test('Kubernetes needs a token, or a client certificate and its key', () => {
  const table = [
    { name: 'nothing', filled: has(), want: 'Authentication: set a token, or a client certificate and client key.' },
    { name: 'server only', filled: has('server', 'ca'), want: 'Authentication: set a token, or a client certificate and client key.' },
    { name: 'a token', filled: has('token'), want: undefined },
    { name: 'certificate and key', filled: has('client_cert', 'client_key'), want: undefined },
    { name: 'a certificate without its key', filled: has('client_cert'), want: 'Authentication: add the client key too.' },
    { name: 'a key without its certificate', filled: has('client_key'), want: 'Authentication: add the client certificate too.' },
    { name: 'a token and half a pair', filled: has('token', 'client_key'), want: undefined },
  ];
  for (const c of table) {
    assert.equal(credentialProblem(kube, c.filled, label), c.want, c.name);
  }
});

test('a plugin with no credential sets needs none', () => {
  assert.equal(credentialProblem({ connection: ['url'], authentication: [], additional: [] }, has(), label), undefined);
});

test('a returned channel is picked once listed, waited for while fetching, fetched again a few times', () => {
  const table = [
    { name: 'listed', args: ['phone', ['mail', 'phone'], false, 0], want: 'pick' },
    { name: 'fetching', args: ['phone', [], true, 0], want: 'wait' },
    { name: 'listed but fetching', args: ['phone', ['phone'], true, 0], want: 'wait' },
    { name: 'not yet listed', args: ['phone', [], false, 0], want: 'refetch' },
    { name: 'still not listed', args: ['phone', ['mail'], false, 4], want: 'refetch' },
    { name: 'never listed', args: ['phone', ['mail'], false, 5], want: 'drop' },
    { name: 'listed on the last try', args: ['phone', ['phone'], false, 5], want: 'pick' },
  ];
  for (const c of table) {
    assert.equal(channelReturnStep(...c.args), c.want, c.name);
  }
});
