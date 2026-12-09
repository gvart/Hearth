import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { deviceOptionLabel } from '../devices.ts';
import { useDevices } from '../api/hooks.ts';
import type { Device } from '../api/client.ts';
import {
  analyze,
  docOf,
  guide,
  highlight,
  insertStep,
  keyHelp,
  snippets,
  stepAt,
  type Analysis,
  type DeviceCeiling,
  type Snippet,
  type StepInfo,
  type StepTone,
} from '../runbookdoc.ts';
import {
  fieldGroup,
  fieldLabel,
  fieldsOf,
  isKindField,
  moveStep,
  removeStep,
  setField,
  setTopField,
  topFieldsOf,
  type StepField,
} from '../runbookfields.ts';
import { literalServices } from '../templates.ts';
import { ChannelPicker } from './ChannelPicker.tsx';
import { Sheet } from './ui/Sheet.tsx';
import { Combobox } from './ui/Combobox.tsx';
import { idFromName } from '../automations/session.ts';
import './RunbookWorkbench.css';
import { classHint, classLabel, classTone } from '../actionclass.ts';

const toneWord: Record<StepTone, string> = {
  act: 'Action',
  check: 'Checks',
  ask: 'Asks you',
  wait: 'Waits',
};
const groups = ['Do something', 'Check the result', 'Ask a person', 'Pause'] as const;

export type RunbookView = 'steps' | 'yaml';

/** Whether the screen is narrow enough that the step's settings open as a sheet. */
function useNarrow(): boolean {
  const query = '(max-width: 900px)';
  const [narrow, setNarrow] = useState(() => window.matchMedia(query).matches);
  useEffect(() => {
    const m = window.matchMedia(query);
    const on = () => {
      setNarrow(m.matches);
    };
    m.addEventListener('change', on);
    return () => {
      m.removeEventListener('change', on);
    };
  }, []);
  return narrow;
}

/**
 * The runbook file as its steps: a card each, in order, and the selected
 * step's settings beside them (a sheet on a phone). The YAML view is the file
 * itself, with colours, line numbers and problems marked as you type. Both are
 * one text: a field changes its value in the file and nothing else.
 */
