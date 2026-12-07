// The schema-driven UI of hub plugins (plugin-ecosystem.md §4): a plugin declares its pages and
// device panels as JSON (the manifest's `ui`), and the web UI draws them with its own components.
// No plugin code runs in the browser. This module turns what a plugin declared, and the data its
// views answer, into a checked view model: anything it does not know is dropped and reported, every
// string is plain text, and links only ever go to http(s). Kept apart from the components so
// node --test can check it (web/test/pluginui.test.mjs).

import type { PluginCommandSpec, PluginDevice, PluginEntity } from './api/plugins.ts';
import type { PluginNames } from './audit.ts';

/** How a value is shown. */
export type Format = 'text' | 'number' | 'bytes' | 'percent' | 'duration' | 'time' | 'status';

const formats: readonly Format[] = ['text', 'number', 'bytes', 'percent', 'duration', 'time', 'status'];

/** A status a value may name, shown as a word and a tone, never by colour alone. off: switched off, not a fault. */
export type StatusTone = 'ok' | 'warn' | 'error' | 'off' | 'unknown';

/** Hearth's own views of a plugin, answered from what it reports, with no call to it. */
export const inventoryViews = ['devices', 'device'] as const;
export type InventoryView = (typeof inventoryViews)[number];

/** Where a section's data comes from. */
export type ViewSource = { kind: 'inventory'; view: InventoryView } | { kind: 'command'; command: string };

export interface Column {
  field: string;
  title: string;
  format: Format;
  /** device: to the plugin device the row is (its id); url: the cell is an http(s) link. */
  link?: 'device' | 'url';
}

/** A button that runs a command the manifest declares. */
export interface Action {
  command: string;
  label: string;
  /** The command's args; a string "{{row.field}}" is that field of the row. */
  args: Record<string, unknown>;
  /** The device it is for: "{{row.id}}" by default in a table of devices. */
  device?: string;
  /** Shown only when a field of the row (or of the panel's device) is, or is not, a value. */
  when?: When;
}

/**
 * When an action applies: `{field: "on", is: false}` shows Turn on only on a lamp that is off. The
 * value is compared as the row shows it, case aside, and on, yes and true are one value, as are off,
 * no and false.
 */
export interface When {
  field: string;
  is?: string | number | boolean;
  not?: string | number | boolean;
}

export type Section =
  | { type: 'stats'; source: ViewSource; title?: string; poll?: number }
  | { type: 'card'; source: ViewSource; title?: string; poll?: number; actions: Action[] }
  | { type: 'table'; source: ViewSource; title?: string; poll?: number; columns: Column[]; rowActions: Action[] }
  | { type: 'text'; title?: string; text?: string; source?: ViewSource }
  /** Known, but not drawn yet: a chart or a log stream. */
  | { type: 'later'; component: 'chart' | 'logs'; title?: string };

export interface Page {
  id: string;
  title: string;
  sections: Section[];
}

export interface Panel {
  title?: string;
  sections: Section[];
}

export interface PluginUI {
  nav: { label: string; icon?: string };
  pages: Page[];
  /** Panels shown on the page of each device the plugin reports. */
  panels: Panel[];
  /** What was dropped, and why: shown to the admin, never drawn. */
  problems: string[];
}

/** Limits: a declared UI is at most 64 KiB (the hub's limit too), a view's answer 1 MiB. */
export const limits = {
  ui: 64 << 10,
  data: 1 << 20,
  pages: 16,
  sections: 16,
  panels: 8,
  columns: 24,
  actions: 8,
  rows: 5000,
  fields: 64,
  stats: 16,
  label: 80,
  text: 4000,
  cell: 1000,
} as const;

/** The shortest poll a section may ask for, in ms: each read is a decided, audited command. */
export const minPollMs = 30_000;

const idRE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const fieldRE = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$/;
const commandRE = /^[a-z0-9][a-z0-9_.-]{0,63}$/;

type Obj = Record<string, unknown>;

