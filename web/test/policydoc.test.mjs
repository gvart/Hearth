// policy.yaml as a form: rules read from the file, decisions as the hub makes
// them, and edits that keep the rest of the file. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseDocument } from 'yaml';
import {
  decide,
  readPolicy,
  replaceRule,
  ruleProblem,
  setApprovalTimeout,
  setGrant,
  setNotify,
  setRule,
  webSummary,
} from '../src/policydoc.ts';

// The example of docs/guardrails.md, comments and all.
const file = `# The lab's policy.
classes:                 # for every operator client
  read: allow
  safe: allow
  dangerous: confirm     # allow | confirm | deny
actors:                  # overrides per actor kind
  automation:
    dangerous: deny
  web:
    safe: confirm
dangerous_automations:   # automations allowed dangerous actions without approval
  - disk-report
approval_timeout: 10m    # how long a held action waits
approval_notify:         # send held actions to your phone
  channel: phone
`;

const js = (s) => parseDocument(s).toJS();

test('reads rules and settings', () => {
  const r = readPolicy(file);
  assert.equal(r.ok, true);
  assert.deepEqual(r.model.rules, [
    { who: 'everyone', cls: 'read', mode: 'allow' },
    { who: 'everyone', cls: 'safe', mode: 'allow' },
    { who: 'everyone', cls: 'dangerous', mode: 'confirm' },
    { who: 'automation', cls: 'dangerous', mode: 'deny' },
    { who: 'web', cls: 'safe', mode: 'confirm' },
  ]);
  assert.deepEqual(r.model.grants, ['disk-report']);
  assert.equal(r.model.approvalTimeout, '10m');
  assert.equal(r.model.notifyChannel, 'phone');
});

test('an empty file is the defaults', () => {
  for (const s of ['', '# nothing\n', '---\n']) {
    const r = readPolicy(s);
    assert.equal(r.ok, true, s);
    assert.deepEqual(r.model.rules, []);
  }
});

test('what the form cannot show opens as YAML', () => {
  for (const [s, why] of [
    ['classes: [read', /parse/],
    ['- read\n', /not a map/],
    ['other: 1\n', /“other”/],
    ['classes:\n  write: allow\n', /“write”/],
    ['classes:\n  read: maybe\n', /“maybe”/],
    ['actors:\n  robot:\n    read: allow\n', /“robot”/],
    ['x: &a 1\nclasses: *a\n', /anchors/],
    ['classes: !!map\n  read: allow\napproval_timeout: !dur 10m\n', /tags/],
    ['classes:\n  read: allow\nclasses:\n  safe: allow\n', /parse/],
    ['dangerous_automations: disk\n', /list/],
  ]) {
    const r = readPolicy(s);
    assert.equal(r.ok, false, s);
    assert.match(r.reason, why, s);
  }
});

test('decides as the hub does: grant, actor, everyone, defaults', () => {
  const m = readPolicy(file).model;
  assert.deepEqual(decide(m, 'automation', 'dangerous', 'disk-report'), { mode: 'allow', by: 'grant' });
  assert.deepEqual(decide(m, 'automation', 'dangerous', 'other'), { mode: 'deny', by: 'rule' });
  assert.deepEqual(decide(m, 'web', 'safe'), { mode: 'confirm', by: 'rule' });
  assert.deepEqual(decide(m, 'mcp', 'dangerous'), { mode: 'confirm', by: 'everyone' });
  const empty = readPolicy('').model;
  assert.deepEqual(decide(empty, 'automation', 'dangerous'), { mode: 'deny', by: 'default' });
  assert.deepEqual(decide(empty, 'mcp', 'dangerous'), { mode: 'confirm', by: 'default' });
  assert.deepEqual(decide(empty, 'guest', 'dangerous'), { mode: 'deny', by: 'default' });
  assert.deepEqual(decide(empty, 'web', 'dangerous'), { mode: 'allow', by: 'allow-default' });
});

test('says in plain words what the rules let the web UI do', () => {
  const model = (src) => {
    const r = readPolicy(src);
    assert.ok(r.ok);
    return r.model;
  };
  assert.equal(webSummary(model('')), 'Signed in to this UI, you may view, make safe changes and make risky changes at once.');
  assert.equal(webSummary(model(file)), 'Signed in to this UI, you may view at once. Safe changes and risky changes wait for approval.');
  assert.equal(
    webSummary(model('classes:\n  read: confirm\n  safe: deny\n  dangerous: confirm\n')),
    'Views and risky changes in this UI wait for approval. Safe changes are refused.',
  );
});

