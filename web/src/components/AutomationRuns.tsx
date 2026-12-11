import { useEffect, useMemo, useRef, useState } from 'react';
import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { adminApi, useAutomationRuns, useDeleteAutomation, type AutomationRun } from '../api/admin.ts';
import { api, ApiError } from '../api/client.ts';
import { useApprovals } from '../api/hooks.ts';
import { useRunAutomation } from '../api/automations.ts';
import { runRefusal } from '../automations/runnow.ts';
import { buttonClass, type ButtonVariant } from './ui/classes.ts';
import { dismissFlash, flash } from './ui/flashes.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { formatDateTime, relativeTime } from '../format.ts';
import { pluginNames } from '../pluginui.ts';
import { stepSpecs } from '../automations/model.ts';
import { pastDue, runScope } from '../automations/follow.ts';
import { heldRunLabel, heldRunRequest, heldRuns, runOutcome, runStepLabels, type HeldRun, type StepIn } from '../automations/runlabels.ts';
import { startedByLabel } from '../audit.ts';
import { indicatorOf, runStatus } from '../runstatus.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Alert, Button, ExpandableSection, StatusIndicator, Table, TableFilter } from './ui/index.tsx';
import { CommandOutput, ProblemText } from './RunOutput.tsx';
import { stepProblem } from './pluginErrors.ts';
import { leaveTo } from './ui/leave.ts';
import './SettingsPage.css';

/** A row of Recent runs: a run the hub recorded, or one under way that waits for an approval. */
type RunRow = AutomationRun & { held?: HeldRun };

/** How a row's status reads. */
function rowStatus(r: RunRow): string {
  return r.held ? 'Waiting for approval' : runStatus(r.status).label;
}

/** The status words a run list can be narrowed to, as the runs on it say them. */
function statusChoices(runs: readonly RunRow[]): string[] {
  return [...new Set(runs.map(rowStatus))].sort();
}

/** A held run as a row: it started at the latest when its step was held. */
function heldRow(h: HeldRun): RunRow {
  return { id: h.run, trigger_id: '', started_at: h.since, finished_at: '', status: 'held', steps: [], held: h };
}

/** A failed step's error in words, for its tooltip. */
function stepTitle(error: string | undefined): string | undefined {
  return error ? stepProblem(error, undefined, undefined, startedByLabel).title : undefined;
}