export default function RunbookWorkbench({
  value,
  invalid,
  view,
  setView,
  isNew,
  onChange,
  noSteps,
}: {
  value: string;
  invalid: boolean;
  isNew: boolean;
  /** Shown in place of the steps while there are none: a new runbook offers its templates. */
  noSteps?: ReactNode;
  view: RunbookView;
  setView: (v: RunbookView) => void;
  onChange: (value: string) => void;
}) {
  const devices = useDevices().data;
  const ceilings = useMemo<DeviceCeiling[]>(
    () =>
      (devices ?? []).map((d) => ({
        names: [d.id, d.name, d.hostname].filter(Boolean),
        restart: d.facts.ceiling?.restart ?? [],
        exec: d.facts.ceiling?.exec ?? [],
        probe: d.facts.ceiling?.probe ?? false,
      })),
    [devices],
  );
  const a = useMemo(() => analyze(value, ceilings), [value, ceilings]);
  const [selected, setSelected] = useState(-1);
  const [sheetOpen, setSheetOpen] = useState(false);
  const narrow = useNarrow();
  // The line the YAML view opens at.
  const [line, setLine] = useState(0);
  const errors = a.problems.filter((p) => p.severity === 'error').length;
  const warnings = a.problems.length - errors;
  const step = a.steps[selected];
  const empty = noSteps !== undefined && a.parsed && a.steps.length === 0;

  // A step opened in YAML is opened once: back in Steps, the next YAML view starts at the selected step.
  const [lastView, setLastView] = useState(view);
  if (lastView !== view) {
    setLastView(view);
    if (view === 'steps') {
      setLine(0);
    }
  }

  /** The file with a form's change, and the step to stay on. */
  const fromForm = (text: string | undefined, stay: number): boolean => {
    if (text === undefined) {
      return false;
    }
    if (text !== value) {
      setSelected(Math.min(stay, analyze(text, ceilings).steps.length - 1));
      onChange(text);
    }
    return true;
  };

  const select = (i: number) => {
    setSelected(i);
    setSheetOpen(true);
  };

  const openInYaml = (n: number) => {
    setLine(n);
    setView('yaml');
  };

  const status = (
    <span className={`pill ${errors ? 'pill-bad' : warnings ? 'pill-warn' : 'pill-ok'}`}>
      {errors
        ? `${String(errors)} problem${errors === 1 ? '' : 's'}`
        : warnings
          ? `${String(warnings)} warning${warnings === 1 ? '' : 's'}`
          : 'No problems'}
    </span>
  );

  if (view === 'yaml') {
    return (
      <YamlView
        value={value}
        a={a}
        invalid={invalid || errors > 0}
        status={status}
        startLine={line || (step?.line ?? 0)}
        onCaretStep={setSelected}
        onChange={onChange}
      />
    );
  }

  const settings = step ? (
    <StepSettings
      inSheet={narrow}
      // One form per step: a field keeps the focus while its own step is edited.
      key={selected}
      step={step}
      no={selected + 1}
      fields={fieldsOf(value, selected)}
      devices={devices ?? []}
      onField={(path, text) => fromForm(setField(value, selected, path, text), selected)}
      move={(by) => {
        fromForm(moveStep(value, a.steps, selected, by), selected + by);
      }}
      canMove={(by) => moveStep(value, a.steps, selected, by) !== undefined}
      remove={() => {
        fromForm(removeStep(value, a.steps, selected), Math.min(selected, a.steps.length - 2));
        setSheetOpen(false);
      }}
      canRemove={removeStep(value, a.steps, selected) !== undefined}
      openInYaml={() => {
        openInYaml(step.line);
      }}
    />
  ) : null;

  return (
    <div className="rb">
      <div className="rb-main">
        {a.parsed ? (
          <About value={value} isNew={isNew} onChange={onChange} />
        ) : (
          <div className="error-box" role="alert">
            <strong>The file does not parse, so its steps cannot be shown.</strong>
            <button
              type="button"
              className="btn btn-small"
              onClick={() => {
                setView('yaml');
              }}
            >
              Fix it in YAML
            </button>
          </div>
        )}

        {a.parsed ? (
          <section className="rb-steps" aria-labelledby="rb-steps-title">
            <header className="rb-steps-head">
              <h2 id="rb-steps-title">Steps</h2>
              <span className="muted small">Run top to bottom. A step that fails stops the run.</span>
              {/* A new runbook with no steps yet asks for its first one below, not with a problem. */}
              {empty ? null : <span className="rb-status">{status}</span>}
            </header>
            {a.steps.length > 0 ? (
              <ol className="rb-list">
                {a.steps.map((s, i) => (
                  <li key={`${String(i)}-${s.id}`}>
                    <StepCard
                      step={s}
                      no={i + 1}
                      a={a}
                      index={i}
                      current={i === selected}
                      onSelect={() => {
                        select(i);
                      }}
                    />
                  </li>
                ))}
              </ol>
            ) : (
              (noSteps ?? <p className="muted small rb-empty">No steps yet. Add the first one.</p>)
            )}
            <AddStep
              after={selected}
              onAdd={(s) => {
                const r = insertStep(value, a, selected, s);
                onChange(r.text);
                select(stepAt(analyze(r.text, ceilings).steps, r.line));
              }}
            />
            {empty ? null : <FileProblems a={a} onStep={select} onLine={openInYaml} />}
          </section>
        ) : null}
      </div>

      {a.parsed && !narrow ? (
        <aside className="rb-panel" aria-label="Step settings">
          {settings ?? <PanelHelp />}
        </aside>
      ) : null}
      {a.parsed && narrow && sheetOpen && step ? (
        <Sheet
          title={`Step ${String(selected + 1)}: ${step.title}`}
          onClose={() => {
            setSheetOpen(false);
          }}
        >
          {settings}
        </Sheet>
      ) : null}
    </div>
  );
}

/**
 * The runbook's name (its description line) up front; a new one's id behind More options, made
 * from the name until it is changed by hand.
 */
