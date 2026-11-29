// The device page: what it shows first, what stays behind "Show all", and how an agent's
// container errors read. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { dockerProblem, mainDisks, mainInterfaces } from '../src/devicepage.ts';

const disk = (mountpoint, fstype = 'ext4') => ({ device: '/dev/x', mountpoint, fstype, total_bytes: 1 });

test('the disks shown first leave out system volumes and virtual file systems', () => {
  const disks = [
    disk('/', 'apfs'),
    disk('/dev', 'devfs'),
    disk('/System/Volumes/VM', 'apfs'),
    disk('/System/Volumes/Data', 'apfs'),
    disk('/mnt/media'),
    disk('/run/user/1000', 'tmpfs'),
    disk('/boot/firmware', 'vfat'),
    disk('/snap/core/1', 'squashfs'),
  ];
  const { shown, hidden } = mainDisks(disks);
  assert.deepEqual(
    shown.map((d) => d.mountpoint),
    ['/', '/mnt/media'],
  );
  assert.equal(hidden, 6);
  // The root is shown whatever its file system.
  assert.equal(mainDisks([disk('/', 'overlay')]).shown.length, 1);
});

test('the interfaces shown first are the ones with a reachable address', () => {
  const ifaces = [
    { name: 'lo0', mac: '', ips: ['127.0.0.1/8', '::1/128'] },
    { name: 'en0', mac: 'aa', ips: ['fe80::1/64', '192.168.2.124/24'] },
    { name: 'anpi0', mac: 'bb', ips: [] },
    { name: 'utun0', mac: '', ips: ['fe80::2/64'] },
    { name: 'eth0', mac: 'cc', ips: ['2001:db8::5/64'] },
  ];
  const { shown, hidden } = mainInterfaces(ifaces);
  assert.deepEqual(
    shown.map((i) => i.name),
    ['en0', 'eth0'],
  );
  assert.equal(hidden, 3);
  assert.deepEqual(shown[0].ips, ['192.168.2.124/24']);
});

test('container errors read as one line with a fix, the agent text kept as details', () => {
  const cases = [
    [
      "no Docker or Podman socket: tried /var/run/docker.sock, /run/podman/podman.sock; set --docker-socket to the engine's socket",
      'No Docker or Podman found on this device.',
      true,
    ],
    [
      'Get "http://docker/containers/json": dial unix /var/run/docker.sock: connect: permission denied',
      'The agent is not allowed to talk to Docker.',
      true,
    ],
    ['dial unix /var/run/docker.sock: connect: connection refused', 'Docker is not running on this device.', true],
    ['context deadline exceeded', 'The device did not answer in time.', true],
    ['something odd', 'Could not read the containers.', false],
  ];
  for (const [message, title, hinted] of cases) {
    const p = dockerProblem(message);
    assert.equal(p.title, title, message);
    assert.equal(p.details, message);
    assert.equal(p.hint !== undefined, hinted, message);
  }
});
