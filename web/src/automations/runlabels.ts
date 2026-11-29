// The steps of an automation run as people say them: "A device went offline → Sent to phone",
// not the ids the hub makes up for steps without one (device-1, notify-1). The hub keeps what a
// trigger saw to itself, so the words come from the automation as written now. No React here:
// web/test/runstatus.test.mjs runs this under Node.

import { pluginEntryWords, type PluginNames } from '../audit.ts';
import { runStatus, type RunStatus } from '../runstatus.ts';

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

/** What an action did, in the past tense, with the channel or service it names. */
function actionLabel(type: string, a: StepIn | undefined, typeLabel: (type: string) => string, plugins?: PluginNames): string {
  const v = a?.values ?? {};
  switch (type) {
    case 'plugin_command':
      return pluginCommandLabel(v, plugins) ?? typeLabel(type);
    case 'notify':
      return str(v.channel) ? `Sent to ${str(v.channel)}` : 'Sent a notification';
    case 'restart':
      return str(v.service) ? `Restarted ${str(v.service)}` : 'Restarted a service';
    case 'exec':
      return 'Ran a command';
    case 'webhook':
      return 'Called a webhook';
    case 'log':
      return 'Wrote a log line';
    case 'script':
      return 'Ran a script';
    default:
      return typeLabel(type);
  }
}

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
    const st = runStatus(s.status);
    const plain = s.status === 'ok' || s.status === 'fired';
    const label =
      i === 0 && s.status === 'fired'
        ? triggerLabel(s, triggers.get(s.id), typeLabel)
        : actionLabel(s.type, byId.get(s.id), typeLabel, plugins);
    return { label, tone: st.tone, status: plain ? undefined : st };
  });
}