test('refuses what the hub refuses, in plain words', () => {
  const m = readPolicy('').model;
  assert.match(ruleProblem(m, { who: 'guest', cls: 'dangerous', mode: 'allow' }), /share link/);
  assert.equal(ruleProblem(m, { who: 'guest', cls: 'dangerous', mode: 'deny' }), '');
  assert.match(ruleProblem(m, { who: 'everyone', cls: 'dangerous', mode: 'deny' }), /Web UI/);
  assert.match(ruleProblem(m, { who: 'admin', cls: 'dangerous', mode: 'deny' }), /CLI/);
  assert.equal(ruleProblem(m, { who: 'mcp', cls: 'dangerous', mode: 'deny' }), '');
  // An override for the web UI rescues an everyone-deny.
  const rescued = readPolicy('actors:\n  web:\n    dangerous: confirm\n  admin:\n    dangerous: allow\n').model;
  assert.equal(ruleProblem(rescued, { who: 'everyone', cls: 'dangerous', mode: 'deny' }), '');
});

test('changing a mode replaces only its word', () => {
  const out = setRule(file, 'everyone', 'dangerous', 'deny');
  assert.equal(out, file.replace('dangerous: confirm ', 'dangerous: deny '));
});

test('a new rule is a new line under its map, comments kept', () => {
  const out = setRule(file, 'web', 'dangerous', 'confirm');
  assert.equal(out, file.replace('    safe: confirm\n', '    safe: confirm\n    dangerous: confirm\n'));
  const mcp = setRule(file, 'mcp', 'read', 'deny');
  assert.equal(mcp, file.replace('    safe: confirm\n', '    safe: confirm\n  mcp:\n    read: deny\n'));
  const fresh = setRule('# mine\n', 'guest', 'safe', 'confirm');
  assert.equal(fresh, '# mine\nactors:\n  guest:\n    safe: confirm\n');
  assert.equal(setRule('', 'everyone', 'read', 'allow'), 'classes:\n  read: allow\n');
});

test('removing a rule removes its line, and a parent left empty', () => {
  const out = setRule(file, 'everyone', 'safe', null);
  assert.equal(out, file.replace('  safe: allow\n', ''));
  const web = setRule(file, 'web', 'safe', null);
  assert.equal(web, file.replace('  web:\n    safe: confirm\n', ''));
  const only = 'actors:\n  web:\n    safe: confirm   # hold\nclasses:\n  read: allow\n';
  assert.equal(setRule(only, 'web', 'safe', null), 'classes:\n  read: allow\n');
  assert.equal(setRule('# kept\nclasses:\n  read: allow\n', 'everyone', 'read', null), '# kept\n');
  assert.equal(setRule(file, 'mcp', 'read', null), file);
});

test('edits in a flow map fall back to the whole document, the same content', () => {
  const flow = 'actors: {web: {safe: confirm}}   # inline\n';
  const out = setRule(flow, 'web', 'dangerous', 'confirm');
  assert.deepEqual(js(out), { actors: { web: { safe: 'confirm', dangerous: 'confirm' } } });
  assert.match(out, /# inline/);
});

test('replacing a rule moves it', () => {
  const out = replaceRule(file, { who: 'web', cls: 'safe', mode: 'confirm' }, { who: 'mcp', cls: 'safe', mode: 'deny' });
  assert.deepEqual(js(out).actors, { automation: { dangerous: 'deny' }, mcp: { safe: 'deny' } });
});

test('grants and approval settings', () => {
  const add = setGrant(file, 'nightly', true);
  assert.equal(add, file.replace('  - disk-report\n', '  - disk-report\n  - nightly\n'));
  assert.equal(setGrant(add, 'nightly', false), file);
  assert.equal(setGrant(file, 'disk-report', true), file);
  assert.equal(setGrant(file, 'disk-report', false), file.replace(/dangerous_automations:.*\n {2}- disk-report\n/, ''));
  assert.equal(setGrant('', 'a', true), 'dangerous_automations:\n  - a\n');
  assert.equal(setApprovalTimeout(file, '30m'), file.replace('10m ', '30m '));
  assert.equal(setApprovalTimeout(file, ''), file.replace(/approval_timeout:.*\n/, ''));
  const url = setNotify(file, 'url', 'https://hearth.lan:8443');
  assert.deepEqual(js(url).approval_notify, { channel: 'phone', url: 'https://hearth.lan:8443' });
  assert.match(url, /# send held actions to your phone/);
  assert.equal(setNotify(file, 'channel', ''), file.replace(/approval_notify:.*\n {2}channel: phone\n/, ''));
});

test('every edit reads back as a valid policy', () => {
  let s = file;
  for (const who of ['everyone', 'web', 'admin', 'automation', 'mcp', 'guest', 'dashboard']) {
    for (const cls of ['read', 'safe', 'dangerous']) {
      s = setRule(s, who, cls, 'confirm');
      assert.equal(readPolicy(s).ok, true, s);
      assert.equal(readPolicy(s).model.rules.find((r) => r.who === who && r.cls === cls)?.mode, 'confirm');
    }
  }
  for (const who of ['everyone', 'web', 'admin', 'automation', 'mcp', 'guest', 'dashboard']) {
    for (const cls of ['read', 'safe', 'dangerous']) {
      s = setRule(s, who, cls, null);
    }
  }
  assert.deepEqual(readPolicy(s).model.rules, []);
  assert.match(s, /# The lab's policy\./);
});
