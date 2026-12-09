// The steps of an automation run as people say them: "A device went offline → Sent to phone",
// not the ids the hub makes up for steps without one (device-1, notify-1). The hub keeps what a
// trigger saw to itself, so the words come from the automation as written now. No React here:
// web/test/runstatus.test.mjs runs this under Node.

import { pluginEntryWords, startedByLabel, type PluginNames } from '../audit.ts';
import { runStatus, type RunStatus } from '../runstatus.ts';
import { approvalTitle } from '../approvals.ts';
import type { Approval } from '../api/client.ts';
import type { AutomationRun } from '../api/admin.ts';
import { stepProblem, type PluginProblem } from '../components/pluginErrors.ts';

/** A step of a recorded run, as the hub lists it. */
export interface RunStepIn {
  id: string;
  type: string;
  status: string;
}

/** A trigger or an action of the automation as written now: what a run's step is matched with. */
export interface StepIn {
  id: string;
  type: string;
  values: Partial<Record<string, unknown>>;
}

export interface RunStepLabel {
  label: string;
  /** Its status, when it is not the plain outcome (ok, fired). */
  status?: RunStatus;
  tone: RunStatus['tone'];
}

const str = (v: unknown) => (typeof v === 'string' ? v : typeof v === 'number' ? String(v) : '');

/** What started the run, from its trigger as written. */
function triggerLabel(step: RunStepIn, t: StepIn | undefined, typeLabel: (type: string) => string): string {
  const v = t?.values ?? {};
  switch (step.type) {
    case 'device': {
      const who = str(v.device) || 'A device';
      const state = str(v.to);
      return state === 'online' ? `${who} came online` : state === 'offline' ? `${who} went offline` : `${who} came online or went offline`;
    }
    case 'metric': {
      const what = str(v.metric) || 'A metric';
      const on = str(v.device) ? ` on ${str(v.device)}` : '';
      const edge = str(v.above) ? ` above ${str(v.above)}` : str(v.below) ? ` below ${str(v.below)}` : ' crossed its threshold';
      return `${what.charAt(0).toUpperCase()}${what.slice(1)}${on}${edge}`;
    }
    case 'http':
    case 'tcp':
    case 'dns':
      return `${str(v.url) || str(v.address) || str(v.name) || 'A check'} stopped answering`;
    case 'network':
      return 'A host on the network';
    case 'schedule':
      return 'On schedule';
    case 'manual':
      return 'Started by hand';
    default:
      return `Started: ${typeLabel(step.type)}`;
  }
}

/**
 * What a plugin command did, in the words of the audit log: "Turned on Porch (Lamps)". Undefined
 * when the plugin is not known.
 */
function pluginCommandLabel(v: Partial<Record<string, unknown>>, plugins: PluginNames | undefined): string | undefined {
  const plugin = str(v.plugin);
  if (!plugins || !plugin) {
    return undefined;
  }
  const command = str(v.command);
  const words = pluginEntryWords(
    { action: 'plugin.command.safe', target: `${plugin}/${command}`, detail: { plugin, command, device: str(v.device) } },
    plugins,
  );
  if (!words?.on) {
    return undefined;
  }
  // With a device, on reads "Porch (Lamps)"; without one, it is the plugin alone: "Ran Status (Lamps)".
  if (!str(v.device)) {
    return `${words.what ?? `Ran ${command}`} (${words.on})`;
  }
  return words.what ? `${words.what} ${words.on}` : `Ran ${command} on ${words.on}`;
}

/**
 * What an action did, in the past tense, with the channel or service it names; one that was not run
 * (policy denied it) says what it would have done: "Run a command", not "Ran a command".
 */
function actionLabel(type: string, a: StepIn | undefined, typeLabel: (type: string) => string, plugins?: PluginNames, ran = true): string {
  const v = a?.values ?? {};
  switch (type) {
    case 'plugin_command':
      return (ran ? pluginCommandLabel(v, plugins) : undefined) ?? typeLabel(type);
    case 'notify':
      return str(v.channel) ? `${ran ? 'Sent' : 'Send'} to ${str(v.channel)}` : ran ? 'Sent a notification' : 'Send a notification';
    case 'restart':
      return `${ran ? 'Restarted' : 'Restart'} ${str(v.service) || 'a service'}`;
    case 'exec':
      return ran ? 'Ran a command' : 'Run a command';
    case 'webhook':
      return ran ? 'Called a webhook' : 'Call a webhook';
    case 'log':
      return ran ? 'Wrote a log line' : 'Write a log line';
    case 'script':
      return ran ? 'Ran a script' : 'Run a script';
    default:
      return typeLabel(type);
  }
}

/** A step policy refused: it never ran, whatever the run's word for it. */
const notRun: RunStatus = { label: 'Denied, not run', tone: 'danger' };

/**
 * Each step of a run as a label: its trigger by what happened, each action by what it did (its
 * channel, its service). A step is matched with the automation's action of the same id, or of
 * the id the hub gives a step without one (type-N); a step it cannot match uses its type. A plugin
 * command reads as the audit log names it, when the hub's plugins are given.
 */
