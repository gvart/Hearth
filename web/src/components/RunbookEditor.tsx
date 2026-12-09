import { Suspense, useEffect, useRef, useState } from 'react';
import { lazyRetry } from '../pageerror.ts';
import {
  problemsOf,
  useDeleteRunbook,
  useRunbookFile,
  useSaveRunbook,
  useValidateRunbook,
  type Validation,
} from '../api/admin.ts';
import type { RunbookPlanStep } from '../api/client.ts';
import { draftKey, dropDraft, keepDraft, readDraft } from '../editordraft.ts';
import { clearRunbookDraft, readRunbookDraft, runbookDraftNotice, type StashedRunbookDraft } from '../runbookdraft.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import type { RunbookView } from './RunbookWorkbench.tsx';
import { Alert, Button, DangerRow, DangerZone, PageHeader, StatusIndicator } from './ui/index.tsx';
import { saveBlockedReason } from '../automations/lastrun.ts';
import { ProblemList } from './SettingsPage.tsx';
import { toast } from './ui/toasts.ts';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';
import { leaveTo } from './ui/leave.ts';
import { sentence, stepDetail, stepTitle } from '../runbooklabels.ts';
import { useRunbookPlan, useStartRunbook } from '../api/hooks.ts';
import { preflight } from '../runstatus.ts';
import { PreflightAlert } from './Preflight.tsx';
import { runbookTemplates } from '../templates.ts';
import { TemplatePicker } from './TemplatePicker.tsx';
import './SettingsPage.css';

// Loaded when a runbook is opened for editing: it brings the YAML parser, which the list does not need.
const RunbookWorkbench = lazyRetry(() => import('./RunbookWorkbench.tsx'));

const listRoute = '#/runbooks';
const templateRoute = '#/runbooks/new/';

// Empty: the steps are added one by one, or a starter template is picked instead.
const newRunbookYaml = `id: my-runbook
description: ""
steps:
`;

/** Opens a runbook file of the hub, or a new one, from a starter template when given. */
export function RunbookEditor({
  file,
  initial,
  pristine,
  draftName,
}: {
  file?: string;
  initial?: string;
  /** What counts as unchanged, when it is not initial: a template's file before its answers. */
  pristine?: string;
  draftName?: string;
}) {
  const doc = useRunbookFile(file);
  // A new runbook may start from a draft made from a recorded terminal session.
  const [draft] = useState(() => (file === undefined ? readRunbookDraft() : null));
  useEffect(() => {
    if (draft) {
      clearRunbookDraft();
    }
  }, [draft]);
  if (file === undefined) {
    return (
      <Editor
        initial={draft?.yaml ?? initial ?? newRunbookYaml}
        pristine={draft ? undefined : pristine}
        revision=""
        draft={draft ?? undefined}
        draftName={draftName ?? 'new'}
      />
    );
  }
  if (doc.isPending) {
    return (
      <main className="content">
        <p className="muted">Loading {file}…</p>
      </main>
    );
  }
  if (doc.isError) {
    return (
      <main className="content">
        <Alert
          type="error"
          header={`Could not load ${file}`}
          action={
            <Button
              onClick={() => {
                void doc.refetch();
              }}
            >
              Retry
            </Button>
          }
        >
          {doc.error.message}
        </Alert>
      </main>
    );
  }
  return <Editor file={file} initial={doc.data.yaml} revision={doc.data.revision} draftName={file} />;
}