function About({ value, isNew, onChange }: { value: string; isNew: boolean; onChange: (v: string) => void }) {
  const fields = topFieldsOf(value);
  const [draft, setDraft] = useState<{ key: string; text: string; refused: boolean }>();
  const [idTouched, setIdTouched] = useState(false);
  const field = (key: 'id' | 'description') => {
    const f = fields[key];
    const mine = draft?.key === key ? draft : undefined;
    const inputId = `rb-about-${key}`;
    return (
      <div className={`field rb-about-${key}`}>
        <label className="field-label" htmlFor={inputId}>
          {key === 'id' ? 'Id' : 'Name'}
        </label>
        <input
          id={inputId}
          aria-describedby={`${inputId}-hint`}
          type="text"
          className={key === 'id' ? 'mono' : undefined}
          value={mine?.text ?? f ?? ''}
          disabled={f === undefined}
          spellCheck={key !== 'id'}
          autoCapitalize="off"
          onChange={(e) => {
            const text = e.target.value;
            let next = setTopField(value, key, text);
            setDraft({ key, text, refused: next === undefined });
            if (key === 'id') {
              setIdTouched(true);
            } else if (next !== undefined && isNew && !idTouched && idFromName(text) !== '') {
              next = setTopField(next, 'id', idFromName(text)) ?? next;
            }
            if (next !== undefined && next !== value) {
              onChange(next);
            }
          }}
          onBlur={() => {
            setDraft(undefined);
          }}
        />
        {mine?.refused ? (
          <span id={`${inputId}-hint`} className="error small" role="alert">
            This cannot be written here without changing the lines around it. Edit it in YAML.
          </span>
        ) : f === undefined ? (
          <span id={`${inputId}-hint`} className="muted small">
            Not in the file: add it in YAML.
          </span>
        ) : (
          <span id={`${inputId}-hint`} className="muted small">
            {key === 'id'
              ? 'Names its file and its runs. Made from the name until you change it: lowercase letters, digits, - and _.'
              : 'What it does, in a few words. The list of runbooks shows it.'}
          </span>
        )}
      </div>
    );
  };
  return (
    <section className="rb-about" aria-label="About this runbook">
      {field('description')}
      {isNew ? (
        <details className="rb-more">
          <summary>More options</summary>
          {field('id')}
        </details>
      ) : null}
    </section>
  );
}

function StepCard({
  step,
  no,
  a,
  index,
  current,
  onSelect,
}: {
  step: StepInfo;
  no: number;
  a: Analysis;
  index: number;
  current: boolean;
  onSelect: () => void;
}) {
  const mine = a.problems.filter((p) => p.step === index);
  const bad = mine.filter((p) => p.severity === 'error').length;
  return (
    <button type="button" className="rb-card" aria-current={current ? 'step' : undefined} onClick={onSelect}>
      <span className="rb-no" aria-hidden="true">
        {no}
      </span>
      <span className="rb-card-main">
        <span className="rb-card-head">
          <span className="rb-card-id">{step.title}</span>
          <StepMark step={step} />
        </span>
        <span className="rb-card-sum">
          {/* A question is its title already: say only how it is answered. */}
          {step.tone === 'ask' && step.title.startsWith('Ask: ') ? step.summary.split(':')[0] : step.summary}
        </span>
      </span>
      {bad > 0 ? (
        <span className="pill pill-bad">
          {bad} problem{bad === 1 ? '' : 's'}
        </span>
      ) : mine.length > 0 ? (
        <span className="pill pill-warn">
          {mine.length} warning{mine.length === 1 ? '' : 's'}
        </span>
      ) : step.dangerous ? (
        <span className="pill pill-warn" title="Policy denies a risky step unless this runbook is trusted with risky actions, or holds it for approval.">Needs permission</span>
      ) : null}
    </button>
  );
}

/** "Add step": the kinds of step, grouped, open in place. */
function AddStep({ after, onAdd }: { after: number; onAdd: (s: Snippet) => void }) {
  const [open, setOpen] = useState(false);
  const menuId = useId();
  return (
    <div
      className="rb-add"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          e.stopPropagation();
          setOpen(false);
        }
      }}
    >
      <button
        type="button"
        className="btn btn-small"
        aria-expanded={open}
        aria-controls={menuId}
        onClick={() => {
          setOpen(!open);
        }}
      >
        <span aria-hidden="true">+</span> Add step
      </button>
      {open ? (
        <div id={menuId} className="rb-palette">
          {groups.map((g) => (
            <div key={g} className="rb-group" role="group" aria-label={g}>
              <span className="rb-group-label">{g}</span>
              {snippets
                .filter((s) => s.group === g)
                .map((s) => (
                  <button
                    key={s.key}
                    type="button"
                    className="rb-option"
                    onClick={() => {
                      setOpen(false);
                      onAdd(s);
                    }}
                  >
                    <span className="rb-option-name">{s.label}</span>
                    <span className="muted small">{s.hint}</span>
                  </button>
                ))}
            </div>
          ))}
          <p className="muted small rb-palette-note">
            {after >= 0 ? 'Added after the selected step.' : 'Added at the end.'} Capitals such as DEVICE are
            yours to fill in.
          </p>
        </div>
      ) : null}
    </div>
  );
}

