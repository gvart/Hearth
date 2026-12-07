// Reads a pasted kubeconfig or talosconfig in the browser, to fill a plugin instance's form: the
// server, the CA, the client certificate and key, the token. Pure: it keeps nothing, sends nothing
// and never puts any of the pasted text in a message (a parser's own error would quote it). What it
// returns goes into the form, and leaves the browser only in the existing, sealed instance save.
// Kept apart from the components so node --test can check it (web/test/kubeconfig.test.mjs).

import { parse } from 'yaml';

/** Settings fields, by the names the kubernetes and talos plugins' schemas give them. */
export type ConfigFields = Record<string, string>;

export type ConfigResult =
  | {
      ok: true;
      /** The context (kubeconfig) or the cluster's context (talosconfig) the fields come from. */
      context: string;
      /** Every context the file names, so the user can pick another. */
      contexts: string[];
      fields: ConfigFields;
      /** Things worth saying, none of them stopping the import. */
      notes: string[];
    }
  | { ok: false; error: string };

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);
const str = (v: unknown): string => (typeof v === 'string' ? v.trim() : '');
const list = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : []);

/** The named entries of a kubeconfig list (clusters, users, contexts) by name. */
function byName(v: unknown): Map<string, Obj> {
  return new Map(list(v).map((e) => [str(e.name), e]));
}

function load(text: string): Obj | undefined {
  if (text.trim() === '') {
    return undefined;
  }
  try {
    const doc: unknown = parse(text, { maxAliasCount: 20 });
    return isObj(doc) ? doc : undefined;
  } catch {
    return undefined;
  }
}

const notYaml = 'That is not a kubeconfig: it does not read as YAML with clusters, users and contexts.';

/** The object under a key of a named entry: the cluster of a clusters entry, the user of a users entry. */
function inner(entries: Map<string, Obj>, name: string | undefined, key: string): Obj | undefined {
  const v = entries.get(name ?? '')?.[key];
  return isObj(v) ? v : undefined;
}

/**
 * Reads a kubeconfig. context picks one of its contexts (the file's current-context, or its only
 * one, when absent). A credential Hearth cannot take (a command, a cloud login, a file on the
 * user's computer) is refused with what to paste instead.
 */
export function parseKubeconfig(text: string, context?: string): ConfigResult {
  const doc = load(text);
  if (!doc || !('clusters' in doc || 'contexts' in doc || 'users' in doc)) {
    return { ok: false, error: notYaml };
  }
  const clusters = byName(doc.clusters);
  const users = byName(doc.users);
  const contexts = byName(doc.contexts);
  const names = [...contexts.keys()].filter((n) => n !== '');
  const current = str(doc['current-context']);
  const picked = context && contexts.has(context) ? context : current && contexts.has(current) ? current : (names[0] ?? '');
  const ctx = inner(contexts, picked, 'context');

  // A kubeconfig with no contexts but one cluster and one user is read as that pair.
  const bare = contexts.size === 0;
  const clusterName = str(ctx?.cluster) || (bare && clusters.size === 1 ? [...clusters.keys()][0] : undefined);
  const userName = str(ctx?.user) || (bare && users.size === 1 ? [...users.keys()][0] : undefined);
  const cluster = inner(clusters, clusterName, 'cluster');
  const user = inner(users, userName, 'user');
  if (!cluster) {
    return { ok: false, error: 'This kubeconfig names no cluster for its current context. Pick the context to use, or paste one that has a cluster.' };
  }
  const server = str(cluster.server);
  if (server === '') {
    return { ok: false, error: 'This kubeconfig’s cluster has no server address.' };
  }

  if (user && isObj(user.exec)) {
    return {
      ok: false,
      error:
        'This kubeconfig gets its credential by running a command (exec), as cloud clusters do. Hearth does not run it. Use a client certificate or a ServiceAccount token instead: kubectl create token <serviceaccount> prints one.',
    };
  }
  if (user && isObj(user['auth-provider'])) {
    return {
      ok: false,
      error:
        'This kubeconfig logs in through an auth provider (a cloud login), which Hearth cannot use. Use a client certificate or a ServiceAccount token instead.',
    };
  }

  const files: string[] = [];
  const data = (obj: Obj | undefined, dataKey: string, fileKey: string): string => {
    const v = str(obj?.[dataKey]);
    if (v === '' && str(obj?.[fileKey]) !== '') {
      files.push(fileKey);
    }
    return v;
  };
  const fields: ConfigFields = {
    server,
    ca: data(cluster, 'certificate-authority-data', 'certificate-authority'),
    tls_server_name: str(cluster['tls-server-name']),
    client_cert: data(user, 'client-certificate-data', 'client-certificate'),
    client_key: data(user, 'client-key-data', 'client-key'),
    token: str(user?.token),
  };
  if (str(user?.tokenFile) !== '') {
    files.push('tokenFile');
  }
  if (files.length > 0) {
    return {
      ok: false,
      error: `This kubeconfig points to files on your computer (${files.join(', ')}), which a browser cannot read. Paste it with the data inside: kubectl config view --raw --flatten.`,
    };
  }
  if (fields.token === '' && (fields.client_cert === '' || fields.client_key === '')) {
    return {
      ok: false,
      error: 'This kubeconfig’s user has no client certificate and key, and no token. Hearth needs one of them to sign in.',
    };
  }

  const notes: string[] = [];
  if (cluster['insecure-skip-tls-verify'] === true) {
    notes.push('The kubeconfig skips checking the server’s certificate. Hearth always checks it: with no CA, it trusts the system’s roots.');
  } else if (fields.ca === '') {
    notes.push('The kubeconfig names no CA: Hearth trusts the system’s roots.');
  }
  if (fields.token !== '' && fields.client_cert !== '') {
    notes.push('The kubeconfig holds both a token and a client certificate: both are filled in.');
  }
  return { ok: true, context: picked, contexts: names, fields, notes };
}

