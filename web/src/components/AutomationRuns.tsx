import { useMemo, useState } from 'react';
import { useAutomationRuns, useDeleteAutomation, type AutomationRun } from '../api/admin.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { formatDateTime } from '../format.ts';
import { pluginNames } from '../pluginui.ts';
import { stepSpecs } from '../automations/model.ts';
import { runStepLabels, type StepIn } from '../automations/runlabels.ts';
import { indicatorOf, runStatus } from '../runstatus.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Alert, Button, StatusIndicator, Table } from './ui/index.tsx';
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
  return (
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
      empty={<p className="muted">No runs yet. It runs when one of its triggers fires, or when you start it by hand.</p>}
      preferencesKey="automation-runs"
      defaultPageSize={10}
      propertyFilter={{
        controls:
          choices.length > 1 ? (
            <label className="ui-table-find">
              <span className="sr-only">Filter runs by status</span>
              <select
                value={status}
                onChange={(e) => {
                  setStatus(e.target.value);
                }}
              >
                <option value="">Any status</option>
                {choices.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </label>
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
          cell: (r) => <span className="small">{formatDateTime(r.started_at)}</span>,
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
              </div>
            );
          },
        },
      ]}
    />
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