/** The problems the file has, each taking you to its step, or to its line in YAML. */
function FileProblems({ a, onStep, onLine }: { a: Analysis; onStep: (i: number) => void; onLine: (n: number) => void }) {
  if (a.problems.length === 0) {
    return null;
  }
  return (
    <ul className="rb-problems" aria-label="Problems">
      {a.problems.map((p) => (
        <li key={`${String(p.line)}${p.message}`}>
          <button
            type="button"
            className="rb-problem"
            onClick={() => {
              if (p.step >= 0) {
                onStep(p.step);
              } else {
                onLine(p.line);
              }
            }}
          >
            <span className={`pill ${p.severity === 'error' ? 'pill-bad' : 'pill-warn'}`}>
              {p.severity === 'error' ? 'Problem' : 'Warning'}
            </span>
            <span className="rb-problem-where">
              {p.step >= 0 ? `Step ${String(p.step + 1)}` : `line ${String(p.line)}`}
            </span>
            <span className="rb-problem-msg">{p.message}</span>
          </button>
        </li>
      ))}
    </ul>
  );
}

/** A step's mark on its card and in the panel: its risk where it acts or looks, else what it does. */
function StepMark({ step }: { step: StepInfo }) {
  const policy = guide[step.guide].policy;
  if (policy) {
    return (
      <span className={`pill ${classTone(policy)}`} title={classHint(policy)}>
        {classLabel(policy)}
      </span>
    );
  }
  return <span className="pill pill-muted">{toneWord[step.tone]}</span>;
}

/** The panel with no step picked: what to do, and what the marks on the steps say. */
function PanelHelp() {
  return (
    <div className="rb-help">
      <h3>Step settings</h3>
      <p className="muted small">Pick a step to change it here. Every field changes the file, and nothing else in it.</p>
      <dl className="rb-kinds">
        <div>
          <dt>
            <span className={`pill ${classTone('read')}`}>{classLabel('read')}</span>
          </dt>
          <dd>Only looks: a check that waits until something is true, and fails if it never is.</dd>
        </div>
        <div>
          <dt>
            <span className={`pill ${classTone('safe')}`}>{classLabel('safe')}</span>
          </dt>
          <dd>Changes something that is easy to undo: a restart, a webhook, a notification.</dd>
        </div>
        <div>
          <dt>
            <span className={`pill ${classTone('dangerous')}`}>{classLabel('dangerous')}</span>
          </dt>
          <dd>Can break or expose something, such as running a command. Policy may hold it for approval.</dd>
        </div>
        <div>
          <dt>
            <span className="pill pill-muted">{toneWord.ask}</span>
          </dt>
          <dd>Stops and asks a person. Waits pauses for a set time.</dd>
        </div>
      </dl>
      <p className="muted small">
        Every step type and its fields are in the{' '}
        <a href="https://github.com/gvart/hearth/blob/main/docs/runbooks.md">runbooks reference</a>.
      </p>
    </div>
  );
}

/** The device a value names: by id, name or hostname. */
const deviceNamed = (devices: Device[], v: string) => devices.find((d) => d.id === v || d.name === v || d.hostname === v);

/**
 * One step as a form: its kind as a header, and every other value of it a field, in the file's
 * order. A field writes its value into the file as it is typed; what cannot be written there
 * without disturbing the rest says so. A device is picked from those enrolled, a service from
 * those the device allows, a channel from the hub's.
 */