export function runStepLabels(
  steps: RunStepIn[],
  written: { triggers: StepIn[]; actions: StepIn[] },
  typeLabel: (type: string) => string = (t) => t,
  plugins?: PluginNames,
): RunStepLabel[] {
  const index = (list: StepIn[]) => new Map(list.map((a, i) => [a.id || `${a.type}-${String(i + 1)}`, a]));
  const triggers = index(written.triggers);
  const byId = index(written.actions);
  return steps.map((s, i) => {
    const denied = s.status === 'denied';
    const st = denied ? notRun : runStatus(s.status);
    const plain = s.status === 'ok' || s.status === 'fired';
    const label =
      i === 0 && s.status === 'fired'
        ? triggerLabel(s, triggers.get(s.id), typeLabel)
        : actionLabel(s.type, byId.get(s.id), typeLabel, plugins, !denied);
    return { label, tone: st.tone, status: plain ? undefined : st };
  });
}

/** A pending approval, as far as a run held by it needs: who asked, for what, and when. */
export type HeldRequest = Pick<Approval, 'id' | 'created_at' | 'expires_at' | 'actor_kind' | 'actor_id' | 'action' | 'target' | 'target_name' | 'detail'>;

/** A run of an automation that waits, mid-way, for an approval of one of its steps. */
export interface HeldRun {
  run: string;
  /** The step policy holds. */
  step: string;
  approval: string;
  /** When the step was held: the run started before. */
  since: string;
  /** When the approval expires: the step is then denied. */
  expires: string;
  /** What the step asks for, in words: "Run a command (lab-node-2)". */
  what: string;
}

/**
 * The runs of automation id that wait for an approval of one of their steps, newest first: the hub
 * records a run once it has finished, so a held run is known by its pending approval only (the
 * automation's request, naming the run and the step). A run already recorded is left out.
 */
export function heldRuns(
  pending: readonly HeldRequest[],
  id: string,
  recorded: ReadonlySet<string> = new Set(),
  now: number = Date.now(),
): HeldRun[] {
  const out = new Map<string, HeldRun>();
  for (const a of pending) {
    const { run, step } = a.detail;
    // An expired request is denied by the hub's sweep within minutes: the run is not waiting any more.
    if (Date.parse(a.expires_at) <= now) {
      continue;
    }
    if (a.actor_kind !== 'automation' || a.actor_id !== id || typeof run !== 'string' || run === '' || recorded.has(run)) {
      continue;
    }
    if (!out.has(run)) {
      out.set(run, { run, step: typeof step === 'string' ? step : '', approval: a.id, since: a.created_at, expires: a.expires_at, what: approvalTitle(a) });
    }
  }
  return [...out.values()].sort((x, y) => Date.parse(y.since) - Date.parse(x.since));
}

/** How much earlier than the click a held request may be dated: the hub's clock and the browser's differ. */
const clockSkew = 5_000;

/**
 * The pending approval of a run by hand of automation id itself (automation.run), if policy holds
 * one made since asked (the click, in ms): an older one is another request, maybe another person's.
 */
export function heldRunRequest(pending: readonly HeldRequest[], id: string, asked: number): HeldRequest | undefined {
  return pending.find((a) => a.action === 'automation.run' && a.target === id && Date.parse(a.created_at) >= asked - clockSkew);
}

/**
 * What a held run waits on, as a line: "Run a program (lab-node-2)". The step's id is the hub's
 * (often made up: exec-1), so it is left out.
 */
export function heldRunLabel(h: Pick<HeldRun, 'what'>): string {
  return h.what;
}

/** A finished run as far as its outcome needs: how it ended, and why. */
export type RunEnd = Pick<AutomationRun, 'status' | 'error'> & { steps: readonly { id: string; error?: string }[] };

/** How a run by hand ended, for the message that follows it. */
export interface RunOutcome {
  type: 'success' | 'error' | 'warning' | 'info';
  header: string;
  /** Why it did not succeed, in words, with the raw error as details. */
  problem?: PluginProblem;
  /** Policy refused a risky step of an automation not trusted with it: the fix is on the Policy page. */
  policy: boolean;
}

/**
 * The message for a run by hand that ended: done, denied (by policy, an approver or an expired
 * approval: each says which), failed (an exit status in words), stopped, or a step that did not
 * answer. called is what the automation is called.
 */
export function runOutcome(run: RunEnd, called: string): RunOutcome {
  const failing = run.steps.find((s) => s.error)?.id;
  const why = run.error ? stepProblem(run.error, failing, 'The hub', startedByLabel) : undefined;
  const policy = !!run.error && /dangerous action not granted/.test(run.error);
  switch (run.status) {
    case 'succeeded':
      return { type: 'success', header: `Run finished: ${called}`, policy };
    case 'denied':
      return { type: 'error', header: `${called} was denied`, problem: why, policy };
    case 'failed':
      return { type: 'error', header: `Run failed: ${called}`, problem: why, policy };
    case 'unknown':
      return { type: 'warning', header: `Outcome unknown: ${called}`, problem: why, policy };
    case 'cancelled':
      return { type: 'info', header: `Run stopped: ${called}`, problem: why, policy };
    default:
      return { type: 'info', header: `Run ended: ${called} (${runStatus(run.status).label})`, problem: why, policy };
  }
}
