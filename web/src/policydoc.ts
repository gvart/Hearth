// policy.yaml as a form: its modes as readable rules, the approval settings,
// and edits that change what was asked and keep the rest of the file, comments
// included. Kept apart from the components so node --test can check it
// (web/test/policydoc.test.mjs). The hub validates the file again on save.

import { isAlias, isMap, isScalar, isSeq, parseDocument, visit, type Document, type Node, type YAMLMap } from 'yaml';

export type PolicyClass = 'read' | 'safe' | 'dangerous';
export type Mode = 'allow' | 'confirm' | 'deny';
/** Who a rule is for: every operator client (the file's classes), or one actor kind. */
export type Who = 'everyone' | 'web' | 'admin' | 'automation' | 'mcp' | 'guest' | 'dashboard';

export const classes: PolicyClass[] = ['read', 'safe', 'dangerous'];
export const modes: Mode[] = ['allow', 'confirm', 'deny'];
export const actorKinds: Exclude<Who, 'everyone'>[] = ['web', 'admin', 'automation', 'mcp', 'guest', 'dashboard'];
export const everyWho: Who[] = ['everyone', ...actorKinds];

export const whoInfo: Record<Who, { label: string; hint: string }> = {
  everyone: { label: 'Everyone', hint: 'Every client below, unless it has a rule of its own.' },
  web: { label: 'Web UI', hint: 'You, signed in to this UI.' },
  admin: { label: 'CLI on the hub host', hint: 'hearth commands run on a hub host.' },
  automation: { label: 'Automations', hint: 'Every automation, as it runs.' },
  mcp: { label: 'AI assistants (MCP)', hint: 'MCP clients such as Claude Code, by their token.' },
  guest: { label: 'Panel share links', hint: 'Whoever holds a panel’s share link.' },
  dashboard: { label: 'Dashboards', hint: 'Dashboards such as Homepage, by their token.' },
};

export const classInfo: Record<PolicyClass, { label: string; hint: string }> = {
  read: { label: 'View only', hint: 'See state: devices, logs, metrics, the audit log.' },
  safe: { label: 'Safe', hint: 'Restart a container or workload, send a notification, start a runbook.' },
  dangerous: { label: 'Risky', hint: 'Run commands, change the configuration, delete, back up the CA.' },
};

export const modeInfo: Record<Mode, { label: string; hint: string }> = {
  allow: { label: 'Allow', hint: 'Runs at once.' },
  confirm: { label: 'Needs approval', hint: 'Held until someone approves it on the Approvals page.' },
  deny: { label: 'Deny', hint: 'Refused.' },
};

/** One mode the file sets: the classes map (who: everyone) or an actor kind's. */
export interface Rule {
  who: Who;
  cls: PolicyClass;
  mode: Mode;
}

export interface PolicyModel {
  rules: Rule[];
  /** dangerous_automations: automation ids allowed risky changes without approval. */
  grants: string[];
  approvalTimeout: string;
  notifyChannel: string;
  notifyUrl: string;
}

export type PolicyRead = { ok: true; model: PolicyModel } | { ok: false; reason: string };

/** What the hub decides when the file says nothing (internal/policy Config.mode). */
export const builtInDefaults: Rule[] = [
  { who: 'automation', cls: 'dangerous', mode: 'deny' },
  { who: 'mcp', cls: 'dangerous', mode: 'confirm' },
  { who: 'guest', cls: 'dangerous', mode: 'deny' },
];

const topKeys = ['classes', 'actors', 'dangerous_automations', 'approval_timeout', 'approval_notify'];

const isClass = (v: unknown): v is PolicyClass => classes.includes(v as PolicyClass);
const isMode = (v: unknown): v is Mode => modes.includes(v as Mode);
const plainString = (n: unknown): n is { value: string } => isScalar(n) && typeof n.value === 'string';

function modesOf(node: unknown, where: string): { modes: [PolicyClass, Mode][] } | { reason: string } {
  if (node === null || node === undefined || (isScalar(node) && node.value === null)) {
    return { modes: [] };
  }
  if (!isMap(node)) {
    return { reason: `${where} is not a list of class: mode.` };
  }
  const out: [PolicyClass, Mode][] = [];
  for (const pair of node.items) {
    const k = isScalar(pair.key) ? pair.key.value : undefined;
    const v = isScalar(pair.value) ? pair.value.value : undefined;
    if (!isClass(k)) {
      return { reason: `${where} names the class “${String(k)}”: the form knows read, safe and dangerous.` };
    }
    if (!isMode(v)) {
      return { reason: `${where}.${k} is “${String(v)}”: the form knows allow, confirm and deny.` };
    }
    out.push([k, v]);
  }
  return { modes: out };
}

