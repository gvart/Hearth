// What the lists say about each automation's or runbook's newest run, and why a Save is not ready.
// No React here: test/ runs this under Node (web/test/automation-lastrun.test.mjs).

/** The least a run record must say for the lists: when it started and how it ended. */
export interface RunLike {
  started_at: string;
  status: string;
}

/**
 * The newest run of each owner, by started_at. Runs may arrive in any order; a run whose time cannot
 * be read ranks last.
 */
export function newestRuns<R extends RunLike>(runs: readonly R[], ownerOf: (r: R) => string | undefined): Map<string, R> {
  const newest = new Map<string, R>();
  const at = (r: R) => {
    const t = Date.parse(r.started_at);
    return Number.isNaN(t) ? -Infinity : t;
  };
  for (const r of runs) {
    const owner = ownerOf(r);
    if (!owner) {
      continue;
    }
    const seen = newest.get(owner);
    if (!seen || at(r) > at(seen)) {
      newest.set(owner, r);
    }
  }
  return newest;
}

/** The id a copy of an automation takes: id-copy, then id-copy-2 and so on, never one in use, at most 64 characters. */
export function copyId(id: string, taken: readonly string[]): string {
  const fit = (suffix: string) => `${id.slice(0, 64 - suffix.length).replace(/[-_]+$/, '')}${suffix}`;
  let candidate = fit('-copy');
  for (let n = 2; taken.includes(candidate); n++) {
    candidate = fit(`-copy-${String(n)}`);
  }
  return candidate;
}

/** What decides whether a Save can go ahead. */
export interface SaveState {
  /** A save or a test is in flight. */
  busy: boolean;
  /** Not yet on the hub: a new file can be saved as it stands, an existing one only when it changed. */
  isNew: boolean;
  /** The file differs from what was saved, or a field is being typed in. */
  changed: boolean;
  /** The file has no id the hub accepts. */
  noId?: boolean;
  /** The first step that still lacks a required field, as "Pick a channel for step 1". */
  missing?: string;
}

/** Why Save is off, in a sentence; undefined when it can go ahead. */
export function saveBlockedReason(s: SaveState): string | undefined {
  if (s.busy) {
    return 'Wait for the save or the test to finish.';
  }
  if (s.noId) {
    return 'Give it an id first: lowercase letters, digits, - and _.';
  }
  if (s.missing) {
    return s.missing;
  }
  if (!s.isNew && !s.changed) {
    return 'No changes to save.';
  }
  return undefined;
}
