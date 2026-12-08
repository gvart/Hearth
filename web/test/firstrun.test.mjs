// The sign-in page's first-run command. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { setPasswordCommand } from '../src/firstrun.ts';

test('the first-run command names the data dir the hub runs with', () => {
  for (const [dir, want] of [
    [undefined, 'hearth admin set-password'],
    ['', 'hearth admin set-password'],
    ['/var/lib/hearth/hub', 'hearth admin set-password --data-dir /var/lib/hearth/hub'],
    ['C:\\ProgramData\\Hearth\\hub', 'hearth admin set-password --data-dir C:\\ProgramData\\Hearth\\hub'],
    ['/srv/my hub', "hearth admin set-password --data-dir '/srv/my hub'"],
    ["/srv/it's", "hearth admin set-password --data-dir '/srv/it'\\''s'"],
    ['/tmp/$(rm -rf ~)', "hearth admin set-password --data-dir '/tmp/$(rm -rf ~)'"],
  ]) {
    assert.equal(setPasswordCommand(dir), want, String(dir));
  }
});
