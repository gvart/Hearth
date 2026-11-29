import { useId, useState, type ReactNode } from 'react';
import { useDevices } from '../api/hooks.ts';
import type { Device } from '../api/client.ts';
import { fillTemplate, literalServices, type Question, type Template } from '../templates.ts';
import { draftKey, readDraft } from '../editordraft.ts';
import { ChannelPicker } from './ChannelPicker.tsx';
import { Button, PageHeader } from './ui/index.tsx';
import './TemplatePicker.css';

const deviceOf = (devices: Device[] | undefined, name: string) =>
  devices?.find((d) => d.name === name || d.id === name || d.hostname === name);

/**
 * A template opened from its card: its questions first, then the editor with the answers filled
 * in. A template with no questions, or one this tab has an unsaved draft of, opens the editor at
 * once (the editor offers the draft back).
 */
export function TemplateStart({
  template,
  kind,
  back,
  editor,
}: {
  template: Template;
  kind: 'automation' | 'runbook';
  back: { href: string; label: string };
  editor: (yaml: string) => ReactNode;
}) {
  const [yaml, setYaml] = useState<string | null>(() =>
    (template.questions ?? []).length === 0 || readDraft(draftKey(kind, `new:${template.id}`), '') !== null
      ? fillTemplate(template.yaml, {})
      : null,
  );
  if (yaml === null) {
    return <TemplateSetup template={template} back={back} onDone={setYaml} />;
  }
  return editor(yaml);
}

/**
 * A template's questions, asked once before its editor opens: which device, which channel. Every
 * step that uses an answer gets it, so nothing is left reading "my-server". An answer left empty
 * is asked for again in the editor.
 */
export function TemplateSetup({
  template,
  back,
  onDone,
}: {
  template: Template;
  back: { href: string; label: string };
  onDone: (yaml: string) => void;
}) {
  const questions = template.questions ?? [];
  const devices = useDevices();
  const [answers, setAnswers] = useState<Record<string, string>>(() =>
    Object.fromEntries(questions.map((q) => [q.key, q.initial ?? ''])),
  );
  // A text answer filled in from a device follows the device until it is typed in.
  const [typed, setTyped] = useState<string[]>([]);
  const set = (key: string, value: string) => {
    setAnswers((a) => {
      const next = { ...a, [key]: value };
      for (const q of questions) {
        if (q.fromDevice?.question === key && !typed.includes(q.key)) {
          const d = deviceOf(devices.data, value);
          next[q.key] = d?.hostname ? `${d.hostname}${q.fromDevice.suffix}` : '';
        }
      }
      return next;
    });
  };

  return (
    <main className="content template-setup">
      <PageHeader
        back={back}
        title={template.title}
        description="A few answers first: every step that needs them gets them. You can change anything in the editor next."
      />
      <form
        className="panel-card template-questions"
        onSubmit={(e) => {
          e.preventDefault();
          onDone(fillTemplate(template.yaml, answers));
        }}
      >
        {questions.map((q) => (
          <QuestionField
            key={q.key}
            q={q}
            value={answers[q.key] ?? ''}
            devices={devices.data}
            servicesFrom={q.servicesOf ? deviceOf(devices.data, answers[q.servicesOf] ?? '') : undefined}
            onChange={(v) => {
              if (q.kind === 'text') {
                setTyped((t) => (t.includes(q.key) ? t : [...t, q.key]));
              }
              set(q.key, v);
            }}
          />
        ))}
        <p className="muted small">Nothing is saved yet. Leave an answer empty to fill it in later.</p>
        <div className="form-actions">
          <Button variant="primary" type="submit">
            Continue
          </Button>
        </div>
      </form>
    </main>
  );
}

function QuestionField({
  q,
  value,
  devices,
  servicesFrom,
  onChange,
}: {
  q: Question;
  value: string;
  devices: Device[] | undefined;
  servicesFrom: Device | undefined;
  onChange: (v: string) => void;
}) {
  const id = useId();
  const hintId = `${id}-hint`;
  const listId = `${id}-list`;
  const suggestions = literalServices(servicesFrom);
  let hint = q.hint;
  if (q.kind === 'device' && devices?.length === 0) {
    hint = 'No device is enrolled yet: add one on the Devices page, or leave this empty for now.';
  }
  return (
    <div className="field">
      <label htmlFor={id}>{q.label}</label>
      {q.kind === 'channel' ? (
        <ChannelPicker id={id} value={value} onChange={onChange} describedBy={hint ? hintId : undefined} />
      ) : q.kind === 'device' ? (
        <select
          id={id}
          value={value}
          aria-describedby={hint ? hintId : undefined}
          onChange={(e) => {
            onChange(e.target.value);
          }}
        >
          <option value="">{devices === undefined ? 'Loading devices…' : 'Choose a device…'}</option>
          {(devices ?? []).map((d) => (
            <option key={d.id} value={d.name}>
              {d.name}
              {d.hostname && d.hostname !== d.name ? ` (${d.hostname})` : ''}
            </option>
          ))}
        </select>
      ) : (
        <>
          <input
            id={id}
            type="text"
            value={value}
            spellCheck={false}
            autoCapitalize="off"
            autoComplete="off"
            list={suggestions.length > 0 ? listId : undefined}
            aria-describedby={hint ? hintId : undefined}
            onChange={(e) => {
              onChange(e.target.value);
            }}
          />
          {suggestions.length > 0 ? (
            <datalist id={listId}>
              {suggestions.map((s) => (
                <option key={s} value={s} />
              ))}
            </datalist>
          ) : null}
        </>
      )}
      {hint ? (
        <span id={hintId} className="muted small">
          {hint}
        </span>
      ) : null}
    </div>
  );
}
