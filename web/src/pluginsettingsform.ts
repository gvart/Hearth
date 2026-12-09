// The settings form of a hub plugin's instance, drawn from its manifest's settings schema
// (plugin-ecosystem.md §3): what each field is, the checks the hub makes before it stores one, and
// the body a save sends. A secret field is write-only: the form never holds its value, only "set",
// a new value to replace it, or "clear". Kept apart from the components so node --test can check it
// (web/test/pluginsettingsform.test.mjs).

/** A field of a plugin's settings schema, as the hub answers it. */
export interface SettingField {
  type: 'string' | 'number' | 'integer' | 'boolean' | 'array';
  format?: 'url' | 'hostport';
  /** For a hostport field: the port of a value typed without one (the hub adds it). */
  default_port?: number;
  title?: string;
  description?: string;
  secret?: boolean;
  /** The longest value the hub takes: a long one (a PEM, a base64 blob) is typed in a text area. */
  max_length?: number;
  enum?: string[];
  default?: unknown;
  visible_if?: Record<string, unknown>;
  items?: { type: 'string' };
}

export interface SettingsSchema {
  type: 'object';
  required?: string[];
  properties: Record<string, SettingField>;
}

/** A field as the form draws it. */
export interface FormField {
  name: string;
  label: string;
  hint?: string;
  field: SettingField;
  required: boolean;
}

/** What the form holds for a field: text as typed, a boolean, or a secret's state. */
export type FormValue = string | boolean;

/** A secret field: kept as it is, replaced by a typed value, or cleared. */
export interface SecretState {
  /** The hub says it is set. */
  set: boolean;
  /** keep: leave it (or leave it unset); replace: send value; clear: unset it. */
  mode: 'keep' | 'replace' | 'clear';
  value: string;
}

export interface FormState {
  values: Record<string, FormValue>;
  secrets: Record<string, SecretState>;
}

/** The shortest secret the hub takes: it could not tell a shorter one from plain text to scrub. */
export const minSecret = 4;

/** The fields in the order the form shows them: required first as listed, then the rest by name, secrets last. */
export function formFields(schema: SettingsSchema | undefined): FormField[] {
  if (!schema) {
    return [];
  }
  const required = schema.required ?? [];
  const names = Object.keys(schema.properties);
  // Secrets last: what a connection is comes before the credential it takes.
  const secret = (n: string) => schema.properties[n]?.secret === true;
  const rest = names.filter((n) => !required.includes(n)).sort();
  const order = [...required.filter((n) => names.includes(n)), ...rest.filter((n) => !secret(n)), ...rest.filter(secret)];
  return order.map((name) => {
    const field = schema.properties[name] as SettingField;
    return { name, label: field.title || name, hint: field.description, field, required: required.includes(name) };
  });
}

function text(v: unknown): string {
  if (v === undefined || v === null) {
    return '';
  }
  if (Array.isArray(v)) {
    return v.filter((x) => typeof x === 'string').join('\n');
  }
  return typeof v === 'string' || typeof v === 'number' ? String(v) : '';
}

/**
 * The form for an instance: its stored settings (or the schema's defaults for a new one), and
 * each secret field's state from what the hub says is set.
 */
export function initialForm(
  schema: SettingsSchema | undefined,
  settings: Record<string, unknown> | undefined,
  secrets: Record<string, string> | undefined,
): FormState {
  const state: FormState = { values: {}, secrets: {} };
  for (const f of formFields(schema)) {
    if (f.field.secret) {
      state.secrets[f.name] = { set: secrets?.[f.name] === 'set', mode: 'keep', value: '' };
      continue;
    }
    const v = settings && Object.hasOwn(settings, f.name) ? settings[f.name] : f.field.default;
    state.values[f.name] = f.field.type === 'boolean' ? v === true : text(v);
  }
  return state;
}

/**
 * An example for a field's placeholder, taken from its own hint ("such as https://10.0.0.2:6443"),
 * so the placeholder and the hint never disagree. Undefined when the hint names none.
 */
export function exampleOf(hint: string | undefined): string | undefined {
  const m = /such as (\S+)/.exec(hint ?? '');
  const e = m?.[1]?.replace(/[.,;:)]+$/, '');
  return e ? e : undefined;
}

/** The rule a field's value must meet, said up front (not only inside an error); undefined when it has none to state. */
export function constraintOf(f: FormField): string | undefined {
  const { field } = f;
  if (field.secret) {
    return field.max_length && field.max_length > 1024 ? 'Pasted as it is, up to a few thousand characters. Never shown again.' : `At least ${String(minSecret)} characters. Never shown again.`;
  }
  if (field.format === 'url') {
    return 'An http:// or https:// address, with its port if it is not the default.';
  }
  if (field.format === 'hostport') {
    return field.default_port ? `A host or host:port. Port ${String(field.default_port)} when none is given.` : 'A host:port.';
  }
  if (field.type === 'array') {
    return 'One per line.';
  }
  if (field.type === 'number' || field.type === 'integer') {
    return field.type === 'integer' ? 'A whole number.' : 'A number.';
  }
  return undefined;
}

