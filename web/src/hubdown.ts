// What the UI says while the hub does not answer, and how often it tries again. Kept apart from the
// components so node --test can check it (web/test/shell.test.mjs).

import { ApiError } from './api/client.ts';

/** How long to wait before trying the hub again after this many failures: 2 s, doubling, up to 30 s. */
export function retryDelayMs(failures: number): number {
  return Math.min(30_000, 2_000 * 2 ** Math.max(0, failures - 1));
}

/**
 * Whether a broken event stream should have the session read again: not while that read is failing or
 * under way, which the app retries itself, with its own backoff.
 */
export function recheckSession(session: { status: string; fetchStatus: string } | undefined): boolean {
  return session?.status !== 'error' && session?.fetchStatus !== 'fetching';
}

/**
 * Follows the session reads (the cache's action types) to tell when the hub is back: a read that
 * succeeds after one failed. A success with no failure before it is no news, so a stream that breaks
 * for another reason keeps its backoff instead of reconnecting at every recheck.
 */
export function watchSession(down: boolean, action: string): { down: boolean; recovered: boolean } {
  if (action === 'error') {
    return { down: true, recovered: false };
  }
  if (action === 'success') {
    return { down: false, recovered: down };
  }
  return { down, recovered: false };
}

/** What to say while the session cannot be read: a header, and the line under it. */
export interface HubDownText {
  header: string;
  detail: string;
}

/**
 * What to say while the session cannot be read. A request that never reached the hub says so in
 * words, never the browser's own text ("Load failed.", "Failed to fetch"); an answer from the hub (or a
 * proxy in front of it) is named by what it said.
 */
export function hubDownText(err: unknown): HubDownText {
  if (err instanceof ApiError && !(err.code === 'unknown' && err.status >= 502 && err.status <= 504)) {
    return { header: 'The hub answered with an error', detail: `${err.message}. Retrying…` };
  }
  return { header: 'Cannot reach the hub', detail: 'Retrying…' };
}