function isObj(v: unknown): v is Obj {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

/** v[k], only when k is v's own key: never one inherited, such as __proto__. */
function own(v: Obj, k: string): unknown {
  return Object.hasOwn(v, k) ? v[k] : undefined;
}

// Control characters, line and paragraph separators, and bidi overrides: a hostile string must
// not reorder or break what is shown around it.
const controlClass = '\\u0000-\\u001f\\u007f-\\u009f\\u2028\\u2029\\u202a-\\u202e\\u2066-\\u2069';
const control = new RegExp(`[${controlClass}]`, 'g');
const controlKeepNewline = new RegExp(`[${controlClass.replace('\\u0000-\\u001f', '\\u0000-\\u0009\\u000b-\\u001f')}]`, 'g');

/** A string as plain text: control characters dropped (a newline kept only where asked), cut to max. */
export function plain(v: unknown, max: number = limits.label, lines = false): string {
  if (typeof v !== 'string') {
    return '';
  }
  const re = lines ? controlKeepNewline : control;
  const s = v.replace(re, lines ? '' : ' ').trim();
  const chars = Array.from(s);
  return chars.length > max ? `${chars.slice(0, max - 1).join('')}…` : s;
}

/**
 * The link a value may become: only an absolute http or https URL, without credentials. Anything
 * else (javascript:, data:, vbscript:, a relative or protocol-relative path) stays text.
 */
export function safeLink(v: unknown): { href: string; host: string } | undefined {
  if (typeof v !== 'string' || v.length > 2048 || v !== v.trim() || !/^https?:\/\//i.test(v)) {
    return undefined;
  }
  // eslint-disable-next-line no-control-regex
  if (/[\u0000- \u007f]/.test(v)) {
    return undefined;
  }
  let u: URL;
  try {
    u = new URL(v);
  } catch {
    return undefined;
  }
  if ((u.protocol !== 'http:' && u.protocol !== 'https:') || u.username !== '' || u.password !== '' || u.host === '') {
    return undefined;
  }
  return { href: u.href, host: u.host };
}

/** Parses a manifest's poll, such as 30s or 2m, at least minPollMs. */
function parsePoll(v: unknown, at: string, problems: string[]): number | undefined {
  if (v === undefined) {
    return undefined;
  }
  const m = typeof v === 'string' ? /^(\d{1,4})(s|m)$/.exec(v) : null;
  if (!m) {
    problems.push(`${at}: poll ${JSON.stringify(v)} is not like 30s or 2m: not polled`);
    return undefined;
  }
  const ms = Number(m[1]) * (m[2] === 'm' ? 60_000 : 1000);
  return Math.max(ms, minPollMs);
}

function parseSource(v: unknown, at: string, commands: PluginCommandSpec[], problems: string[]): ViewSource | undefined {
  if (typeof v !== 'string' || v === '') {
    problems.push(`${at}: names no view: dropped`);
    return undefined;
  }
  if ((inventoryViews as readonly string[]).includes(v)) {
    return { kind: 'inventory', view: v as InventoryView };
  }
  const c = commands.find((c) => c.name === v);
  if (!c) {
    problems.push(`${at}: view ${plain(v, 64)} is neither devices, device nor a command it declares: dropped`);
    return undefined;
  }
  if (c.class !== 'read') {
    // A view is looked at on every page load: only a read command may answer one.
    problems.push(`${at}: view ${c.name} is a ${c.class} command, not a read one: dropped`);
    return undefined;
  }
  return { kind: 'command', command: c.name };
}

function parseActions(v: unknown, at: string, commands: PluginCommandSpec[], problems: string[]): Action[] {
  if (v === undefined) {
    return [];
  }
  if (!Array.isArray(v)) {
    problems.push(`${at}: not a list: dropped`);
    return [];
  }
  const out: Action[] = [];
  for (const [i, a] of v.entries()) {
    const here = `${at}[${String(i)}]`;
    if (out.length >= limits.actions) {
      problems.push(`${at}: more than ${String(limits.actions)} actions: the rest dropped`);
      break;
    }
    if (!isObj(a)) {
      problems.push(`${here}: not an object: dropped`);
      continue;
    }
    const name = own(a, 'command');
    if (typeof name !== 'string' || !commandRE.test(name) || !commands.some((c) => c.name === name)) {
      problems.push(`${here}: command ${plain(name, 64) || '(none)'} is not one it declares: dropped`);
      continue;
    }
    const args = own(a, 'args');
    if (args !== undefined && !isObj(args)) {
      problems.push(`${here}: args are not an object: dropped`);
      continue;
    }
    const device = own(a, 'device');
    const when = parseWhen(own(a, 'when'), here, problems);
    out.push({
      command: name,
      label: plain(own(a, 'label')) || name,
      args: args ? { ...args } : {},
      device: typeof device === 'string' ? device : undefined,
      ...(when ? { when } : {}),
    });
  }
  return out;
}

const scalar = (v: unknown): v is string | number | boolean => typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean';

/** An action's when: a field, and the value it is or is not. Anything else is dropped: the action always shows. */
function parseWhen(v: unknown, at: string, problems: string[]): When | undefined {
  if (v === undefined) {
    return undefined;
  }
  const field = isObj(v) ? own(v, 'field') : undefined;
  const is = isObj(v) ? own(v, 'is') : undefined;
  const not = isObj(v) ? own(v, 'not') : undefined;
  if (!isObj(v) || typeof field !== 'string' || !fieldRE.test(field) || (is === undefined) === (not === undefined) || ![is, not].some(scalar)) {
    problems.push(`${at}: when wants a field and one of is or not, a string, number or boolean: ignored, always shown`);
    return undefined;
  }
  return is !== undefined ? { field, is: is as When['is'] } : { field, not: not as When['not'] };
}

/** A value as a when compares it: lower case, and on, yes, true (or off, no, false) as one. */
function whenValue(v: unknown): string {
  const s = typeof v === 'string' ? v.trim().toLowerCase() : typeof v === 'number' || typeof v === 'boolean' ? String(v) : '';
  if (['on', 'yes', 'true'].includes(s)) {
    return 'true';
  }
  return ['off', 'no', 'false'].includes(s) ? 'false' : s;
}

/**
 * Whether an action applies to a row: always without a when, or without a row to test (a page's
 * own buttons). A row without the field shows it too: what is not known hides nothing.
 */
export function actionApplies(a: Pick<Action, 'when'>, row: Row | undefined): boolean {
  if (!a.when || !row || !Object.hasOwn(row, a.when.field)) {
    return true;
  }
  const v = whenValue(row[a.when.field]);
  return a.when.is !== undefined ? v === whenValue(a.when.is) : v !== whenValue(a.when.not);
}

function parseColumns(v: unknown, at: string, problems: string[]): Column[] {
  if (!Array.isArray(v)) {
    return [];
  }
  const out: Column[] = [];
  for (const [i, c] of v.entries()) {
    const here = `${at}[${String(i)}]`;
    if (out.length >= limits.columns) {
      problems.push(`${at}: more than ${String(limits.columns)} columns: the rest dropped`);
      break;
    }
    const field = isObj(c) ? own(c, 'field') : undefined;
    if (!isObj(c) || typeof field !== 'string' || !fieldRE.test(field)) {
      problems.push(`${here}: names no field: dropped`);
      continue;
    }
    const format = own(c, 'format');
    const link = own(c, 'link');
    if (format !== undefined && !formats.includes(format as Format)) {
      problems.push(`${here}: format ${plain(format, 32)} is unknown: shown as text`);
    }
    if (link !== undefined && link !== 'device' && link !== 'url') {
      problems.push(`${here}: link ${plain(link, 32)} is unknown: not a link`);
    }
    out.push({
      field,
      title: plain(own(c, 'title')) || field,
      format: formats.includes(format as Format) ? (format as Format) : 'text',
      link: link === 'device' || link === 'url' ? link : undefined,
    });
  }
  return out;
}

const sectionKeys: Record<string, string[]> = {
  stats: ['type', 'view', 'title', 'poll', 'live'],
  card: ['type', 'view', 'title', 'poll', 'live', 'actions'],
  table: ['type', 'view', 'title', 'poll', 'live', 'columns', 'row_actions'],
  text: ['type', 'view', 'title', 'text'],
  chart: ['type', 'view', 'title', 'poll', 'live', 'kind'],
  logs: ['type', 'view', 'title'],
  form: ['type'],
};

function parseSection(s: unknown, at: string, commands: PluginCommandSpec[], problems: string[]): Section | undefined {
  if (!isObj(s)) {
    problems.push(`${at}: not an object: dropped`);
    return undefined;
  }
  const type = own(s, 'type');
  if (typeof type !== 'string' || !Object.hasOwn(sectionKeys, type)) {
    problems.push(`${at}: component ${plain(type, 32) || '(none)'} is unknown: dropped`);
    return undefined;
  }
  for (const k of Object.keys(s)) {
    if (!(sectionKeys[type] ?? []).includes(k)) {
      problems.push(`${at}: ${plain(k, 32)} is not a field of ${type}: ignored`);
    }
  }
  const title = plain(own(s, 'title')) || undefined;
  switch (type) {
    case 'form':
      // The settings form is drawn from the settings schema, on the Settings tab.
      problems.push(`${at}: a form is drawn from the settings, on its own tab: dropped here`);
      return undefined;
    case 'chart':
    case 'logs':
      return { type: 'later', component: type, title };
    case 'text': {
      const text = plain(own(s, 'text'), limits.text, true) || undefined;
      const source = own(s, 'view') === undefined ? undefined : parseSource(own(s, 'view'), at, commands, problems);
      if (!text && !source) {
        problems.push(`${at}: a text with neither text nor view: dropped`);
        return undefined;
      }
      return { type: 'text', title, text, source };
    }
  }
  const source = parseSource(own(s, 'view'), at, commands, problems);
  if (!source) {
    return undefined;
  }
  const poll = parsePoll(own(s, 'poll'), at, problems);
  if (type === 'stats') {
    return { type, source, title, poll };
  }
  if (type === 'card') {
    return { type, source, title, poll, actions: parseActions(own(s, 'actions'), `${at}.actions`, commands, problems) };
  }
  const columns = parseColumns(own(s, 'columns'), `${at}.columns`, problems);
  return {
    type: 'table',
    source,
    title,
    poll,
    columns: columns.length > 0 ? columns : [{ field: 'name', title: 'Name', format: 'text', link: source.kind === 'inventory' ? 'device' : undefined }],
    rowActions: parseActions(own(s, 'row_actions'), `${at}.row_actions`, commands, problems),
  };
}

function parseSections(v: unknown, at: string, commands: PluginCommandSpec[], problems: string[]): Section[] {
  if (!Array.isArray(v)) {
    problems.push(`${at}: no sections`);
    return [];
  }
  const out: Section[] = [];
  for (const [i, s] of v.entries()) {
    if (out.length >= limits.sections) {
      problems.push(`${at}: more than ${String(limits.sections)} sections: the rest dropped`);
      break;
    }
    const sec = parseSection(s, `${at}[${String(i)}]`, commands, problems);
    if (sec) {
      out.push(sec);
    }
  }
  return out;
}

/**
 * The checked view model of a plugin's declared ui. A command a button or a view names must be one
 * the plugin declares; its class always comes from the manifest, never from the ui.
 */
export function parseUI(raw: unknown, pluginName: string, commands: PluginCommandSpec[]): PluginUI {
  const problems: string[] = [];
  const ui: PluginUI = { nav: { label: plain(pluginName) || 'Plugin' }, pages: [], panels: [], problems };
  if (raw === undefined || raw === null) {
    return ui;
  }
  let size: number;
  try {
    size = JSON.stringify(raw).length;
  } catch {
    size = Infinity;
  }
  if (size > limits.ui) {
    problems.push(`its ui is larger than ${String(limits.ui >> 10)} KiB: nothing drawn`);
    return ui;
  }
  if (!isObj(raw)) {
    problems.push('its ui is not an object: nothing drawn');
    return ui;
  }
  const nav = own(raw, 'nav');
  if (isObj(nav)) {
    const label = plain(own(nav, 'label'), 40);
    const icon = own(nav, 'icon');
    ui.nav = { label: label || ui.nav.label, icon: typeof icon === 'string' && idRE.test(icon) ? icon : undefined };
  }
  const pages = own(raw, 'pages');
  if (Array.isArray(pages)) {
    const seen = new Set<string>();
    for (const [i, p] of pages.entries()) {
      const at = `pages[${String(i)}]`;
      if (ui.pages.length >= limits.pages) {
        problems.push(`more than ${String(limits.pages)} pages: the rest dropped`);
        break;
      }
      const id = isObj(p) ? own(p, 'id') : undefined;
      if (!isObj(p) || typeof id !== 'string' || !idRE.test(id) || id === 'settings' || id === 'about' || seen.has(id)) {
        problems.push(`${at}: an id is 1-64 lower-case letters, digits, '-' and '_', unique, not settings or about: dropped`);
        continue;
      }
      seen.add(id);
      ui.pages.push({ id, title: plain(own(p, 'title')) || id, sections: parseSections(own(p, 'sections'), `${at}.sections`, commands, problems) });
    }
  }
  const panels = own(raw, 'device_panels');
  if (Array.isArray(panels)) {
    for (const [i, p] of panels.entries()) {
      const at = `device_panels[${String(i)}]`;
      if (ui.panels.length >= limits.panels) {
        problems.push(`more than ${String(limits.panels)} device panels: the rest dropped`);
        break;
      }
      const match = isObj(p) ? own(p, 'match') : undefined;
      if (!isObj(p) || !isObj(match) || own(match, 'plugin_device') !== true || Object.keys(match).length !== 1) {
        // Linking a plugin's devices to Hearth's own needs link keys: until then a panel shows on
        // the plugin's own devices only.
        problems.push(`${at}: matches only {plugin_device: true} for now: dropped`);
        continue;
      }
      ui.panels.push({ title: plain(own(p, 'title')) || undefined, sections: parseSections(own(p, 'sections'), `${at}.sections`, commands, problems) });
    }
  }
  for (const k of Object.keys(raw)) {
    if (!['nav', 'pages', 'device_panels'].includes(k)) {
      problems.push(`${plain(k, 32)} is not a field of ui: ignored`);
    }
  }
  return ui;
}

// The data a view answers.

/** A value as a cell shows it: text, and a status tone when the format is status. */
export interface Shown {
  text: string;
  tone?: StatusTone;
  /** A large number in a few characters (152.8K), for a narrow tile; text stays the full value. */
  compact?: string;
}

const compactFormat = new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 });

