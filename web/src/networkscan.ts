// The Devices page's network scan: the line it shows when one ends, and its
// state as done events and reconnects change it. Kept apart from
// the components so node --test can check it (web/test/networkscan.test.mjs).

import { ApiError, type NetworkScanDone } from './api/client.ts';

/** "Found 14 hosts, 3 new", or why the scan failed. */
export function scanSummary(done: NetworkScanDone): string {
  if (done.error) {
    return `The scan failed: ${done.error}`;
  }
  const parts = [`Found ${done.hosts === 1 ? '1 host' : `${String(done.hosts)} hosts`}`];
  if (done.new > 0) {
    parts.push(`${String(done.new)} new`);
  }
  if (done.returned > 0) {
    parts.push(`${String(done.returned)} back`);
  }
  return parts.join(', ');
}

/**
 * What the last scan changed, beside the count of hosts on Network, which says how many there are:
 * "last scan: 3 new, 2 back", or "last scan: nothing new". A failed scan is a line of its own.
 */
export function scanNews(done: NetworkScanDone): string {
  const parts: string[] = [];
  if (done.new > 0) {
    parts.push(`${String(done.new)} new`);
  }
  if (done.returned > 0) {
    parts.push(`${String(done.returned)} back`);
  }
  return `last scan: ${parts.length ? parts.join(', ') : 'nothing new'}`;
}

/**
 * Whether every host was found the same way (the same sources): then a Source column says the
 * same thing on every row, and the list says it once instead.
 */
export function sameSources(hosts: { sources: readonly string[] }[]): boolean {
  const key = (h: { sources: readonly string[] }) => [...h.sources].sort().join(',');
  return new Set(hosts.map(key)).size <= 1;
}

/** A network scan asked for from this UI: running, its id, and how it ended. */
export interface NetworkScanState {
  running: boolean;
  /** The id POST /api/v1/network/scan answered; absent for a scan another admin started (409). */
  id?: string;
  done?: NetworkScanDone;
}

/** How long the UI waits for a scan's done event before it stops showing it as running. */
export const scanTimeoutMs = 60_000;

/**
 * The state once a network.scan.done event arrives: it ends this UI's scan
 * when it carries its id, or, for a scan another admin started (no id), the
 * first one to end. Other admins' scans leave it as it is.
 */
export function applyScanDone(state: NetworkScanState, done: NetworkScanDone): NetworkScanState {
  const mine = state.id === undefined ? state.running : done.id === state.id;
  return mine ? { running: false, id: state.id, done } : state;
}

/**
 * The state once POST /api/v1/network/scan answered with the scan's id: it
 * runs, unless its done event came first (a scan that failed at once).
 */
export function scanStarted(state: NetworkScanState, id: string): NetworkScanState {
  return state.done?.id === id ? { ...state, id } : { running: true, id };
}

/**
 * The state once the done event may have been missed (the event stream
 * reopened, or it did not come in time): not running any more. A done event
 * with its id that comes later still applies.
 */
export function scanInterrupted(state: NetworkScanState): NetworkScanState {
  return state.running ? { ...state, running: false } : state;
}

/** How asking the hub for a scan went: the start mutation's error and whether it is in flight. */
export interface ScanStart {
  error: Error | null;
  isPending: boolean;
}

/** Whether the scan asked for here could not start (one already running is not a failure), or failed. */
export function scanFailed(state: NetworkScanState, start: ScanStart): boolean {
  const refused = start.error !== null && !(start.error instanceof ApiError && start.error.code === 'scan_running');
  return refused || !!state.done?.error;
}

/**
 * How the scan asked for here is going, in a few words beside a count of hosts: "scanning…",
 * "last scan: 3 new"; undefined before one, or when it failed (a line of its own says why).
 */
export function scanNote(state: NetworkScanState, start: ScanStart): string | undefined {
  if (scanFailed(state, start)) {
    return undefined;
  }
  if (state.running || start.isPending) {
    return 'scanning…';
  }
  return state.done ? scanNews(state.done) : undefined;
}
