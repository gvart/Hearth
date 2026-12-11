import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { deviceOptionLabel } from '../devices.ts';
import type { AutomationDraft } from '../api/ai.ts';
import type { AutomationDryRun, AutomationProblem, PolicyDecision } from '../api/automations.ts';
import { useAutomation, useDryRunAutomation, useSaveAutomation } from '../api/automations.ts';
import { useDevices } from '../api/hooks.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import {
  argFields,
  argValue,
  automationMayRun,
  commandLabel,
  deviceGroups,
  devicesOf,
  instanceIds,
  pluginLabel,
  setArg,
  type ArgField,
  type CommandInfo,
  type PluginSummaryInfo,
} from '../automations/plugincommand.ts';
import type { Device } from '../api/client.ts';
import { literalServices } from '../templates.ts';
import { Combobox } from './ui/Combobox.tsx';
import { ApiError } from '../api/client.ts';
import { classHint, classLabel, classTone } from '../actionclass.ts';
import type {
  AutomationModel,
  Block,
  FieldSpec,
  FieldValue,
  ReadOnlyYaml,
  Section,
  StepBlock,
  StepRef,
} from '../automations/model.ts';
import {
  addStep,
  moveStep,
  newAutomationYaml,
  readAutomation,
  removeStep,
  setField,
  setKey,
  sections,
  setLocal,
  stepSpecs,
} from '../automations/model.ts';
import { readableParts, templatedFields, triggerFields, type TriggerField } from '../automations/placeholders.ts';
import { placeProblems, stepKey, type Placement, type PlacedProblem } from '../automations/problems.ts';
import { idFromName, mayEdit, preflightDue, savedNotice, savedQuietly } from '../automations/session.ts';
import { firstMissing, listWords, missingFields, stepSummary } from '../automations/summary.ts';
import { saveBlockedReason } from '../automations/lastrun.ts';
import { draftKey, dropDraft, keepDraft, readDraft } from '../editordraft.ts';
import { AutomationDraftCard } from './AutomationDraft.tsx';
import { AutomationRuns, DeleteAutomationButton, RunNowButton } from './AutomationRuns.tsx';
import { EditorFormBar } from './EditorFormBar.tsx';
import { runNowBlockedReason } from '../automations/runnow.ts';
import { PreflightBody } from './Preflight.tsx';
import { preflight, preflightHeader } from '../runstatus.ts';
import { dismissFlash, flash } from './ui/flashes.ts';
import { ChannelPicker } from './ChannelPicker.tsx';
import { TemplateText, type TemplateTextHandle } from './TemplateText.tsx';
import { Alert, Badge, Button, DangerRow, DangerZone, PageHeader } from './ui/index.tsx';
import { toast } from './ui/toasts.ts';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';
import { leaveTo } from './ui/leave.ts';

const listRoute = '#/automations';

/**
 * Opens an automation of the hub, or a new one without an id, from a starter template when given.
 * draftName names the unsaved text kept for it in this tab: the template it started from, or "new".
 */
export function AutomationEditor({
  id,
  initial,
  pristine,
  draftName = 'new',
}: {
  id?: string;
  initial?: string;
  /** What counts as unchanged, when it is not initial: a template's file before its answers. */
  pristine?: string;
  draftName?: string;
}) {
  if (id === undefined) {
    const start = initial ?? newAutomationYaml('my-automation');
    return <Editor initial={start} pristine={pristine ?? start} revision="" draftName={draftName} />;
  }
  return <ExistingAutomation id={id} />;
}

function ExistingAutomation({ id }: { id: string }) {
  const automation = useAutomation(id);
  if (automation.isPending) {
    return (
      <main className="content">
        <p className="muted">Loading {id}…</p>
      </main>
    );
  }
  if (automation.isError) {
    return (
      <main className="content">
        <Alert
          type="error"
          header={`Could not load ${id}`}
          action={
            <Button
              onClick={() => {
                void automation.refetch();
              }}
            >
              Retry
            </Button>
          }
        >
          {automation.error.message}
        </Alert>
      </main>
    );
  }
  return (
    <Editor
      id={id}
      initial={automation.data.yaml}
      revision={automation.data.revision}
      problems={automation.data.problems}
      draftName={id}
    />
  );
}

interface EditorProps {
  id?: string;
  initial: string;
  pristine?: string;
  revision: string;
  problems?: AutomationProblem[];
  draftName: string;
}

