// The starter templates of the empty Automations and Runbooks pages. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parse } from 'yaml';
import { readAutomation } from '../src/automations/model.ts';
import { automationTemplates, fillTemplate, runbookTemplates, templateOf } from '../src/templates.ts';

/** Each question answered with what a person might type. */
const answersOf = (t, value = (q) => `answer-${q.key}`) => Object.fromEntries((t.questions ?? []).map((q) => [q.key, value(q)]));

test('every automation template, filled in, opens in the visual editor, its id the file id', () => {
  assert.ok(automationTemplates.length >= 3);
  for (const t of automationTemplates) {
    const yaml = fillTemplate(t.yaml, answersOf(t));
    const r = readAutomation(yaml);
    assert.ok(r.ok, `${t.id}: ${JSON.stringify(r.problems)}`);
    assert.equal(parse(yaml).id, t.id);
  }
});

test('every runbook template, filled in, is a runbook with unique step ids', () => {
  for (const t of runbookTemplates) {
    const doc = parse(fillTemplate(t.yaml, answersOf(t)));
    assert.equal(doc.id, t.id);
    const ids = doc.steps.map((s) => s.id);
    assert.equal(new Set(ids).size, ids.length, t.id);
    for (const s of doc.steps) {
      assert.ok(['action', 'check', 'prompt', 'wait'].includes(s.type), `${t.id}/${s.id}: ${s.type}`);
    }
  }
});

test('templates hold no made-up names: every one of their placeholders is a question', () => {
  for (const t of [...automationTemplates, ...runbookTemplates]) {
    assert.doesNotMatch(t.yaml, /my-server|\bphone\b/, t.id);
    const keys = new Set((t.questions ?? []).map((q) => q.key));
    for (const m of t.yaml.matchAll(/\$\{([a-z]+)(\|plain)?\}/g)) {
      assert.ok(keys.has(m[1]), `${t.id}: \${${m[1]}} is not asked`);
    }
    const filled = fillTemplate(t.yaml, answersOf(t));
    assert.doesNotMatch(filled, /\$\{[a-z|]+\}/, t.id);
    if (t.questions?.some((q) => q.kind === 'channel')) {
      assert.ok(t.needsChannel, `${t.id} asks for a channel: it needs one`);
    }
  }
});

test('the restart template asks about a service as people know it, and restarts it as written', () => {
  const t = templateOf(runbookTemplates, 'restart-and-verify');
  const doc = parse(fillTemplate(t.yaml, { device: 'pihole-pi', service: 'systemd:pihole-FTL.service', address: 'pihole-pi:53' }));
  const [ask, restart] = doc.steps;
  assert.equal(ask.message, 'Restart pihole-FTL (systemd) on pihole-pi?');
  assert.equal(restart.action.service, 'systemd:pihole-FTL.service');
  const docker = parse(fillTemplate(t.yaml, { device: 'nas', service: 'docker:say "hi"', address: 'nas:80' }));
  assert.equal(docker.steps[0].message, 'Restart say "hi" (Docker) on nas?');
  assert.equal(docker.steps[1].action.service, 'docker:say "hi"');
});

test('an answer goes everywhere its placeholder is, read back exactly, whatever it holds', () => {
  const hostile = ['pi #2', 'say "hi"', 'a: b', 'true', '010', 'back\\slash', '- dash', 'x:', '{flow}', "it's", ''];
  const t = templateOf(runbookTemplates, 'restart-and-verify');
  for (const name of hostile) {
    const doc = parse(fillTemplate(t.yaml, { device: name, service: name, address: name }));
    const [ask, restart, check] = doc.steps;
    assert.equal(restart.action.device, name, JSON.stringify(name));
    assert.equal(restart.action.service, name, JSON.stringify(name));
    assert.equal(check.check.address, name, JSON.stringify(name));
    assert.equal(ask.message, `Restart ${name} on ${name}?`, JSON.stringify(name));
  }
  const a = templateOf(automationTemplates, 'restart-unhealthy');
  for (const name of hostile) {
    const r = readAutomation(fillTemplate(a.yaml, { device: name, container: name, url: name }));
    assert.ok(r.ok, JSON.stringify(name));
    const [trigger] = r.model.blocks.triggers;
    const [action] = r.model.blocks.actions;
    assert.equal(trigger.values.from ?? '', name, JSON.stringify(name));
    assert.equal(action.values.service, `docker:${name}`, JSON.stringify(name));
  }
});

test('a plain answer stays plain: the file reads as it would be typed', () => {
  const t = templateOf(automationTemplates, 'offline-alert');
  assert.match(fillTemplate(t.yaml, { channel: 'phone-ntfy' }), /\n {4}channel: phone-ntfy\n/);
  assert.match(fillTemplate(t.yaml, {}), /\n {4}channel: ""\n/);
});

test('templates are short and unique, and a link finds them by id', () => {
  for (const list of [automationTemplates, runbookTemplates]) {
    assert.equal(new Set(list.map((t) => t.id)).size, list.length);
    for (const t of list) {
      assert.ok(t.detail.length <= 100, `${t.id}: one line`);
      assert.equal(templateOf(list, t.id), t);
    }
  }
  assert.equal(templateOf(automationTemplates, 'nope'), undefined);
});
