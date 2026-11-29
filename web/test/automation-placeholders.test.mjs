// The trigger fields an action's text can include, and that text as people read it.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { joinParts, readable, readableParts, triggerFields } from '../src/automations/placeholders.ts';

test('a device trigger offers its name, hostname and state, and every trigger the time', () => {
  const labels = triggerFields([{ type: 'device' }]).map((f) => f.label);
  assert.deepEqual(labels.slice(0, 2), ['Device name', 'Hostname']);
  assert.ok(labels.includes('Time it fired'));
  assert.equal(triggerFields([{ type: 'device' }])[0].template, '{{ .Trigger.Name }}');
});

test('with two triggers, only the fields both give: one the other lacks would fail the file', () => {
  const templates = triggerFields([{ type: 'device' }, { type: 'http' }]).map((f) => f.template);
  assert.deepEqual(templates, ['{{ .Trigger.Time }}', '{{ .Trigger.At }}']);
  assert.deepEqual(triggerFields([]), []);
  assert.ok(triggerFields([{ type: 'network', batch: true }]).some((f) => f.label === 'Number of hosts'));
});

test('text reads with field names; another expression is named by the field it uses', () => {
  assert.equal(readable('{{ .Trigger.Name }} is offline', [{ type: 'device' }]), '[Device name] is offline');
  assert.equal(readable('{{ .Trigger.Name }} is new', [{ type: 'network' }]), '[Host name] is new');
  const printf = '{{ .Trigger.Device }} disk is {{ printf "%.0f" .Trigger.Value }}% full';
  assert.equal(readable(printf, [{ type: 'metric' }]), '[Device] disk is [Value]% full');
  assert.equal(readable('{{ if .Trigger.A }}{{ .Trigger.B }}{{ end }}'), '[Expression]{{ .Trigger.B }}[Expression]');
  assert.equal(readable('at {{ .Trigger.Time }}', [{ type: 'device' }]), 'at [Time it fired]');
  assert.deepEqual(readableParts('no fields'), [{ text: 'no fields' }]);
  assert.deepEqual(readableParts('{{.Trigger.Error}}'), [{ field: 'Why it failed', template: '{{.Trigger.Error}}' }]);
});

test('text put back together from its parts is the text, byte for byte', () => {
  for (const t of [
    '',
    'plain',
    '{{ .Trigger.Name }} stopped reporting at {{ .Trigger.Time }}',
    '{{- .Trigger.Name -}}!',
    '{{ printf "%.0f" .Trigger.Value }}% {{ .Trigger.Unknown }} {{ unclosed',
    'line one\n{{ .Trigger.Hosts }}\nline three',
  ]) {
    assert.equal(joinParts(readableParts(t, [{ type: 'device' }])), t);
  }
});
