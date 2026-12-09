import { ApiError } from '../api/client.ts';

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

/**
 * A run step's failure for a person, as platform pages say theirs: a failure of the hub's own to
 * reach a host (dialling it, a URL, a name lookup) becomes a sentence and a hint ("Cannot reach
 * 127.0.0.1:9: nothing answers there."), with the step's own words kept as details. Anything else
 * keeps its own words (a policy denial, an expired approval, an exit status, a cancelled run), as
 * they are all there is. A run's error reads "step: error": given step, its id is left out.
 */
export function stepProblem(raw: string, step?: string, label = 'The hub'): PluginProblem {
  let details = raw.trim();
  if (step && details.startsWith(`${step}: `)) {
    details = details.slice(step.length + 2);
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