/** The id the file gives itself, if it is one the hub accepts. */
function idOf(yaml: string): string {
  return /^id:\s*["']?([a-z0-9_-]+)["']?\s*$/m.exec(yaml)?.[1] ?? '';
}

/** The file a new runbook goes in: its id.yaml. */
function fileOf(yaml: string): string {
  const id = idOf(yaml);
  return id ? `${id}.yaml` : '';
}

/** Its name: the description line, as the list shows it. */
function nameOf(yaml: string): string {
  return /^description:[ \t]*["']?(.*?)["']?[ \t]*$/m.exec(yaml)?.[1] ?? '';
}

function Editor({
  file,
  initial,
  pristine = initial,
  revision: initialRevision,
  draft,
  draftName,
}: {
  file?: string;
  initial: string;
  pristine?: string;
  revision: string;
  draft?: StashedRunbookDraft;
  draftName: string;
}) {
  const key = draftKey('runbook', draftName);
  // Unsaved text this tab kept from before a reload or a slip of the back button.
  const [restored, setRestored] = useState(() => (draft ? null : readDraft(key, initial)));
  const [yaml, setYaml] = useState(restored?.yaml ?? initial);
  const [saved, setSaved] = useState(pristine);
  // A restored draft saves against the revision it started from: a file changed since is refused, not overwritten.
  const [revision, setRevision] = useState(restored && file !== undefined ? restored.revision : initialRevision);
  const [checked, setChecked] = useState<Validation | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [view, setView] = useState<RunbookView>('steps');
  const validate = useValidateRunbook();
  const save = useSaveRunbook();
  const del = useDeleteRunbook();
  const start = useStartRunbook();
  // What policy decides now on each step of the saved runbook: said before Start run, not at the failing step.
  // The hub's plan reads policy only; nothing is run or audited.
  const savedId = file !== undefined ? idOf(saved) : '';
  const plan = useRunbookPlan(savedId, savedId !== '');
  const checks = plan.data
    ? preflight(
        plan.data.steps.map((s, i) => ({
          label: `Step ${String(i + 1)}: ${stepTitle(s)}`,
          decision: s.decision,
          reason: s.reason,
        })),
      )
    : undefined;
  const target = file ?? fileOf(yaml);
  const problems = checked && !checked.valid ? checked.problems : problemsOf(save.error);
  // A draft from a recorded session is unsaved work from the start.
  const dirty = yaml !== saved || (draft !== undefined && file === undefined);
  const leaveGuard = useLeaveGuard(dirty, () => {
    dropDraft(key);
  });

  // Every change is kept for this tab until it is saved or discarded.
  useEffect(() => {
    if (yaml !== saved) {
      keepDraft(key, { yaml, revision });
    } else {
      dropDraft(key);
    }
  }, [key, yaml, saved, revision]);

  const change = (next: string) => {
    setYaml(next);
    setChecked(null);
    save.reset();
  };

  const test = () => {
    validate.mutate(
      { yaml, file: target },
      {
        onSuccess: (v) => {
          setChecked(v);
        },
      },
    );
  };

  // A draft is tested as it opens.
  const checkedDraft = useRef(false);
  useEffect(() => {
    if (draft && !checkedDraft.current && target !== '') {
      checkedDraft.current = true;
      test();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, as the draft opens
  }, []);

  /** Checks the file, then saves it: no confirmation, as Save is what was asked for. */
  const runSave = () => {
    validate.mutate(
      { yaml, file: target },
      {
        onSuccess: (v) => {
          setChecked(v);
          if (!v.valid) {
            return;
          }
          save.mutate(
            { file: target, yaml, revision },
            {
              onSuccess: (doc) => {
                setRevision(doc.revision);
                setSaved(yaml);
                setRestored(null);
                setChecked(null);
                dropDraft(key);
                toast('Runbook saved. Every hub has it within seconds.');
                if (file === undefined) {
                  leaveTo(`#/runbooks/edit/${encodeURIComponent(doc.file)}`);
                }
              },
            },
          );
        },
      },
    );
  };

  const discardRestored = () => {
    setRestored(null);
    setRevision(initialRevision);
    change(pristine);
    dropDraft(key);
  };

  const busy = save.isPending || validate.isPending;
  // A new runbook is ready to save as it stands (its template is the change); a saved one needs a change.
  const saveReason = saveBlockedReason({ busy, isNew: file === undefined, changed: dirty, noId: target === '' });

  return (
    <main className="content rb-editor">
      <PageHeader
        title={nameOf(yaml) || (file === undefined ? 'New runbook' : idOf(yaml)) || 'Runbook'}
        info="runbooks"
        description={
          <span aria-live="polite">
            {idOf(yaml) ? <span className="mono">{idOf(yaml)}</span> : null}
            {idOf(yaml) ? ' · ' : ''}
            {file === undefined ? 'not saved yet' : dirty ? 'unsaved changes' : 'saved'}
          </span>
        }
        actions={
          <>
            <div className="range-picker rb-view" role="group" aria-label="Editor view">
              {(['steps', 'yaml'] as const).map((v) => (
                <button
                  key={v}
                  type="button"
                  className="range-option"
                  aria-pressed={view === v}
                  onClick={() => {
                    setView(v);
                  }}
                >
                  {v === 'steps' ? 'Steps' : 'YAML'}
                </button>
              ))}
            </div>
            {file !== undefined ? (
              <Button
                disabledReason={
                  dirty
                    ? 'Save first: a run uses the saved runbook.'
                    : busy || start.isPending || idOf(saved) === ''
                      ? 'Wait for the save or the test to finish.'
                      : undefined
                }
                onClick={() => {
                  start.mutate(idOf(saved), {
                    onSuccess: (run) => {
                      leaveTo(`#/runbooks/run/${encodeURIComponent(run.id)}`);
                    },
                  });
                }}
              >
                {start.isPending ? 'Starting…' : 'Start run'}
              </Button>
            ) : null}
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
      {draft ? (
        <p className={draft.valid ? 'notice' : 'warn-box'} role="status">
          {runbookDraftNotice(draft)}
        </p>
      ) : null}
      {checks && !dirty ? <PreflightAlert preflight={checks} what="runbook" /> : null}
      {start.isError ? (
        <div className="error-box" role="alert">
          Could not start a run: {start.error.message}
        </div>
      ) : null}
      {target === '' ? <p className="error">The runbook needs an id: lowercase letters, digits, - and _.</p> : null}
      {problems.length > 0 ? (
        <div className="error-box" role="alert">
          <strong>{save.isError ? 'Not saved: the hub' : 'The hub'} does not accept this runbook yet</strong>
          <ProblemList problems={problems} />
        </div>
      ) : null}
      {validate.isError ? (
        <div className="error-box" role="alert">
          {validate.error.message}
        </div>
      ) : null}
      {save.isError && problemsOf(save.error).length === 0 ? (
        <div className="error-box" role="alert">
          Not saved: {save.error.message}
        </div>
      ) : null}
      {save.isPending ? (
        <p className="notice" role="status">
          Saving. If policy holds this for approval, it finishes once someone approves it on the Approvals page.
        </p>
      ) : null}
      {checked?.valid && checked.plan ? (
        <section className="rb-plan" aria-labelledby="rb-plan-title">
          <header className="rb-plan-head">
            <h2 id="rb-plan-title">Test result</h2>
            <span className="muted small">What a run would do, and what policy decides now. Nothing has run.</span>
            <button
              type="button"
              className="btn btn-small btn-ghost"
              onClick={() => {
                setChecked(null);
              }}
            >
              Hide
            </button>
          </header>
          <ol className="rb-plan-list">
            {checked.plan.steps.map((s, i) => (
              <li key={s.id}>
                <span className="rb-no" aria-hidden="true">
                  {i + 1}
                </span>
                <div className="rb-plan-main">
                  <PlanLine step={s} />
                  {s.rollback ? (
                    <div className="rb-plan-rollback">
                      <span className="muted small">If a later step fails, undo with</span>
                      <PlanLine step={s.rollback} />
                    </div>
                  ) : null}
                </div>
              </li>
            ))}
          </ol>
        </section>
      ) : null}

      <Suspense
        fallback={
          <p className="muted" role="status">
            Loading the editor…
          </p>
        }
      >
        <RunbookWorkbench
          value={yaml}
          invalid={problems.length > 0}
          view={view}
          setView={setView}
          isNew={file === undefined}
          onChange={change}
          noSteps={
            file === undefined ? (
              <>
                <p className="muted small rb-empty">Add the first step, or start from a template: it opens here, filled in.</p>
                <TemplatePicker templates={runbookTemplates} hrefOf={(t) => `${templateRoute}${encodeURIComponent(t.id)}`} label="Starter templates" />
              </>
            ) : undefined
          }
        />
      </Suspense>

      {file ? (
        <DangerZone>
          <DangerRow
            title="Delete this runbook"
            action={
              <Button
                variant="danger"
                onClick={() => {
                  setDeleting(true);
                }}
              >
                Delete
              </Button>
            }
          >
            Every hub stops offering it within seconds. Runs already started can finish.
          </DangerRow>
        </DangerZone>
      ) : null}

      {deleting && file ? (
        <ConfirmDialog
          title={`Delete ${file}`}
          actionClass="dangerous"
          confirmLabel="Delete runbook"
          pendingLabel="Deleting…"
          pending={del.isPending}
          error={del.isError ? del.error.message : undefined}
          asksPassword
          typeToConfirm={file}
          onConfirm={() => {
            del.mutate(file, {
              onSuccess: () => {
                dropDraft(key);
                toast(`Deleted ${file}`);
                leaveTo(listRoute);
              },
            });
          }}
          onClose={() => {
            setDeleting(false);
          }}
        >
          <p>
            Every hub stops offering this runbook within seconds. Runs already started keep their own copy and can
            finish. Policy decides, and the audit log records it.
          </p>
        </ConfirmDialog>
      ) : null}
      <div className="rb-formbar" role="group" aria-label="Save, test or leave this runbook">
        <a className="btn btn-ghost" href={listRoute}>
          Cancel
        </a>
        <Button
          disabledReason={target === '' ? 'Give it an id first: lowercase letters, digits, - and _.' : busy ? 'Wait for the save or the test to finish.' : undefined}
          title="Asks the hub whether it accepts this runbook, and what a run would do. Nothing is saved or run."
          onClick={test}
        >
          {validate.isPending && !save.isPending ? 'Testing…' : 'Test'}
        </Button>
        {saveReason && !busy ? <span className="muted small formbar-why">{saveReason}</span> : null}
        <Button variant="primary" disabledReason={saveReason} onClick={runSave}>
          {save.isPending ? 'Saving…' : 'Save'}
        </Button>
      </div>
      {leaveGuard}
    </main>
  );
}

const decision = {
  allow: { type: 'success', label: 'Allowed' },
  confirm: { type: 'warning', label: 'Needs approval' },
  deny: { type: 'error', label: 'Denied' },
} as const;

function PlanLine({ step }: { step: RunbookPlanStep }) {
  return (
    <>
      <div className="rb-plan-row">
        <span className="rb-plan-name">
          <strong>{stepTitle(step)}</strong> <span className="muted small">{sentence(stepDetail(step))}</span>
        </span>
        {step.decision ? (
          <StatusIndicator type={decision[step.decision].type}>{decision[step.decision].label}</StatusIndicator>
        ) : null}
      </div>
      {step.reason ? <span className="error small">{step.reason}</span> : null}
    </>
  );
}
