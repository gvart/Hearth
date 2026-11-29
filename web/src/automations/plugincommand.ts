// The "Run a plugin command" action as pickers: a plugin by its name, one of its commands by what
// it does and its risk, one of its devices by name, and its arguments as a form when the command's
// manifest declares their schema. The file keeps what it always had (plugin, command, device ids
// and an args map); only the form around it changes. No React here: test/ runs this under Node
// (web/test/automation-plugincommand.test.mjs).

/** A command as GET /api/v1/plugins answers it. */
export interface CommandInfo {
  name: string;
  class: string;
  description?: string;
  /** The actor kinds that may run it (web, automation, mcp); empty or absent is all of them. */
  actors?: string[];
  /** The JSON Schema of its arguments (manifest 2), when it declares one. */
  args?: unknown;
}

/** A plugin's device as GET /api/v1/plugins answers it. */
export interface DeviceInfo {
  id: string;
  name: string;
  instance?: string;
}

/** "turn_on" reads "Turn on". */
const humanize = (name: string) => {
  const words = name.replace(/[_-]+/g, ' ').trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
};

/** What a command is called in the picker: what it does, as its manifest says, or its name in words. */
export function commandLabel(c: Pick<CommandInfo, 'name' | 'description'>): string {
  const d = c.description?.trim() ?? '';
  // A description of a few words names it; a paragraph does not fit an option.
  return d !== '' && d.length <= 60 && !d.includes('\n') ? d.replace(/\.$/, '') : humanize(c.name);
}

/** A plugin as the picker names it: the name its ui gives it, then its own. */
export function pluginLabel(name: string, title?: string): string {
  return title && title !== name ? `${title} (${name})` : name;
}

/** Whether an automation may run the command: its manifest may keep it to people. */
export function automationMayRun(c: Pick<CommandInfo, 'actors'>): boolean {
  return !c.actors || c.actors.length === 0 || c.actors.includes('automation');
}

/** An argument the form draws. */
export interface ArgField {
  name: string;
  label: string;
  hint?: string;
  type: 'string' | 'number' | 'integer' | 'boolean';
  enum?: string[];
  required: boolean;
}

/**
 * The fields of a command's arguments, from the JSON Schema its manifest declares: required first,
 * then the rest by name. Undefined when it declares none, or one the form cannot draw (nested
 * objects, lists): the arguments are then written as lines.
 */
export function argFields(schema: unknown): ArgField[] | undefined {
  if (!schema || typeof schema !== 'object') {
    return undefined;
  }
  const s = schema as { type?: unknown; properties?: unknown; required?: unknown };
  if (s.type !== 'object' || !s.properties || typeof s.properties !== 'object') {
    return undefined;
  }
  const props = s.properties as Record<string, unknown>;
  const required = Array.isArray(s.required) ? s.required.filter((r): r is string => typeof r === 'string') : [];
  const names = Object.keys(props);
  if (names.length === 0) {
    return undefined;
  }
  const order = [...required.filter((n) => names.includes(n)), ...names.filter((n) => !required.includes(n)).sort()];
  const out: ArgField[] = [];
  for (const name of order) {
    const p = props[name] as { type?: unknown; title?: unknown; description?: unknown; enum?: unknown } | undefined;
    const type = p?.type;
    if (type !== 'string' && type !== 'number' && type !== 'integer' && type !== 'boolean') {
      return undefined;
    }
    const values = Array.isArray(p?.enum) ? p.enum.filter((v): v is string => typeof v === 'string') : undefined;
    out.push({
      name,
      label: typeof p?.title === 'string' && p.title ? p.title : humanize(name),
      hint: typeof p?.description === 'string' && p.description ? p.description : undefined,
      type,
      enum: values && values.length > 0 ? values : undefined,
      required: required.includes(name),
    });
  }
  return out;
}

/** The args map with one argument set, in place, or added at the end; an empty value removes it. */
export function setArg(entries: [string, string][], name: string, value: string): [string, string][] {
  const v = value.trim();
  const at = entries.findIndex(([k]) => k === name);
  if (v === '') {
    return at === -1 ? entries : entries.filter((_, i) => i !== at);
  }
  if (at === -1) {
    return [...entries, [name, v]];
  }
  return entries.map((e, i) => (i === at ? [name, v] : e));
}

/** One argument's value as the form shows it; '' when the file does not set it. */
export function argValue(entries: [string, string][], name: string): string {
  return entries.find(([k]) => k === name)?.[1] ?? '';
}

/**
 * A plugin's devices for the picker: by instance when it has several (each group named after its
 * instance), else one list. Each list is sorted by name.
 */
export function deviceGroups(devices: DeviceInfo[]): { instance: string; devices: DeviceInfo[] }[] {
  const byName = (a: DeviceInfo, b: DeviceInfo) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
  const instances = [...new Set(devices.map((d) => d.instance ?? ''))];
  if (instances.length <= 1) {
    return [{ instance: '', devices: [...devices].sort(byName) }];
  }
  return instances
    .sort()
    .map((instance) => ({ instance, devices: devices.filter((d) => (d.instance ?? '') === instance).sort(byName) }));
}

/** A plugin as the step summary names it: its title (the name its ui gives it), commands and devices. */
export interface PluginSummaryInfo {
  name: string;
  title?: string;
  commands: Pick<CommandInfo, 'name' | 'description'>[];
  devices: DeviceInfo[];
}

/**
 * A plugin command step in the words of its pickers: "Lamps: Turn the lamp on · Porch". The ids
 * stand ("go-wasm-lamp turn_on on porch") when the plugin is not installed, or not known yet; a
 * command or device the plugin does not have, or a templated device, reads as written.
 */
export function commandStepSummary(plugin: string, command: string, device: string, plugins?: PluginSummaryInfo[]): string {
  const p = plugins?.find((x) => x.name === plugin);
  if (!p) {
    return `${plugin} ${command}${device ? ` on ${device}` : ''}`;
  }
  const c = p.commands.find((x) => x.name === command);
  const d = p.devices.find((x) => x.id === device);
  const on = device ? ` · ${d?.name || device}` : '';
  return `${p.title || p.name}: ${c ? commandLabel(c) : command}${on}`;
}

/**
 * The instances of a plugin, sorted: those the hub lists, and any its devices name. A command for a
 * plugin of more than one must name one (the hub refuses it otherwise).
 */
export function instanceIds(plugin: { instances?: { id: string }[]; devices: DeviceInfo[] } | undefined): string[] {
  if (!plugin) {
    return [];
  }
  const ids = new Set((plugin.instances ?? []).map((i) => i.id));
  for (const d of plugin.devices) {
    if (d.instance) {
      ids.add(d.instance);
    }
  }
  return [...ids].sort();
}

/** The devices of instance, or every device when none is chosen. */
export function devicesOf(devices: DeviceInfo[], instance: string): DeviceInfo[] {
  return instance === '' ? devices : devices.filter((d) => d.instance === instance);
}