function Editor({ id, initial, pristine = initial, revision: initialRevision, problems = [], draftName }: EditorProps) {
  const key = draftKey('automation', draftName);
  // Unsaved text this tab kept from before a reload or a slip of the back button.
  const [restored, setRestored] = useState(() => readDraft(key, initial));
  const [source, setSource] = useState(restored?.yaml ?? initial);
  const [saved, setSaved] = useState(pristine);
  // Typed in a field that writes to the file only as it loses the focus: Save is ready for it.
  const [typing, setTyping] = useState(false);
  // A restored draft saves against the revision it started from: a file changed since is refused, not overwritten.
  const [revision, setRevision] = useState(restored && id !== undefined ? restored.revision : initialRevision);
  const [view, setView] = useState<'visual' | 'yaml'>('visual');
  const [editError, setEditError] = useState('');
  const [savedNote, setSavedNote] = useState('');
  const [loadProblems, setLoadProblems] = useState(problems);
  const [dryRunResult, setDryRunResult] = useState<AutomationDryRun | null>(null);
  const [draftProblems, setDraftProblems] = useState<AutomationProblem[]>([]);
  const save = useSaveAutomation();
  const dryRun = useDryRunAutomation();
  // After a save, what policy will decide on each action when it runs: said at once, not at the first run.
  const preflightRun = useDryRunAutomation();
  const read = useMemo(() => readAutomation(source), [source]);
  const dirty = source !== saved;
  const editErrorBox = useRef<HTMLDivElement>(null);
  const leaveGuard = useLeaveGuard(dirty, () => {
    dropDraft(key);
  });

  // The field that was refused may be far below this message.
  useEffect(() => {
    if (editError) {
      editErrorBox.current?.scrollIntoView({ block: 'center' });
    }
  }, [editError]);

  // Every change is kept for this tab until it is saved or discarded.
  useEffect(() => {
    if (dirty) {
      keepDraft(key, { yaml: source, revision });
    } else {
      dropDraft(key);
    }
  }, [key, dirty, source, revision]);

  /** Every change of the file goes here: what was checked no longer holds. */
  const change = (next: string) => {
    // A save in flight is of the file as it was sent.
    if (!mayEdit(save.isPending)) {
      return;
    }
    setSource(next);
    setDryRunResult(null);
    setDraftProblems([]);
    setSavedNote('');
    setEditError('');
    save.reset();
    dryRun.reset();
  };

  const edit = (fn: (current: string) => string) => {
    try {
      change(fn(source));
    } catch (err) {
      setEditError(err instanceof Error ? err.message : String(err));
    }
  };

  const discardRestored = () => {
    setRestored(null);
    setRevision(initialRevision);
    change(pristine);
    setTyping(false);
    dropDraft(key);
  };

  /** A draft from the model replaces the file, unsaved; a valid one is tested at once. */
  const applyDraft = (d: AutomationDraft) => {
    change(d.yaml);
    setDraftProblems(d.problems);
    setView(d.valid ? 'visual' : 'yaml');
    if (d.valid) {
      dryRun.mutate({ id, yaml: d.yaml, revision }, { onSuccess: setDryRunResult });
    }
  };

  const body = { id, yaml: source, revision };
  const runTest = () => {
    setSavedNote('');
    dryRun.mutate(body, { onSuccess: setDryRunResult });
  };
  const runSave = () => {
    // Save is enabled once something is typed, while the file may still be clean: a field
    // being typed in writes to the file only as this click takes the focus from it.
    if (!dirty && id !== undefined) {
      toast('No changes to save');
      return;
    }
    setSavedNote('');
    save.mutate(body, {
      onSuccess: (res) => {
        setSaved(source);
        setTyping(false);
        setRestored(null);
        setLoadProblems([]);
        setRevision(res.revision);
        setDryRunResult(null);
        dropDraft(key);
        toast('Automation saved');
        // As the Test button does (decisions audited as dry runs), only when the actions changed;
        // the flash outlives the page change of a first save.
        if (preflightDue(res.id, source)) {
          void preflightRun
            .mutateAsync({ id: res.id, yaml: source, revision: res.revision })
            .then((r) => {
              const checks = preflight(
                r.actions.map((a) => ({
                  label: `${stepSpecs.actions[a.type]?.label ?? a.type}${a.target ? ` on ${a.target}` : ''}`,
                  decision: a.decision,
                  reason: a.reason,
                })),
              );
              const header = preflightHeader(checks, 'automation');
              if (header) {
                flash({
                  id: 'preflight-automation',
                  scope: `#/automations/edit/${encodeURIComponent(res.id)}`,
                  type: checks.denied.length > 0 ? 'warning' : 'info',
                  header,
                  content: <PreflightBody preflight={checks} what="automation" />,
                });
              } else {
                // An earlier save's warning no longer holds.
                dismissFlash('preflight-automation');
              }
            })
            .catch(() => undefined);
        }
        // What still has to happen for it to run stays on the page.
        if (!savedQuietly(res)) {
          setSavedNote(savedNotice(res));
        }
        if (id === undefined) {
          leaveTo(`#/automations/edit/${encodeURIComponent(res.id)}`);
        }
      },
      onError: (err) => {
        // The test puts each problem where it is.
        if (err instanceof ApiError && err.code === 'invalid') {
          runTest();
        }
      },
    });
  };

  const busy = save.isPending || dryRun.isPending;
  const yamlOnly = !read.ok && read.yamlOnly === true ? read.problems[0]?.message : undefined;
  const shownView = yamlOnly === undefined ? view : 'yaml';
  // The hub's problems with the file, put on the steps and fields in the visual view.
  const hubProblems = [...(dryRunResult?.problems ?? []), ...draftProblems, ...(dirty ? [] : loadProblems)];
  const placement = read.ok && shownView === 'visual' ? placeProblems(read.model, hubProblems) : null;
  const invalidSave = save.error instanceof ApiError && save.error.code === 'invalid';

  // Why Save is off, said on hover, on focus and to a screen reader; a new file is ready as it stands.
  const saveReason = saveBlockedReason({
    busy,
    isNew: id === undefined,
    changed: dirty || typing,
    // Only the visual form blocks on it; in YAML the hub validates and it is a warning.
    missing: shownView === 'visual' && read.ok ? firstMissing(read.model) : undefined,
  });
  const missingWarning = shownView === 'yaml' && read.ok ? firstMissing(read.model) : undefined;
  // Called by its name; its id is the small print.
  const name = read.ok ? read.model.description : '';
  const shownId = read.ok ? read.model.id : id;
  const manual = read.ok ? read.model.blocks.triggers.some((b) => b.kind === 'step' && b.type === 'manual') : undefined;
  // A run uses the file as saved; unsaved, it is what is on screen.
  const runReason = runNowBlockedReason({
    saved: id !== undefined,
    dirty: dirty || typing,
    busy,
    invalid: loadProblems.length > 0,
    manual,
  });
  return (
    <main
      className="content auto-editor"
      onInput={() => {
        setTyping(true);
      }}
    >
      <PageHeader
        title={name || (id === undefined ? 'New automation' : shownId) || 'Automation'}
        info="automations"
        description={
          <span aria-live="polite">
            {shownId ? <span className="mono">{shownId}</span> : null}
            {shownId ? ' · ' : ''}
            {id === undefined ? 'not saved yet' : dirty ? 'unsaved changes' : 'saved'}
          </span>
        }
        actions={
          <>
            {id !== undefined ? (
              <RunNowButton
                id={id}
                revision={revision}
                name={name}
                disabledReason={runReason}
                onViewRuns={() => {
                  document.getElementById('automation-runs')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
                }}
              />
            ) : null}
            {id !== undefined && manual === false ? (
              <Button
                disabledReason={busy ? 'Wait for the save or the test to finish.' : undefined}
                title="Adds the trigger to the triggers below. Save, and Run now starts it."
                onClick={() => {
                  edit((s) => addStep(s, 'triggers', 'manual'));
                }}
              >
                Add a Run by hand trigger
              </Button>
            ) : null}
            <div className="range-picker auto-view" role="group" aria-label="Editor view">
              {(['visual', 'yaml'] as const).map((v) => (
                <button
                  key={v}
                  type="button"
                  className="range-option"
                  aria-pressed={shownView === v}
                  disabled={v === 'visual' && yamlOnly !== undefined}
                  onClick={() => {
                    setView(v);
                  }}
                >
                  {v === 'visual' ? 'Visual' : 'YAML'}
                </button>
              ))}
            </div>
          </>
        }
      />

      {restored ? (
        <div className="notice restored-note" role="status">
          <span>Restored your unsaved draft.</span>
          <button type="button" className="btn btn-small btn-ghost" onClick={discardRestored}>
            Discard it
          </button>
        </div>
      ) : null}
      {id === undefined ? <AutomationDraftCard disabled={busy} onDraft={applyDraft} /> : null}
      {placement === null && draftProblems.length > 0 ? (
        <Problems title="The hub does not accept this draft yet" problems={draftProblems} />
      ) : null}
      {placement === null && loadProblems.length > 0 && !dirty ? (
        <Problems title="The hub cannot load this file" problems={loadProblems} />
      ) : null}
      {placement && placement.general.length > 0 && !dryRunResult ? (
        <PlacedSummary placement={placement} title="The hub does not accept this automation yet" />
      ) : null}
      {yamlOnly !== undefined ? (
        <div className="error-box" role="alert">
          <strong>This file opens in the YAML view only</strong>
          {yamlOnly}
        </div>
      ) : null}
      {editError ? (
        <div ref={editErrorBox} className="error-box" role="alert">
          That edit was not applied: {editError}
        </div>
      ) : null}
      {save.isPending ? (
        <p className="notice" role="status">
          Saving. If policy holds this for approval, it finishes once someone approves it on the Approvals page.
        </p>
      ) : null}
      {save.isError && !(invalidSave && (dryRun.isPending || dryRunResult)) ? (
        <div className="error-box" role="alert">
          Not saved: {save.error.message}
        </div>
      ) : null}
      {dryRun.isError ? (
        <div className="error-box" role="alert">
          The test failed: {dryRun.error.message}
        </div>
      ) : null}
      {savedNote ? (
        <p className="notice" role="status">
          {savedNote}
        </p>
      ) : null}
      {dryRunResult ? <AutomationTestResult result={dryRunResult} placement={placement} notSaved={invalidSave} /> : null}

      <fieldset className="auto-lock" disabled={!mayEdit(save.isPending)}>
        {shownView === 'yaml' ? (
          <YamlView source={source} problems={read.ok || read.yamlOnly ? [] : read.problems} onChange={change} />
        ) : read.ok ? (
          <VisualView
            model={read.model}
            isNew={id === undefined}
            saved={id !== undefined && !dirty}
            edit={edit}
            placement={placement}
          />
        ) : (
          <>
            <Problems title="This YAML cannot be shown visually" problems={read.problems} />
            <button
              type="button"
              className="btn"
              onClick={() => {
                setView('yaml');
              }}
            >
              Fix it in YAML
            </button>
          </>
        )}
      </fieldset>
      {id !== undefined ? <AutomationRuns id={id} written={read.ok ? writtenOf(read.model) : { triggers: [], actions: [] }} /> : null}
      {id !== undefined ? (
        <DangerZone>
          <DangerRow title="Delete this automation" action={<DeleteAutomationButton id={id} disabled={busy} />}>
            Every hub stops running it within seconds; its run history stays.
          </DangerRow>
        </DangerZone>
      ) : null}
      <EditorFormBar
        label="Save, test or leave this automation"
        cancelHref={listRoute}
        onTest={runTest}
        testTitle="Asks the hub whether it accepts this automation and what policy decides. Nothing is saved or run."
        testReason={busy ? 'Wait for the save or the test to finish.' : undefined}
        testing={dryRun.isPending}
        note={saveReason && !busy ? saveReason : missingWarning ? `${missingWarning}. The hub will check it on Save.` : undefined}
        onSave={runSave}
        saveReason={saveReason}
        saving={save.isPending}
      />
      {leaveGuard}
    </main>
  );
}

/** The automation's triggers and actions as written, for its runs to name their steps by. */
function writtenOf(model: AutomationModel) {
  const steps = (blocks: Block[]) =>
    // A read-only step keeps its place: an id the hub makes up counts steps by position.
    blocks.map((b) => (b.kind === 'step' ? { id: b.id, type: b.type, values: b.values } : { id: '', type: '', values: {} }));
  return { triggers: steps(model.blocks.triggers), actions: steps(model.blocks.actions) };
}