const statusWords: Record<StatusTone, string> = { ok: 'OK', warn: 'Warning', error: 'Error', off: 'Off', unknown: 'Unknown' };

/** The status tone a value names: ok, warn, error, or unknown for anything else. */
export function statusOf(v: unknown): StatusTone {
  const s = typeof v === 'string' ? v.toLowerCase() : typeof v === 'boolean' ? (v ? 'ok' : 'error') : '';
  if (['ok', 'up', 'on', 'running', 'online', 'healthy', 'connected'].includes(s)) {
    return 'ok';
  }
  if (['warn', 'warning', 'degraded', 'starting', 'pending'].includes(s)) {
    return 'warn';
  }
  if (['error', 'down', 'failed', 'offline', 'stopped', 'critical'].includes(s)) {
    return 'error';
  }
  // Switched off, idle or turned off on purpose: a state, not a fault and not unknown.
  if (['off', 'idle', 'disabled', 'paused', 'standby'].includes(s)) {
    return 'off';
  }
  return 'unknown';
}

function bytes(n: number): string {
  const steps = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = 0;
  let v = Math.abs(n);
  while (v >= 1024 && i < steps.length - 1) {
    v /= 1024;
    i++;
  }
  return `${n < 0 ? '-' : ''}${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${steps[i] ?? ''}`;
}

