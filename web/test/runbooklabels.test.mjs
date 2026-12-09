// A runbook step's name and plain-words detail, the same in the workbench and on the run page, and a
// failed step's error led by a plain sentence. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  explainError,
  plainDuration,
  plainService,
  stepDetail,
  stepTitle,
  stepTitles,
} from '../src/runbooklabels.ts';
import { guide } from '../src/runbookdoc.ts';

test('Go durations read as people say them', () => {
  assert.equal(plainDuration('1m0s'), '1 min');
  assert.equal(plainDuration('30s'), '30 sec');
  assert.equal(plainDuration('1h30m0s'), '1 hour 30 min');
  assert.equal(plainDuration('2h0m0s'), '2 hours');
  assert.equal(plainDuration('1m30s'), '1 min 30 sec');
  assert.equal(plainDuration('500ms'), '500 ms');
  assert.equal(plainDuration('0s'), '0 sec');
  assert.equal(plainDuration('${{ vars.t }}'), '${{ vars.t }}');
});

test('a service reads as its name and its manager', () => {
  assert.equal(plainService('systemd:pihole-FTL.service'), 'pihole-FTL (systemd)');
  assert.equal(plainService('systemd-user:sync.service'), 'sync (systemd, user)');
  assert.equal(plainService('docker:nginx'), 'nginx (Docker)');
  assert.equal(plainService('nginx'), 'nginx');
});

test('the run page names a step as the workbench does', () => {
  for (const key of Object.keys(stepTitles)) {
    assert.equal(guide[key].title, stepTitles[key], key);
  }
  assert.equal(stepTitle({ type: 'action', kind: 'restart', what: 'restart systemd:x.service' }), 'Restart a service');
  assert.equal(stepTitle({ type: 'check', kind: 'tcp', what: 'check TCP connect to a:1' }), 'Check: a port is open');
  assert.equal(
    stepTitle({ type: 'prompt', kind: 'confirm', what: 'Go?', prompt: { kind: 'confirm', message: 'Restart it?' } }),
    'Ask: Restart it?',
  );
  assert.equal(stepTitle({ type: 'wait', what: 'wait 30s' }), 'Wait');
  assert.equal(stepTitle({ type: 'action', kind: 'exec', what: 'run ["/bin/sh" "-c" "x" "sh"]' }), 'Run a script');
  assert.equal(stepTitle({ type: 'action', kind: 'exec', what: 'run ["/usr/bin/df"]' }), 'Run a command');
  // A card cuts a long question; the run page asks for all of it.
  const long = { type: 'prompt', what: 'q', prompt: { kind: 'confirm', message: 'x'.repeat(60) } };
  assert.equal(stepTitle(long).length, 'Ask: '.length + 48);
  assert.equal(stepTitle(long, Infinity), `Ask: ${'x'.repeat(60)}`);
  // A hub that names no kind (a run from before), and a kind the workbench has no name for.
  assert.equal(stepTitle({ type: 'check', what: 'check TCP connect to a:1' }), 'Check');
  assert.equal(stepTitle({ type: 'action', kind: 'kube_restart', what: 'x' }), 'Kube restart');
  assert.equal(stepTitle({ type: 'action', what: 'x' }), 'An action');
});

test('a step says what it does in plain words, with no Go in it', () => {
  const cases = [
    [{ type: 'action', kind: 'restart', what: 'restart systemd:pihole-FTL.service' }, 'restarts pihole-FTL (systemd)'],
    [{ type: 'action', what: 'restart docker:web' }, 'restarts web (Docker)'],
    // Go writes a []string with %q as ["a" "b"].
    [{ type: 'action', kind: 'exec', what: 'run ["/usr/bin/apt-get" "update" "-y"]' }, 'runs apt-get update -y'],
    [{ type: 'action', kind: 'exec', what: 'run ["/usr/bin/df"]' }, 'runs df'],
    [{ type: 'action', kind: 'exec', what: 'run ["/bin/sh" "-c" "echo \\"hi\\"" "sh"]' }, 'runs a script'],
    [{ type: 'action', kind: 'notify', what: 'notify phone: "done"' }, 'notifies phone'],
    [{ type: 'action', kind: 'webhook', what: 'send POST hooks.example/…' }, 'calls hooks.example/…'],
    [{ type: 'action', kind: 'log', what: 'log "x"' }, 'writes a log line'],
    [{ type: 'check', kind: 'tcp', what: 'check TCP connect to 127.0.0.1:18090, for up to 1m0s' }, 'port open at 127.0.0.1:18090, up to 1 min'],
    [
      { type: 'check', kind: 'tcp', what: 'check TCP connect to nas:22 from device pi, for up to 2m0s' },
      'port open at nas:22, from pi, up to 2 min',
    ],
    [{ type: 'check', kind: 'http', what: 'check HTTP GET http://nas/ (expecting 2xx or 3xx)' }, 'HTTP answers at http://nas/'],
    [{ type: 'check', kind: 'dns', what: 'check DNS lookup of nas.lan A at the system resolver' }, 'DNS resolves nas.lan'],
    [{ type: 'check', kind: 'kube_node', what: 'check Kubernetes node n1 in cluster c is Ready, for up to 5m0s' }, 'Kubernetes node n1 in cluster c is Ready, up to 5 min'],
    [{ type: 'wait', what: 'wait 1m30s' }, 'waits 1 min 30 sec'],
    [{ type: 'prompt', what: 'Go?', prompt: { kind: 'confirm', message: 'Go?' } }, 'asks yes or no'],
    [{ type: 'prompt', what: 'Which?', prompt: { kind: 'input', message: 'Which?' } }, 'asks for text'],
  ];
  for (const [step, want] of cases) {
    assert.equal(stepDetail(step), want, step.what);
  }
});

test('a known error leads with a plain sentence; the hub words stay as the detail', () => {
  const systemctl =
    'restart systemd:pihole-FTL.service on device pihole-pi: exec: "systemctl": executable file not found in $PATH';
  assert.deepEqual(explainError(systemctl), {
    lead: "pihole-pi has no systemd, so it can't restart services this way.",
    detail: systemctl,
  });
  assert.equal(
    explainError('restart docker:web on device nas: exec: "docker": executable file not found in $PATH').lead,
    "nas has no Docker, so it can't restart containers.",
  );
  assert.equal(explainError('exec: "/opt/x.sh": executable file not found in $PATH').lead, 'The device has no program x.sh.');
  assert.match(
    explainError("device pi: beyond the device's capability ceiling: denied by policy").lead,
    /^pi's agent does not allow this/,
  );
  assert.equal(explainError('automation.exec: denied by policy').lead, 'Policy refused this step, so it was not run.');
  assert.equal(
    explainError('declined by web/127.0.0.1', (a) => (a.startsWith('web/') ? 'admin' : a)).lead,
    'admin answered No, so the run stopped here.',
  );
  assert.equal(
    explainError('dial tcp 127.0.0.1:18090: connect: connection refused').lead,
    'Nothing answered: the connection was refused.',
  );
  // One we do not know is shown as it is, with no sentence made up for it.
  assert.deepEqual(explainError('something odd'), { detail: 'something odd' });
});