function parse(source: string): Document | string {
  const doc = parseDocument(source, { uniqueKeys: true });
  if (doc.errors.length > 0) {
    return `It does not parse: ${doc.errors[0]?.message.split('\n')[0] ?? 'a YAML error'}.`;
  }
  let odd = '';
  visit(doc, {
    Node(_, n) {
      if (isAlias(n) || (n as { anchor?: string }).anchor) {
        odd = 'It uses YAML anchors or aliases.';
        return visit.BREAK;
      }
      if ((n as { tag?: string }).tag && !(n as { tag: string }).tag.startsWith('tag:yaml.org,2002:')) {
        odd = 'It uses YAML tags.';
        return visit.BREAK;
      }
      return undefined;
    },
  });
  return odd || doc;
}

/** The file as rules and settings, or why the form cannot show it (it then opens as YAML). */
export function readPolicy(source: string): PolicyRead {
  const doc = parse(source);
  if (typeof doc === 'string') {
    return { ok: false, reason: doc };
  }
  const root = doc.contents;
  const model: PolicyModel = { rules: [], grants: [], approvalTimeout: '', notifyChannel: '', notifyUrl: '' };
  if (root === null || (isScalar(root) && root.value === null)) {
    return { ok: true, model };
  }
  if (!isMap(root)) {
    return { ok: false, reason: 'It is not a map of settings.' };
  }
  for (const pair of root.items) {
    const key = isScalar(pair.key) ? String(pair.key.value) : '';
    if (!topKeys.includes(key)) {
      return { ok: false, reason: `It has the key “${key}”, which the form does not know.` };
    }
  }
  const cls = modesOf(root.get('classes', true), 'classes');
  if ('reason' in cls) {
    return { ok: false, reason: cls.reason };
  }
  model.rules.push(...cls.modes.map(([c, m]) => ({ who: 'everyone' as const, cls: c, mode: m })));
  const actors = root.get('actors', true);
  if (actors !== undefined && !(isScalar(actors) && actors.value === null)) {
    if (!isMap(actors)) {
      return { ok: false, reason: 'actors is not a map of actor kinds.' };
    }
    for (const pair of actors.items) {
      const kind = isScalar(pair.key) ? pair.key.value : undefined;
      if (!actorKinds.includes(kind as Exclude<Who, 'everyone'>)) {
        return { ok: false, reason: `actors names “${String(kind)}”, which is not an actor kind the form knows.` };
      }
      const m = modesOf(pair.value, `actors.${String(kind)}`);
      if ('reason' in m) {
        return { ok: false, reason: m.reason };
      }
      model.rules.push(...m.modes.map(([c, mode]) => ({ who: kind as Who, cls: c, mode })));
    }
  }
  const grants = root.get('dangerous_automations', true);
  if (grants !== undefined && !(isScalar(grants) && grants.value === null)) {
    if (!isSeq(grants) || !grants.items.every(plainString)) {
      return { ok: false, reason: 'dangerous_automations is not a list of automation ids.' };
    }
    model.grants = grants.items.map((n) => n.value);
  }
  const timeout = root.get('approval_timeout', true);
  if (timeout !== undefined && !(isScalar(timeout) && timeout.value === null)) {
    const v = isScalar(timeout) ? timeout.value : undefined;
    if (typeof v !== 'string' && typeof v !== 'number') {
      return { ok: false, reason: 'approval_timeout is not a duration.' };
    }
    model.approvalTimeout = String(v);
  }
  const notify = root.get('approval_notify', true);
  if (notify !== undefined && !(isScalar(notify) && notify.value === null)) {
    if (!isMap(notify)) {
      return { ok: false, reason: 'approval_notify is not a map.' };
    }
    for (const pair of notify.items) {
      const k = isScalar(pair.key) ? String(pair.key.value) : '';
      if ((k !== 'channel' && k !== 'url') || !(plainString(pair.value) || (isScalar(pair.value) && pair.value.value === null))) {
        return { ok: false, reason: `approval_notify.${k} is not something the form knows.` };
      }
    }
    model.notifyChannel = plainString(notify.get('channel', true)) ? String(notify.get('channel')) : '';
    model.notifyUrl = plainString(notify.get('url', true)) ? String(notify.get('url')) : '';
  }
  return { ok: true, model };
}

