// What a page that failed to draw says, and how its code is loaded again. Kept apart from the
// component (components/ui/ErrorBoundary.tsx) so node --test can check it (web/test/shell.test.mjs).

import { createElement, lazy, type ComponentType } from 'react';
import { ApiError } from './api/client.ts';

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
 * "Load failed"): a request that never reached the hub, or met only a proxy in front of a hub that is
 * down, says so in words; an answer from the hub is named by what it said. Pages that failed to read
 * are read again by themselves once the hub answers (App.tsx), so the sentence says that too.
 */
export function loadErrorText(err: unknown): string {
  if (err instanceof ApiError && !(err.code === 'unknown' && err.status >= 502 && err.status <= 504)) {
    return err.message;
  }
  return 'The hub did not answer. This loads by itself once the hub is back, or press Retry.';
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
