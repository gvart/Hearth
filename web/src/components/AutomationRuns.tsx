import { useMemo, useState } from 'react';
import { useAutomationRuns, useDeleteAutomation, type AutomationRun } from '../api/admin.ts';
import { useRunAutomation } from '../api/automations.ts';
import { runRefusal } from '../automations/runnow.ts';
import { buttonClass, type ButtonVariant } from './ui/classes.ts';
import { dismissFlash, flash } from './ui/flashes.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { formatDateTime, relativeTime } from '../format.ts';
import { pluginNames } from '../pluginui.ts';
import { stepSpecs } from '../automations/model.ts';
import { runStepLabels, type StepIn } from '../automations/runlabels.ts';
import { indicatorOf, runStatus } from '../runstatus.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Alert, Button, StatusIndicator, Table, TableFilter } from './ui/index.tsx';
import { CommandOutput } from './RunOutput.tsx';
import { leaveTo } from './ui/leave.ts';
import './SettingsPage.css';

/** The status words a run list can be narrowed to, as the runs on it say them. */
function statusChoices(runs: readonly AutomationRun[]): string[] {
  return [...new Set(runs.map((r) => runStatus(r.status).label))].sort();
}

/** The recent runs of an automation, as `hearth automation runs` lists them: each step by what it did. */
export function AutomationRuns({ id, written }: { id: string; written: { triggers: StepIn[]; actions: StepIn[] } }) {
  const runs = useAutomationRuns(id);
  const list = runs.data ?? [];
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
      <Table<AutomationRun>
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
          match: (r) => status === '' || runStatus(r.status).label === status,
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
            sortingField: (r) => runStatus(r.status).label,
            cell: (r) => <StatusIndicator type={indicatorOf(r.status)}>{runStatus(r.status).label}</StatusIndicator>,
          },
          {
            id: 'steps',
            header: 'What happened',
            cell: (r) => {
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
                          <span className={s.status ? `auto-run-step-${s.tone}` : undefined} title={r.steps[i]?.error}>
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
                  {r.error ? <span className="error small">{r.error}</span> : null}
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

/**
 * Runs an automation now, by its manual trigger, as `hearth automation run` does. While policy holds
 * the run for approval a message says so; once it starts, a message links to its runs.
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
        flash({
          id: flashId,
          type: 'info',
          header: `Starting ${called}`,
          content: 'If policy holds the run for approval, it starts once someone approves it on the Approvals page.',
          dismissible: false,
        });
        // Answered also when this button is gone meanwhile, such as after a long hold.
        run.mutateAsync({ id, revision }).then(
          (res) => {
            flash({
              id: flashId,
              type: res.warning ? 'warning' : 'success',
              header: `Run started: ${called}`,
              content: `It shows in Recent runs once it finishes.${res.warning ? ` ${res.warning}` : ''}`,
              action: viewRuns,
              autoDismiss: !res.warning,
            });
          },
          (err: unknown) => {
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