// ---- Decisions ----

/** Where a decision came from, for "Test a request" and the effective table. */
export type DecidedBy = 'grant' | 'rule' | 'everyone' | 'default' | 'allow-default';

/** The mode for an action of cls by who, as internal/policy Config.mode decides it from this file. */
export function decide(m: PolicyModel, who: Exclude<Who, 'everyone'>, cls: PolicyClass, automationId = ''): { mode: Mode; by: DecidedBy } {
  if (cls === 'dangerous' && who === 'automation' && automationId !== '' && m.grants.includes(automationId)) {
    return { mode: 'allow', by: 'grant' };
  }
  const own = m.rules.find((r) => r.who === who && r.cls === cls);
  if (own) {
    return { mode: own.mode, by: 'rule' };
  }
  const all = m.rules.find((r) => r.who === 'everyone' && r.cls === cls);
  if (all) {
    return { mode: all.mode, by: 'everyone' };
  }
  const d = builtInDefaults.find((r) => r.who === who && r.cls === cls);
  return d ? { mode: d.mode, by: 'default' } : { mode: 'allow', by: 'allow-default' };
}

const doVerbs: Record<PolicyClass, string> = { read: 'view', safe: 'make safe changes', dangerous: 'make risky changes' };
const doNouns: Record<PolicyClass, string> = { read: 'views', safe: 'safe changes', dangerous: 'risky changes' };

