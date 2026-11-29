// The details of what started a run ({{ .Trigger.Name }}) that an action's text can include, by
// the triggers that have them, and that text read as words and field names for people. The hub
// renders the templates; this only names them. See docs/automations.md, "Templates". No React
// here: test/ runs this under Node (web/test/automation-placeholders.test.mjs).

export interface TriggerField {
  /** The template: {{ .Trigger.Name }}. */
  template: string;
  /** What a person calls it: Device name. */
  label: string;
}

const field = (name: string, label: string): TriggerField => ({ template: `{{ .Trigger.${name} }}`, label });

const common = [field('Time', 'Time it fired'), field('At', 'Time it fired (UTC)')];

/** The fields each trigger type gives an action, in the order a menu lists them. */
const byTrigger: Record<string, TriggerField[]> = {
  device: [
    field('Name', 'Device name'),
    field('Hostname', 'Hostname'),
    field('State', 'Online or offline'),
    field('Device', 'Device id'),
  ],
  network: [
    field('Name', 'Host name'),
    field('IP', 'IP address'),
    field('MAC', 'MAC address'),
    field('Vendor', 'Vendor'),
    field('Event', 'New or returned'),
  ],
  metric: [field('Value', 'Value'), field('Device', 'Device')],
  http: [field('Target', 'URL checked'), field('Error', 'Why it failed')],
  dns: [field('Target', 'Name checked'), field('Error', 'Why it failed')],
  tcp: [field('Target', 'Address checked'), field('Error', 'Why it failed')],
};

/** The fields of an action's text that are templates, by action type. */
export const templatedFields: Record<string, string[]> = {
  notify: ['title', 'message'],
  log: ['message'],
  webhook: ['body'],
};

/**
 * The fields every one of these triggers gives: a field one of them lacks would fail the file
 * (the hub tries each template against each trigger). A network trigger in batch mode has others.
 */
export function triggerFields(triggers: { type: string; batch?: boolean }[]): TriggerField[] {
  if (triggers.length === 0) {
    return [];
  }
  const lists = triggers.map((t) =>
    t.type === 'network' && t.batch ? [field('Count', 'Number of hosts'), field('Hosts', 'The hosts')] : (byTrigger[t.type] ?? []),
  );
  const [first = [], ...rest] = lists;
  // Device on a metric trigger is there only when the trigger names one: keep it to device triggers.
  const shared = first.filter((f) => rest.every((l) => l.some((g) => g.template === f.template)));
  return [...shared, ...common];
}

/**
 * A piece of text as it reads: words, or a template shown by its name. template is the
 * expression exactly as written, so text put back together from its parts is the text.
 */
export type TextPart = { text: string } | { field: string; template: string };

const known = new Map<string, string>();
for (const list of Object.values(byTrigger)) {
  for (const f of list) {
    const name = /\.Trigger\.(\w+)/.exec(f.template)?.[1] ?? '';
    if (!known.has(name)) {
      known.set(name, f.label);
    }
  }
}
known.set('ID', 'Trigger id');
known.set('Type', 'Trigger type');
known.set('Time', 'Time it fired');
known.set('At', 'Time it fired (UTC)');
known.set('Count', 'Number of hosts');
known.set('Hosts', 'The hosts');

/**
 * Text with each template it holds as a name: {{ .Trigger.Name }} as "Device name". Any other
 * expression ({{ printf "%.0f" .Trigger.Value }}, an if) is named by the one field it uses, or
 * "Expression": the form shows it whole and leaves it as written.
 */
export function readableParts(text: string, triggers: { type: string; batch?: boolean }[] = []): TextPart[] {
  const mine = new Map(triggerFields(triggers).map((f) => [/\.Trigger\.(\w+)/.exec(f.template)?.[1] ?? '', f.label]));
  const labelOf = (name: string) => mine.get(name) ?? known.get(name);
  const parts: TextPart[] = [];
  const re = /\{\{[\s\S]*?\}\}/g;
  let at = 0;
  for (const m of text.matchAll(re)) {
    const plain = /^\{\{-?\s*\.Trigger\.(\w+)\s*-?\}\}$/.exec(m[0]);
    let label: string | undefined;
    if (plain) {
      label = labelOf(plain[1] ?? '');
    } else {
      const used = [...new Set([...m[0].matchAll(/\.Trigger\.(\w+)/g)].map((u) => u[1] ?? ''))];
      label = (used.length === 1 ? labelOf(used[0] ?? '') : undefined) ?? 'Expression';
    }
    if (label === undefined) {
      continue;
    }
    if (m.index > at) {
      parts.push({ text: text.slice(at, m.index) });
    }
    parts.push({ field: label, template: m[0] });
    at = m.index + m[0].length;
  }
  if (at < text.length) {
    parts.push({ text: text.slice(at) });
  }
  return parts;
}

/** The text again from its parts: each template as written. */
export function joinParts(parts: TextPart[]): string {
  return parts.map((p) => ('template' in p ? p.template : p.text)).join('');
}

/** Text with each template as its name in brackets, for one line of plain text: "[Device name] is offline". */
export function readable(text: string, triggers: { type: string; batch?: boolean }[] = []): string {
  return readableParts(text, triggers)
    .map((p) => ('field' in p ? `[${p.field}]` : p.text))
    .join('');
}

/** Whether text holds a template the form can name. */
export function hasFields(text: string): boolean {
  return readableParts(text).some((p) => 'field' in p);
}