/** The recent runs of an automation, as `hearth automation runs` lists them: each step by what it did. */
export function AutomationRuns({ id, written }: { id: string; written: { triggers: StepIn[]; actions: StepIn[] } }) {
  const runs = useAutomationRuns(id);
  const recorded = runs.data;
  // A run is recorded once it has finished: one whose step waits for an approval is known by it.
  const pending = useApprovals('pending').data;
  const held = useMemo(() => heldRuns(pending ?? [], id, new Set((recorded ?? []).map((r) => r.id))), [pending, id, recorded]);
  const list = useMemo<RunRow[]>(() => [...held.map(heldRow), ...(recorded ?? [])], [held, recorded]);
  // Once a held run's approval is decided, the run goes on or ends: read its runs again at once.
  const heldIds = held.map((h) => h.run).join(' ');
  const lastHeld = useRef(heldIds);
  const refetchRuns = runs.refetch;
  useEffect(() => {
    const before = lastHeld.current.split(' ').filter(Boolean);
    lastHeld.current = heldIds;
    if (before.some((r) => !heldIds.split(' ').includes(r))) {
      void refetchRuns();
    }
  }, [heldIds, refetchRuns]);
  const [status, setStatus] = useState('');
  const typeLabel = (t: string) => stepSpecs.triggers[t]?.label ?? stepSpecs.actions[t]?.label ?? stepSpecs.conditions[t]?.label ?? t;
  // A plugin command reads as the audit log names it: "Turned on", on "Porch (Lamps)".
  const hasPlugin = written.actions.some((a) => a.type === 'plugin_command');
  const views = usePluginViews().data?.plugins;
  const runtime = usePlugins(hasPlugin).data?.plugins;
  const plugins = useMemo(() => (hasPlugin ? pluginNames(views ?? [], runtime ?? []) : undefined), [hasPlugin, views, runtime]);
  const choices = statusChoices(list);
  // As of the last read: relative times move on with each one.
  const now = runs.dataUpdatedAt;
  return (
    <div id="automation-runs">
      <Table<RunRow>
        label="Recent runs"
        items={list}
        rowKey={(r) => r.id}
        loading={runs.isPending}
        error={
          runs.isError ? (
            <Alert type="error" header="Could not load runs" action={<Button onClick={() => void runs.refetch()}>Retry</Button>}>
              {runs.error.message}
            </Alert>
          ) : undefined
        }
        empty={<p className="muted">No runs yet. It runs when one of its triggers fires, or by hand with Run now.</p>}
        preferencesKey="automation-runs"
        defaultPageSize={10}
        propertyFilter={{
          controls:
            choices.length > 1 ? (
              <TableFilter label="Status" value={status} options={choices.map((c) => ({ value: c, label: c }))} onChange={setStatus} />
            ) : null,
          match: (r) => status === '' || rowStatus(r) === status,
          active: status !== '',
          clear: () => {
            setStatus('');
          },
        }}
        columns={[
          {
            id: 'started',
            header: 'Started',
            alwaysVisible: true,
            sortingField: (r) => Date.parse(r.started_at),
            cell: (r) => (
              <span className="small" title={formatDateTime(r.started_at)}>
                {relativeTime(r.started_at, now)}
              </span>
            ),
          },
          {
            id: 'status',
            header: 'Status',
            alwaysVisible: true,
            sortingField: rowStatus,
            cell: (r) =>
              r.held ? (
                <StatusIndicator type="pending">Waiting for approval</StatusIndicator>
              ) : (
                <StatusIndicator type={indicatorOf(r.status)}>{runStatus(r.status).label}</StatusIndicator>
              ),
          },
          {
            id: 'steps',
            header: 'What happened',
            cell: (r) => {
              if (r.held) {
                return (
                  <div className="auto-run">
                    <span className="small">{heldRunLabel(r.held)}</span>
                    <a className="small" href="#/approvals">
                      Review in Approvals
                    </a>
                  </div>
                );
              }
              const steps = runStepLabels(r.steps, written, typeLabel, plugins);
              return (
                <div className="auto-run">
                  {r.steps.length > 0 ? (
                    <p className="auto-run-steps small">
                      {steps.map((s, i) => (
                        <span key={`${r.steps[i]?.id ?? ''}-${String(i)}`} className="auto-run-step">
                          {i > 0 ? (
                            <span className="muted" aria-label="then">
                              {' → '}
                            </span>
                          ) : null}
                          <span
                            className={s.status ? `auto-run-step-${s.tone}` : undefined}
                            title={stepTitle(r.steps[i]?.error)}
                          >
                            {s.label}
                            {s.status ? ` · ${s.status.label}` : ''}
                          </span>
                        </span>
                      ))}
                    </p>
                  ) : null}
                  {r.steps[0]?.ran_on ? (
                    <span className="muted small">
                      Ran on the device{r.steps[0].hub_unreachable ? ' while the hub was unreachable' : ''}
                    </span>
                  ) : null}
                  {r.error ? <ProblemText problem={stepProblem(r.error, r.steps.find((st) => st.error)?.id, undefined, startedByLabel)} /> : null}
                  {r.steps
                    .filter((s) => s.output)
                    .map((s, _, withOutput) => (
                      <CommandOutput key={s.id} output={s.output} label={withOutput.length > 1 ? `Output of ${s.id}` : 'Output'} />
                    ))}
                </div>
              );
            },
          },
        ]}
      />
    </div>
  );
}

const sleep = (ms: number) =>
  new Promise<void>((resolve) => {
    setTimeout(resolve, ms);
  });

/** How long a run by hand is followed to its end, besides a hold: past it, Recent runs still says how it ended. */
const followFor = 10 * 60_000;

/** How long after it started the run is read again: often at first, as most runs end within seconds. */
const lookAfter = (elapsed: number) => (elapsed < 10_000 ? 1_000 : elapsed < 60_000 ? 2_000 : 5_000);

/** Shows the runs of automation id: on its own page, scrolls to them; elsewhere, opens that page. */
function showRuns(id: string) {
  const page = `#/automations/edit/${encodeURIComponent(id)}`;
  if (window.location.hash.split('?')[0] === page) {
    document.getElementById('automation-runs')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  } else {
    window.location.hash = page;
  }
}

