// What a page that failed to draw says, and how its code is loaded again. Kept apart from the
// component (components/ui/ErrorBoundary.tsx) so node --test can check it (web/test/shell.test.mjs).

import { createElement, lazy, type ComponentType } from 'react';
import { ApiError, NetworkError } from './api/client.ts';

/** What the browsers say when a page's code (a chunk) did not arrive. */
const chunkMessages = [
  'failed to fetch dynamically imported module', // Chromium
  'error loading dynamically imported module', // Firefox
  'importing a module script failed', // Safari
  'unable to preload css', // Vite, for a chunk's stylesheet
];

/** Whether a page failed because its code did not arrive, not because it broke while drawing. */
export function isChunkError(err: unknown): boolean {
  if (!(err instanceof Error)) {
    return false;
  }
  const msg = err.message.toLowerCase();
  return chunkMessages.some((m) => msg.includes(m));
}

/** What to say in place of a page that could not be drawn: a header, and the line under it. */
export interface PageErrorText {
  header: string;
  detail: string;
}

export function pageErrorText(err: unknown, hubDown: boolean): PageErrorText {
  if (isChunkError(err)) {
    return {
      header: 'This page could not load',
      detail: hubDown
        ? 'The hub did not answer when the page was opened. It loads by itself once the hub is back.'
        : 'Its code did not arrive from the hub. Retry, or reload Hearth if the hub was just upgraded.',
    };
  }
  const why = err instanceof Error && err.message ? ` It said: ${err.message}` : '';
  return {
    header: 'This page stopped working',
    detail: `Something went wrong while drawing it.${why} Retry, or reload Hearth.`,
  };
}

/**
 * What a read that failed says on its page, in place of the browser's own text ("Failed to fetch",
 * "Load failed"): a request that never got an answer (NetworkError), or met only a proxy in front of
 * a hub that is down (a 502-504 without the hub's error body), says so in words. Reads that failed are
 * made again by themselves once the hub answers (App.tsx), so the sentence says that too. Anything
 * else (the hub's own error, a page that is not the hub's) is named by what it said.
 */
export function loadErrorText(err: unknown): string {
  if (err instanceof NetworkError || (err instanceof ApiError && err.code === 'unknown' && err.status >= 502 && err.status <= 504)) {
    return 'The hub did not answer. This loads again by itself once the hub is back.';
  }
  if (isClusterUnavailable(err)) {
    return `${clusterUnreachable}, so this can't be read right now. See Cluster.`;
  }
  return err instanceof Error && err.message ? err.message : 'Something went wrong.';
}

/** The start of every sentence about a cluster that cannot take a read or a write now. */
export const clusterUnreachable = "Another hub of the cluster can't be reached";

/**
 * Whether the hub answered that the cluster cannot serve this now (503 cluster_unavailable): a hub
 * it needs is down. Retrying later works; nothing about the request itself was wrong.
 */
export function isClusterUnavailable(err: unknown): err is ApiError {
  return err instanceof ApiError && err.code === 'cluster_unavailable';
}

/**
 * What the password prompt says when checking the password failed: a wrong password only when the
 * hub said so (reauth_failed). A cluster that cannot check it now never reads as a wrong password;
 * its raw text is kept for Show details.
 */
export function reauthErrorText(err: unknown): { text: string; wrong: boolean; raw?: string } {
  if (err instanceof ApiError && err.code === 'reauth_failed') {
    return { text: 'Wrong password.', wrong: true };
  }
  if (isClusterUnavailable(err)) {
    return {
      text: `${clusterUnreachable}, so your password can't be checked right now. Try again once it is back.`,
      wrong: false,
      raw: err.message,
    };
  }
  return { text: loadErrorText(err), wrong: false };
}

/** The pages of lazyRetry whose last load failed, each with the way to try it again. */
const failed = new Set<() => void>();

/**
 * Lets every page whose load failed load again on its next draw. The error boundary calls it when it
 * draws its page again (Retry, another page, the hub back): only then, never while a draw still waits
 * on the failed load, which would load again at once, in a loop, instead of reaching the boundary.
 */
export function retryFailedLoads() {
  for (const again of failed) {
    again();
  }
  failed.clear();
}

/**
 * Like React's lazy, but a load that failed can be tried again (retryFailedLoads): React keeps a
 * failed lazy failed for good, so a fresh one takes its place.
 */
export function lazyRetry<P extends object>(load: () => Promise<{ default: ComponentType<P> }>): ComponentType<P> {
  const make = (): ComponentType<P> =>
    lazy(() =>
      load().catch((err: unknown) => {
        failed.add(() => {
          current = make();
        });
        throw err;
      }),
    );
  let current = make();
  return function Retrying(props: P) {
    return createElement(current, props);
  };
}
