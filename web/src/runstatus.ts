// One set of words for how a run or a step of it stands, used by the automation runs, the runbook
// list and run page, and Home: Done, Failed, Denied, Running, Stopped, Waiting for you. The words
// match the activity log's outcomes (Done, Failed, Denied). Apart from the components so
// node --test can check it (web/test/runstatus.test.mjs).

/** How a status looks: its word, and the tone of its pill. */
export interface RunStatus {
  label: string;
  tone: 'ok' | 'warn' | 'danger' | 'neutral';
}

const statuses: Record<string, RunStatus> = {
  // Runs: automation (internal/automation/runtime.go) and runbook (runbook_state.go).
  succeeded: { label: 'Done', tone: 'ok' },
  failed: { label: 'Failed', tone: 'danger' },
  denied: { label: 'Denied', tone: 'danger' },
  cancelled: { label: 'Stopped', tone: 'neutral' },
  skipped: { label: 'Skipped', tone: 'neutral' },
  running: { label: 'Running', tone: 'warn' },
  waiting: { label: 'Waiting for you', tone: 'warn' },
  // A step that did not answer: it may or may not have happened. "Stopped" is a run ended for good.
  unknown: { label: 'Outcome unknown', tone: 'danger' },
  stopped: { label: 'Stopped', tone: 'neutral' },
  rolling_back: { label: 'Rolling back', tone: 'warn' },
  rollback_failed: { label: 'Rollback failed', tone: 'danger' },
  rolled_back: { label: 'Rolled back', tone: 'ok' },
  // Steps.
  fired: { label: 'Started it', tone: 'neutral' },
  ok: { label: 'Done', tone: 'ok' },
  not_met: { label: 'Not met', tone: 'neutral' },
  pending: { label: 'Not run', tone: 'neutral' },
};

/** The word and tone for a run's or a step's status; one the UI does not know reads as written. */
export function runStatus(status: string): RunStatus {
  return statuses[status] ?? { label: status.replace(/_/g, ' '), tone: 'neutral' };
}

/** The status indicator's icon family: the word is always shown with it. */
export type IndicatorType = 'success' | 'error' | 'warning' | 'info' | 'stopped' | 'pending' | 'in-progress';

/**
 * The icon of a status. Running and rolling back are in progress; waiting for you is a warning; a
 * stopped or skipped run is stopped; a step that has not run is pending.
 */
export function indicatorOf(status: string): IndicatorType {
  switch (status) {
    case 'running':
    case 'rolling_back':
      return 'in-progress';
    case 'pending':
      return 'pending';
    case 'fired':
      return 'info';
    default: {
      const tone = runStatus(status).tone;
      return tone === 'ok' ? 'success' : tone === 'danger' ? 'error' : tone === 'warn' ? 'warning' : 'stopped';
    }
  }
}

/** The pill class of a tone. */
export function pillOfTone(tone: RunStatus['tone']): string {
  return { ok: 'pill-ok', warn: 'pill-warn', danger: 'pill-bad', neutral: 'pill-muted' }[tone];
}

/** A step's "what" as a line of its own: "restart systemd:x on pi" reads "Restart systemd:x on pi". */
export function sentence(what: string): string {
  return what.charAt(0).toUpperCase() + what.slice(1);
}