/** The message on how a run by hand ended: done goes by itself; denied or failed stays, with what to do. */
function flashOutcome(flashId: string, id: string, run: AutomationRun, called: string, warning?: string, asked?: string) {
  const o = runOutcome(run, called);
  const view = (
    <Button
      onClick={() => {
        dismissFlash(flashId);
        showRuns(id);
      }}
    >
      View run
    </Button>
  );
  flash({
    id: flashId,
    type: warning && o.type === 'success' ? 'warning' : o.type,
    header: o.header,
    // What happened, what to do, and the hub's own words behind Show details.
    content: (
      <>
        {o.problem ? <p>{o.problem.title}</p> : null}
        {o.problem?.hint ? (
          <p className="muted small">
            {o.problem.hint}
            {/* The fix of a missing grant is on the Policy page: one link there, the flash's button views the run. */}
            {o.policy ? (
              <>
                {' '}
                <a href="#/settings/policy">Open Policy</a>
              </>
            ) : null}
          </p>
        ) : null}
        {warning ? <p>{warning}</p> : null}
        {o.problem && o.problem.details !== o.problem.title ? (
          <ExpandableSection header="Show details">
            <pre className="run-output-text" tabIndex={0} aria-label="Error details">
              {o.problem.details}
            </pre>
          </ExpandableSection>
        ) : null}
      </>
    ),
    action: view,
    autoDismiss: o.type === 'success' && !warning,
    // About this automation: shown on its page, on Automations and where it was asked; hidden elsewhere until dismissed.
    scope: runScope(id, asked),
  });
}

/** A run by hand being followed to its end. */
interface Followed {
  runId: string;
  called: string;
  flashId: string;
  warning?: string;
  /** The page it was asked on: its outcome shows there too. */
  asked?: string;
  started: number;
  /** Followed until then: a hold moves it to the approval's expiry, a decision a minute on. */
  until: number;
  /** The hold its message shows. */
  shown?: HeldRun;
}

/** The runs by hand followed now, by automation: one loop for each automation, however many clicks. */
const following = new Map<string, Map<string, Followed>>();

/** How many of an automation's newest runs a look reads: enough for the runs followed, not its history. */
const runsRead = (followed: number) => Math.min(100, 5 + followed);

/** Resolves once the page is shown: nothing is read while it is hidden (another tab, a locked phone). */
function whenShown(): Promise<void> {
  if (!document.hidden) {
    return Promise.resolve();
  }
  return new Promise((resolve) => {
    const onChange = () => {
      if (!document.hidden) {
        document.removeEventListener('visibilitychange', onChange);
        resolve();
      }
    };
    document.addEventListener('visibilitychange', onChange);
  });
}

/**
 * Follows a run by hand that started until the hub records it (it records a run once it has
 * finished): its outcome then replaces the message (done, or denied or failed with why and what to
 * do). While policy holds one of its steps for approval, a message says so and links to Approvals; a
 * run can be held again after one is decided. Runs of the same automation share one loop, which
 * reads the pending approvals and the automation's few newest runs, and pauses while the page is
 * hidden (its deadlines do not move). It lives on when the button is gone (the person went to
 * Approvals); a read refused as signed out ends it.
 */
// Approvals follows an approved run with the same loop; moving it out would move this file's whole follow-up.
// eslint-disable-next-line react-refresh/only-export-components
export function followRun(qc: QueryClient, id: string, runId: string, called: string, flashId: string, warning?: string, asked?: string): string {
  const now = Date.now();
  const f: Followed = { runId, called, flashId, warning, asked, started: now, until: now + followFor };
  const runs = following.get(id);
  // A run followed already keeps its message and its hold; it is now asked about here too.
  const was = runs?.get(runId);
  if (was) {
    was.asked = asked ?? was.asked;
    return was.flashId;
  }
  if (runs) {
    runs.set(runId, f);
    return flashId;
  }
  const followed = new Map([[runId, f]]);
  following.set(id, followed);
  void followLoop(qc, id, followed).finally(() => following.delete(id));
  return flashId;
}