function StepSettings({
  inSheet,
  step,
  no,
  fields,
  devices,
  onField,
  move,
  canMove,
  remove,
  canRemove,
  openInYaml,
}: {
  inSheet: boolean;
  step: StepInfo;
  no: number;
  fields: StepField[];
  devices: Device[];
  onField: (path: string, text: string) => boolean;
  move: (by: -1 | 1) => void;
  canMove: (by: -1 | 1) => boolean;
  remove: () => void;
  canRemove: boolean;
  openInYaml: () => void;
}) {
  // What is being typed, as typed: the file holds the value without the space at its ends, the field keeps it.
  const [draft, setDraft] = useState<{ path: string; text: string; refused: boolean }>();
  const formId = useId();
  const entry = guide[step.guide];
  const shown = fields.filter((f) => !isKindField(f));
  const valueAt = (path: string) => fields.find((f) => f.path === path)?.value ?? '';
  // An action this panel has no guide for: its type, as written.
  const actionType = step.guide === 'action' ? valueAt('action.type') : '';
  const main = shown.filter((f) => f.path !== 'id');
  const idField = shown.find((f) => f.path === 'id');
  /** One value as a field, with a heading where the keys above it change from prev's: "Rollback", "Headers". */
  const fieldView = (f: StepField, prev: StepField | undefined) => {
    const group = fieldGroup(f.group);
    const rollbackType = group === 'Rollback' ? valueAt('rollback.type') : '';
    const heading = group !== fieldGroup(prev?.group ?? '') ? group : '';
    const mine = draft?.path === f.path ? draft : undefined;
    const change = (text: string) => {
      setDraft({ path: f.path, text, refused: !onField(f.path, text) });
    };
    const blur = () => {
      setDraft(undefined);
    };
    const help = docOf(f.key);
    const id = `${formId}-${f.path}`;
    const hintId = `${id}-hint`;
    const label = fieldLabel(f);
    // Unique in the panel: a rollback's Device is not the step's Device.
    const name = group ? `${group}: ${label}` : label;
    const value = mine?.text ?? f.value;
    const common = {
      id,
      'aria-label': group ? name : undefined,
      'aria-describedby': mine?.refused || help ? hintId : undefined,
    };
    // A device of the step or its rollback, which the service beside it is restarted on.
    const device = deviceNamed(devices, valueAt(f.path.replace(/[^.]+$/, 'device')));
    let control;
    if (f.kind === 'block') {
      control = (
        <textarea
          {...common}
          className="rb-field-block"
          rows={Math.min(12, Math.max(3, value.split('\n').length + 1))}
          wrap="off"
          spellCheck={false}
          value={value}
          onChange={(e) => {
            change(e.target.value);
          }}
          onBlur={blur}
        />
      );
    } else if (f.key === 'device' && !value.includes('${{') && devices.length > 0) {
      const current = deviceNamed(devices, value);
      control = (
        <select
          {...common}
          value={value}
          onChange={(e) => {
            change(e.target.value);
          }}
        >
          {value === '' ? <option value="">Choose a device…</option> : null}
          {value !== '' && !current ? <option value={value}>{value} (not enrolled)</option> : null}
          {devices.map((d) => (
            // The device the file names keeps the name it is written with.
            <option key={d.id} value={d === current ? value : d.name}>
              {deviceOptionLabel(d, devices)}
            </option>
          ))}
        </select>
      );
    } else if (f.key === 'channel' && step.guide === 'notify') {
      control = (
        <ChannelPicker
          id={id}
          value={value}
          describedBy={common['aria-describedby']}
          onChange={(v) => {
            change(v);
            blur();
          }}
        />
      );
    } else {
      const suggestions =
        f.key === 'service' ? literalServices(device) : f.key === 'from' ? devices.map((d) => d.name) : [];
      // A real list to pick from; anything may still be typed (${{ vars }}, a pattern the device allows).
      control =
        suggestions.length > 0 && !value.includes('${{') ? (
          <Combobox
            {...common}
            className="mono"
            spellCheck={false}
            autoCapitalize="off"
            label={f.key === 'service' ? 'Services the device allows' : 'Devices'}
            suggestions={suggestions}
            value={value}
            onChange={change}
            onBlur={blur}
          />
        ) : (
          <input
            {...common}
            type="text"
            className="mono"
            spellCheck={false}
            autoCapitalize="off"
            autoComplete="off"
            value={value}
            onChange={(e) => {
              change(e.target.value);
            }}
            onBlur={blur}
          />
        );
    }
    return (
      <div key={f.path} className="rb-field-wrap">
        {heading ? (
          <span className="rb-group-label">
            {heading}
            {rollbackType ? <span className="mono"> · {rollbackType}</span> : null}
          </span>
        ) : null}
        <div className="field rb-field">
          <label className="field-label" htmlFor={id}>
            {label}
          </label>
          {control}
          {mine?.refused ? (
            <span id={hintId} className="error small" role="alert">
              This cannot be written here without changing the lines around it. Edit it in YAML.
            </span>
          ) : help ? (
            <span id={hintId} className="muted small">
              {help}
            </span>
          ) : null}
        </div>
      </div>
    );
  };

  return (
    <div className="rb-settings">
      <header className="rb-settings-head">
        {inSheet ? null : (
          <h3>
            Step {no}: {entry.title}
            {actionType ? <span className="mono small">{actionType}</span> : null}
            <StepMark step={step} />
          </h3>
        )}
        {inSheet ? (
          <p className="rb-kind-line">
            <strong>{entry.title}</strong> <StepMark step={step} />
          </p>
        ) : null}
        <p className="muted small">{entry.lead}</p>
        {entry.notes.map((n) => (
          <p key={n} className="muted small">
            {n}
          </p>
        ))}
      </header>
      {main.length === 0 ? <p className="muted small">This step has no values yet. Write them in YAML.</p> : null}
      {main.map((f, i) => fieldView(f, main[i - 1]))}
      {idField ? (
        // Its id names it in the file, the log and the answers later steps use: rarely changed.
        <details className="rb-more rb-step-more">
          <summary>More options</summary>
          {fieldView(idField, undefined)}
        </details>
      ) : null}
      <p className="muted small">
        A setting that is not here yet, such as a rollback or a timeout, is added in YAML.{' '}
        <button type="button" className="rb-link" onClick={openInYaml}>
          Open this step in YAML
        </button>
      </p>
      <div className="rb-settings-tools">
        <button
          className="btn btn-small btn-ghost"
          type="button"
          aria-label="Move the step up"
          disabled={!canMove(-1)}
          onClick={() => {
            move(-1);
          }}
        >
          ↑ Up
        </button>
        <button
          className="btn btn-small btn-ghost"
          type="button"
          aria-label="Move the step down"
          disabled={!canMove(1)}
          onClick={() => {
            move(1);
          }}
        >
          ↓ Down
        </button>
        <button className="btn btn-small btn-ghost rb-remove" type="button" disabled={!canRemove} onClick={remove}>
          Remove step
        </button>
      </div>
    </div>
  );
}