function duration(secs: number): string {
  const s = Math.max(0, Math.round(secs));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d > 0) {
    return `${String(d)}d ${String(h)}h`;
  }
  if (h > 0) {
    return `${String(h)}h ${String(m)}m`;
  }
  return m > 0 ? `${String(m)}m ${String(s % 60)}s` : `${String(s)}s`;
}

/** A value of a view, shown in its format. Objects and lists become their JSON text. */
export function show(v: unknown, format: Format = 'text'): Shown {
  if (v === null || v === undefined || v === '') {
    return { text: '—' };
  }
  const n = typeof v === 'number' && Number.isFinite(v) ? v : undefined;
  switch (format) {
    case 'status': {
      const tone = statusOf(v);
      const word = typeof v === 'string' ? plain(v, 40) : statusWords[tone];
      return { text: word || statusWords[tone], tone };
    }
    case 'bytes':
      if (n !== undefined) {
        return { text: bytes(n) };
      }
      break;
    case 'percent':
      if (n !== undefined) {
        return { text: `${n.toFixed(n >= 10 || n === 0 ? 0 : 1)}%` };
      }
      break;
    case 'duration':
      if (n !== undefined) {
        return { text: duration(n) };
      }
      break;
    case 'number':
      if (n !== undefined) {
        return Math.abs(n) >= 10000 ? { text: n.toLocaleString(), compact: compactFormat.format(n) } : { text: n.toLocaleString() };
      }
      break;
    case 'time': {
      const t = n !== undefined ? (n < 1e12 ? n * 1000 : n) : typeof v === 'string' ? Date.parse(v) : NaN;
      if (!Number.isNaN(t) && t > 0) {
        return { text: new Date(t).toLocaleString() };
      }
      break;
    }
    case 'text':
      break;
  }
  if (typeof v === 'boolean') {
    return { text: v ? 'Yes' : 'No' };
  }
  if (typeof v === 'string') {
    return { text: plain(v, limits.cell) || '—' };
  }
  if (n !== undefined) {
    return { text: String(n) };
  }
  let json: string;
  try {
    json = JSON.stringify(v);
  } catch {
    json = '';
  }
  return { text: plain(json, limits.cell) || '—' };
}