async function followLoop(qc: QueryClient, id: string, followed: Map<string, Followed>) {
  const runsChanged = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ['automations', 'runs', id] }),
      qc.invalidateQueries({ queryKey: ['automations', 'all-runs'] }),
    ]);
  while (followed.size > 0) {
    const newest = Math.max(...[...followed.values()].map((f) => f.started));
    await sleep(lookAfter(Date.now() - newest));
    await whenShown();
    let pending: Awaited<ReturnType<typeof api.approvals>>;
    let runs: AutomationRun[];
    try {
      [pending, runs] = await Promise.all([api.approvals('pending'), adminApi.automationRuns(id, runsRead(followed.size))]);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        for (const f of followed.values()) {
          dismissFlash(`run-held-${f.runId}`);
          dismissFlash(f.flashId);
        }
        return;
      }
      // A read that keeps failing keeps nothing followed past its time.
      for (const f of pastDue(followed.values(), Date.now())) {
        followed.delete(f.runId);
        dismissFlash(`run-held-${f.runId}`);
        flash({ id: f.flashId, type: 'info', header: `Still running: ${f.called}`, content: 'It shows in Recent runs once it finishes.', autoDismiss: true });
      }
      continue;
    }
    for (const f of [...followed.values()]) {
      const heldFlash = `run-held-${f.runId}`;
      const done = runs.find((r) => r.id === f.runId);
      if (done) {
        followed.delete(f.runId);
        dismissFlash(heldFlash);
        flashOutcome(f.flashId, id, done, f.called, f.warning, f.asked);
        void runsChanged();
        if (f.shown) {
          void qc.invalidateQueries({ queryKey: ['approvals'] });
        }
        continue;
      }
      const held = heldRuns(pending, id).find((h) => h.run === f.runId);
      if (held && held.approval !== f.shown?.approval) {
        f.shown = held;
        f.until = Math.max(f.until, Date.parse(held.expires) + 30_000);
        dismissFlash(f.flashId);
        flash({
          id: heldFlash,
          type: 'info',
          header: `Waiting for approval: ${f.called}`,
          content: `${heldRunLabel(held)}. It goes on once someone approves it; until then Recent runs shows the run as waiting.`,
          action: (
            <a className={buttonClass('secondary')} href="#/approvals">
              Review
            </a>
          ),
        });
        void qc.invalidateQueries({ queryKey: ['approvals'] });
      } else if (!held && f.shown) {
        // Decided: the run goes on, or ends with the step denied. Its outcome follows.
        f.shown = undefined;
        f.until = Math.max(f.until, Date.now() + 60_000);
        dismissFlash(heldFlash);
        flash({
          id: f.flashId,
          type: 'in-progress',
          header: `Running ${f.called}`,
          content: 'The approval is no longer waiting. How the run ends shows here.',
          scope: runScope(id, f.asked),
        });
        void qc.invalidateQueries({ queryKey: ['approvals'] });
      }
      if (Date.now() >= f.until) {
        // Still going after all this time: Recent runs shows how it ends.
        followed.delete(f.runId);
        dismissFlash(heldFlash);
        flash({ id: f.flashId, type: 'info', header: `Still running: ${f.called}`, content: 'It shows in Recent runs once it finishes.', autoDismiss: true });
        void runsChanged();
      }
    }
  }
}

/** While the run request itself is unanswered after this long, a hold of it is looked for. */
const requestHoldLook = 1_500;

/**
 * Runs an automation now, by its manual trigger, as `hearth automation run` does. While policy holds
 * the run for approval a message says so; once it starts, a message says it runs and links to its
 * runs; if policy then holds one of its steps, a message says which and links to Approvals; once it
 * ends, a message says how (followRun).
 */