function andList(words: string[]): string {
  return words.length < 2 ? (words[0] ?? '') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1] ?? ''}`;
}

/**
 * What the rules, as written, let the signed-in admin do in this UI, in plain words: "Signed in to
 * this UI, you may view and make safe changes at once. Risky changes wait for approval."
 */
export function webSummary(m: PolicyModel): string {
  const by: Record<Mode, PolicyClass[]> = { allow: [], confirm: [], deny: [] };
  for (const cls of classes) {
    by[decide(m, 'web', cls).mode].push(cls);
  }
  const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
  const out: string[] = [];
  if (by.allow.length) {
    out.push(`Signed in to this UI, you may ${andList(by.allow.map((c) => doVerbs[c]))} at once.`);
  }
  if (by.confirm.length) {
    out.push(`${cap(andList(by.confirm.map((c) => doNouns[c])))} ${by.allow.length ? '' : 'in this UI '}wait for approval.`);
  }
  if (by.deny.length) {
    out.push(`${cap(andList(by.deny.map((c) => doNouns[c])))} ${by.allow.length || by.confirm.length ? '' : 'in this UI '}are refused.`);
  }
  return out.join(' ');
}

/**
 * Why the hub would refuse a rule, in plain words, or ''. A guest is never
 * granted a risky change, and a policy that denies risky changes to the web UI
 * or the CLI could never be changed back from there.
 */
export function ruleProblem(m: PolicyModel, rule: Rule): string {
  if (rule.who === 'guest' && rule.cls === 'dangerous' && rule.mode !== 'deny') {
    return 'A share link can never take a risky change: this must be Deny.';
  }
  const next = { ...m, rules: [...m.rules.filter((r) => !(r.who === rule.who && r.cls === rule.cls)), rule] };
  for (const who of ['web', 'admin'] as const) {
    if (decide(next, who, 'dangerous').mode === 'deny') {
      return `This would deny risky changes to the ${whoInfo[who].label}, so the policy could never be changed back from there: the hub refuses it. Use Needs approval instead.`;
    }
  }
  return '';
}

// ---- Edits ----

/** The file's lines' start offsets, to find the line an offset is on. */
function lineStart(source: string, at: number): number {
  return source.lastIndexOf('\n', at - 1) + 1;
}

function lineEnd(source: string, at: number): number {
  const n = source.indexOf('\n', at);
  return n === -1 ? source.length : n;
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** A map as "key: value" lines at indent, nested maps below their key. */
function block(value: unknown, indent: string): string {
  if (value !== null && typeof value === 'object' && !Array.isArray(value)) {
    return Object.entries(value)
      .map(([k, v]) =>
        v !== null && typeof v === 'object' && !Array.isArray(v)
          ? `${indent}${k}:\n${block(v, `${indent}  `)}`
          : Array.isArray(v)
            ? `${indent}${k}:\n${v.map((x) => `${indent}  - ${scalar(x)}`).join('\n')}`
            : `${indent}${k}: ${scalar(v)}`,
      )
      .join('\n');
  }
  return `${indent}${scalar(value)}`;
}

function scalar(v: unknown): string {
  const s = String(v);
  return /^[A-Za-z0-9_./:-]+$/.test(s) && !/^(true|false|null|yes|no|on|off|~)$/i.test(s) && !/^[-:]/.test(s) && !/:\s|:$/.test(s)
    ? s
    : JSON.stringify(s);
}

/**
 * Tries to make the change in the text: a value replaced in place, a line
 * removed, a line added after the last line of its map. The result must read
 * back as exactly what was wanted; otherwise the whole document is written
 * again, which keeps every comment and key but may move a comment or a space.
 */
function apply(source: string, want: (doc: Document) => void, text: (doc: Document) => string | undefined): string {
  const doc = parseDocument(source);
  const target = parseDocument(source);
  want(target);
  prune(target);
  const goal = target.toJS() as unknown;
  const tried = text(doc);
  if (tried !== undefined) {
    const back = parseDocument(tried);
    if (back.errors.length === 0 && same(back.toJS(), goal)) {
      return tried;
    }
  }
  if (goal === null || goal === undefined || (typeof goal === 'object' && Object.keys(goal).length === 0)) {
    // Nothing left but comments: keep the comments.
    const comments = source
      .split('\n')
      .filter((l) => /^\s*#/.test(l))
      .join('\n');
    return comments ? `${comments}\n` : '';
  }
  return target.toString();
}

/** Removes maps and lists the edit left empty, so "actors: {}" never stays behind. */
function prune(doc: Document): void {
  const root = doc.contents;
  if (!isMap(root)) {
    return;
  }
  const actors = root.get('actors', true);
  if (isMap(actors)) {
    for (const pair of [...actors.items]) {
      if (isMap(pair.value) && pair.value.items.length === 0) {
        actors.delete(pair.key);
      }
    }
  }
  for (const key of ['classes', 'actors', 'dangerous_automations', 'approval_notify']) {
    const n = root.get(key, true);
    if ((isMap(n) || isSeq(n)) && n.items.length === 0) {
      root.delete(key);
    }
  }
}

/** The node at path, if the file has it. */
function nodeAt(doc: Document, path: string[]): Node | undefined {
  return doc.getIn(path, true) as Node | undefined;
}

/** The text with the pair at path cut out, with its comment, and with its parents if it was their only child. */
function cutText(source: string, doc: Document, path: string[]): string | undefined {
  for (let depth = path.length; depth >= 1; depth--) {
    const parent = depth === 1 ? doc.contents : nodeAt(doc, path.slice(0, depth - 1));
    if (!isMap(parent) || parent.flow) {
      return undefined;
    }
    if (parent.items.length > 1 || depth === 1) {
      const pair = parent.items.find((p) => isScalar(p.key) && String(p.key.value) === path[depth - 1]);
      const keyRange = pair && isScalar(pair.key) ? pair.key.range : undefined;
      const valueEnd = (pair?.value as Node | null | undefined)?.range?.[1] ?? keyRange?.[1];
      if (!keyRange || valueEnd === undefined) {
        return undefined;
      }
      const from = lineStart(source, keyRange[0]);
      if (source.slice(from, keyRange[0]).trim() !== '') {
        return undefined;
      }
      const to = Math.min(source.length, lineEnd(source, Math.max(valueEnd - 1, keyRange[1])) + 1);
      return source.slice(0, from) + source.slice(to);
    }
  }
  return undefined;
}

/** The text with path set to value, added under the deepest map of path the file already has. */
function addText(source: string, doc: Document, path: string[], value: unknown): string | undefined {
  let depth = path.length - 1;
  while (depth > 0 && !isMap(nodeAt(doc, path.slice(0, depth)))) {
    depth--;
  }
  const parent = (depth === 0 ? doc.contents : nodeAt(doc, path.slice(0, depth))) as YAMLMap | null;
  let nested: unknown = value;
  for (let i = path.length - 1; i > depth; i--) {
    nested = { [path[i] ?? '']: nested };
  }
  const entry = { [path[depth] ?? '']: nested };
  if (parent === null || (isScalar(parent) && (parent as { value: unknown }).value === null)) {
    if (depth !== 0) {
      return undefined;
    }
    const body = source.trimEnd();
    return `${body === '' ? '' : `${body}\n`}${block(entry, '')}\n`;
  }
  if (!isMap(parent) || parent.flow || parent.items.length === 0) {
    return undefined;
  }
  const first = parent.items[0]?.key;
  const last = parent.items[parent.items.length - 1];
  if (!isScalar(first) || !first.range || !last) {
    return undefined;
  }
  const indent = ' '.repeat(first.range[0] - lineStart(source, first.range[0]));
  const end = (last.value as Node | null)?.range?.[1] ?? (isScalar(last.key) ? last.key.range?.[1] : undefined);
  if (end === undefined) {
    return undefined;
  }
  // After the last line of the map's last value: its own comment stays on it.
  let at = lineEnd(source, Math.max(end - 1, 0));
  if (at === source.length) {
    return `${source}\n${block(entry, indent)}\n`;
  }
  at += 1;
  return `${source.slice(0, at)}${block(entry, indent)}\n${source.slice(at)}`;
}

/** The text with the scalar at path replaced in place. */
function replaceText(source: string, doc: Document, path: string[], value: string): string | undefined {
  const n = nodeAt(doc, path);
  if (!isScalar(n) || !n.range) {
    return undefined;
  }
  return source.slice(0, n.range[0]) + scalar(value) + source.slice(n.range[1]);
}

/** Sets path to a string value, or removes it when value is empty. */
function setPath(source: string, path: string[], value: string): string {
  if (value === '') {
    return apply(
      source,
      (d) => {
        if (d.hasIn(path)) {
          d.deleteIn(path);
        }
      },
      (d) => (nodeAt(d, path) === undefined ? source : cutText(source, d, path)),
    );
  }
  return apply(
    source,
    (d) => {
      d.setIn(path, value);
    },
    (d) => (isScalar(nodeAt(d, path)) ? replaceText(source, d, path, value) : addText(source, d, path, value)),
  );
}

const rulePath = (who: Who, cls: PolicyClass) => (who === 'everyone' ? ['classes', cls] : ['actors', who, cls]);

/** The file with who's mode for cls set, or removed with null. */
export function setRule(source: string, who: Who, cls: PolicyClass, mode: Mode | null): string {
  return setPath(source, rulePath(who, cls), mode ?? '');
}

/** Replaces one rule with another: an edit that changed who or what. */
export function replaceRule(source: string, from: Rule, to: Rule): string {
  const cut = from.who === to.who && from.cls === to.cls ? source : setRule(source, from.who, from.cls, null);
  return setRule(cut, to.who, to.cls, to.mode);
}

export function setApprovalTimeout(source: string, value: string): string {
  return setPath(source, ['approval_timeout'], value.trim());
}

export function setNotify(source: string, key: 'channel' | 'url', value: string): string {
  return setPath(source, ['approval_notify', key], value.trim());
}

/** The file with an automation id added to, or removed from, dangerous_automations. */
export function setGrant(source: string, id: string, on: boolean): string {
  const want = (d: Document) => {
    const list = d.getIn(['dangerous_automations'], true);
    if (on) {
      if (isSeq(list)) {
        if (!list.items.some((n) => isScalar(n) && n.value === id)) {
          list.add(d.createNode(id));
        }
      } else {
        d.setIn(['dangerous_automations'], d.createNode([id]));
      }
    } else if (isSeq(list)) {
      list.items = list.items.filter((n) => !(isScalar(n) && n.value === id));
    }
  };
  return apply(source, want, (d) => {
    const list = nodeAt(d, ['dangerous_automations']);
    if (!isSeq(list) || list.flow || list.items.length === 0) {
      return on && list === undefined ? addText(source, d, ['dangerous_automations'], [id]) : undefined;
    }
    const items = list.items as Node[];
    if (on && items.some((n) => isScalar(n) && n.value === id)) {
      return source;
    }
    if (on) {
      const last = items[items.length - 1];
      const first = items[0];
      if (!last?.range || !first?.range) {
        return undefined;
      }
      const dash = source.lastIndexOf('-', first.range[0]);
      const indent = ' '.repeat(dash - lineStart(source, dash));
      const at = lineEnd(source, last.range[1] - 1);
      return `${source.slice(0, at)}\n${indent}- ${scalar(id)}${source.slice(at)}`;
    }
    const item = items.find((n) => isScalar(n) && n.value === id);
    if (!item?.range) {
      return source;
    }
    if (items.length === 1) {
      return cutText(source, d, ['dangerous_automations']);
    }
    const from = lineStart(source, item.range[0]);
    return source.slice(0, from) + source.slice(Math.min(source.length, lineEnd(source, item.range[1] - 1) + 1));
  });
}