/** A row of a table: its own keys only, each value a JSON scalar or kept as-is for show(). */
export type Row = Record<string, unknown>;

export interface Field {
  label: string;
  value: unknown;
  format: Format;
}

export interface Stat extends Field {
  status?: StatusTone;
}

export type Answer<T> = { ok: true; value: T } | { ok: false; error: string };

function sizeOK(data: unknown): Answer<null> {
  let n: number;
  try {
    n = JSON.stringify(data ?? null).length;
  } catch {
    return { ok: false, error: 'The plugin answered something that is not JSON.' };
  }
  return n > limits.data ? { ok: false, error: 'The plugin answered more than 1 MiB: not shown.' } : { ok: true, value: null };
}

function cleanRow(r: Obj): Row {
  // A fresh object without a prototype: a field named __proto__ or constructor is only a field.
  const out: Row = Object.create(null) as Row;
  for (const k of Object.keys(r).slice(0, 64)) {
    if (fieldRE.test(k)) {
      out[k] = r[k];
    }
  }
  return out;
}

function parseFields(list: unknown): Field[] {
  if (!Array.isArray(list)) {
    return [];
  }
  return list
    .filter(isObj)
    .slice(0, limits.fields)
    .map((f) => ({
      label: plain(own(f, 'label')) || '—',
      value: own(f, 'value'),
      format: formats.includes(own(f, 'format') as Format) ? (own(f, 'format') as Format) : 'text',
    }));
}

/** A table view's answer: {rows: [...], total}, rows capped at 5,000. */
export function parseTableData(data: unknown): Answer<{ rows: Row[]; total: number; cut: boolean }> {
  const size = sizeOK(data);
  if (!size.ok) {
    return size;
  }
  const rows = isObj(data) ? own(data, 'rows') : Array.isArray(data) ? data : undefined;
  if (!Array.isArray(rows)) {
    return { ok: false, error: 'The plugin answered no rows.' };
  }
  const kept = rows.filter(isObj).slice(0, limits.rows).map(cleanRow);
  const total = isObj(data) && typeof own(data, 'total') === 'number' ? (own(data, 'total') as number) : rows.length;
  return { ok: true, value: { rows: kept, total, cut: rows.length > limits.rows } };
}

