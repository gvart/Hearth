import { lazy, Suspense, useEffect, useRef, useState } from 'react';
import {
  problemsOf,
  useDeleteRunbook,
  useRunbookFile,
  useSaveRunbook,
  useValidateRunbook,
  type Validation,
} from '../api/admin.ts';
import type { RunbookPlanStep } from '../api/client.ts';
import { clearRunbookDraft, readRunbookDraft, runbookDraftNotice, type StashedRunbookDraft } from '../runbookdraft.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import type { RunbookView } from './RunbookWorkbench.tsx';
import { Badge, Button, DangerRow, DangerZone, PageHeader } from './ui/index.tsx';
import { ProblemList } from './SettingsPage.tsx';
import './SettingsPage.css';

// Loaded when a runbook is opened for editing: it brings the YAML parser, which the list does not need.
const RunbookWorkbench = lazy(() => import('./RunbookWorkbench.tsx'));

const listRoute = '#/runbooks';

const newRunbookYaml = `id: my-runbook
description: What this procedure does.
steps:
  - id: go-ahead
    type: prompt
    prompt: confirm
    message: Go ahead?
  - id: settle
    type: wait
    duration: 30s
`;

/** Opens a runbook file of the hub, or a new one, from a starter template when given. */
export function RunbookEditor({ file, initial }: { file?: string; initial?: string }) {
  const doc = useRunbookFile(file);
  // A new runbook may start from a draft made from a recorded terminal session.
  const [draft] = useState(() => (file === undefined ? readRunbookDraft() : null));
  useEffect(() => {
    if (draft) {
      clearRunbookDraft();
    }
  }, [draft]);
  if (file === undefined) {
    return <Editor initial={draft?.yaml ?? initial ?? newRunbookYaml} revision="" draft={draft ?? undefined} />;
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
        <div className="error-box" role="alert">
          Could not load {file}: {doc.error.message}
          <a href={listRoute}>Back to runbooks</a>
        </div>
      </main>
    );
  }
  return <Editor file={file} initial={doc.data.yaml} revision={doc.data.revision} />;
}