export function RunNowButton({
  id,
  revision,
  name,
  disabledReason,
  variant = 'secondary',
  small,
  label = 'Run now',
  onViewRuns,
}: {
  id: string;
  /** The revision of the file the person sees: the hub runs that one, or refuses if it changed. */
  revision: string;
  /** What the automation is called (its description), shown in place of its id when set. */
  name?: string;
  disabledReason?: string;
  variant?: ButtonVariant;
  small?: boolean;
  label?: string;
  /** Shows its runs on this page; without it, the message links to the automation's page. */
  onViewRuns?: () => void;
}) {
  const run = useRunAutomation();
  const qc = useQueryClient();
  const called = name || id;
  const flashId = `run-automation-${id}`;
  const viewRuns = onViewRuns ? (
    <Button
      onClick={() => {
        dismissFlash(flashId);
        onViewRuns();
      }}
    >
      View runs
    </Button>
  ) : (
    <a className={buttonClass('secondary')} href={`#/automations/edit/${encodeURIComponent(id)}`}>
      View runs
    </a>
  );
  return (
    <Button
      variant={variant}
      small={small}
      aria-label={`${label}: ${called}`}
      disabledReason={run.isPending ? 'It is starting.' : disabledReason}
      onClick={() => {
        // The page the run was asked on: the run's success is about this automation, and goes once another page opens.
        const scope = window.location.hash;
        const asked = Date.now();
        const req = { answered: false };
        const answered = () => req.answered;
        flash({
          id: flashId,
          type: 'in-progress',
          header: `Starting ${called}`,
          content: 'If policy holds the run for approval, it starts once someone approves it on the Approvals page.',
          dismissible: false,
        });
        // Still unanswered: policy may hold the request itself. The message then says so and links to it.
        // It is looked for until the request is answered (a password asked first delays the hold).
        void (async () => {
          while (!answered()) {
            await sleep(requestHoldLook);
            const pending = await api.approvals('pending').catch(() => []);
            if (!answered() && heldRunRequest(pending, id, asked)) {
              flash({
                id: flashId,
                type: 'info',
                header: `Waiting for approval to run ${called}`,
                content: 'It starts once someone approves it on the Approvals page.',
                action: (
                  <a className={buttonClass('secondary')} href="#/approvals">
                    Review
                  </a>
                ),
                dismissible: false,
              });
              return;
            }
          }
        })();
        // Answered also when this button is gone meanwhile, such as after a long hold.
        run.mutateAsync({ id, revision }).then(
          (res) => {
            req.answered = true;
            // Under way: how it ends replaces this message (followRun).
            flash({
              id: flashId,
              type: 'in-progress',
              header: `Running ${called}`,
              content: `Its outcome shows here once it finishes.${res.warning ? ` ${res.warning}` : ''}`,
              action: viewRuns,
              scope,
            });
            followRun(qc, id, res.id, called, flashId, res.warning, scope);
          },
          (err: unknown) => {
            req.answered = true;
            const message = err instanceof Error ? err.message : '';
            flash({ id: flashId, type: 'error', header: `${called} did not run`, content: runRefusal(message) });
          },
        );
      }}
    >
      {run.isPending ? 'Starting…' : label}
    </Button>
  );
}

/**
 * The confirmation of deleting an automation, as `hearth config delete` does it: the admin password
 * and, as it cannot be undone, the word "confirm" typed.
 */
export function DeleteAutomationDialog({
  id,
  name,
  onClose,
  onDeleted,
}: {
  id: string;
  /** What the automation is called (its description), shown in place of its id when set. */
  name?: string;
  onClose: () => void;
  /** Called once it is gone; the editor leaves for the list, the list only refreshes. */
  onDeleted?: () => void;
}) {
  const del = useDeleteAutomation();
  return (
    <ConfirmDialog
      title={`Delete ${name || id}`}
      actionClass="dangerous"
      confirmLabel="Delete automation"
      pendingLabel="Deleting…"
      pending={del.isPending}
      error={del.isError ? del.error.message : undefined}
      asksPassword
      typeToConfirm={id}
      onConfirm={() => {
        del.mutate(id, {
          onSuccess: () => {
            onClose();
            onDeleted?.();
          },
        });
      }}
      onClose={onClose}
    >
      <p>
        Every hub stops running {name ? <strong>{name}</strong> : <strong className="mono">{id}</strong>} within seconds; its run history stays. Policy
        decides, and the audit log records it.
      </p>
    </ConfirmDialog>
  );
}

/** Deletes an automation, as `hearth config delete` does. */
export function DeleteAutomationButton({ id, disabled }: { id: string; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        variant="danger"
        disabledReason={disabled ? 'Wait for the save or the test to finish.' : undefined}
        onClick={() => {
          setOpen(true);
        }}
      >
        Delete
      </Button>
      {open ? (
        <DeleteAutomationDialog
          id={id}
          onClose={() => {
            setOpen(false);
          }}
          onDeleted={() => {
            leaveTo('#/automations');
          }}
        />
      ) : null}
    </>
  );
}
