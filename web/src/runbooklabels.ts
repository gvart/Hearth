// What a runbook step is called and what it does, in plain words: one set of names for the
// workbench's step cards and the run page, so a step reads the same before and during a run. The
// workbench names a step from its YAML (runbookdoc.ts); the run page from what the hub says about
// it (its type, kind and "what"), without the YAML parser. A failed step's error leads with a plain
// sentence when it is one we know. Kept apart from the components so node --test can check it
// (web/test/runbooklabels.test.mjs).

import { refusalProblem } from './components/pluginErrors.ts';

/** A step's name by its kind: an action's type, a check's type or a prompt's kind. */
export const stepTitles = {
  restart: 'Restart a service',
  exec: 'Run a command',
  script: 'Run a script',
  webhook: 'Call a webhook',
  notify: 'Notify me',
  log: 'Write a log line',
  action: 'An action',
  http: 'Check: HTTP answers',
  tcp: 'Check: a port is open',
  dns: 'Check: DNS resolves',
  plugin_check: 'Check: a plugin command succeeds',
  confirm: 'Ask yes or no',
  input: 'Ask for a line of text',
  wait: 'Wait',
} as const;

const units: Record<string, [string, string]> = {
  h: ['hour', 'hours'],
  m: ['min', 'min'],
  s: ['sec', 'sec'],
  ms: ['ms', 'ms'],
};

/**
 * A Go duration as people say it: "1m0s" is "1 min", "1h30m0s" "1 hour 30 min", "90s" "90 sec".
 * Anything else is returned as written.
 */
export function plainDuration(d: string): string {
  const t = d.trim();
  if (!/^(\d+(\.\d+)?(ms|h|m|s))+$/.test(t)) {
    return d;
  }
  const parts: string[] = [];
  for (const [, n, u] of t.matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g)) {
    if (Number(n) === 0 || !u) {
      continue;
    }
    const [one, many] = units[u] ?? [u, u];
    parts.push(`${n ?? ''} ${Number(n) === 1 ? one : many}`);
  }
  return parts.length > 0 ? parts.join(' ') : '0 sec';
}

const managers: Record<string, string> = { systemd: 'systemd', 'systemd-user': 'systemd, user', docker: 'Docker' };

/** A service as people know it: "systemd:pihole-FTL.service" is "pihole-FTL (systemd)". */
export function plainService(s: string): string {
  const m = /^(systemd|systemd-user|docker):(.+)$/.exec(s.trim());
  if (!m?.[1] || !m[2]) {
    return s;
  }
  const name = m[1] === 'docker' ? m[2] : m[2].replace(/\.service$/, '');
  return `${name} (${managers[m[1]] ?? m[1]})`;
}

/** A line cut to max characters. */
export const short = (s: string, max: number) => (s.length > max ? `${s.slice(0, max - 1)}…` : s);

/** A step as the hub describes it, in a run or a plan. */
export interface DescribedStep {
  type: string;
  /** The step's kind within its type; absent from runs a hub made before it said so. */
  kind?: string;
  what: string;
  prompt?: { kind: string; message: string };
}

/**
 * What a step is called: the workbench's name for its kind, a question by its words. The run page
 * asks for the whole question (max Infinity); a card cuts it.
 */
export function stepTitle(s: DescribedStep, max = 48): string {
  if (s.type === 'prompt') {
    const message = s.prompt?.message ?? s.what;
    return message ? `Ask: ${short(message, max)}` : stepTitles[s.prompt?.kind === 'confirm' ? 'confirm' : 'input'];
  }
  // A command run through /bin/sh -c is a script, as the workbench calls it.
  if (s.kind === 'exec' && isScriptArgv(argvOf(s.what))) {
    return stepTitles.script;
  }
  if (s.type === 'wait') {
    return stepTitles.wait;
  }
  const kind = s.kind ?? '';
  if (kind in stepTitles) {
    return stepTitles[kind as keyof typeof stepTitles];
  }
  if (s.type === 'check') {
    return 'Check';
  }
  // An action the workbench has no name for: its kind in words.
  return kind ? sentence(kind.replace(/_/g, ' ')) : 'An action';
}

/** "restart x" reads "Restart x". */
export const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** ", for up to 1m0s" is ", up to 1 min"; " from device pi" is ", from pi". */
function plainTail(s: string): string {
  return s
    .replace(/ from device (\S+?)(?=,|$)/, ', from $1')
    .replace(/,? for up to (\S+)$/, (_, d: string) => `, up to ${plainDuration(d)}`);
}

/**
 * One line on what a step does, in the workbench's words where the hub's description allows:
 * "restarts pihole-FTL (systemd)", "port open at 10.0.0.5:53, up to 1 min", "waits 30 sec".
 */
