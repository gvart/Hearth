// A plugin's errors as sentences (components/pluginErrors.ts). Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { errorSummary, pluginProblem } from '../src/components/pluginErrors.ts';

test('pluginProblem turns the common failures into a sentence and keeps the raw text', () => {
  const cases = [
    [
      'plugin command failed: cannot reach 127.0.0.1:9: sdk: http: http POST http://127.0.0.1:9/phone: dial tcp 127.0.0.1:9: connect: connection refused',
      'ntfy',
      'Cannot reach 127.0.0.1:9: nothing answers there.',
    ],
    ["plugin command failed: set a credential: the token, or client_cert and client_key, of the kubeconfig's user", 'Kubernetes', 'Kubernetes has no credential set.'],
    ['plugin command failed: Get "https://10.0.0.2:6443/api": dial tcp 10.0.0.2:6443: i/o timeout', 'Kubernetes', '10.0.0.2:6443 did not answer in time.'],
    ['plugin kubernetes command status: no reply within 30s', 'Kubernetes', 'The server did not answer in time.'],
    ['plugin command failed: Get "https://pve.lan:8006": tls: failed to verify certificate: x509: certificate signed by unknown authority', 'Proxmox VE', 'Proxmox VE does not trust the certificate of pve.lan:8006.'],
    ['plugin command failed: api: 401 Unauthorized', 'Pi-hole', 'Pi-hole was refused: the credential is wrong or expired.'],
    ['plugin command failed: dial tcp: lookup nas.lan: no such host', 'NAS', 'The name nas.lan does not resolve.'],
    ['plugin command failed: the plugin said: odd thing: more', 'X', 'The plugin said.'],
  ];
  for (const [raw, label, title] of cases) {
    const p = pluginProblem(raw, label);
    assert.equal(p.title, title, raw);
    assert.equal(p.details, raw);
  }
  assert.ok(pluginProblem('dial tcp 1.2.3.4:80: connect: connection refused').hint);
});

test('errorSummary names a host it could not reach, and leaves other errors as they are', () => {
  assert.equal(
    errorSummary(
      'pi-hole summary: cannot reach 127.0.0.1:27997: sdk: http: http GET 127.0.0.1:27997: dial tcp 127.0.0.1:27997: connect: connection refused',
    ),
    'Cannot reach 127.0.0.1:27997: nothing answers there.',
  );
  assert.equal(errorSummary('Get "https://10.0.0.2:6443/api": dial tcp 10.0.0.2:6443: i/o timeout'), '10.0.0.2:6443 did not answer in time.');
  assert.equal(errorSummary('Get "https://nas.lan/x": 401 Unauthorized', 'NAS'), 'NAS was refused: the credential is wrong or expired.');
  // No host: an agent's timeout is not a server's, and the words stand.
  assert.equal(errorSummary('exec on device nas-box: context deadline exceeded'), 'exec on device nas-box: context deadline exceeded');
  assert.equal(errorSummary('exit status 1'), 'exit status 1');
  const docker = 'cannot reach the Docker engine at /var/run/docker.sock: dial unix /var/run/docker.sock: connect: connection refused';
  assert.equal(errorSummary(docker), docker);
});