/** Whether a field takes a long value (a certificate, a key): a text area, not a line. */
export function isLongField(field: SettingField): boolean {
  return field.type === 'string' && (field.max_length ?? 0) > 1024 && !field.enum;
}

/**
 * Fills the form from fields read out of a pasted config (kubeconfig.ts), by setting name: the
 * plain ones as typed values, the secret ones as new values to set. A name the schema lacks is
 * left out, and so is an empty one, so what was already typed stays.
 */
export function applyFields(schema: SettingsSchema | undefined, state: FormState, fields: Record<string, string>): FormState {
  const next: FormState = { values: { ...state.values }, secrets: { ...state.secrets } };
  for (const f of formFields(schema)) {
    const v = fields[f.name];
    if (v === undefined || v === '') {
      continue;
    }
    if (f.field.secret) {
      next.secrets[f.name] = { set: state.secrets[f.name]?.set ?? false, mode: 'replace', value: v };
    } else {
      next.values[f.name] = v;
    }
  }
  return next;
}

/** Whether a field shows now: every field its visible_if names holds the value it says. */
export function visible(f: FormField, state: FormState): boolean {
  const cond = f.field.visible_if;
  if (!cond) {
    return true;
  }
  return Object.entries(cond).every(([k, want]) => {
    const have = state.values[k];
    return typeof want === 'boolean' ? have === want : have === text(want);
  });
}

function checkURL(s: string): string | undefined {
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return 'Enter an http(s) URL, such as https://10.0.0.5:8006.';
  }
  if ((u.protocol !== 'http:' && u.protocol !== 'https:') || u.hostname === '') {
    return 'Enter an http(s) URL, such as https://10.0.0.5:8006.';
  }
  if (u.username !== '' || u.password !== '') {
    return 'A URL may not carry a login: put it in a secret field.';
  }
  return undefined;
}

function checkHostPort(s: string, defaultPort?: number): string | undefined {
  if (defaultPort && !/^(\[[^\]]*\]|[^:]+):\d+$/.test(s)) {
    // No port: the hub adds the default one, so check it as it would be granted.
    const host = s.replace(/^\[(.*)\]$/, '$1');
    s = `${host.includes(':') ? `[${host}]` : host}:${String(defaultPort)}`;
  }
  const m = /^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9.-]+):(\d{1,5})$/.exec(s);
  const port = m ? Number(m[2]) : 0;
  return m && port >= 1 && port <= 65535 ? undefined : 'Enter a host and port, such as 10.0.0.5:8080.';
}

/** A field's value, typed, or why it is refused; undefined when left empty. */
function valueOf(f: FormField, v: FormValue | undefined): { value?: unknown; error?: string } {
  const field = f.field;
  if (field.type === 'boolean') {
    return { value: v === true };
  }
  const s = typeof v === 'string' ? v.trim() : '';
  if (s === '') {
    return {};
  }
  switch (field.type) {
    case 'number':
    case 'integer': {
      const n = Number(s);
      if (!Number.isFinite(n)) {
        return { error: 'Enter a number.' };
      }
      if (field.type === 'integer' && !Number.isInteger(n)) {
        return { error: 'Enter a whole number.' };
      }
      return { value: n };
    }
    case 'array':
      return { value: s.split('\n').map((x) => x.trim()).filter((x) => x !== '') };
    case 'string':
      if (field.enum && field.enum.length > 0 && !field.enum.includes(s)) {
        return { error: `Pick one of ${field.enum.join(', ')}.` };
      }
      if (field.format === 'url') {
        const e = checkURL(s);
        return e ? { error: e } : { value: s };
      }
      if (field.format === 'hostport') {
        const e = checkHostPort(s, field.default_port);
        return e ? { error: e } : { value: s };
      }
      return { value: s };
  }
  return {};
}

/**
 * The problems of a form, by field, as the hub would find them: required fields (a secret already
 * set counts), numbers, URLs, host:port, a choice of the list, a secret of at least 4 characters.
 * A hidden field is not checked, and not sent.
 */
export function validate(schema: SettingsSchema | undefined, state: FormState): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const f of formFields(schema)) {
    if (!visible(f, state)) {
      continue;
    }
    if (f.field.secret) {
      const s = state.secrets[f.name];
      const typed = s?.mode === 'replace' ? s.value : '';
      if (typed !== '' && typed.length < minSecret) {
        errors[f.name] = `A secret is at least ${String(minSecret)} characters.`;
      } else if (f.required && typed === '' && (!s?.set || s.mode === 'clear')) {
        errors[f.name] = s?.mode === 'clear' ? 'Required: replace it instead of clearing it.' : 'Required.';
      }
      continue;
    }
    const r = valueOf(f, state.values[f.name]);
    if (r.error) {
      errors[f.name] = r.error;
    } else if (f.required && r.value === undefined) {
      errors[f.name] = 'Required.';
    }
  }
  return errors;
}

