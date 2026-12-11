import { ApiError } from '../api/client.ts';
import { clusterUnreachable } from '../pageerror.ts';

/** What a change's errors say, beyond the hub's own message. */
export function changeError(err: Error): string | undefined {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'reauth_cancelled':
        return undefined;
      case 'index_changed':
        return 'What the source offers changed since you opened this. Close, review the plugin again and retry.';
      case 'pin_mismatch':
        return `The module downloaded is not the one pinned, so nothing was installed. ${err.message}`;
      case 'module_changed':
        return `The release now holds another module than the one you reviewed, so nothing was installed. ${err.message}`;
      case 'index_untrusted':
        return `The plugin index is not signed by a key this hub trusts, so nothing was installed. ${err.message}`;
      case 'index_replay':
        return `The index is older than one this hub read before: it may hide a withdrawal, so it is refused. ${err.message}`;
      case 'index_expired':
        return 'That index has expired: nothing new installs or updates from it until its publisher signs it again.';
      case 'revoked':
        return `Its publisher withdrew it, and it cannot be installed again, from any source. ${err.message}`;
      case 'reserved_name':
        return `That name belongs to an official plugin, so a community or custom plugin cannot take it. ${err.message}`;
      case 'repo_changed':
        return `The repo was renamed, transferred or re-created since it was installed, so it is not updated. ${err.message}`;
      case 'not_plugin':
        return `That release is not a WASM plugin the hub can run. ${err.message}`;
      case 'changed_on_disk':
        return `The drop-in changed on disk since you reviewed it. Reload and review it again. ${err.message}`;
      case 'installed':
        return `A plugin of that name is installed already. ${err.message}`;
      case 'up_to_date':
        return 'It is at the newest version its source offers.';
      case 'downgrade':
        return `That is an older version: pick it in the version list to confirm a downgrade. ${err.message}`;
      case 'not_in_index':
        return `The index does not list that plugin. ${err.message}`;
      case 'forbidden':
        return 'Policy denies this.';
      case 'invalid_settings':
        return `The hub refuses these settings: ${err.message}`;
      case 'settings_unchanged':
        return 'These are the settings it runs with already.';
      case 'index_in_use':
        return `A plugin installed from that index needs it: remove the plugin first. ${err.message}`;
      case 'index_exists':
        return 'That index is added already.';
    }
  }
  return err.message;
}

/** A plugin's failure for a person: one sentence, what to do, and the raw error kept for Details. */
export interface PluginProblem {
  title: string;
  hint?: string;
  details: string;
}

// The wrappers the hub and the SDK put around a plugin's own words.
const wrappers = [/^plugin command failed:\s*/i, /^plugin [\w.-]+ command [\w.-]+:\s*/i, /^the plugin did not answer:\s*/i, /^sdk:\s*/i];

