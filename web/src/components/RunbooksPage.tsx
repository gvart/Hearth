import { useEffect, useRef, useState, type SyntheticEvent } from 'react';
import { api, type Runbook, type RunbookPlanStep, type RunbookRun, type RunbookStep } from '../api/client.ts';
import {
  useRunbookPlan,
  useRunbookRun,
  useRunbookRunAction,
  useRunbookRuns,
  useRunbooks,
  useSkipRunbookStep,
  useStartRunbook,
  useStopRunbookRun,
} from '../api/hooks.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { useRunbookFiles } from '../api/admin.ts';
import { formatDateTime, relativeTime, timeLeft } from '../format.ts';
import { planOfHash } from '../nav.ts';
import { runLogText, startedByLabel } from '../audit.ts';
import { RunbookEditor } from './RunbookEditor.tsx';
import './RunbooksPage.css';
import { Tip } from './Tip.tsx';
import { runbookTemplates, templateOf, type Template } from '../templates.ts';
import { TemplatePicker } from './TemplatePicker.tsx';
import { TemplateStart } from './TemplateSetup.tsx';
import { ResumeDrafts } from './ResumeDrafts.tsx';
import { pillOfTone, runStatus } from '../runstatus.ts';
import { actionDetail, explainError, sentence, stepDetail, stepTitle } from '../runbooklabels.ts';
import { EmptyState, PageHeader } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';

const runHash = '#/runbooks/run/';
const editHash = '#/runbooks/edit/';
const newHash = '#/runbooks/new';
const templateHash = '#/runbooks/new/';

const templateHref = (t: Template) => templateHash + encodeURIComponent(t.id);

/** The URL hash, kept current. */
function useHash(): string {
  const [hash, setHash] = useState(() => window.location.hash);
  useEffect(() => {
    const onHash = () => {
      setHash(window.location.hash);
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);
  return hash;
}

/** The current time, ticking every second while mounted. */
function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, 1000);
    return () => {
      clearInterval(t);
    };
  }, []);
  return now;
}

