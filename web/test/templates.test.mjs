// The starter templates of the empty Automations and Runbooks pages. Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parse } from 'yaml';
import { readAutomation } from '../src/automations/model.ts';
import { automationTemplates, runbookTemplates, templateOf } from '../src/templates.ts';

test('every automation template opens in the visual editor, its id the file id', () => {
  assert.ok(automationTemplates.length >= 3);
  for (const t of automationTemplates) {
    const r = readAutomation(t.yaml);
    assert.ok(r.ok, `${t.id}: ${JSON.stringify(r.problems)}`);
    assert.equal(parse(t.yaml).id, t.id);
  }
});

test('every runbook template is a runbook with unique step ids', () => {
  for (const t of runbookTemplates) {
    const doc = parse(t.yaml);
    assert.equal(doc.id, t.id);
    const ids = doc.steps.map((s) => s.id);
    assert.equal(new Set(ids).size, ids.length, t.id);
    for (const s of doc.steps) {
      assert.ok(['action', 'check', 'prompt', 'wait'].includes(s.type), `${t.id}/${s.id}: ${s.type}`);
    }
  }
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