/** The file a new runbook goes in: its id.yaml. */
function fileOf(yaml: string): string {
  const id = /^id:\s*["']?([a-z0-9_-]+)["']?\s*$/m.exec(yaml)?.[1];
  return id ? `${id}.yaml` : '';
}

function Editor({
  file,
  initial,
  revision: initialRevision,
  draft,
}: {
  file?: string;
  initial: string;
  revision: string;
  draft?: StashedRunbookDraft;
}) {
  const [yaml, setYaml] = useState(initial);
  const [revision, setRevision] = useState(initialRevision);
  const [checked, setChecked] = useState<Validation | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [note, setNote] = useState('');
  const [view, setView] = useState<RunbookView>('steps');
  const validate = useValidateRunbook();
  const save = useSaveRunbook();
  const del = useDeleteRunbook();
  const target = file ?? fileOf(yaml);
  const problems = checked && !checked.valid ? checked.problems : problemsOf(save.error);

  const check = () => {
    setNote('');
    validate.mutate(
      { yaml, file: target },
      {
        onSuccess: (v) => {
          setChecked(v);
        },
      },
    );
  };

  // A draft is checked and planned as it opens.
  const checkedDraft = useRef(false);
  useEffect(() => {
    if (draft && !checkedDraft.current && target !== '') {
      checkedDraft.current = true;
      check();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, as the draft opens
  }, []);

  const startSave = () => {
    setNote('');
    validate.mutate(
      { yaml, file: target },
      {
        onSuccess: (v) => {
          setChecked(v);
          setConfirming(v.valid);
        },
      },
    );
  };

  return (
    <main className="content rb-editor">
      <a className="back-link" href={listRoute}>
        ← Runbooks
      </a>
      <PageHeader
        title={file ?? 'New runbook'}
        description={file ? 'A runbook file of the hub' : target ? `Will be saved as ${target}` : 'Not saved yet'}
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
            <Button disabled={validate.isPending || target === ''} onClick={check}>
              {validate.isPending ? 'Checking…' : 'Check and plan'}
            </Button>
            <Button variant="primary" disabled={save.isPending || validate.isPending || target === ''} onClick={startSave}>
              Save
            </Button>
          </>
        }
      />

      {draft ? (
        <p className={draft.valid ? 'notice' : 'warn-box'} role="status">
          {runbookDraftNotice(draft)}
        </p>
      ) : null}
      {target === '' ? <p className="error">The runbook needs an id: lowercase letters, digits, - and _.</p> : null}
      {problems.length > 0 ? (
        <div className="error-box" role="alert">
          <strong>The hub would refuse this runbook</strong>
          <ProblemList problems={problems} />
        </div>
      ) : null}
      {validate.isError ? (
        <div className="error-box" role="alert">
          {validate.error.message}
        </div>
      ) : null}
      {note ? (
        <p className="ok-box" role="status">
          {note}
        </p>
      ) : null}
      {checked?.valid && checked.plan ? (
        <section className="rb-plan" aria-labelledby="rb-plan-title">
          <header className="rb-plan-head">
            <h2 id="rb-plan-title">Plan</h2>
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
          onChange={(next) => {
            setYaml(next);
            setChecked(null);
            setConfirming(false);
            setNote('');
            save.reset();
          }}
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

      {confirming ? (
        <ConfirmDialog
          title={`Save ${target}?`}
          actionClass="dangerous"
          confirmLabel="Save runbook"
          pendingLabel="Saving…"
          pending={save.isPending}
          error={save.isError && problemsOf(save.error).length === 0 ? save.error.message : undefined}
          onConfirm={() => {
            save.mutate(
              { file: target, yaml, revision },
              {
                onSuccess: (doc) => {
                  setRevision(doc.revision);
                  setConfirming(false);
                  setNote('Saved. Every hub has it within seconds.');
                  if (file === undefined) {
                    window.location.hash = `#/runbooks/edit/${encodeURIComponent(doc.file)}`;
                  }
                },
                onError: (err) => {
                  if (problemsOf(err).length > 0) {
                    setConfirming(false);
                  }
                },
              },
            );
          }}
          onClose={() => {
            setConfirming(false);
          }}
        >
          <p>
            The runbook is valid. Saving is <code>config.import</code>, decided by policy and audited. Every hub has
            the new file within seconds; runs already started keep the version they started from.
          </p>
        </ConfirmDialog>
      ) : null}

      {deleting && file ? (
        <ConfirmDialog
          title={`Delete ${file}`}
          actionClass="dangerous"
          confirmLabel="Delete runbook"
          pendingLabel="Deleting…"
          pending={del.isPending}
          error={del.isError ? del.error.message : undefined}
          onConfirm={() => {
            del.mutate(file, {
              onSuccess: () => {
                window.location.hash = listRoute;
              },
            });
          }}
          onClose={() => {
            setDeleting(false);
          }}
        >
          <p>
            Every hub stops offering this runbook within seconds. Runs already started keep their own copy and can
            finish. Deleting is <code>config.import</code>, decided by policy and audited.
          </p>
        </ConfirmDialog>
      ) : null}
    </main>
  );
}

const decision = {
  allow: { tone: 'ok', label: 'Allowed' },
  confirm: { tone: 'warn', label: 'Needs approval' },
  deny: { tone: 'danger', label: 'Denied' },
} as const;

function PlanLine({ step }: { step: RunbookPlanStep }) {
  return (
    <>
      <div className="rb-plan-row">
        <span>
          <strong>{step.id}</strong> <span className="muted small">{step.type}</span>
        </span>
        {step.decision ? <Badge tone={decision[step.decision].tone}>{decision[step.decision].label}</Badge> : null}
      </div>
      <span className="small">{step.what}</span>
      {step.reason ? <span className="error small">{step.reason}</span> : null}
    </>
  );
}