export function stepDetail(s: DescribedStep): string {
  const what = s.what.trim();
  if (s.type === 'prompt') {
    return s.prompt?.kind === 'confirm' || s.kind === 'confirm' ? 'asks yes or no' : 'asks for text';
  }
  if (s.type === 'wait') {
    return `waits ${plainDuration(what.replace(/^wait /, ''))}`;
  }
  if (s.type === 'check') {
    const c = what.replace(/^check /, '');
    const from = / from device (\S+?)(?=,|$)/.exec(c)?.[1];
    const within = /,? for up to (\S+)$/.exec(c)?.[1];
    const tcp = /^TCP connect to (\S+?)(?=,| |$)/.exec(c)?.[1];
    const http = /^HTTP GET (\S+)/.exec(c)?.[1];
    const dns = /^DNS lookup of (\S+)/.exec(c)?.[1];
    if (tcp ?? http ?? dns) {
      const lead = tcp ? `port open at ${tcp}` : http ? `HTTP answers at ${short(http, 40)}` : `DNS resolves ${dns ?? ''}`;
      return `${lead}${from ? `, from ${from}` : ''}${within ? `, up to ${plainDuration(within)}` : ''}`;
    }
    return plainTail(c);
  }
  return actionDetail(s.kind ?? '', what);
}

/** An action's description in the workbench's words: what it does, without the step's name again. */
export function actionDetail(kind: string, what: string): string {
  const restart = /^restart (\S+)(.*)$/.exec(what);
  if ((kind === 'restart' || kind === '') && restart?.[1]) {
    return `restarts ${plainService(restart[1])}${restart[2] ?? ''}`;
  }
  const argv = argvOf(what);
  if (argv) {
    if (isScriptArgv(argv)) {
      return 'runs a script';
    }
    const [program = '', ...args] = argv;
    return `runs ${short(`${program.split('/').pop() ?? ''} ${args.join(' ')}`.trim(), 40)}`;
  }
  const notify = /^notify (\S+?):/.exec(what);
  if (notify?.[1]) {
    return `notifies ${notify[1]}`;
  }
  const webhook = /^send \S+ (\S+)$/.exec(what);
  if (webhook?.[1]) {
    return `calls ${webhook[1]}`;
  }
  if (kind === 'log' || what.startsWith('log "')) {
    return 'writes a log line';
  }
  return what;
}

/**
 * The program and arguments of a command step, from the hub's description of it: Go writes the list
 * as run ["/usr/bin/apt-get" "update"], each a quoted string. Undefined for anything else.
 */
export function argvOf(what: string): string[] | undefined {
  const list = /^run \[(.*)\]$/.exec(what)?.[1];
  if (list === undefined) {
    return undefined;
  }
  const argv: string[] = [];
  const rest = list.replace(/"((?:[^"\\]|\\.)*)"/g, (whole: string) => {
    try {
      argv.push(JSON.parse(whole) as string);
    } catch {
      argv.push(whole.slice(1, -1));
    }
    return '';
  });
  return rest.trim() === '' && argv.length > 0 ? argv : undefined;
}

/** A command that runs a shell script written in the file: /bin/sh -c. */
const isScriptArgv = (argv: string[] | undefined) => argv?.[0] === '/bin/sh' && argv[1] === '-c';

/** An error as a person reads it: a plain sentence first, when it is one we know, and the hub's words. */
export interface ExplainedError {
  /** The plain sentence; absent when the error is not one we know. */
  lead?: string;
  /** The error as the hub wrote it. */
  detail: string;
}

/**
 * Leads a step's error with a plain sentence for the failures people meet most: a device without
 * the service manager or program, an agent that does not allow it, policy or an approval that did
 * not go through, a command's exit status (refusalProblem), a declined question, nothing
 * answering. An error we do not know is left as it is.
 */
export function explainError(error: string, who: (actor: string) => string = (a) => a): ExplainedError {
  const device = /on device (\S+?):/.exec(error)?.[1] ?? /^device (\S+?):/.exec(error)?.[1];
  const it = device ?? 'The device';
  const missing = /exec: "([^"]+)": executable file not found/.exec(error)?.[1];
  // A refusal by policy, an approval that did not go through, a ceiling, an exit status.
  const refusal = refusalProblem(error, 'runbook', who);
  let lead: string | undefined;
  if (missing === 'systemctl') {
    lead = `${it} has no systemd, so it can't restart services this way.`;
  } else if (missing === 'docker') {
    lead = `${it} has no Docker, so it can't restart containers.`;
  } else if (missing) {
    lead = `${it} has no program ${missing.split('/').pop() ?? missing}.`;
  } else if (refusal) {
    lead = refusal.hint ? `${refusal.title} ${refusal.hint}` : refusal.title;
  } else if (error.startsWith('declined by ')) {
    lead = `${who(error.slice('declined by '.length))} answered No, so the run stopped here.`;
  } else if (error.includes('agent not connected')) {
    lead = `${it} is not connected to the hub, so the step could not reach it.`;
  } else if (error.includes('connection refused')) {
    lead = 'Nothing answered: the connection was refused.';
  } else if (error.includes('no such host')) {
    lead = 'That name does not resolve.';
  } else if (error.includes('i/o timeout') || error.includes('deadline exceeded')) {
    lead = 'No answer came in time.';
  }
  return lead ? { lead, detail: error } : { detail: error };
}
