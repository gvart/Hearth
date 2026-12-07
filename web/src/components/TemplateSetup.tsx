import { useEffect, useId, useState, type ReactNode } from 'react';
import { deviceOptionLabel } from '../devices.ts';
import { useDevices, useNotifyChannels } from '../api/hooks.ts';
import type { Device } from '../api/client.ts';
import { fillTemplate, literalServices, type Question, type Template } from '../templates.ts';
import { draftKey, dropDraft, keepDraft, readAnswers, readDraft } from '../editordraft.ts';
import { Combobox } from './ui/Combobox.tsx';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';
import { ChannelPicker } from './ChannelPicker.tsx';
import { connectPlatformHash } from '../nav.ts';
import { leaveTo } from './ui/leave.ts';
import { Button, Form, PageHeader } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import './TemplatePicker.css';

const deviceOf = (devices: Device[] | undefined, name: string) =>
  devices?.find((d) => d.name === name || d.id === name || d.hostname === name);

/**
 * A template opened from its card: its questions first, then the editor with the answers filled
 * in. A template with no questions, or one this tab has an unsaved draft of, opens the editor at
 * once (the editor offers the draft back). The answers are edits: the editor counts its file as
 * changed from the template as written, and answers given are kept for this tab like a draft.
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
  editor: (yaml: string, pristine: string) => ReactNode;
}) {
  const key = draftKey(kind, `new:${template.id}`);
  const pristine = fillTemplate(template.yaml, {});
  const [yaml, setYaml] = useState<string | null>(() =>
    (template.questions ?? []).length === 0 || readDraft(key, '') !== null ? pristine : null,
  );
  if (yaml === null) {
    return <TemplateSetup template={template} back={back} draftKey={key} onDone={setYaml} />;
  }
  return editor(yaml, pristine);
}

/**
 * A template's questions, asked once before its editor opens: which device, which channel. Every
 * step that uses an answer gets it, so nothing is left reading "my-server". An answer left empty
 * is asked for again in the editor.
 */
export function TemplateSetup({
  template,
  back,
  draftKey: key,
  onDone,
}: {
  template: Template;
  back: { href: string; label: string };
  /** Where the answers given so far are kept for this tab. */
  draftKey: string;
  onDone: (yaml: string) => void;
}) {
  const questions = template.questions ?? [];
  const devices = useDevices();
  const [defaults] = useState<Record<string, string>>(() =>
    Object.fromEntries(questions.map((q) => [q.key, q.initial ?? ''])),
  );
  const [answers, setAnswers] = useState<Record<string, string>>(() => ({ ...defaults, ...readAnswers(key) }));
  const answered = questions.some((q) => (answers[q.key] ?? '') !== (defaults[q.key] ?? ''));
  // Kept as they are given, so a reload or a slip of Back loses nothing; the list offers them back.
  useEffect(() => {
    if (answered) {
      keepDraft(key, { yaml: '', revision: '', answers });
    } else {
      dropDraft(key);
    }
  }, [key, answered, answers]);
  const leaveGuard = useLeaveGuard(answered, () => {
    dropDraft(key);
  });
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
        title={template.title}
        description="A few answers first: every step that needs them gets them. You can change anything in the editor next."
      />
      <div className="panel-card template-questions">
        <Form
          onSubmit={() => {
            onDone(fillTemplate(template.yaml, answers));
          }}
          actions={
            <Button variant="primary" type="submit">
              Continue
            </Button>
          }
          secondaryActions={
            <>
              {/* Back keeps the answers for this tab (the guard offers to), Cancel forgets them. */}
              <a className={buttonClass('ghost')} href={back.href}>
                Back to {back.label.toLowerCase()}
              </a>
              <Button
                onClick={() => {
                  dropDraft(key);
                  leaveTo(back.href);
                }}
              >
                Cancel
              </Button>
            </>
          }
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
        </Form>
      </div>
      {leaveGuard}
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
  const suggestions = literalServices(servicesFrom);
  const channels = useNotifyChannels(q.kind === 'channel');
  const noChannel = q.kind === 'channel' && channels.isSuccess && channels.data.length === 0;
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
              {deviceOptionLabel(d, devices ?? [])}
            </option>
          ))}
        </select>
      ) : !q.servicesOf ? (
        <input
          id={id}
          type="text"
          value={value}
          spellCheck={false}
          autoCapitalize="off"
          autoComplete="off"
          aria-describedby={hint ? hintId : undefined}
          onChange={(e) => {
            onChange(e.target.value);
          }}
        />
      ) : (
        <Combobox
          id={id}
          value={value}
          suggestions={suggestions}
          label="Services the device allows"
          spellCheck={false}
          autoCapitalize="off"
          aria-describedby={hint ? hintId : undefined}
          onChange={onChange}
        />
      )}
      {hint ? (
        <span id={hintId} className="muted small">
          {hint}
        </span>
      ) : null}
      {noChannel ? (
        <span className="small">
          {/* Slice E's Connect platform wizard reads category=notify and return= (until it merges they are ignored and the link opens the connect page). */}
          <a href={`${connectPlatformHash}?category=notify&return=${encodeURIComponent(window.location.hash)}`}>
            Set up ntfy or Telegram
          </a>
          {' '}
          <span className="muted">and come back here: your answers are kept.</span>
        </span>
      ) : null}
    </div>
  );
}