/**
 * Reads a talosconfig: its context's endpoints, nodes, CA, client certificate and key. context
 * picks one of its contexts (the file's own `context`, or its only one, when absent).
 */
export function parseTalosconfig(text: string, context?: string): ConfigResult {
  const doc = load(text);
  const all = isObj(doc?.contexts) ? doc.contexts : undefined;
  if (!doc || !all) {
    return { ok: false, error: 'That is not a talosconfig: it does not read as YAML with contexts.' };
  }
  const names = Object.keys(all);
  const current = str(doc.context);
  const picked = context && names.includes(context) ? context : names.includes(current) ? current : (names[0] ?? '');
  const ctx = all[picked];
  if (!isObj(ctx)) {
    return { ok: false, error: 'This talosconfig has no context to read.' };
  }
  const endpoints = Array.isArray(ctx.endpoints) ? ctx.endpoints.map(str).filter((e) => e !== '') : [];
  if (endpoints.length === 0) {
    return { ok: false, error: 'This talosconfig’s context lists no endpoint.' };
  }
  const nodes = Array.isArray(ctx.nodes) ? ctx.nodes.map(str).filter((n) => n !== '') : [];
  const fields: ConfigFields = {
    endpoint: endpoints[0] ?? '',
    endpoint_2: endpoints[1] ?? '',
    nodes: nodes.join('\n'),
    ca: str(ctx.ca),
    crt: str(ctx.crt),
    key: str(ctx.key),
  };
  if (fields.ca === '' || fields.crt === '' || fields.key === '') {
    return { ok: false, error: 'This talosconfig’s context lacks its ca, crt or key. Hearth needs all three.' };
  }
  const notes: string[] = [];
  if (endpoints.length > 2) {
    notes.push(`The context lists ${String(endpoints.length)} endpoints: the first two are filled in.`);
  }
  return { ok: true, context: picked, contexts: names, fields, notes };
}

/** The pasted config a plugin takes, by plugin name: what it is called, how to read it, how to get it. */
export const configKinds: Record<string, { label: string; parse: (text: string, context?: string) => ConfigResult; command: string }> = {
  kubernetes: { label: 'kubeconfig', parse: parseKubeconfig, command: 'kubectl config view --raw --flatten --minify' },
  talos: { label: 'talosconfig', parse: parseTalosconfig, command: 'cat ~/.talos/config' },
};