/** A card view's answer: {fields: [{label, value, format}]}. */
export function parseCardData(data: unknown): Answer<Field[]> {
  const size = sizeOK(data);
  if (!size.ok) {
    return size;
  }
  if (!isObj(data) || !Array.isArray(own(data, 'fields'))) {
    return { ok: false, error: 'The plugin answered no fields.' };
  }
  return { ok: true, value: parseFields(own(data, 'fields')) };
}

/** A stats view's answer: [{label, value, format, status}], or {stats: [...]}. */
export function parseStatsData(data: unknown): Answer<Stat[]> {
  const size = sizeOK(data);
  if (!size.ok) {
    return size;
  }
  const list = Array.isArray(data) ? data : isObj(data) ? own(data, 'stats') : undefined;
  if (!Array.isArray(list)) {
    return { ok: false, error: 'The plugin answered no figures.' };
  }
  const stats = parseFields(list.slice(0, limits.stats)).map((f, i): Stat => {
    const raw = list[i] as Obj;
    const st = own(raw, 'status');
    return st === undefined ? f : { ...f, status: statusOf(st) };
  });
  return { ok: true, value: stats };
}

/** A text view's answer: a string, or {text}. Never markup. */
export function parseTextData(data: unknown): Answer<string> {
  const size = sizeOK(data);
  if (!size.ok) {
    return size;
  }
  const t = typeof data === 'string' ? data : isObj(data) ? own(data, 'text') : undefined;
  return typeof t === 'string' ? { ok: true, value: plain(t, limits.text, true) } : { ok: false, error: 'The plugin answered no text.' };
}

// Hearth's own views, from what the plugin reports.

/** An entity's state as a cell shows it: on/off for a switch, the value and its unit otherwise. */
export function entityValue(e: PluginEntity): string {
  const v = e.state;
  if (v === null || v === undefined) {
    return '—';
  }
  if (typeof v === 'boolean') {
    return e.kind === 'switch' || e.kind === undefined ? (v ? 'On' : 'Off') : v ? 'Yes' : 'No';
  }
  const text = show(v).text;
  return e.unit ? `${text} ${plain(e.unit, 16)}` : text;
}

/**
 * Why a view backed by a read command is not shown, from what policy decides for the web UI's
 * reads; undefined when it is allowed. Pending decisions show as loading, not as a refusal.
 */
export function viewBlocked(read: 'allow' | 'confirm' | 'deny' | undefined): string | undefined {
  if (read === 'deny') {
    return 'Policy does not allow the web UI to read from plugins, so this is not shown.';
  }
  if (read === 'confirm') {
    return 'Policy holds reads from plugins for approval, so this is not fetched on its own.';
  }
  return undefined;
}

/** The devices view: a row per device, id, name and kind, and each entity's state by its id. */
export function deviceRows(devices: PluginDevice[]): Row[] {
  return devices.slice(0, limits.rows).map((d) => {
    const row: Row = Object.create(null) as Row;
    for (const e of d.entities) {
      if (fieldRE.test(e.id) && !['id', 'name', 'kind', 'instance'].includes(e.id)) {
        row[e.id] = entityValue(e);
      }
    }
    row.id = d.id;
    row.name = d.name || d.id;
    row.kind = d.kind ?? '';
    if (d.instance) {
      row.instance = d.instance;
    }
    return row;
  });
}

/** The device view: one device's entities as a card's fields. */
export function deviceFields(device: PluginDevice): Field[] {
  return device.entities.slice(0, limits.fields).map((e) => ({ label: plain(e.name) || plain(e.id), value: entityValue(e), format: entityFormat(e) }));
}

/** How an entity's value reads from its kind: a switch as a status, a time as a local time. */
function entityFormat(e: PluginEntity): Format {
  if (e.kind === 'switch' && typeof e.state === 'boolean') {
    return 'status';
  }
  return e.kind === 'time' && typeof e.state === 'string' ? 'time' : 'text';
}

// Actions.

const templateRE = /^\{\{\s*row\.([A-Za-z0-9_][A-Za-z0-9_.-]{0,63})\s*\}\}$/;

/**
 * A template filled from a row: a string that is exactly "{{row.field}}" becomes that field's value,
 * of its own type; any other value is kept as it is. Nothing is evaluated.
 */
export function fill(v: unknown, row: Row | undefined): unknown {
  if (typeof v === 'string') {
    const m = templateRE.exec(v);
    if (m) {
      return row && Object.hasOwn(row, m[1] ?? '') ? row[m[1] ?? ''] : undefined;
    }
    return v;
  }
  if (Array.isArray(v)) {
    return v.map((x) => fill(x, row));
  }
  if (isObj(v)) {
    // No prototype, and no key that could reach one: a manifest's args are data, never an object's
    // own machinery.
    const out = Object.create(null) as Obj;
    for (const k of Object.keys(v)) {
      if (k === '__proto__' || k === 'constructor' || k === 'prototype') {
        continue;
      }
      out[k] = fill(v[k], row);
    }
    return out;
  }
  return v;
}