/** The file itself: colours, line numbers, problems marked, and a line of help for the key under the caret. */
function YamlView({
  value,
  a,
  invalid,
  status,
  startLine,
  onCaretStep,
  onChange,
}: {
  value: string;
  a: Analysis;
  invalid: boolean;
  status: ReactNode;
  startLine: number;
  onCaretStep: (i: number) => void;
  onChange: (value: string) => void;
}) {
  const lines = useMemo(() => highlight(value), [value]);
  const [line, setLine] = useState(startLine);
  const area = useRef<HTMLTextAreaElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  // Where the caret goes once an edit made here (Tab, Enter) has rendered.
  const caret = useRef<{ at: number }>(undefined);
  const selected = line > 0 ? stepAt(a.steps, line) : -1;
  const step = a.steps[selected];
  const help = keyHelp(lines, line, a.vars);
  const worst = new Map<number, 'error' | 'warning'>();
  for (const p of a.problems) {
    if (worst.get(p.line) !== 'error') {
      worst.set(p.line, p.severity);
    }
  }

  useEffect(() => {
    onCaretStep(selected);
  }, [selected, onCaretStep]);

  /** Puts the caret at the start of a line and brings it into view. */
  const goTo = (n: number) => {
    const el = area.current;
    if (!el) {
      return;
    }
    const at =
      value
        .split('\n')
        .slice(0, n - 1)
        .join('\n').length + (n > 1 ? 1 : 0);
    el.focus();
    el.setSelectionRange(at, at);
    setLine(n);
    if (scroller.current) {
      const lineHeight = parseFloat(getComputedStyle(el).lineHeight) || 20;
      scroller.current.scrollTop = Math.max(0, (n - 4) * lineHeight);
    }
  };

  // Opening on a step: the caret on its first line.
  const opened = useRef(false);
  useEffect(() => {
    if (!opened.current && startLine > 0) {
      opened.current = true;
      goTo(startLine);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, as the view opens
  }, []);

  useLayoutEffect(() => {
    const el = area.current;
    const c = caret.current;
    if (!el || !c) {
      return;
    }
    caret.current = undefined;
    el.focus();
    el.setSelectionRange(c.at, c.at);
  }, [value]);

  const readCaret = () => {
    const el = area.current;
    if (el) {
      setLine(el.value.slice(0, el.selectionStart).split('\n').length);
    }
  };

  // Tab indents by two spaces; Enter keeps the indent, and deepens it after "key:" or "- ".
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((e.key !== 'Tab' || e.shiftKey) && e.key !== 'Enter') {
      return;
    }
    const el = e.currentTarget;
    const from = el.selectionStart;
    let insert = '  ';
    if (e.key === 'Enter') {
      const current = el.value.slice(el.value.lastIndexOf('\n', from - 1) + 1, from);
      const indent = /^ */.exec(current)?.[0] ?? '';
      insert = `\n${indent}${/:\s*$/.test(current) || /^\s*- /.test(current) ? '  ' : ''}`;
    }
    e.preventDefault();
    caret.current = { at: from + insert.length };
    onChange(el.value.slice(0, from) + insert + el.value.slice(el.selectionEnd));
    setLine(el.value.slice(0, from).split('\n').length + (e.key === 'Enter' ? 1 : 0));
  };

  return (
    <section className="rb-yaml" aria-label="Runbook file">
      <div className="rb-yaml-bar">
        {status}
        <span className="muted small">Checked as you type. Test asks the hub, which has the last word.</span>
      </div>
      <div className="code" ref={scroller}>
        <div className="code-inner">
          <div className="code-lines" aria-hidden="true">
            {lines.map((l, i) => {
              const n = i + 1;
              const sev = worst.get(n);
              const inStep = step !== undefined && n >= step.line && n <= step.endLine;
              return (
                <div
                  key={n}
                  className={`code-line${n === line ? ' is-cur' : ''}${inStep ? ' is-sel' : ''}${sev === 'error' ? ' is-err' : sev === 'warning' ? ' is-warn' : ''}`}
                >
                  <span className="code-no">{n}</span>
                  <span className="code-text">
                    {l.indent}
                    <span className="y-punct">{l.dash}</span>
                    <span className="y-key">{l.key}</span>
                    <span className="y-punct">{l.sep}</span>
                    {l.parts.map((p, k) => (
                      <span key={k} className={p.cls}>
                        {p.text}
                      </span>
                    ))}
                    <span className="y-com">{l.comment}</span>
                  </span>
                </div>
              );
            })}
          </div>
          <textarea
            ref={area}
            className="code-input"
            aria-label="Runbook file, YAML"
            aria-invalid={invalid}
            wrap="off"
            spellCheck={false}
            autoCapitalize="off"
            autoCorrect="off"
            autoComplete="off"
            value={value}
            onChange={(e) => {
              onChange(e.target.value);
              setLine(e.target.value.slice(0, e.target.selectionStart).split('\n').length);
            }}
            onKeyDown={onKeyDown}
            onKeyUp={readCaret}
            onClick={readCaret}
          />
        </div>
      </div>
      <p className="code-help" aria-live="polite">
        {help ? (
          <>
            <span className="y-key">{help.key}</span>
            <span>{help.text}</span>
          </>
        ) : (
          <span className="muted">Put the caret on a line to see what it means. Tab indents; Enter keeps the indent.</span>
        )}
      </p>
      {a.problems.length > 0 ? (
        <ul className="rb-problems" aria-label="Problems">
          {a.problems.map((p) => (
            <li key={`${String(p.line)}${p.message}`}>
              <button
                type="button"
                className="rb-problem"
                onClick={() => {
                  goTo(p.line);
                }}
              >
                <span className={`pill ${p.severity === 'error' ? 'pill-bad' : 'pill-warn'}`}>
                  {p.severity === 'error' ? 'Problem' : 'Warning'}
                </span>
                <span className="rb-problem-where">line {p.line}</span>
                <span className="rb-problem-msg">{p.message}</span>
              </button>
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  );
}