/** The host:port (or host) an error names: after "cannot reach", "dial tcp", "lookup", or in a URL. */
function hostOf(raw: string): string | undefined {
  const m =
    /cannot reach ([^\s;,]+?)(?::\s|$|\s)/i.exec(raw) ??
    /dial tcp ([^\s;,]+?):\s/i.exec(raw) ??
    /https?:\/\/([^/\s"]+)/i.exec(raw) ??
    /lookup ([^\s:]+)/i.exec(raw);
  return m?.[1];
}

/**
 * Turns a plugin's error chain into a sentence: it cannot reach the host, the host did not answer in
 * time, its certificate is not trusted, no credential is set or the one set is refused. label is
 * what its ui calls the plugin (Kubernetes). Anything else keeps the plugin's own words, without the
 * hub's wrappers; the raw text is always kept as details.
 */
export function pluginProblem(raw: string, label = 'The plugin'): PluginProblem {
  const details = raw.trim();
  const known = knownProblem(details, label);
  if (known) {
    return known;
  }
  let own = details;
  for (const w of wrappers) {
    own = own.replace(w, '');
  }
  // The first clause of what is left: the rest of the chain is for Details.
  const first = own.split(/:\s/)[0] || own;
  const title = first.charAt(0).toUpperCase() + first.slice(1);
  return { title: /[.!?]$/.test(title) ? title : `${title}.`, details };
}

/**
 * An error as one line for a table, where Details keeps the raw text: a failure to reach a host the
 * error names ("Cannot reach 127.0.0.1:9: nothing answers there.") instead of its chain of wrappers
 * (sdk: http: dial tcp …); any other error as it is (a socket, an agent's own words), since its own words may be all there is (an
 * exit status). label says who was refused or does not trust a certificate.
 */
export function errorSummary(raw: string, label = 'The hub'): string {
  const details = raw.trim();
  // A refusal of the hub's own (a pinned certificate, plain http to a pinned host) says why itself.
  if (/denied by policy/i.test(details)) {
    return details;
  }
  // The cluster refusing a write or a read while a hub it needs is down: never "cannot reach <host>".
  // A certificate's refusal in the chain keeps its meaning (knownProblem checks it first).
  if (isClusterDown(details)) {
    return (knownProblem(details, label) ?? clusterDownProblem(details)).title;
  }
  // Only a network error of the hub's own: dialling a host, a URL or a name lookup.
  return /dial tcp|https?:\/\/|lookup /i.test(details) && hostOf(details) ? (knownProblem(details, label)?.title ?? details) : details;
}

/**
 * Why the model gave no answer, for a person: a failure of the model's plugin (ai_error,
 * ai_unavailable, ai_timeout) as pluginProblem says it, with the raw chain as details; any other
 * refusal (AI off, policy, a bad request) in the hub's own words.
 */
export function aiProblem(err: Error): PluginProblem {
  if (err instanceof ApiError && (err.code === 'ai_error' || err.code === 'ai_unavailable' || err.code === 'ai_timeout')) {
    return pluginProblem(err.message, 'The model');
  }
  return { title: err.message, details: err.message };
}

/** Why a step did not run or failed, in words: what the run outcome and its links say. */
export type RefusalKind = 'not-granted' | 'ceiling' | 'approval-denied' | 'approval-expired' | 'approval-withdrawn' | 'policy' | 'exit';

/** A refusal or a command's failure, in words, with what kind it is. */
export interface RefusalProblem extends PluginProblem {
  kind: RefusalKind;
}

/** The device an error names: "… on device nas-box: …" or "device nas-box: …". */
const deviceOf = (raw: string) => /on device (\S+?):/.exec(raw)?.[1] ?? /^device (\S+?):/.exec(raw)?.[1];

/**
 * A step policy refused, an approval that did not go through, a device's ceiling or a command that
 * exited non-zero, in plain words: what happened and why, the raw error kept as details. Each keeps
 * its meaning (a refusal is never "cannot reach"). The order matters: a command's stderr, after
 * its exit status, may say anything (a URL, a refused connection, "denied by policy"), and a
 * ceiling and an approval's outcome end in "denied by policy" too. who names the one who denied an approval (web/127.0.0.1); undefined for anything
 * else (a network error, a cancelled run).
 */
export function refusalProblem(raw: string, what: 'automation' | 'runbook' = 'automation', who: (actor: string) => string = (a) => a): RefusalProblem | undefined {
  const details = raw.trim();
  const device = deviceOf(details);
  // First: what follows the exit status is the command's own stderr, which may say anything.
  const exit = /exit status (\d+)(?::\s*([\s\S]*))?$/.exec(details);
  if (exit) {
    const said = exit[2]?.trim();
    return {
      kind: 'exit',
      title: `The command${device ? ` on ${device}` : ''} failed: it exited with code ${exit[1] ?? ''}.`,
      hint: said ? `It wrote: ${said.length > 160 ? `${said.slice(0, 159)}…` : said}` : undefined,
      details,
    };
  }
  if (/beyond the device's capability ceiling/.test(details)) {
    return {
      kind: 'ceiling',
      title: `${device ? `${device}'s` : "The device's"} agent does not allow this, so the step was not run.`,
      hint: "Allow it in the device's Capabilities, then run it again.",
      details,
    };
  }
  if (/dangerous action not granted/.test(details)) {
    // The Policy page trusts automations; a runbook is granted in the policy file, by its actor id.
    const runbook = /by automation\/(runbook\/[^\s:]+):/.exec(details)?.[1] ?? 'runbook/<id>';
    return {
      kind: 'not-granted',
      title: `Policy does not let this ${what} take risky actions on its own, so the step was not run.`,
      hint:
        what === 'runbook'
          ? `Add ${runbook} to dangerous_automations in the policy, or have policy ask for approval.`
          : 'Trust the automation on the Policy page, or have policy ask for approval.',
      details,
    };
  }
  const by = /approval denied by (\S+?)(?::\s|$)/.exec(details)?.[1];
  if (by) {
    return { kind: 'approval-denied', title: `The approval was denied (by ${who(by)}), so the step was not run.`, details };
  }
  if (/approval expired/.test(details)) {
    return {
      kind: 'approval-expired',
      title: 'Nobody decided the approval in time, so it expired and the step was not run.',
      hint: 'Run it again and approve it in Approvals before it expires.',
      details,
    };
  }
  if (/approval withdrawn/.test(details)) {
    return { kind: 'approval-withdrawn', title: 'The approval was withdrawn before anyone decided, so the step was not run.', details };
  }
  if (/needs approval, (which this hub cannot hold|but it could not be held)/.test(details)) {
    return { kind: 'policy', title: 'Policy asks for an approval, but the hub could not hold one, so the step was not run.', details };
  }
  if (/denied by policy/.test(details)) {
    // The clause before "denied by policy", without the action and actor policy names (x by kind/id).
    const reason = details
      .replace(/^.*\bby [\w-]+\/[^\s:]+:\s*/, '')
      .split(/:?\s*\(?denied by policy\)?:?\s*/)
      // An action's id alone (automation.exec) says nothing a person needs.
      .filter((part) => part !== '' && !/^[a-z_]+(\.[a-z_]+)+$/.test(part))
      .join(': ');
    return {
      kind: 'policy',
      title: reason ? `Policy refused this step, so it was not run: ${reason}.` : 'Policy refused this step, so it was not run.',
      details,
    };
  }
  return undefined;
}

/**
 * A run step's failure for a person, as platform pages say theirs: a refusal by policy, an approval
 * that did not go through or a command's exit status as refusalProblem says it; a failure of the hub's
 * own to reach a host (dialling it, a URL, a name lookup) as a sentence and a hint ("Cannot reach
 * 127.0.0.1:9: nothing answers there."), with the step's own words kept as details. Anything else
 * keeps its own words (a cancelled run), as they are all there is. A run's error reads "step:
 * error": given step, its id is left out. who names an approver (web/127.0.0.1).
 */
export function stepProblem(raw: string, step?: string, label = 'The hub', who?: (actor: string) => string): PluginProblem {
  let details = raw.trim();
  if (step && details.startsWith(`${step}: `)) {
    details = details.slice(step.length + 2);
  }
  const refusal = refusalProblem(details, 'automation', who);
  if (refusal) {
    return { title: refusal.title, hint: refusal.hint, details: refusal.details };
  }
  if (isClusterDown(details)) {
    return knownProblem(details, label) ?? clusterDownProblem(details);
  }
  const title = errorSummary(details, label);
  if (title === details) {
    return { title: details, details };
  }
  const known = knownProblem(details, label);
  // A step signs in as nothing the hub knows of: a 403 is the server's refusal, not an account's reach.
  if (known && /may not read/.test(known.title)) {
    return { title: `${hostOf(details) ?? 'The server'} refused the request (403).`, details };
  }
  // A credential or a certificate is set in the step, not in "its settings": that hint is a plugin's.
  if (!known || /credential|certificate/.test(known.title)) {
    return { title, details };
  }
  return known;
}

/** The failures pluginProblem knows by their words, undefined for any other. */
function knownProblem(details: string, label: string): PluginProblem | undefined {
  const m = details.toLowerCase();
  const host = hostOf(details);
  const at = host ? ` ${host}` : '';
  if (/set a credential|no credential|credential is required|missing (token|password|api key)/.test(m)) {
    return { title: `${label} has no credential set.`, hint: 'Add a token, or a client certificate and key, in its settings.', details };
  }
  if (/\b401\b|unauthori[sz]ed|authentication failed|invalid (token|password|api key|credentials)|wrong password/.test(m)) {
    return { title: `${label} was refused: the credential is wrong or expired.`, hint: 'Check the token or password in its settings.', details };
  }
  // An HTTP refusal only: a socket's "connect: permission denied" is not one.
  if (/\b403\b|forbidden/.test(m)) {
    return { title: `${label} signed in but may not read this.`, hint: 'Give its account or token read access.', details };
  }
  // The server refused the certificate the hub showed it, not the other way round.
  if (/remote error: tls: (bad|unknown|expired|revoked|unsupported) certificate|certificate required/.test(m)) {
    return {
      title: `${host ?? 'The server'} refused the client certificate ${label === 'The hub' ? 'the hub' : label} sent.`,
      hint: 'Check the client certificate and key in its settings.',
      details,
    };
  }
  if (/x509|certificate|tls:|handshake failure|pin mismatch|fingerprint/.test(m)) {
    return {
      title: `${label} does not trust the certificate of${at || ' the server'}.`,
      hint: 'Pin its certificate or set its CA in the settings, or check the address.',
      details,
    };
  }
  // After a certificate's refusal, which keeps its meaning; before any network error the chain names.
  if (isClusterDown(details)) {
    return clusterDownProblem(details);
  }
  if (/no such host|server misbehaving|name resolution/.test(m)) {
    return { title: `The name${at} does not resolve.`, hint: 'Check the address in its settings, or use an IP address.', details };
  }
  if (/connection refused|econnrefused/.test(m)) {
    return { title: `Cannot reach${at || ' the server'}: nothing answers there.`, hint: 'Check the address and port, and that the service runs.', details };
  }
  if (/timeout|timed out|deadline exceeded|no reply within|did not answer in time/.test(m)) {
    return { title: `${host ?? 'The server'} did not answer in time.`, hint: 'Check that it is up and that the hub can reach it (firewall, VLAN).', details };
  }
  if (/no route to host|network is unreachable|host is down|cannot reach/.test(m)) {
    return { title: `Cannot reach${at || ' the server'}.`, hint: 'Check that it is up and that the hub can reach it.', details };
  }
  return undefined;
}

/**
 * Whether an error is the cluster refusing something because a hub it needs is down: too few of the
 * hubs holding a record answer ("1 of 2 replicas reachable, 2 needed", "too few replicas reachable").
 */
export function isClusterDown(raw: string): boolean {
  // Only the hub cluster's own words: a Kubernetes or Talos plugin may say "cluster unavailable" of its cluster.
  return /too few replicas reachable|\d+ of \d+ replicas reachable/i.test(raw);
}

/** The cluster refusing something while a hub is down, in words: nothing was done, and where to look. */
export function clusterDownProblem(raw: string): PluginProblem {
  return {
    title: `${clusterUnreachable}, so the cluster refused this and nothing was done.`,
    hint: 'See Cluster.',
    details: raw.trim(),
  };
}

/** A plugin that does not run, as the Devices page lists it. */
export interface FailingPlugin {
  name: string;
  error?: string;
}

/**
 * The plugins that cannot start only because a hub of the cluster is down (the cluster needs it to
 * record each start), apart from those failing for their own reasons, each shown as it is.
 */
export function splitClusterDown<T extends FailingPlugin>(failing: readonly T[]): { cluster: T[]; other: T[] } {
  const cluster = failing.filter((p) => p.error && isClusterDown(p.error));
  return { cluster, other: failing.filter((p) => !cluster.includes(p)) };
}

/**
 * One message for every plugin the cluster keeps from starting: how many, which hub is down (by its
 * id; "another hub" when no member is known to be down) and why. down lists the hubs that are not
 * up, each with how it is said (downWord: "down", or "not answering" while it may come back).
 */
export function clusterDownPluginsText(
  names: readonly string[],
  down: readonly { id: string; word: string }[],
): { header: string; text: string } {
  const words = [...new Set(down.map((d) => d.word))];
  const word = words.length === 1 ? (words[0] ?? 'down') : 'unreachable';
  const first = down[0];
  const hub =
    down.length === 1 && first
      ? `hub ${first.id} is ${first.word}`
      : down.length > 1
        ? `hubs ${down.map((d) => d.id).join(' and ')} are ${word}`
        : 'another hub of the cluster is down';
  const one = names.length === 1;
  const many = down.length > 1;
  const which = names.length === 1 ? `Plugin ${names[0] ?? ''} cannot` : `${String(names.length)} plugins cannot`;
  const list = names.length > 1 ? ` (${listWords(names)})` : '';
  return {
    header: `${which} start while ${hub}`,
    text: `The cluster needs ${many ? 'those hubs' : 'that hub'} to record ${one ? 'its' : 'their'} start${list}. ${one ? 'It starts by itself' : 'They start by themselves'} once ${many ? 'they are' : 'it is'} back, or after removing ${many ? 'them' : 'it'} on the Cluster page.`,
  };
}

const listWords = (xs: readonly string[]) => (xs.length < 2 ? (xs[0] ?? '') : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1] ?? ''}`);