/** The command an action sends for a row (or none): its args and device filled in. */
export function actionRequest(
  a: Action,
  row: Row | undefined,
  defaultDevice: string | undefined,
): { command: string; args?: Record<string, unknown>; device?: string } {
  const args = fill(a.args, row) as Record<string, unknown>;
  const device = a.device !== undefined ? fill(a.device, row) : defaultDevice;
  return {
    command: a.command,
    args: Object.keys(args).length > 0 ? { ...args } : undefined,
    device: typeof device === 'string' && device !== '' ? device : undefined,
  };
}

/**
 * The instance (connection) a command goes to, or why it is not sent: never a guess.
 *
 * - A plugin of protocol 1 has none.
 * - A command on a device goes to the instance that reports the device, when that is known. For a
 *   plugin of `instances: one` that is its only instance.
 * - A plugin of `instances: many` whose device's instance is not known gets no device commands:
 *   two connections may each report a device "100", and the wrong one must never be touched.
 * - Any other command goes to the connection picked on the page, if one is.
 */
export function commandInstance(o: {
  protocol: number;
  instances: 'one' | 'many';
  /** The instance the page shows (picked, or the only one). */
  page?: string;
  /** The command names a device. */
  onDevice: boolean;
  /** The instance known to report that device. */
  deviceInstance?: string;
}): { instance?: string; blocked?: string } {
  if (o.protocol < 2) {
    return {};
  }
  if (o.onDevice && o.deviceInstance) {
    return { instance: o.deviceInstance };
  }
  if (o.instances === 'one') {
    return o.page ? { instance: o.page } : { blocked: 'Set it up first.' };
  }
  if (o.onDevice) {
    return { blocked: 'Which connection reports this device is not known yet, so it takes no commands from here.' };
  }
  return o.page ? { instance: o.page } : { blocked: 'Pick a connection first.' };
}

/** What a row is called in a confirm: its name, or its id. */
export function rowName(row: Row | undefined): string {
  if (!row) {
    return '';
  }
  for (const k of ['name', 'title', 'id']) {
    if (Object.hasOwn(row, k) && (typeof row[k] === 'string' || typeof row[k] === 'number')) {
      return plain(String(row[k]));
    }
  }
  return '';
}

/**
 * Where a person goes next with an installed plugin: its settings while it waits to be set up, else
 * its own page. Undefined for a plugin with neither (its devices are on the Devices page).
 */
export function pluginLanding(v: { name: string; ui?: unknown; commands: PluginCommandSpec[]; settings: boolean; configured: number } | undefined):
  | { label: string; action: string; hash: string; setUp: boolean }
  | undefined {
  if (!v) {
    return undefined;
  }
  const ui = parseUI(v.ui, v.name, v.commands);
  const setUp = !v.settings || v.configured > 0;
  if (!setUp) {
    return { label: ui.nav.label, action: `Set up ${ui.nav.label}`, hash: pluginPageHash(v.name), setUp };
  }
  if (ui.pages.length === 0) {
    return undefined;
  }
  return { label: ui.nav.label, action: `Open ${ui.nav.label}`, hash: pluginPageHash(v.name), setUp };
}

/** A hub plugin's entry under Platforms in the navigation and the command bar. */
export interface PluginNavItem {
  name: string;
  /** What its ui calls it: "Lamps". */
  label: string;
  /** The icon its ui names, if Hearth draws one by that name. */
  icon?: string;
  hash: string;
}

/**
 * The plugins that have a page of their own, by the name their ui gives them: those with pages, or
 * with settings to fill in (their page holds the form). Sorted by label.
 */
export function pluginNavItems(views: { name: string; ui?: unknown; commands: PluginCommandSpec[]; settings: boolean }[]): PluginNavItem[] {
  return views
    .map((v) => ({ v, ui: parseUI(v.ui, v.name, v.commands) }))
    .filter(({ v, ui }) => ui.pages.length > 0 || v.settings)
    .map(({ v, ui }) => ({ name: v.name, label: ui.nav.label, icon: ui.nav.icon, hash: pluginPageHash(v.name) }))
    .sort((a, b) => a.label.localeCompare(b.label));
}

/** What a hub plugin is called: the label its ui gives it, else its name. */
export function pluginLabel(views: { name: string; ui?: unknown; commands: PluginCommandSpec[] }[], name: string): string {
  const v = views.find((x) => x.name === name);
  return v ? parseUI(v.ui, v.name, v.commands).nav.label : name;
}