/** The body a create, an update or a review sends: plain settings, new secrets, secrets to clear. */
export function formBody(
  schema: SettingsSchema | undefined,
  state: FormState,
): { settings: Record<string, unknown>; clear_secrets: string[] } {
  const settings: Record<string, unknown> = {};
  const clear: string[] = [];
  for (const f of formFields(schema)) {
    if (f.field.secret) {
      const s = state.secrets[f.name];
      if (s?.mode === 'replace' && s.value !== '') {
        settings[f.name] = s.value;
      } else if (s?.mode === 'clear' && s.set) {
        clear.push(f.name);
      }
      continue;
    }
    if (!visible(f, state)) {
      continue;
    }
    const r = valueOf(f, state.values[f.name]);
    if (r.value !== undefined) {
      settings[f.name] = r.value;
    }
  }
  return { settings, clear_secrets: clear };
}

/**
 * The body of an instance's save and of its review: always named, since the review of an update
 * plans that instance (the PUT itself takes the id from its path).
 */
export function instanceBody(
  id: string,
  schema: SettingsSchema | undefined,
  state: FormState,
): { instance: string; settings: Record<string, unknown>; clear_secrets: string[] } {
  return { instance: id, ...formBody(schema, state) };
}

/** A hub refusal of a settings save, by field: what it says, and whether a stored secret must be typed again. */
export interface ServerFieldError {
  field?: string;
  message: string;
  /** The field is a stored secret the save would not keep (the instance reaches another server): open it to type again. */
  reenter?: boolean;
}

/**
 * The field a hub's refusal names, and what it says: the hub answers "plugin p instance i: invalid
 * plugin instance: <field>: <why>", "<field> is required", or "<field> is required: <what changed>,
 * so enter it again" for a stored secret that is not sent to another server. That last one names the
 * field by its title: "Enter Topic again: the server changed."
 */
export function serverFieldError(message: string, schema: SettingsSchema | undefined): ServerFieldError {
  const at = message.indexOf('invalid plugin instance: ');
  const rest = at >= 0 ? message.slice(at + 'invalid plugin instance: '.length) : message;
  const names = schema ? Object.keys(schema.properties) : [];
  const title = (n: string) => schema?.properties[n]?.title || n;
  const sentence = (s: string) => `${s.charAt(0).toUpperCase()}${s.slice(1)}.`.replace(/\.\.$/, '.');
  const m = /^([a-z][a-z0-9_]{0,63})(: | is required)(.*)$/.exec(rest);
  const field = m?.[1] ?? '';
  if (!m || !names.includes(field)) {
    return { message: rest };
  }
  const tail = (m[3] ?? '').trim();
  if (m[2] === ': ') {
    return { field, message: tail ? sentence(tail) : 'Required.' };
  }
  const why = tail.replace(/^:\s*/, '');
  if (why === '') {
    return { field, message: 'Required.' };
  }
  const again = /^(.*), so enter it again$/.exec(why);
  if (!again) {
    return { field, message: sentence(`Required: ${why}`) };
  }
  const cause = again[1] ?? '';
  const changed = /^(.+) changed$/.exec(cause);
  const what =
    cause === 'the instance reaches another host'
      ? 'the server changed'
      : changed && !cause.startsWith('the certificate pin of ')
        ? `${(changed[1] ?? '').split(', ').map(title).join(', ')} changed`
        : cause;
  return { field, message: `Enter ${title(field)} again: ${what}.`, reenter: true };
}

/**
 * The form with a stored secret opened to be typed again, after the hub said the save would not
 * keep it: no "Set" any more (the stored one is not sent to the new server), its box empty.
 */
export function reopenSecret(state: FormState, field: string): FormState {
  if (!Object.hasOwn(state.secrets, field)) {
    return state;
  }
  return { ...state, secrets: { ...state.secrets, [field]: { set: false, mode: 'replace', value: '' } } };
}

/**
 * The titles of the URL settings a save sets to a plain http:// address: what the plugin sends there,
 * its tokens with it, crosses the network unencrypted. The review says so before the save.
 */
export function plainHTTPFields(settings: Record<string, unknown>, schema?: SettingsSchema): string[] {
  const out: string[] = [];
  for (const [name, value] of Object.entries(settings)) {
    const f = schema?.properties[name];
    if (f?.format === 'url' && typeof value === 'string' && /^http:\/\//i.test(value.trim())) {
      out.push(f.title || name);
    }
  }
  return out.sort();
}

/**
 * What a save does to certificate pins, in words: each host it pins (to which fingerprint), and each
 * host whose pin it sets, changes or removes. A changed pin trusts another server on the same address,
 * so the review says so, and the secrets not entered again are cleared.
 */
export function pinLines(review: { pins?: Record<string, string>; pins_changed?: string[] }): string[] {
  const pins = review.pins ?? {};
  const out = Object.keys(pins)
    .sort()
    .map((h) => `Trusts the certificate of ${h} with the SHA-256 ${pins[h] ?? ''}, instead of a CA`);
  for (const h of [...(review.pins_changed ?? [])].sort()) {
    out.push(pins[h] ? `Certificate pin changed for ${h}` : `Certificate pin removed for ${h}: it is checked against the system's CAs again`);
  }
  return out;
}
