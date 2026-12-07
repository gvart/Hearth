// One line that says what a step of the visual editor does, for its collapsed
// card, and the required fields it still lacks. No React here: test/ runs this
// under Node (web/test/automation-summary.test.mjs).

import { sections, type AutomationModel, type FieldValue, type Section, type StepBlock } from './model.ts';
import { commandStepSummary, type PluginSummaryInfo } from './plugincommand.ts';

const text = (v: FieldValue | undefined): string =>
  typeof v === 'string'
    ? v.trim()
    : v === true
      ? 'yes'
      : Array.isArray(v)
        ? (v as unknown[]).map((x) => (Array.isArray(x) ? `${String(x[0])}: ${String(x[1])}` : String(x))).join(' ')
        : '';

const oneLine = (s: string, max = 90): string => {
  const flat = s.replace(/\s+/g, ' ').trim();
  return flat.length > max ? `${flat.slice(0, max - 1)}…` : flat;
};

/** "from DEVICE", when a check runs from a device. */
const from = (b: StepBlock) => (text(b.values.from) ? ` from ${text(b.values.from)}` : '');

/** The words a step type is summed up in, given its values; '' when its values say nothing yet. */
const byType: Record<string, (b: StepBlock, v: (k: string) => string, plugins?: PluginSummaryInfo[]) => string> = {
  manual: () => 'Starts only when run by hand',
  device: (_, v) => (v('to') ? `${v('device') || 'Any device'} goes ${v('to')}` : ''),
  network: (b, v) =>
    `${v('event') ? `A ${v('event')} host` : 'A new or returning host'} on the network${b.values.batch === true ? ', once per scan' : ''}`,
  metric: (_, v) => {
    const what = v('query') || [v('device'), v('metric')].filter(Boolean).join(' ');
    const bound = v('above') ? `above ${v('above')}` : v('below') ? `below ${v('below')}` : '';
    return what ? [what, bound, v('for') ? `for ${v('for')}` : ''].filter(Boolean).join(' ') : '';
  },
  http: (b, v) => (v('url') ? `${v('url')} fails${from(b)}` : ''),
  dns: (b, v) => (v('name') ? `${v('name')} does not resolve${from(b)}` : ''),
  tcp: (b, v) => (v('address') ? `${v('address')} does not answer${from(b)}` : ''),
  schedule: (_, v) => (v('cron') ? `On the schedule ${v('cron')}` : ''),
  log: (_, v) => v('message'),
  webhook: (_, v) => (v('url') ? `${v('method') || 'POST'} ${v('url')}` : ''),
  notify: (_, v) => (v('channel') ? `To ${v('channel')}${v('title') || v('message') ? `: ${v('title') || v('message')}` : ''}` : ''),
  plugin_command: (_, v, plugins) =>
    v('plugin') && v('command') ? commandStepSummary(v('plugin'), v('command'), v('device'), plugins) : '',
  restart: (_, v) => (v('service') ? `${v('service')}${v('device') ? ` on ${v('device')}` : ''}` : ''),
  check: (b, v) => {
    const target = v('url') || v('address') || v('name');
    return target ? `${v('check') ? `${v('check').toUpperCase()} ` : ''}${target}${from(b)}` : '';
  },
  exec: (_, v) => (v('command') ? `${v('command')}${v('device') ? ` on ${v('device')}` : ''}` : ''),
  script: (_, v) => (v('source') ? (v('source').split('\n')[0] ?? '') : ''),
};

/**
 * What the step does, in one short line; its note when it has one and nothing else says more. A
 * plugin command reads in the words of its pickers when the hub's plugins are given.
 */
export function stepSummary(b: StepBlock, plugins?: PluginSummaryInfo[]): string {
  const v = (k: string) => text(b.values[k]);
  const own = byType[b.type]?.(b, v, plugins) ?? '';
  if (own) {
    return oneLine(own);
  }
  if (b.description) {
    return oneLine(b.description);
  }
  // A type this list does not know: its first values, as label: value.
  const generic = b.spec.fields
    .filter((f) => v(f.key) !== '')
    .slice(0, 2)
    .map((f) => `${f.label}: ${v(f.key)}`)
    .join(' · ');
  return oneLine(generic || 'Not set up yet');
}

/** The labels of the required fields this step leaves empty. */
export function missingFields(b: StepBlock): string[] {
  return b.spec.fields.filter((f) => f.required && text(b.values[f.key]) === '').map((f) => f.label);
}

const nouns: Record<Section, string> = { triggers: 'trigger', conditions: 'condition', actions: 'action' };

/**
 * What the first step that lacks a required field needs, as a reason a Save is off: "Pick a channel
 * for action 1", or "Fill in Message and Goes for trigger 2". Undefined when every step is complete.
 */
export function firstMissing(model: AutomationModel): string | undefined {
  for (const section of sections) {
    for (const [i, b] of model.blocks[section].entries()) {
      const missing = b.kind === 'step' ? missingFields(b) : [];
      if (missing.length > 0) {
        const where = `${nouns[section]} ${String(i + 1)}`;
        return missing.length === 1 && missing[0] === 'Channel'
          ? `Pick a channel for ${where}`
          : `Fill in ${listWords(missing)} for ${where}`;
      }
    }
  }
  return undefined;
}

/** "Message" / "Device and Goes" / "Url, Method and Body", for a sentence. */
export function listWords(words: string[]): string {
  if (words.length <= 1) {
    return words[0] ?? '';
  }
  return `${words.slice(0, -1).join(', ')} and ${words[words.length - 1] ?? ''}`;
}