/** The devices hub plugins report, for the command bar: each by name, its plugin by label, its page. */
export function pluginDeviceEntries(
  views: { name: string; ui?: unknown; commands: PluginCommandSpec[] }[],
  runtime: { name: string; devices: PluginDevice[] }[],
): { name: string; plugin: string; hash: string }[] {
  return runtime.flatMap((p) => {
    const label = pluginLabel(views, p.name);
    return p.devices.map((d) => ({ name: plain(d.name) || plain(d.id), plugin: label, hash: pluginDeviceHash(p.name, d.id) }));
  });
}

/** The names the audit log gives plugins, their commands and their devices: those their pages show. */
export function pluginNames(
  views: { name: string; ui?: unknown; commands: PluginCommandSpec[] }[],
  runtime: { name: string; devices: PluginDevice[] }[],
): PluginNames {
  const uis = new Map(views.map((v) => [v.name, { ui: parseUI(v.ui, v.name, v.commands), commands: v.commands }]));
  const labels = new Map<string, Record<string, string>>();
  const commandsOf = (plugin: string) => {
    const u = uis.get(plugin);
    if (!u) {
      return undefined;
    }
    let l = labels.get(plugin);
    if (!l) {
      l = commandLabels(u.ui, u.commands);
      labels.set(plugin, l);
    }
    return l;
  };
  return {
    label: (plugin) => uis.get(plugin)?.ui.nav.label,
    command: (plugin, command) => commandsOf(plugin)?.[command],
    device: (plugin, id) => {
      const d = runtime.find((p) => p.name === plugin)?.devices.find((x) => x.id === id);
      return d ? plain(d.name) || undefined : undefined;
    },
  };
}

/**
 * What each command is called on a plugin's buttons: the label its ui gives the command (the first
 * one it gives), else the command's name in words ("turn_on" is "Turn on"). Never a raw id.
 */
export function commandLabels(ui: PluginUI, commands: PluginCommandSpec[]): Record<string, string> {
  const out: Record<string, string> = Object.create(null) as Record<string, string>;
  const sections = [...ui.pages.flatMap((p) => p.sections), ...ui.panels.flatMap((p) => p.sections)];
  for (const s of sections) {
    const actions = s.type === 'table' ? s.rowActions : s.type === 'card' ? s.actions : [];
    for (const a of actions) {
      if (!(a.command in out) && a.label !== a.command) {
        out[a.command] = a.label;
      }
    }
  }
  for (const c of commands) {
    if (!(c.name in out)) {
      const s = c.name.replace(/[_.-]+/g, ' ').trim();
      out[c.name] = s.charAt(0).toUpperCase() + s.slice(1);
    }
  }
  return out;
}

// Routes.

/** A plugin's pages: #/integrations/plugins/<name>[/<instance>[/<page>]], under Platforms. */
export const pluginPagePrefix = '#/integrations/plugins/';

export function pluginPageHash(name: string, instance?: string, page?: string): string {
  // A page with no instance (a plugin that runs none) names the instance "-".
  const parts = page ? [name, instance || '-', page] : instance ? [name, instance] : [name];
  return `${pluginPagePrefix}${parts.map(encodeURIComponent).join('/')}`;
}

export function pluginPageOfHash(hash: string): { name: string; instance?: string; page?: string } | undefined {
  if (!hash.startsWith(pluginPagePrefix)) {
    return undefined;
  }
  // A link's ?query (Add to <plugin>'s host) is not part of the page.
  const q = hash.indexOf('?');
  const parts = hash.slice(pluginPagePrefix.length, q < 0 ? undefined : q).split('/');
  if (parts.length > 3 || !parts[0]) {
    return undefined;
  }
  try {
    const [name, instance, page] = parts.map(decodeURIComponent);
    return { name: name ?? '', instance: instance && instance !== '-' ? instance : undefined, page: page || undefined };
  } catch {
    return undefined;
  }
}

/** The ?query of a plugin page link, without the ?: empty when it has none. */
export function pluginPageQuery(hash: string): string {
  const q = hash.indexOf('?');
  return hash.startsWith(pluginPagePrefix) && q >= 0 ? hash.slice(q + 1) : '';
}

/** A device a hub plugin reports, on a page of its own: #/devices/plugin/<name>/<device>. */
export const pluginDevicePrefix = '#/devices/plugin/';

export function pluginDeviceHash(name: string, device: string): string {
  return `${pluginDevicePrefix}${encodeURIComponent(name)}/${encodeURIComponent(device)}`;
}

export function pluginDeviceOfHash(hash: string): { name: string; device: string } | undefined {
  if (!hash.startsWith(pluginDevicePrefix)) {
    return undefined;
  }
  const parts = hash.slice(pluginDevicePrefix.length).split('/');
  if (parts.length !== 2 || !parts[0] || !parts[1]) {
    return undefined;
  }
  try {
    return { name: decodeURIComponent(parts[0]), device: decodeURIComponent(parts[1]) };
  } catch {
    return undefined;
  }
}
