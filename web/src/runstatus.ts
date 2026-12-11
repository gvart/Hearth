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

/** A step policy refused: it never ran, whatever the run's word for it ("Denied" for a run). */
const notRun: RunStatus = { label: 'Denied, not run', tone: 'danger' };

/** The word and tone for a step's status: runStatus, except that a denied step says it did not run. */
export function stepStatus(status: string): RunStatus {
  return status === 'denied' ? notRun : runStatus(status);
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

/** What policy decides on a step before it runs, as the hub's plan or dry run says it. */
export interface StepDecision {
  /** The step as people read it: "Step 3: Run a command". */
  label: string;
  decision?: 'allow' | 'confirm' | 'deny';
  reason?: string;
}

/** The steps policy will refuse, and those it will hold for approval, before anything runs. */
export interface Preflight {
  denied: StepDecision[];
  held: StepDecision[];
}

/** Which steps a run would be stopped at, or held at, by policy as it stands now. */
export function preflight(steps: readonly StepDecision[]): Preflight {
  return {
    denied: steps.filter((s) => s.decision === 'deny'),
    held: steps.filter((s) => s.decision === 'confirm'),
  };
}

/** The headline of a preflight: where a run will stop, or wait; empty when policy lets every step run. */
export function preflightHeader(p: Preflight, what: 'automation' | 'runbook'): string {
  if (p.denied.length > 0) {
    return `A run of this ${what} will stop at a step policy denies`;
  }
  return p.held.length > 0 ? `A run of this ${what} will wait for approval` : '';
}

/**
 * Why policy refuses a step, in words. The hub's reason for a missing grant reads "dangerous action
 * not granted to this automation"; one beyond a device's ceiling names the ceiling.
 */
export function denialReason(reason: string | undefined, what: 'automation' | 'runbook'): string {
  if (!reason || /not granted|denied by the policy configuration/i.test(reason)) {
    return `policy does not let this ${what} take risky actions on its own`;
  }
  if (/capability ceiling/i.test(reason)) {
    return 'the device does not allow it (its capability ceiling)';
  }
  return reason.replace(/: denied by policy$/, '');
}

/** An approval as far as a run needs it: its id, and the run and step it holds in its detail. */
export interface HeldRequest {
  id: string;
  detail: Record<string, unknown>;
}

/** The pending approval holding each step of the run runId, by step id. */
export function heldSteps(approvals: readonly HeldRequest[], runId: string): Map<string, string> {
  const out = new Map<string, string>();
  for (const a of approvals) {
    const { run, step } = a.detail;
    if (run === runId && typeof step === 'string') {
      out.set(step, a.id);
    }
  }
  return out;
}
