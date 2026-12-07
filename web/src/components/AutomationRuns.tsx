import { useMemo, useState } from 'react';
import { useAutomationRuns, useDeleteAutomation } from '../api/admin.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { formatDateTime } from '../format.ts';
import { pluginNames } from '../pluginui.ts';
import { stepSpecs } from '../automations/model.ts';
import { runStepLabels, type StepIn } from '../automations/runlabels.ts';
import { pillOfTone, runStatus } from '../runstatus.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { leaveTo } from './ui/leave.ts';
import './SettingsPage.css';

/** The recent runs of an automation, as `hearth automation runs` lists them: each step by what it did. */
export function AutomationRuns({ id, written }: { id: string; written: { triggers: StepIn[]; actions: StepIn[] } }) {
  const runs = useAutomationRuns(id);
  const list = runs.data ?? [];
  const typeLabel = (t: string) => stepSpecs.triggers[t]?.label ?? stepSpecs.actions[t]?.label ?? stepSpecs.conditions[t]?.label ?? t;
  // A plugin command reads as the audit log names it: "Turned on", on "Porch (Lamps)".
  const hasPlugin = written.actions.some((a) => a.type === 'plugin_command');
  const views = usePluginViews().data?.plugins;
  const runtime = usePlugins(hasPlugin).data?.plugins;
  const plugins = useMemo(() => (hasPlugin ? pluginNames(views ?? [], runtime ?? []) : undefined), [hasPlugin, views, runtime]);
  return (
    <section className="auto-runs" aria-labelledby="auto-runs-title">
      <h2 id="auto-runs-title" className="section-title">
        Recent runs
      </h2>
      {runs.isError ? (
        <p className="error" role="alert">
          Could not load runs: {runs.error.message}
        </p>
      ) : list.length === 0 ? (
        <p className="muted small">{runs.isPending ? 'Loading…' : 'No runs yet.'}</p>
      ) : (
        <ol>
          {list.map((r) => {
            const status = runStatus(r.status);
            const steps = runStepLabels(r.steps, written, typeLabel, plugins);
            return (
              <li key={r.id} className="auto-run">
                <div className="auto-run-head">
                  <span className="small">{formatDateTime(r.started_at)}</span>
                  <span className={`pill ${pillOfTone(status.tone)}`}>{status.label}</span>
                </div>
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
                          title={r.steps[i]?.error}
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
                {r.error ? <span className="error small">{r.error}</span> : null}
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

/** Deletes an automation, as `hearth config delete` does. */
export function DeleteAutomationButton({ id, disabled }: { id: string; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  const del = useDeleteAutomation();
  return (
    <>
      <button
        type="button"
        className="btn btn-danger"
        disabled={disabled}
        onClick={() => {
          del.reset();
          setOpen(true);
        }}
      >
        Delete
      </button>
      {open ? (
        <ConfirmDialog
          title={`Delete ${id}`}
          actionClass="dangerous"
          confirmLabel="Delete automation"
          pendingLabel="Deleting…"
          pending={del.isPending}
          error={del.isError ? del.error.message : undefined}
          asksPassword
          onConfirm={() => {
            del.mutate(id, {
              onSuccess: () => {
                leaveTo('#/automations');
              },
            });
          }}
          onClose={() => {
            setOpen(false);
          }}
        >
          <p>
            Every hub stops running <strong className="mono">{id}</strong> within seconds; its run history stays.
            Policy decides, and the audit log records it.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}