/** The run the URL points at, if any, so a reload or a link keeps it open. */
function useOpenRun(): string {
  const read = () => (window.location.hash.startsWith(runHash) ? window.location.hash.slice(runHash.length) : '');
  const [id, setId] = useState(read);
  useEffect(() => {
    const onHash = () => {
      setId(read());
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);
  return id;
}

function Status({ status }: { status: string }) {
  const st = runStatus(status);
  return <span className={`pill ${pillOfTone(st.tone)}`}>{st.label}</span>;
}

/** A runbook's name: its description, or its id when it has none. */
function useRunbookName(): (id: string) => string {
  const runbooks = useRunbooks();
  return (id) => runbooks.data?.runbooks.find((r) => r.id === id)?.description || id;
}

/** Where a kept draft opens again, by what its editor was opened with. */
const draftHref = (name: string) =>
  name === 'new'
    ? newHash
    : name.startsWith('new:')
      ? templateHash + encodeURIComponent(name.slice(4))
      : editHash + encodeURIComponent(name);

/** The runbooks on the hub and their recent runs, or the run the URL opens. */
export function RunbooksPage() {
  const open = useOpenRun();
  const hash = useHash();
  if (hash === newHash) {
    return <RunbookEditor key="new" />;
  }
  if (hash.startsWith(templateHash)) {
    const t = templateOf(runbookTemplates, decodeURIComponent(hash.slice(templateHash.length)));
    if (!t) {
      return <RunbookEditor key="new" />;
    }
    return (
      <TemplateStart
        key={t.id}
        template={t}
        kind="runbook"
        back={{ href: '#/runbooks', label: 'Runbooks' }}
        editor={(yaml, pristine) => <RunbookEditor initial={yaml} pristine={pristine} draftName={`new:${t.id}`} />}
      />
    );
  }
  if (hash.startsWith(editHash)) {
    const file = decodeURIComponent(hash.slice(editHash.length));
    return <RunbookEditor key={file} file={file} />;
  }
  return open ? <RunPage key={open} id={open} /> : <ListPage />;
}

function ListPage() {
  const runbooks = useRunbooks();
  const runs = useRunbookRuns();
  const list = runbooks.data?.runbooks ?? [];
  const now = useNow();
  // A plan link (#/runbooks/plan/<id>) opens that runbook's plan.
  const planned = planOfHash(useHash());
  // Absent on a hub that keeps its configuration in files.
  const files = useRunbookFiles();
  const fileOf = (id: string) => files.data?.find((f) => f.id === id)?.file;
  const nameOf = (id: string) => list.find((r) => r.id === id)?.description || id;

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Runbooks <Tip id="runbooks" />
          </>
        }
        description="Step-by-step procedures with checks, prompts and a way back."
        actions={
          files.isSuccess ? (
            <a className={`${buttonClass('primary')} runbooks-new`} href={newHash}>
              New runbook
            </a>
          ) : undefined
        }
      />

      <ResumeDrafts kind="runbook" templates={runbookTemplates} hrefOf={draftHref} />
      {runbooks.data?.errors.map((e) => (
        <div key={e} className="error-box" role="alert">
          {e}
        </div>
      ))}
      {runbooks.isError ? (
        <div className="error-box" role="alert">
          Could not load runbooks: {runbooks.error.message}
        </div>
      ) : runbooks.isPending ? (
        <p className="muted">Loading runbooks…</p>
      ) : list.length === 0 ? (
        files.isSuccess ? (
          <EmptyState
            title="Write down a procedure once"
            action={<TemplatePicker templates={runbookTemplates} hrefOf={templateHref} label="Starter templates" />}
          >
            A runbook runs its steps in order, asks before it acts and can roll back. Start from a template: it opens
            in the workbench, and nothing runs until you start it.
          </EmptyState>
        ) : (
          <EmptyState title="No runbooks yet">
            Put runbook YAML files in the hub&apos;s runbooks directory (<code>--runbooks-dir</code>) and they appear
            here.
          </EmptyState>
        )
      ) : (
        <ul className="runbook-list">
          {list.map((r) => (
            <RunbookCard
              // Remounted when a link asks for its plan, so the plan opens.
              key={r.id === planned ? `${r.id}:plan` : r.id}
              runbook={r}
              file={fileOf(r.id)}
              planned={r.id === planned}
            />
          ))}
        </ul>
      )}

      <h2 className="section-title">Recent runs</h2>
      {runs.isError ? (
        <div className="error-box" role="alert">
          Could not load runs: {runs.error.message}
        </div>
      ) : !runs.data || runs.data.length === 0 ? (
        <p className="muted">{runs.isPending ? 'Loading…' : 'No runs yet.'}</p>
      ) : (
        <ul className="runbook-list">
          {runs.data.map((r) => (
            <li key={r.id} className="runbook-card">
              <div className="runbook-row">
                <span className="runbook-name">
                  <a href={runHash + encodeURIComponent(r.id)}>{nameOf(r.runbook_id)}</a>
                  <span className="muted small mono">{r.runbook_id}</span>
                </span>
                <Status status={r.status} />
              </div>
              <span className="muted small" title={formatDateTime(r.started_at)}>
                Started {relativeTime(r.started_at, now)} by {startedByLabel(r.started_by)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </main>
  );
}

function RunbookCard({ runbook, file, planned }: { runbook: Runbook; file?: string; planned: boolean }) {
  const [planning, setPlanning] = useState(planned);
  const start = useStartRunbook();
  const card = useRef<HTMLLIElement>(null);
  // A link to this runbook's plan (the command bar makes them) brings the card into view.
  useEffect(() => {
    if (planned) {
      card.current?.scrollIntoView({ block: 'center' });
    }
  }, [planned]);
  return (
    <li ref={card} className={planned ? 'runbook-card runbook-card-planned' : 'runbook-card'}>
      <div className="runbook-row">
        {/* Called by its name; its id is the small print. */}
        <span className="runbook-name">
          <strong>{runbook.description || runbook.id}</strong>
          <span className="muted small mono">{runbook.id}</span>
        </span>
        <span className="muted small">
          {runbook.steps} {runbook.steps === 1 ? 'step' : 'steps'}
        </span>
      </div>
      <div className="runbook-actions">
        <button
          className="btn"
          type="button"
          aria-expanded={planning}
          onClick={() => {
            setPlanning(!planning);
          }}
        >
          {planning ? 'Hide test' : 'Test'}
        </button>
        <button
          className="btn btn-primary"
          type="button"
          disabled={start.isPending}
          onClick={() => {
            start.mutate(runbook.id, {
              onSuccess: (run) => {
                window.location.hash = runHash + encodeURIComponent(run.id);
              },
            });
          }}
        >
          Start run
        </button>
        {file ? (
          <a className="btn btn-ghost" href={editHash + encodeURIComponent(file)}>
            Edit
          </a>
        ) : null}
      </div>
      {start.isError ? (
        <p className="error" role="alert">
          {start.error.message}
        </p>
      ) : null}
      {planning ? <Plan id={runbook.id} /> : null}
    </li>
  );
}

function Plan({ id }: { id: string }) {
  const plan = useRunbookPlan(id, true);
  if (plan.isError) {
    return (
      <p className="error" role="alert">
        Could not test this runbook: {plan.error.message}
      </p>
    );
  }
  if (!plan.data) {
    return <p className="muted">Testing…</p>;
  }
  return (
    <>
      <p className="muted small">What a run would do, and what policy decides now. Nothing has run.</p>
      <ol className="runbook-steps">
        {plan.data.steps.map((s) => (
          <li key={s.id} className="runbook-step">
            <PlanStep step={s} />
            {s.rollback ? (
              <div className="runbook-sub">
                <span className="muted small">Rollback</span>
                <PlanStep step={s.rollback} />
              </div>
            ) : null}
          </li>
        ))}
      </ol>
    </>
  );
}

const decision = {
  allow: { pill: 'pill-ok', label: 'Allowed' },
  confirm: { pill: 'pill-warn', label: 'Needs approval' },
  deny: { pill: 'pill-bad', label: 'Denied' },
} as const;

function PlanStep({ step }: { step: RunbookPlanStep }) {
  return (
    <>
      <div className="runbook-row">
        <span className="runbook-name">
          <strong>{stepTitle(step)}</strong>
          <span className="muted small">{sentence(stepDetail(step))}</span>
        </span>
        {step.decision ? <span className={`pill ${decision[step.decision].pill}`}>{decision[step.decision].label}</span> : null}
      </div>
      {step.action ? (
        <span className="muted small mono">
          {step.action} ({step.class})
        </span>
      ) : null}
      {step.reason ? <span className="error">{step.reason}</span> : null}
    </>
  );
}

function RunPage({ id }: { id: string }) {
  const run = useRunbookRun(id);
  return (
    <main className="content">
      <a className="back-link" href="#/runbooks">
        ← Runbooks
      </a>
      {run.isError ? (
        <div className="error-box" role="alert">
          Could not load this run: {run.error.message}
        </div>
      ) : !run.data ? (
        <p className="muted">Loading the run…</p>
      ) : (
        <RunDetail run={run.data} />
      )}
    </main>
  );
}

function RunDetail({ run }: { run: RunbookRun }) {
  const awaiting = run.steps.find((s) => s.id === run.awaiting);
  const nameOf = useRunbookName();
  // Absent on a hub that keeps its configuration in files: the runbook is then edited there.
  const file = useRunbookFiles().data?.find((f) => f.id === run.runbook_id)?.file;
  // A log line about a step names it by its place in the list, as the steps are numbered.
  const stepNo = (id: string) => run.steps.findIndex((s) => s.id === id) + 1;
  const logText = (l: RunbookRun['log'][number]) => {
    const no = l.step ? stepNo(l.step) : 0;
    const text = runLogText({ ...l, step: no > 0 ? undefined : l.step });
    return no > 0 ? `Step ${String(no)}: ${text}` : text;
  };
  const stopped = run.can_retry || run.can_rollback || run.can_pass_over;
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{nameOf(run.runbook_id)}</h1>
          <p className="muted small" title={formatDateTime(run.started_at)}>
            <span className="mono">{run.runbook_id}</span> · started by {startedByLabel(run.started_by)}
          </p>
        </div>
        <div className="runbook-actions runbook-head-actions">
          <Status status={run.status} />
          {/* Always here, so its dialog stays open while the run moves on (a step fails, or ends). */}
          {run.can_stop ? <StopRun run={run} /> : null}
        </div>
      </div>

      {stopped ? <Stopped run={run} file={file} /> : null}
      {awaiting?.prompt ? <Prompt key={awaiting.id} run={run} step={awaiting} /> : null}
      {run.error ? (
        <div className="error-box" role="alert">
          <Explained error={run.error} />
        </div>
      ) : null}

      <h2 className="section-title">Steps</h2>
      <ol className="runbook-steps">
        {run.steps.map((s, i) => (
          <Step key={s.id} step={s} no={i + 1} />
        ))}
      </ol>

      <h2 className="section-title">Log</h2>
      <ol className="runbook-log" aria-label="Run log">
        {run.log.map((l, i) => (
          <li key={`${l.at}-${String(i)}`}>
            <span className="muted">{new Date(l.at).toLocaleTimeString()}</span> {logText(l)}
          </li>
        ))}
      </ol>
    </>
  );
}

/**
 * An error as a person reads it: a plain sentence first when it is one we know, the hub's words
 * under Details; one we do not know, as the hub wrote it.
 */
function Explained({ error }: { error: string }) {
  const e = explainError(error, startedByLabel);
  if (!e.lead) {
    return <pre className="runbook-step-error">{e.detail}</pre>;
  }
  return (
    <div className="runbook-explained">
      <p className="runbook-explained-lead">{e.lead}</p>
      <details className="runbook-explained-details">
        <summary>Details</summary>
        <pre className="runbook-step-error">{e.detail}</pre>
      </details>
    </div>
  );
}

/** A step of the run, named as the workbench names it, with what it does in plain words. */
function Step({ step, no }: { step: RunbookStep; no: number }) {
  const rollback = step.rollback;
  return (
    <li className="runbook-step">
      <div className="runbook-row">
        <span className="runbook-step-head">
          <span className="runbook-no" aria-hidden="true">
            {no}
          </span>
          <span className="runbook-name">
            <strong>{stepTitle(step, Infinity)}</strong>
            <span className="muted small">{sentence(stepDetail(step))}</span>
            {step.description ? <span className="muted small">{step.description}</span> : null}
          </span>
        </span>
        <Status status={step.status} />
      </div>
      {step.attempts > 1 ? <span className="muted small">{step.attempts} attempts</span> : null}
      {step.error ? <Explained error={step.error} /> : null}
      {rollback && rollback.status !== 'pending' ? (
        <div className="runbook-sub">
          <div className="runbook-row">
            <span className="muted small">Undo: {actionDetail('', rollback.what)}</span>
            <Status status={rollback.status} />
          </div>
          {rollback.error ? <Explained error={rollback.error} /> : null}
        </div>
      ) : null}
    </li>
  );
}

/** What an operator can do with a run that stopped. */
function Stopped({ run, file }: { run: RunbookRun; file?: string }) {
  const retry = useRunbookRunAction(run.id, () => api.retryRunbookRun(run.id, run.version));
  const rollback = useRunbookRunAction(run.id, () => api.rollbackRunbookRun(run.id, run.version));
  const passOver = useRunbookRunAction(run.id, () => api.passOverRunbookStep(run.id, run.pass_over_step ?? '', run.version));
  const busy = retry.isPending || rollback.isPending || passOver.isPending;
  const inRollback = run.phase === 'rollback';
  // Nothing to undo with: no step of this runbook names a rollback.
  const undoable = run.steps.some((s) => s.rollback);
  const failure = retry.error ?? rollback.error ?? passOver.error;
  return (
    <section className="runbook-stopped" aria-labelledby="runbook-stopped-title">
      {/* Says why it stopped in the words of its status pill: Failed, or Stopped when no answer came. */}
      <strong id="runbook-stopped-title">
        {run.status === 'unknown' ? 'A step did not answer' : inRollback ? 'A rollback step failed' : 'A step failed'}
      </strong>
      <p className="small">
        {run.status === 'unknown'
          ? 'No answer came back from this step, so it may or may not have happened. Check the device, then choose.'
          : inRollback
            ? 'Retry the rollback step, or pass over it and go on rolling back.'
            : undoable
              ? 'Retry the step, or undo the completed steps through their rollback steps.'
              : 'Fix what made it fail, then retry the step.'}
        {file && !inRollback && run.status !== 'unknown' ? ' A change to the runbook applies to the next run.' : ''}
        {run.can_skip ? ' Or skip the step and go on with the next one.' : ''}
      </p>
      {failure ? (
        <p className="error" role="alert">
          {failure.message}
        </p>
      ) : null}
      <div className="runbook-actions">
        <button
          className="btn btn-primary"
          type="button"
          disabled={busy || !run.can_retry}
          onClick={() => {
            retry.mutate(undefined);
          }}
        >
          {inRollback ? 'Retry rollback step' : 'Retry step'}
        </button>
        {run.can_skip ? <SkipStep run={run} disabled={busy} /> : null}
        {inRollback ? (
          <button
            className="btn"
            type="button"
            disabled={busy || !run.can_pass_over}
            onClick={() => {
              passOver.mutate(undefined);
            }}
          >
            Pass over and continue
          </button>
        ) : undoable ? (
          <button
            className="btn"
            type="button"
            disabled={busy || !run.can_rollback}
            onClick={() => {
              rollback.mutate(undefined);
            }}
          >
            Roll back
          </button>
        ) : null}
        {file ? (
          // The fix may be in the runbook itself; a run goes on with the file it started from.
          <a
            className="btn btn-ghost"
            href={editHash + encodeURIComponent(file)}
            title="Changes apply to the next run: this one keeps the steps it started with."
          >
            Edit runbook
          </a>
        ) : null}
      </div>
    </section>
  );
}

/** Skips the step a run stopped at, once confirmed; a dangerous one asks for the password again. */
function SkipStep({ run, disabled }: { run: RunbookRun; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  const skip = useSkipRunbookStep(run);
  const no = run.steps.findIndex((s) => s.id === run.skip_step) + 1;
  const step = run.steps[no - 1];
  if (!step) {
    return null;
  }
  return (
    <>
      <button
        className="btn"
        type="button"
        disabled={disabled}
        onClick={() => {
          skip.reset();
          setOpen(true);
        }}
      >
        Skip step
      </button>
      {open ? (
        <ConfirmDialog
          title={`Skip step ${String(no)}?`}
          actionClass={run.skip_dangerous ? 'dangerous' : 'safe'}
          asksPassword={run.skip_dangerous}
          confirmLabel="Skip step"
          pendingLabel="Skipping…"
          pending={skip.isPending}
          error={skip.error?.message}
          onConfirm={() => {
            skip.mutate(undefined, {
              onSuccess: () => {
                setOpen(false);
              },
            });
          }}
          onClose={() => {
            setOpen(false);
          }}
        >
          <p>
            Marks step {no}, {stepTitle(step, Infinity)}, as skipped and goes on with the next step. What it should have done
            stays undone, and a roll back leaves it alone.
          </p>
          {step.status === 'unknown' ? <p>No answer came back from it, so it may have half happened: check the device first.</p> : null}
          {run.skip_dangerous ? <p>Its action is dangerous: the steps after it run as if it had done its part.</p> : null}
        </ConfirmDialog>
      ) : null}
    </>
  );
}

/** Stops a run for good, once confirmed. */
function StopRun({ run }: { run: RunbookRun }) {
  const [open, setOpen] = useState(false);
  const stop = useStopRunbookRun(run);
  const busy = run.status === 'running' || run.status === 'rolling_back';
  return (
    <>
      <button
        className="btn btn-ghost"
        type="button"
        onClick={() => {
          stop.reset();
          setOpen(true);
        }}
      >
        Stop run
      </button>
      {open ? (
        <ConfirmDialog
          title="Stop this run?"
          actionClass="safe"
          confirmLabel="Stop run"
          pendingLabel="Stopping…"
          pending={stop.isPending}
          error={stop.error?.message}
          onConfirm={() => {
            stop.mutate(undefined, {
              onSuccess: () => {
                setOpen(false);
              },
            });
          }}
          onClose={() => {
            setOpen(false);
          }}
        >
          <p>Ends the run for good: nothing more of it runs, and it cannot be resumed. Start a new run to try again.</p>
          {busy ? (
            <p>The step it is running is cancelled. An action cancelled while it runs may or may not have completed: check the device.</p>
          ) : null}
        </ConfirmDialog>
      ) : null}
    </>
  );
}

/** Answers the prompt the run is waiting at. A secret answer is never kept here after it is sent. */
function Prompt({ run, step }: { run: RunbookRun; step: RunbookStep }) {
  const [value, setValue] = useState('');
  const now = useNow();
  const answer = useRunbookRunAction(run.id, (v: string) => api.answerRunbookPrompt(run.id, step.id, v));
  const prompt = step.prompt;
  if (!prompt) {
    return null;
  }
  const send = (v: string) => {
    answer.mutate(v, {
      onSettled: () => {
        setValue('');
      },
    });
  };
  const onSubmit = (e: SyntheticEvent) => {
    e.preventDefault();
    send(value);
  };
  return (
    <section className="runbook-prompt" aria-label="Prompt">
      <div className="runbook-row">
        <strong>{prompt.message}</strong>
        {run.deadline ? (
          <span className="pill pill-warn" title={formatDateTime(run.deadline)}>
            Expires in {timeLeft(run.deadline, now)}
          </span>
        ) : null}
      </div>
      {answer.isError ? (
        <p className="error" role="alert">
          {answer.error.message}
        </p>
      ) : null}
      {prompt.kind === 'confirm' ? (
        <div className="runbook-actions">
          <button
            className="btn btn-primary"
            type="button"
            disabled={answer.isPending}
            onClick={() => {
              send('yes');
            }}
          >
            Yes
          </button>
          <button
            className="btn"
            type="button"
            disabled={answer.isPending}
            onClick={() => {
              send('no');
            }}
          >
            No
          </button>
        </div>
      ) : (
        <form className="runbook-answer" onSubmit={onSubmit}>
          <label className="field">
            {prompt.secret ? 'Answer (secret, never stored)' : 'Answer'}
            <input
              type={prompt.secret ? 'password' : 'text'}
              autoComplete="off"
              value={value}
              onChange={(e) => {
                setValue(e.target.value);
              }}
            />
          </label>
          <button className="btn btn-primary" type="submit" disabled={answer.isPending || value === ''}>
            Send answer
          </button>
        </form>
      )}
    </section>
  );
}