/** Problems with their lines: the YAML view's, where a line is how you find them. */
function Problems({ title, problems }: { title: string; problems: AutomationProblem[] }) {
  return (
    <div className="error-box" role="alert">
      <strong>{title}</strong>
      <ul className="auto-problems">
        {problems.map((p) => (
          <li key={`${String(p.line)}:${p.message}`}>
            {p.line > 0 ? `Line ${String(p.line)}: ` : ''}
            {p.message}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** How many problems the visual view marks on its steps, and those it has nowhere to put. */
function PlacedSummary({ placement, title }: { placement: Placement; title: string }) {
  const onSteps =
    Object.values(placement.steps).reduce((n, list) => n + list.length, 0) + placement.about.length;
  return (
    <div className="error-box" role="alert">
      <strong>{title}</strong>
      {placement.general.length > 0 ? (
        <ul className="auto-problems">
          {placement.general.map((m) => (
            <li key={m}>{m}</li>
          ))}
        </ul>
      ) : null}
      {onSteps > 0 ? (
        <span>
          {onSteps === 1 ? 'One problem is' : `${String(onSteps)} problems are`} marked on the form below.
        </span>
      ) : null}
    </div>
  );
}

function YamlView({
  source,
  problems,
  onChange,
}: {
  source: string;
  problems: AutomationProblem[];
  onChange: (next: string) => void;
}) {
  return (
    <>
      {problems.length > 0 ? <Problems title="This YAML does not parse" problems={problems} /> : null}
      <label className="field">
        Automation file
        <textarea
          className="auto-yaml"
          value={source}
          rows={Math.min(32, Math.max(14, source.split('\n').length + 1))}
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          wrap="off"
          onChange={(e) => {
            onChange(e.target.value);
          }}
        />
      </label>
    </>
  );
}

type Edit = (fn: (current: string) => string) => void;

/** What started a run, by trigger: what an action's text may include. */
type Triggers = { type: string; batch?: boolean }[];

const sectionInfo: Record<Section, { title: string; hint: string; noun: string; empty: string }> = {
  triggers: { title: 'When', hint: 'Any one of these starts it.', noun: 'trigger', empty: 'Nothing starts it yet.' },
  conditions: { title: 'Only if', hint: 'All of these must hold, or the run is skipped.', noun: 'condition', empty: '' },
  actions: {
    title: 'Then do',
    hint: 'In order. The first failure or denial ends the run.',
    noun: 'action',
    empty: 'It does nothing yet.',
  },
};

/**
 * A section with no step types and nothing in the file: Only if, until the hub has a condition type.
 * It is not shown, so the editor offers nothing the hub cannot do.
 */
function unused(section: Section, model: AutomationModel): boolean {
  return Object.keys(stepSpecs[section]).length === 0 && model.blocks[section].length === 0 && !model.rawSections[section];
}

/** The one step card that is open, if any. */
type OpenStep = { section: Section; index: number } | null;

function VisualView({
  model,
  isNew,
  saved,
  edit,
  placement,
}: {
  model: AutomationModel;
  isNew: boolean;
  /** Saved with no change since: Run now runs what the form shows. */
  saved: boolean;
  edit: Edit;
  placement: Placement | null;
}) {
  const [open, setOpen] = useState<OpenStep>(null);
  const triggers: Triggers = model.blocks.triggers.flatMap((b) =>
    b.kind === 'step' ? [{ type: b.type, batch: b.values.batch === true }] : [],
  );

  // A test that found problems opens the first step that has one.
  const [shownPlacement, setShownPlacement] = useState(placement);
  if (shownPlacement !== placement) {
    setShownPlacement(placement);
    const first = sections
      .flatMap((section) => model.blocks[section].map((b) => ({ section, index: b.index })))
      .find((s) => (placement?.steps[stepKey(s.section, s.index)]?.length ?? 0) > 0);
    if (first) {
      setOpen(first);
    }
  }

  return (
    <div className="auto-visual">
      <AboutCard model={model} isNew={isNew} edit={edit} problems={placement?.about ?? []} />
      <ol className="auto-flow">
        {sections.filter((section) => !unused(section, model)).map((section) => (
          <li key={section}>
            <SectionView
              section={section}
              model={model}
              edit={edit}
              open={open}
              setOpen={setOpen}
              placement={placement}
              triggers={triggers}
              saved={saved}
            />
          </li>
        ))}
      </ol>
    </div>
  );
}

/** Its name up front; its id, how runs overlap and where it runs behind More options. */
function AboutCard({
  model,
  isNew,
  edit,
  problems,
}: {
  model: AutomationModel;
  isNew: boolean;
  edit: Edit;
  problems: PlacedProblem[];
}) {
  const errorOf = (key: string) => problems.find((p) => p.field === key)?.message;
  const idError = errorOf('id');
  const [more, setMore] = useState(model.local || model.mode !== '' || idError !== undefined);
  // A new automation's id follows its name until it is changed by hand.
  const [idTouched, setIdTouched] = useState(false);
  if (idError !== undefined && !more) {
    setMore(true);
  }
  return (
    <section className="auto-card" aria-label="About this automation">
      <div className="auto-about">
        <TextField
          label="Name"
          value={model.description}
          help="What it does, in a few words. The list of automations shows it."
          error={errorOf('description')}
          onCommit={(v) => {
            const id = idFromName(v);
            edit((s) => {
              const named = setKey(s, null, 'description', v);
              return isNew && !idTouched && id !== '' ? setKey(named, null, 'id', id) : named;
            });
          }}
        />
      </div>
      <details
        className="auto-more"
        open={more}
        onToggle={(e) => {
          setMore(e.currentTarget.open);
        }}
      >
        <summary>More options</summary>
        <div className="auto-more-body">
          <div className="auto-fields">
            {isNew ? (
              <TextField
                label="Id"
                value={model.id}
                required
                mono
                help="Names its file and its runs. Made from the name until you change it: lowercase letters, digits, - and _."
                error={idError}
                onCommit={(v) => {
                  setIdTouched(true);
                  edit((s) => setKey(s, null, 'id', v));
                }}
              />
            ) : null}
            <SelectField
              label="While a run is in progress"
              value={model.mode}
              options={['single', 'queued', 'restart']}
              emptyLabel="Default (single)"
              help="single skips a new start, queued runs it next, restart stops the run and starts again."
              error={errorOf('mode')}
              onChange={(v) => {
                edit((s) => setKey(s, null, 'mode', v));
              }}
            />
          </div>
          <label className="auto-check">
            <input
              type="checkbox"
              checked={model.local}
              onChange={(e) => {
                edit((s) => setLocal(s, e.target.checked));
              }}
            />
            Run on the device (works when the hub is down)
          </label>
          {model.local ? <LocalNote model={model} /> : null}
        </div>
      </details>
      {model.extras.map((e) => (
        <ReadOnly key={e.yaml} part={e} />
      ))}
    </section>
  );
}

/** The first protocol minor version whose agents run local automations. */
const localRulesMinor = 12;

/** What running on the device means, and whether the device's agent can. */
function LocalNote({ model }: { model: AutomationModel }) {
  const devices = useDevices();
  const first = model.blocks.triggers[0];
  const from = first?.kind === 'step' && typeof first.values.from === 'string' ? first.values.from : '';
  const device = from
    ? devices.data?.find((d) => d.id === from || d.name === from || d.hostname.toLowerCase() === from.toLowerCase())
    : undefined;
  const minor = device?.facts.protocol_minor ?? 0;
  return (
    <div className="auto-local small">
      <p className="muted">
        The device in the checks&apos; <strong>From device</strong> runs it itself and reports its runs when it
        reaches a hub again; the hub stops watching it. Only HTTP, TCP and DNS checks from that device can trigger
        it, and it can only restart a service on that device or run a check from it.
      </p>
      {!from ? <p className="error">Set From device on its checks.</p> : null}
      {device && minor < localRulesMinor ? (
        <p className="error" role="alert">
          The agent of {device.name} is too old to run automations itself: upgrade it. Until then the automation
          does not run.
        </p>
      ) : null}
    </div>
  );
}

function SectionView({
  section,
  model,
  edit,
  open,
  setOpen,
  placement,
  triggers,
  saved,
}: {
  section: Section;
  model: AutomationModel;
  edit: Edit;
  open: OpenStep;
  setOpen: (o: OpenStep) => void;
  placement: Placement | null;
  triggers: Triggers;
  saved: boolean;
}) {
  const info = sectionInfo[section];
  const types = Object.keys(stepSpecs[section]);
  const focus = useRef<string | null>(null);
  const blocks = model.blocks[section];
  const raw = model.rawSections[section];
  const addId = `auto-add-${section}`;

  // Keeps the keyboard on the step that moved, or on Add after a removal.
  useEffect(() => {
    if (focus.current !== null) {
      document.getElementById(focus.current)?.focus();
      focus.current = null;
    }
  });

  return (
    <section className="auto-section" aria-labelledby={`auto-${section}`}>
      <header className="auto-section-head">
        <h2 id={`auto-${section}`}>{info.title}</h2>
        <p className="muted small">{info.hint}</p>
      </header>
      {raw ? <ReadOnly part={raw} /> : null}
      {blocks.length > 0 ? (
        <ol className="auto-steps">
          {blocks.map((block) => (
            <li key={block.index}>
              <StepView
                block={block}
                section={section}
                count={blocks.length}
                edit={edit}
                expanded={open?.section === section && open.index === block.index}
                setExpanded={(on, index = block.index) => {
                  setOpen(on ? { section, index } : null);
                }}
                onFocus={(target) => {
                  focus.current = target;
                }}
                addId={addId}
                problems={placement?.steps[stepKey(section, block.index)] ?? []}
                triggers={triggers}
                saved={saved}
              />
            </li>
          ))}
        </ol>
      ) : !raw && info.empty ? (
        <p className="muted small auto-empty">{info.empty}</p>
      ) : null}
      {raw ? null : types.length > 0 ? (
        <AddStep
          id={addId}
          section={section}
          types={types}
          onAdd={(type) => {
            edit((s) => addStep(s, section, type));
            setOpen({ section, index: blocks.length });
          }}
        />
      ) : null}
    </section>
  );
}

/** "Add trigger": a button that opens the kinds of step to pick from, in place. */
function AddStep({
  id,
  section,
  types,
  onAdd,
}: {
  id: string;
  section: Section;
  types: string[];
  onAdd: (type: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const noun = sectionInfo[section].noun;
  const menuId = `${id}-menu`;
  return (
    <div
      className="auto-add"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          e.stopPropagation();
          setOpen(false);
          document.getElementById(id)?.focus();
        }
      }}
    >
      <button
        id={id}
        type="button"
        className="btn btn-small auto-add-btn"
        aria-expanded={open}
        aria-controls={menuId}
        onClick={() => {
          setOpen(!open);
        }}
      >
        <span aria-hidden="true">+</span> Add {noun}
      </button>
      {open ? (
        <div id={menuId} className="auto-add-menu" role="group" aria-label={`Kinds of ${noun}`}>
          {types.map((t) => (
            <button
              key={t}
              type="button"
              className="auto-add-option"
              onClick={() => {
                setOpen(false);
                onAdd(t);
              }}
            >
              {stepSpecs[section][t]?.label ?? t}
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function StepView({
  block,
  section,
  count,
  edit,
  expanded,
  setExpanded,
  onFocus,
  addId,
  problems,
  triggers,
  saved,
}: {
  block: Block;
  section: Section;
  count: number;
  edit: Edit;
  expanded: boolean;
  setExpanded: (on: boolean, index?: number) => void;
  onFocus: (id: string) => void;
  addId: string;
  problems: PlacedProblem[];
  triggers: Triggers;
  saved: boolean;
}) {
  const { index } = block;
  const position = `${sectionInfo[section].noun} ${String(index + 1)}`;
  const title = block.kind === 'step' ? block.spec.label : 'Read-only step';
  const plugins = usePluginSummaries(block.kind === 'step' && block.type === 'plugin_command');
  const summary =
    block.kind !== 'step'
      ? 'Kept as written; change it in the YAML view.'
      : block.type === 'manual'
        ? `Starts only when run by hand: Run now, at the top of this page${saved ? '' : ', once saved'}`
        : stepSummary(block, plugins);
  const missing = block.kind === 'step' ? missingFields(block) : [];
  const buttonId = (dir: string, i: number) => `auto-${section}-${String(i)}-${dir}`;
  const bodyId = `auto-${section}-${String(index)}-body`;
  // A problem about a field the form shows goes under that field; any other, at the top of the step.
  const fieldKeys = block.kind === 'step' ? block.spec.fields.map((f) => f.key) : [];
  const onStep = problems.filter((p) => p.field === undefined || !fieldKeys.includes(p.field));
  const move = (delta: -1 | 1, dir: string) => {
    edit((s) => moveStep(s, section, index, delta));
    const next = index + delta;
    setExpanded(true, next);
    // At the end of the list the button is disabled: use the other one.
    const edge = next === 0 || next === count - 1;
    onFocus(buttonId(edge ? (dir === 'up' ? 'down' : 'up') : dir, next));
  };

  return (
    <article
      className={`auto-step${expanded ? ' is-open' : ''}${problems.length > 0 ? ' has-problem' : ''}`}
      aria-label={`${title}, ${position}`}
    >
      <button
        type="button"
        className="auto-step-head"
        aria-expanded={expanded}
        aria-controls={bodyId}
        onClick={() => {
          setExpanded(!expanded);
        }}
      >
        {section === 'actions' ? (
          <span className="auto-step-no" aria-hidden="true">
            {index + 1}
          </span>
        ) : null}
        <span className="auto-step-main">
          <span className="auto-step-title">{title}</span>
          <span className="auto-step-sum">
            <Readable text={summary} triggers={triggers} />
          </span>
        </span>
        {problems.length > 0 ? (
          <Badge tone="danger">{problems.length === 1 ? '1 problem' : `${String(problems.length)} problems`}</Badge>
        ) : missing.length > 0 ? (
          <Badge tone="warn">Missing {listWords(missing)}</Badge>
        ) : block.kind === 'raw' ? (
          <Badge>Read-only</Badge>
        ) : null}
        <span className="auto-step-chevron" aria-hidden="true" />
      </button>
      {expanded ? (
        <div id={bodyId} className="auto-step-body">
          {onStep.length > 0 ? (
            <ul className="auto-step-problems error" role="alert">
              {onStep.map((p) => (
                <li key={p.message}>{p.message}</li>
              ))}
            </ul>
          ) : null}
          {block.kind === 'raw' ? (
            <ReadOnly part={block} />
          ) : (
            <StepFields block={block} section={section} edit={edit} problems={problems} triggers={triggers} />
          )}
          <div className="auto-step-tools">
            <button
              id={buttonId('up', index)}
              type="button"
              className="btn btn-small btn-ghost"
              disabled={index === 0}
              aria-label={`Move ${position} up`}
              onClick={() => {
                move(-1, 'up');
              }}
            >
              ↑ Up
            </button>
            <button
              id={buttonId('down', index)}
              type="button"
              className="btn btn-small btn-ghost"
              disabled={index === count - 1}
              aria-label={`Move ${position} down`}
              onClick={() => {
                move(1, 'down');
              }}
            >
              ↓ Down
            </button>
            <button
              type="button"
              className="btn btn-small btn-ghost auto-remove"
              aria-label={`Remove ${position}`}
              onClick={() => {
                edit((s) => removeStep(s, section, index));
                setExpanded(false);
                onFocus(addId);
              }}
            >
              Remove
            </button>
          </div>
        </div>
      ) : null}
    </article>
  );
}

function StepFields({
  block,
  section,
  edit,
  problems,
  triggers,
}: {
  block: StepBlock;
  section: Section;
  edit: Edit;
  problems: PlacedProblem[];
  triggers: Triggers;
}) {
  const ref: StepRef = { section, index: block.index };
  const [more, setMore] = useState(
    block.id !== '' || block.description !== '' || (block.type === 'plugin_command' && Array.isArray(block.values.args) && block.values.args.length > 0),
  );
  const templated = section === 'actions' ? (templatedFields[block.type] ?? []) : [];
  const insertable = templated.length > 0 ? triggerFields(triggers) : [];
  // A plugin command is picked, not typed: its plugin, then its command and device, then its arguments.
  const pluginCommand = section === 'actions' && block.type === 'plugin_command';
  const argsField = block.spec.fields.find((f) => f.key === 'args');
  const [argsAsLines, setArgsAsLines] = useState(false);
  // Fields the pickers do not draw (a plugin command's later keys, such as an instance) stay plain fields.
  const otherFields = pluginCommand
    ? block.spec.fields.filter((f) => !pickedKeys.has(f.key))
    : block.spec.fields;
  return (
    <>
      {pluginCommand ? (
        <PluginCommandFields
          block={block}
          edit={edit}
          refOf={ref}
          problems={problems}
          triggers={triggers}
          onArgsAsLines={setArgsAsLines}
        />
      ) : null}
      {pluginCommand && otherFields.length === 0 ? null : otherFields.length > 0 ? (
        <div className="auto-fields">
          {otherFields.map((field) => (
            <FieldInput
              key={field.key}
              field={field}
              stepType={section === 'actions' ? block.type : ''}
              pick={devicePick(section, block.type, field.key)}
              deviceOfStep={typeof block.values.device === 'string' ? block.values.device : ''}
              value={block.values[field.key]}
              shadowed={block.extras.some((e) => e.yaml.startsWith(`${field.key}:`))}
              error={problems.find((p) => p.field === field.key)?.message}
              insertable={templated.includes(field.key) ? insertable : []}
              triggers={triggers}
              onChange={(v) => {
                edit((s) => setField(s, ref, field, v));
              }}
            />
          ))}
        </div>
      ) : (
        <p className="muted small">Nothing to set up.</p>
      )}
      {block.extras.map((e) => (
        <ReadOnly key={e.yaml} part={e} />
      ))}
      <details
        className="auto-more"
        open={more}
        onToggle={(e) => {
          setMore(e.currentTarget.open);
        }}
      >
        <summary>More options</summary>
        <div className="auto-fields auto-more-body">
          {pluginCommand && argsAsLines && argsField ? (
            // Arguments the form cannot draw: as lines, name: value, the way the file holds them.
            <FieldInput
              field={{ ...argsField, help: 'One per line, as name: value. The command says which it takes.' }}
              stepType={block.type}
              deviceOfStep=""
              value={block.values.args}
              shadowed={block.extras.some((e) => e.yaml.startsWith('args:'))}
              error={problems.find((p) => p.field === 'args')?.message}
              insertable={[]}
              triggers={triggers}
              onChange={(v) => {
                edit((s) => setField(s, ref, argsField, v));
              }}
            />
          ) : null}
          <TextField
            label="Step id"
            value={block.id}
            mono
            help="Names the step in runs and the audit log. Optional."
            onCommit={(v) => {
              edit((s) => setKey(s, ref, 'id', v));
            }}
          />
          <TextField
            label="Note"
            value={block.description}
            help="For whoever reads the file. Optional."
            onCommit={(v) => {
              edit((s) => setKey(s, ref, 'description', v));
            }}
          />
        </div>
      </details>
    </>
  );
}

/** The plugin command keys the pickers set; any other key in its schema is a plain field. */
const pickedKeys = new Set(['plugin', 'command', 'instance', 'device', 'args']);

/** The name a plugin's ui gives it in the navigation, if it declares one. */
function navTitle(ui: unknown): string | undefined {
  const nav = ui && typeof ui === 'object' ? (ui as { nav?: unknown }).nav : undefined;
  const label = nav && typeof nav === 'object' ? (nav as { label?: unknown }).label : undefined;
  return typeof label === 'string' && label.trim() !== '' ? label.trim().slice(0, 40) : undefined;
}

/** The hub's plugins as a plugin command step's summary names them; undefined until they load, or when off. */
function usePluginSummaries(enabled: boolean): PluginSummaryInfo[] | undefined {
  const plugins = usePlugins(enabled).data?.plugins;
  const views = usePluginViews().data?.plugins;
  return useMemo(
    () =>
      plugins?.map((p) => ({
        name: p.name,
        title: navTitle(views?.find((v) => v.name === p.name)?.ui),
        commands: p.commands,
        devices: p.devices,
      })),
    [plugins, views],
  );
}

/**
 * "Run a plugin command" as pickers: the plugin by its name, then one of its commands by what it does
 * and its risk, then one of its devices by name (grouped by instance when it has several), then the
 * command's arguments as a form when its manifest declares their schema. Each writes the same keys
 * the file always had: plugin, command, device (the plugin's device id) and args. A value the hub's
 * plugins do not have is kept and shown as written; a device may be a template.
 */
function PluginCommandFields({
  block,
  edit,
  refOf,
  problems,
  triggers,
  onArgsAsLines,
}: {
  block: StepBlock;
  edit: Edit;
  refOf: { section: Section; index: number };
  problems: PlacedProblem[];
  triggers: Triggers;
  onArgsAsLines: (lines: boolean) => void;
}) {
  const plugins = usePlugins();
  const views = usePluginViews();
  const ids = { plugin: useId(), command: useId(), instance: useId(), device: useId() };
  const specOf = (key: string) => block.spec.fields.find((f) => f.key === key);
  const text = (key: string) => (typeof block.values[key] === 'string' ? block.values[key] : '');
  const errorOf = (key: string) => problems.find((p) => p.field === key)?.message;
  const shadowed = (key: string) => block.extras.some((e) => e.yaml.startsWith(`${key}:`));
  /** Sets fields together: one edit, so each sees the others. */
  const set = (values: Record<string, FieldValue | undefined>) => {
    edit((source) =>
      Object.entries(values).reduce((s, [key, v]) => {
        const spec = specOf(key);
        return spec ? setField(s, refOf, spec, v) : s;
      }, source),
    );
  };
  const plugin = text('plugin');
  const command = text('command');
  const device = text('device');
  const list = plugins.data?.plugins ?? [];
  const current = list.find((p) => p.name === plugin);
  const commands = (current?.commands ?? []) as CommandInfo[];
  const cmd = commands.find((c) => c.name === command);
  const fields = cmd ? argFields(cmd.args) : undefined;
  const args = Array.isArray(block.values.args) ? (block.values.args as [string, string][]) : [];
  // Arguments the form draws no field for are kept as lines under More options.
  const asLines = !fields || args.some(([k]) => !fields.some((f) => f.name === k));
  useEffect(() => {
    onArgsAsLines(asLines);
  }, [asLines, onArgsAsLines]);
  const title = (name: string) => navTitle(views.data?.plugins.find((v) => v.name === name)?.ui);
  const instance = text('instance');
  // An instance is picked only for a plugin of several, and narrows its devices to that instance's.
  const instances = instanceIds(current);
  const pickInstance = instances.length > 1 || (instance !== '' && !instances.includes(instance));
  const groups = deviceGroups(devicesOf(current?.devices ?? [], pickInstance ? instance : ''));
  const deviceKnown = groups.some((g) => g.devices.some((d) => d.id === device));
  const loading = plugins.isPending;

  return (
    <div className="auto-fields">
      {shadowed('plugin') ? null : (
        <div className="field">
          <label htmlFor={ids.plugin}>Plugin</label>
          <select
            id={ids.plugin}
            value={plugin}
            required
            aria-invalid={plugin === '' || errorOf('plugin') !== undefined}
            aria-describedby={`${ids.plugin}-hint`}
            onChange={(e) => {
              const next = list.find((p) => p.name === e.target.value);
              // A command or device of another plugin means nothing to this one.
              set({
                plugin: e.target.value,
                command: next?.commands.some((c) => c.name === command) ? command : undefined,
                instance: instanceIds(next).includes(instance) ? instance : undefined,
                device: next?.devices.some((d) => d.id === device) || device.includes('{{') ? device : undefined,
              });
            }}
          >
            <option value="" disabled>
              {loading ? 'Loading plugins…' : list.length === 0 ? 'No plugins on this hub' : 'Choose a plugin…'}
            </option>
            {plugin !== '' && !current ? (
              <option value={plugin}>{loading ? plugin : `${plugin} (not installed)`}</option>
            ) : null}
            {list.map((p) => (
              <option key={p.name} value={p.name}>
                {pluginLabel(p.name, title(p.name))}
              </option>
            ))}
          </select>
          <Hint
            id={`${ids.plugin}-hint`}
            help={list.length === 0 && !loading ? 'Install one under Settings, Plugins.' : undefined}
            missing={plugin === ''}
            error={errorOf('plugin')}
          />
        </div>
      )}
      {shadowed('command') ? null : (
        <div className="field">
          <label htmlFor={ids.command}>Command</label>
          <select
            id={ids.command}
            value={command}
            required
            disabled={plugin === '' && command === ''}
            aria-invalid={command === '' || errorOf('command') !== undefined}
            aria-describedby={`${ids.command}-hint`}
            onChange={(e) => {
              set({ command: e.target.value });
            }}
          >
            <option value="" disabled>
              {plugin === '' ? 'Choose a plugin first' : 'Choose a command…'}
            </option>
            {command !== '' && !cmd ? (
              <option value={command}>{loading ? command : `${command} (not declared)`}</option>
            ) : null}
            {commands.map((c) => (
              <option key={c.name} value={c.name} disabled={!automationMayRun(c) && c.name !== command}>
                {commandLabel(c)} · {classLabel(c.class)}
                {automationMayRun(c) ? '' : ' · not for automations'}
              </option>
            ))}
          </select>
          <span id={`${ids.command}-hint`} className={command === '' || errorOf('command') ? 'error auto-hint' : 'muted auto-hint'}>
            {errorOf('command') ?? (command === '' ? 'Required.' : null)}
            {cmd && !errorOf('command') ? (
              <>
                <span className={`pill ${classTone(cmd.class)}`} title={classHint(cmd.class)}>
                  {classLabel(cmd.class)}
                </span>{' '}
                The plugin&apos;s manifest sets its action class; policy decides on it when the automation runs.
              </>
            ) : null}
          </span>
        </div>
      )}
      {shadowed('instance') || !pickInstance ? null : (
        <div className="field">
          <label htmlFor={ids.instance}>Connection</label>
          <select
            id={ids.instance}
            value={instance}
            required
            aria-invalid={instance === '' || errorOf('instance') !== undefined}
            aria-describedby={`${ids.instance}-hint`}
            onChange={(e) => {
              const next = e.target.value;
              // A device of another instance is not this one's.
              const keep = device.includes('{{') || devicesOf(current?.devices ?? [], next).some((d) => d.id === device);
              set({ instance: next === '' ? undefined : next, device: keep ? device : undefined });
            }}
          >
            <option value="" disabled>
              Choose a connection…
            </option>
            {instance !== '' && !instances.includes(instance) ? (
              <option value={instance}>{loading ? instance : `${instance} (not found)`}</option>
            ) : null}
            {instances.map((id) => (
              <option key={id} value={id}>
                {id}
              </option>
            ))}
          </select>
          <Hint
            id={`${ids.instance}-hint`}
            help="The plugin has several connections: the command goes to this one."
            missing={instance === ''}
            error={errorOf('instance')}
          />
        </div>
      )}
      {shadowed('device') ? null : device.includes('{{') ? (
        <TextField
          label="Device"
          value={device}
          mono
          help="A template, filled in when it runs."
          error={errorOf('device')}
          triggers={triggers}
          onCommit={(v) => {
            set({ device: v });
          }}
        />
      ) : (
        <div className="field">
          <label htmlFor={ids.device}>Device</label>
          <select
            id={ids.device}
            value={device}
            disabled={plugin === '' && device === ''}
            aria-invalid={errorOf('device') !== undefined}
            aria-describedby={`${ids.device}-hint`}
            onChange={(e) => {
              set({ device: e.target.value === '' ? undefined : e.target.value });
            }}
          >
            <option value="">{(current?.devices.length ?? 0) === 0 ? 'No device' : 'No device: the plugin itself'}</option>
            {device !== '' && !deviceKnown ? (
              <option value={device}>{loading ? device : `${device} (not found)`}</option>
            ) : null}
            {groups.map((g) =>
              g.instance === '' ? (
                g.devices.map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name || d.id}
                  </option>
                ))
              ) : (
                <optgroup key={g.instance} label={`Connection ${g.instance}`}>
                  {g.devices.map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.name || d.id}
                    </option>
                  ))}
                </optgroup>
              ),
            )}
          </select>
          <Hint
            id={`${ids.device}-hint`}
            help={groups.length > 1 ? 'Grouped by the connection that reports them.' : 'If the command is for one of its devices.'}
            missing={false}
            error={errorOf('device')}
          />
        </div>
      )}
      {fields && !shadowed('args')
        ? fields.map((f) => (
            <ArgInput
              key={f.name}
              field={f}
              value={argValue(args, f.name)}
              error={errorOf('args')}
              onCommit={(v) => {
                const next = setArg(args, f.name, v);
                set({ args: next.length > 0 ? next : undefined });
              }}
            />
          ))
        : null}
    </div>
  );
}

/** One argument of a plugin command, drawn from its schema. */
function ArgInput({
  field,
  value,
  error,
  onCommit,
}: {
  field: ArgField;
  value: string;
  error?: string;
  onCommit: (value: string) => void;
}) {
  if (field.type === 'boolean') {
    return (
      <label className="auto-check">
        <input
          type="checkbox"
          checked={value === 'true'}
          onChange={(e) => {
            onCommit(e.target.checked ? 'true' : '');
          }}
        />
        {field.label}
      </label>
    );
  }
  if (field.enum) {
    return (
      <SelectField
        label={field.label}
        value={value}
        options={field.enum}
        emptyLabel={field.required ? 'Choose…' : 'Not set'}
        required={field.required}
        help={field.hint}
        error={error}
        onChange={onCommit}
      />
    );
  }
  return (
    <TextField
      label={field.label}
      value={value}
      required={field.required}
      help={field.hint}
      error={error}
      inputMode={field.type === 'string' ? undefined : 'decimal'}
      onCommit={onCommit}
    />
  );
}

/**
 * Which fields name an enrolled device, and what leaving them empty means: any device (a device
 * trigger), the hub (where a check runs from), or nothing yet. A plugin command's device is the
 * plugin's own id, not one of these.
 */
function devicePick(section: Section, type: string, key: string): DevicePick | undefined {
  if (section === 'triggers') {
    return key === 'device' ? (type === 'device' ? 'any' : 'unset') : key === 'from' ? 'hub' : undefined;
  }
  if (section === 'actions') {
    return key === 'device' && (type === 'restart' || type === 'exec') ? 'unset' : key === 'from' ? 'hub' : undefined;
  }
  return undefined;
}

type DevicePick = 'any' | 'hub' | 'unset';

const pickEmpty: Record<DevicePick, string> = {
  any: 'Any device',
  hub: 'The hub',
  unset: 'Choose a device…',
};

function FieldInput({
  field,
  stepType,
  pick,
  deviceOfStep,
  value,
  shadowed,
  error,
  insertable,
  triggers,
  onChange,
}: {
  field: FieldSpec;
  stepType: string;
  pick?: DevicePick;
  deviceOfStep: string;
  value: FieldValue | undefined;
  shadowed: boolean;
  error?: string;
  insertable: TriggerField[];
  triggers: Triggers;
  onChange: (value: FieldValue | undefined) => void;
}) {
  // Its value is shown read-only below: an input here would replace it.
  if (shadowed) {
    return null;
  }
  const { label, required, help } = field;
  if (stepType === 'notify' && field.key === 'channel') {
    return (
      <ChannelField
        label={label}
        value={typeof value === 'string' ? value : ''}
        required={required}
        error={error}
        onChange={onChange}
      />
    );
  }
  const text = typeof value === 'string' ? value : '';
  if (pick) {
    return (
      <DeviceField
        label={label}
        value={text}
        pick={pick}
        required={required}
        help={help}
        error={error}
        triggers={triggers}
        onChange={onChange}
      />
    );
  }
  if (stepType === 'restart' && field.key === 'service') {
    return (
      <ServiceField
        label={label}
        value={text}
        device={deviceOfStep}
        required={required}
        help={help}
        error={error}
        onCommit={onChange}
      />
    );
  }
  switch (field.kind) {
    case 'bool':
      return (
        <label className="auto-check">
          <input
            type="checkbox"
            checked={value === true}
            onChange={(e) => {
              onChange(e.target.checked ? true : undefined);
            }}
          />
          {label}
        </label>
      );
    case 'select':
      return (
        <SelectField
          label={label}
          value={typeof value === 'string' ? value : ''}
          options={field.options ?? []}
          emptyLabel={required ? 'Choose…' : 'Not set'}
          required={required}
          help={help}
          error={error}
          onChange={onChange}
        />
      );
    case 'list':
      return (
        <LinesField
          label={label}
          required={required}
          help={help}
          error={error}
          text={Array.isArray(value) ? (value as string[]).join('\n') : ''}
          parse={(text) => ({ value: text.split('\n').map((l) => l.trim()).filter((l) => l !== '') })}
          onCommit={onChange}
        />
      );
    case 'map':
      return (
        <LinesField
          label={label}
          required={required}
          help={help}
          error={error}
          text={Array.isArray(value) ? (value as [string, string][]).map(([k, v]) => `${k}: ${v}`).join('\n') : ''}
          parse={parseEntries}
          onCommit={onChange}
        />
      );
    default:
      return (
        <TextField
          label={label}
          value={typeof value === 'string' ? value : ''}
          required={required}
          help={help}
          error={error}
          multiline={field.kind === 'multiline'}
          inputMode={field.kind === 'number' ? 'decimal' : undefined}
          placeholder={field.kind === 'duration' ? 'e.g. 30s, 5m' : undefined}
          insertable={insertable}
          triggers={triggers}
          onCommit={onChange}
        />
      );
  }
}

function parseEntries(text: string): { value?: [string, string][]; error?: string } {
  const entries: [string, string][] = [];
  for (const line of text.split('\n')) {
    if (line.trim() === '') {
      continue;
    }
    const at = line.indexOf(':');
    if (at <= 0) {
      return { error: `"${line.trim()}" needs the form Name: value.` };
    }
    entries.push([line.slice(0, at).trim(), line.slice(at + 1).trim()]);
  }
  return { value: entries };
}

/**
 * Help, a required field's reminder, or the hub's problem with it, tied to the input by
 * aria-describedby: never inside its label, which is its name.
 */
function Hint({ id, help, missing, error }: { id: string; help?: string; missing: boolean; error?: string }) {
  if (error) {
    return (
      <span id={id} className="error auto-hint">
        {error}
      </span>
    );
  }
  if (!help && !missing) {
    return null;
  }
  return (
    <span id={id} className={missing ? 'error auto-hint' : 'muted auto-hint'}>
      {missing ? 'Required. ' : ''}
      {help}
    </span>
  );
}

/** Text with the fields of what started the run shown by their names, as chips. */
function Readable({ text, triggers }: { text: string; triggers: Triggers }) {
  return (
    <>
      {readableParts(text, triggers).map((p, i) =>
        'field' in p ? (
          <span key={i} className="auto-chip">
            {p.field}
          </span>
        ) : (
          <span key={i}>{p.text}</span>
        ),
      )}
    </>
  );
}

/** The device a value names: by id, name or hostname. */
function deviceNamed(devices: Device[] | undefined, v: string): Device | undefined {
  const lower = v.toLowerCase();
  return devices?.find((d) => d.id === v || d.name === v || d.hostname.toLowerCase() === lower);
}

/** The template of the device that started the run, when every trigger gives one. */
const triggerDevice = '{{ .Trigger.Device }}';

/**
 * An enrolled device, picked by its name: or, empty, what that means here (any device, the hub).
 * An action may name the device that started the run. A value the form cannot name (another
 * template) is shown as written, in a text field.
 */
function DeviceField({
  label,
  value,
  pick,
  required = false,
  help,
  error,
  triggers,
  onChange,
}: {
  label: string;
  value: string;
  pick: DevicePick;
  required?: boolean;
  help?: string;
  error?: string;
  triggers: Triggers;
  onChange: (value: string) => void;
}) {
  const devices = useDevices();
  const id = useId();
  const hintId = `${id}-hint`;
  const fromTrigger = pick === 'unset' && triggerFields(triggers).some((f) => f.template === triggerDevice);
  const isTrigger = value.replace(/\s+/g, ' ') === triggerDevice;
  if (value.includes('{{') && !isTrigger) {
    return <TextField label={label} value={value} required={required} help={help} error={error} mono onCommit={onChange} />;
  }
  const current = deviceNamed(devices.data, value);
  const missing = required && value === '';
  const hint =
    pick === 'any' ? 'Empty means any device.' : pick === 'hub' ? 'Where the check runs from.' : undefined;
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <select
        id={id}
        value={value}
        required={required}
        aria-invalid={missing || error !== undefined}
        aria-describedby={hint || missing || error ? hintId : undefined}
        onChange={(e) => {
          onChange(e.target.value);
        }}
      >
        <option value="" disabled={pick === 'unset' && required}>
          {devices.isPending ? 'Loading devices…' : pickEmpty[pick]}
        </option>
        {fromTrigger || isTrigger ? <option value={isTrigger ? value : triggerDevice}>The device that started it</option> : null}
        {value !== '' && !isTrigger && !current ? <option value={value}>{value} (not enrolled)</option> : null}
        {(devices.data ?? []).map((d) => (
          // The device the file names keeps the name it is written with.
          <option key={d.id} value={d === current ? value : d.name}>
            {deviceOptionLabel(d, devices.data ?? [])}
          </option>
        ))}
      </select>
      <Hint id={hintId} help={hint} missing={missing} error={error} />
    </div>
  );
}

/**
 * A service to restart: typed, or picked from those the device's agent allows. Written to the
 * file when it loses focus, like every text field.
 */
function ServiceField({
  label,
  value,
  device,
  required = false,
  help,
  error,
  onCommit,
}: {
  label: string;
  value: string;
  device: string;
  required?: boolean;
  help?: string;
  error?: string;
  onCommit: (value: string) => void;
}) {
  const devices = useDevices();
  const [draft, setDraft] = useState(value);
  const [shown, setShown] = useState(value);
  const id = useId();
  const hintId = `${id}-hint`;
  if (shown !== value) {
    setShown(value);
    setDraft(value);
  }
  const missing = required && draft.trim() === '';
  const allowed = literalServices(deviceNamed(devices.data, device));
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <Combobox
        id={id}
        className="mono"
        value={draft}
        suggestions={allowed}
        label="Services the device allows"
        spellCheck={false}
        autoCapitalize="off"
        required={required}
        aria-invalid={missing || error !== undefined}
        aria-describedby={hintId}
        data-pending={draft !== value ? 'true' : undefined}
        onChange={setDraft}
        onBlur={() => {
          if (draft !== value) {
            onCommit(draft);
          }
        }}
      />
      <Hint
        id={hintId}
        help={allowed.length > 0 ? `${help ?? ''} Pick one the device allows, or type it.`.trim() : help}
        missing={missing}
        error={error}
      />
    </div>
  );
}

/** One of the hub's notification channels, or a new one added in place. */
function ChannelField({
  label,
  value,
  required = false,
  error,
  onChange,
}: {
  label: string;
  value: string;
  required?: boolean;
  error?: string;
  onChange: (value: string) => void;
}) {
  const id = useId();
  const hintId = `${id}-hint`;
  const missing = required && value === '';
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <ChannelPicker
        id={id}
        value={value}
        required={required}
        invalid={missing || error !== undefined}
        describedBy={hintId}
        onChange={onChange}
      />
      <Hint id={hintId} help="Where the notification goes." missing={missing} error={error} />
    </div>
  );
}

/**
 * A text input that writes to the file when it loses focus: a value cleared
 * on the way to a new one must not remove the key and its comment. A field that
 * takes templates offers the fields of what started the run, and shows them by name.
 */
function TextField({
  label,
  value,
  required = false,
  help,
  error,
  multiline = false,
  mono = false,
  inputMode,
  placeholder,
  insertable = [],
  triggers = [],
  onCommit,
}: {
  label: string;
  value: string;
  required?: boolean;
  help?: string;
  error?: string;
  multiline?: boolean;
  mono?: boolean;
  inputMode?: 'decimal';
  placeholder?: string;
  insertable?: TriggerField[];
  triggers?: Triggers;
  onCommit: (value: string) => void;
}) {
  const [draft, setDraft] = useState(value);
  const [shown, setShown] = useState(value);
  const [menu, setMenu] = useState(false);
  const id = useId();
  const hintId = `${id}-hint`;
  const menuId = `${id}-fields`;
  const input = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  // Where the caret was when the field lost the focus to the menu.
  const caret = useRef<[number, number] | null>(null);
  if (shown !== value) {
    setShown(value);
    setDraft(value);
  }
  const missing = required && draft.trim() === '';
  const props = {
    id,
    ref: input,
    value: draft,
    required,
    placeholder,
    className: mono ? 'mono' : undefined,
    'aria-invalid': missing || error !== undefined,
    'aria-describedby': help || missing || error ? hintId : undefined,
    // Typed but not yet written to the file: leaving the page asks first.
    'data-pending': draft !== value ? 'true' : undefined,
    onChange: (e: { target: { value: string } }) => {
      setDraft(e.target.value);
    },
    onBlur: () => {
      const el = input.current;
      caret.current = el ? [el.selectionStart, el.selectionEnd] : null;
      if (draft !== value) {
        onCommit(draft);
      }
    },
  };
  // A field that takes templates shows them as chips: no template syntax in the form.
  const tokens = useRef<TemplateTextHandle>(null);
  const templated = insertable.length > 0;
  const insert = (f: TriggerField) => {
    setMenu(false);
    if (templated) {
      const next = tokens.current?.insert(f.template);
      if (next !== undefined) {
        setDraft(next);
        onCommit(next);
      }
      return;
    }
    const [from, to] = caret.current ?? [draft.length, draft.length];
    const next = draft.slice(0, from) + f.template + draft.slice(to);
    setDraft(next);
    onCommit(next);
    // Back to the field, the caret after what was inserted.
    requestAnimationFrame(() => {
      const el = input.current;
      if (el) {
        el.focus();
        el.setSelectionRange(from + f.template.length, from + f.template.length);
      }
    });
  };
  const labelId = `${id}-label`;
  return (
    <div className={multiline ? 'field auto-wide' : 'field'}>
      <span className="auto-label-row">
        <label id={labelId} htmlFor={id}>
          {label}
        </label>
        {templated ? (
          <span
            className="auto-insert"
            onKeyDown={(e) => {
              if (e.key === 'Escape' && menu) {
                e.stopPropagation();
                setMenu(false);
              }
            }}
          >
            <button
              type="button"
              className="btn btn-small btn-ghost"
              aria-expanded={menu}
              aria-controls={menuId}
              aria-label={`Insert a field into ${label}`}
              onClick={() => {
                setMenu(!menu);
              }}
            >
              + Insert field
            </button>
            {menu ? (
              <span id={menuId} className="auto-add-menu auto-insert-menu" role="group" aria-label="Fields of what started it">
                {insertable.map((f) => (
                  <button
                    key={f.template}
                    type="button"
                    className="auto-add-option"
                    onClick={() => {
                      insert(f);
                    }}
                  >
                    {f.label}
                  </button>
                ))}
              </span>
            ) : null}
          </span>
        ) : null}
      </span>
      {templated ? (
        <TemplateText
          id={id}
          labelId={labelId}
          value={draft}
          triggers={triggers}
          multiline={multiline}
          invalid={missing || error !== undefined}
          describedBy={props['aria-describedby']}
          pending={draft !== value}
          handle={tokens}
          onChange={setDraft}
          onBlur={() => {
            if (draft !== value) {
              onCommit(draft);
            }
          }}
        />
      ) : multiline ? (
        <textarea rows={3} {...props} />
      ) : (
        <input type="text" inputMode={inputMode} {...props} />
      )}
      <Hint id={hintId} help={help} missing={missing} error={error} />
    </div>
  );
}

function SelectField({
  label,
  value,
  options,
  emptyLabel,
  required = false,
  help,
  error,
  onChange,
}: {
  label: string;
  value: string;
  options: string[];
  emptyLabel: string;
  required?: boolean;
  help?: string;
  error?: string;
  onChange: (value: string) => void;
}) {
  const id = useId();
  const hintId = `${id}-hint`;
  const missing = required && value === '';
  // A value the hub may reject is still the file's value: keep it selectable.
  const all = value === '' || options.includes(value) ? options : [value, ...options];
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <select
        id={id}
        value={value}
        required={required}
        aria-invalid={missing || error !== undefined}
        aria-describedby={help || missing || error ? hintId : undefined}
        onChange={(e) => {
          onChange(e.target.value);
        }}
      >
        <option value="">{emptyLabel}</option>
        {all.map((o) => (
          <option key={o} value={o}>
            {o}
          </option>
        ))}
      </select>
      <Hint id={hintId} help={help} missing={missing} error={error} />
    </div>
  );
}

/** A list or map, edited as lines and written when it loses focus. */
function LinesField({
  label,
  required = false,
  help,
  error: hubError,
  text,
  parse,
  onCommit,
}: {
  label: string;
  required?: boolean;
  help?: string;
  error?: string;
  text: string;
  parse: (text: string) => { value?: FieldValue; error?: string };
  onCommit: (value: FieldValue | undefined) => void;
}) {
  const [draft, setDraft] = useState(text);
  const [shown, setShown] = useState(text);
  const [error, setError] = useState('');
  const id = useId();
  const hintId = `${id}-hint`;
  if (shown !== text) {
    setShown(text);
    setDraft(text);
    setError('');
  }
  const missing = required && draft.trim() === '';
  return (
    <div className="field auto-wide">
      <label htmlFor={id}>{label}</label>
      <textarea
        id={id}
        className="mono"
        rows={Math.max(2, draft.split('\n').length)}
        value={draft}
        spellCheck={false}
        required={required}
        aria-invalid={missing || error !== '' || hubError !== undefined}
        aria-describedby={hintId}
        data-pending={draft !== text ? 'true' : undefined}
        onChange={(e) => {
          setDraft(e.target.value);
        }}
        onBlur={() => {
          if (draft === text) {
            setError('');
            return;
          }
          const parsed = parse(draft);
          setError(parsed.error ?? '');
          if (parsed.error === undefined) {
            onCommit(parsed.value);
          }
        }}
      />
      {error ? (
        <span id={hintId} className="error auto-hint" role="alert">
          {error}
        </span>
      ) : (
        <Hint id={hintId} help={help} missing={missing} error={hubError} />
      )}
    </div>
  );
}

/** Part of the file the form cannot edit, exactly as it is written. */
function ReadOnly({ part }: { part: ReadOnlyYaml }) {
  return (
    <figure className="auto-raw">
      <figcaption className="small">
        <strong>Read-only YAML.</strong> {part.reason} It is kept as written; change it in the YAML view.
      </figcaption>
      {/* Focusable so that the keyboard can scroll a wide block. */}
      <pre tabIndex={0} aria-label="Read-only YAML">
        <code>{part.yaml}</code>
      </pre>
    </figure>
  );
}

const decisionLabel: Record<PolicyDecision, string> = {
  allow: 'Allowed',
  confirm: 'Needs approval',
  deny: 'Denied',
};

function Decision({ decision }: { decision: PolicyDecision }) {
  return <span className={`badge auto-decision auto-decision-${decision}`}>{decisionLabel[decision]}</span>;
}

/** The risk of an action, in the words every page uses: View only, Safe, Risky. */
function Risk({ policyClass }: { policyClass: string }) {
  return (
    <span className={`pill ${classTone(policyClass)}`} title={classHint(policyClass)}>
      {classLabel(policyClass)}
    </span>
  );
}

/** What Test found: the hub's problems, and what policy decides for the save and each action. */
export function AutomationTestResult({
  result,
  placement,
  notSaved,
}: {
  result: AutomationDryRun;
  placement: Placement | null;
  notSaved: boolean;
}) {
  const title = notSaved ? 'Not saved: the hub does not accept this automation yet' : 'The hub does not accept this automation yet';
  return (
    <section className="auto-card auto-result" aria-labelledby="auto-test" role="status">
      <h2 id="auto-test">Test result</h2>
      <p className="muted small">Checked by the hub. Nothing was saved and nothing ran.</p>
      {result.problems.length > 0 ? (
        placement ? (
          <PlacedSummary placement={placement} title={title} />
        ) : (
          <Problems title={title} problems={result.problems} />
        )
      ) : null}
      {result.blocked ? (
        <div className="error-box">
          <strong>It could not be saved right now</strong>
          {result.blocked}
        </div>
      ) : null}
      {result.save ? (
        <ul className="auto-decisions">
          {/* Saving is worth a line only when policy holds or refuses it. */}
          {result.save.decision !== 'allow' ? (
            <li>
              <div>
                <strong>Save this automation</strong>
                {result.save.reason ? <span className="small">{result.save.reason}</span> : null}
              </div>
              <Decision decision={result.save.decision} />
            </li>
          ) : null}
          {result.actions.map((a) => (
            <li key={a.step}>
              <div>
                <strong>{stepSpecs.actions[a.type]?.label ?? a.type}</strong>
                <span className="auto-decision-risk">
                  <Risk policyClass={a.class} />
                  {a.target ? <span className="muted small">{a.target}</span> : null}
                </span>
                {a.reason ? <span className="small">{a.reason}</span> : null}
              </div>
              <Decision decision={a.decision} />
            </li>
          ))}
        </ul>
      ) : null}
      {result.plan ? (
        <details>
          <summary>What it would do</summary>
          <pre tabIndex={0} aria-label="Plan" className="auto-plan">
            {result.plan}
          </pre>
        </details>
      ) : null}
    </section>
  );
}
