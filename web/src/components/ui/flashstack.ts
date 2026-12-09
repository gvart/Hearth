// Which flashbar messages show (Flashbar in feedback.tsx), apart from the component so node --test
// can check it (web/test/flashstack.test.mjs). A message whose one button opens the page already
// open says nothing new there, and three or more stack into one with a count, as Cloudscape's
// Flashbar does.

import type { FlashItem } from './flashes.ts';

/** From this many messages on, they stack: the most pressing shows, the rest behind "Show all". */
export const stackFrom = 3;

/** The route a location hash names: without its query, "#/" for none. */
function routeOf(hash: string): string {
  const path = hash.split('?')[0] ?? '';
  return path === '' || path === '#' ? '#/' : path;
}

/** Where a message's button goes, when it is a link: "#/approvals". */
function actionHref(f: Pick<FlashItem, 'action'>): string | undefined {
  const a = f.action as { props?: { href?: unknown } } | null | undefined;
  return typeof a?.props?.href === 'string' ? a.props.href : undefined;
}

/**
 * Whether a message only points at the page open now (route, a location hash): "Waiting for
 * approval… Review" on Approvals, where the request is listed already. It is hidden there, not
 * dismissed: it shows again on another page while it still applies. A failure or a warning always
 * shows.
 */
export function pointsHere(f: Pick<FlashItem, 'type' | 'action'>, route: string): boolean {
  if (f.type === 'error' || f.type === 'warning') {
    return false;
  }
  const href = actionHref(f);
  return href !== undefined && href.startsWith('#') && routeOf(href) === routeOf(route);
}

const severity: Record<FlashItem['type'], number> = { error: 4, warning: 3, info: 2, 'in-progress': 1, success: 0 };

/**
 * The messages to show and those stacked behind them. Under stackFrom, or expanded, all show.
 * Stacked, the most pressing shows (the newest failure, else the newest message) and the rest wait
 * behind the count.
 */
export function stackFlashes<T extends Pick<FlashItem, 'id' | 'type'>>(items: T[], expanded: boolean): { shown: T[]; stacked: T[] } {
  if (expanded || items.length < stackFrom) {
    return { shown: items, stacked: [] };
  }
  let top: T | undefined;
  for (const f of items) {
    if (top === undefined || severity[f.type] >= severity[top.type]) {
      top = f;
    }
  }
  return { shown: top ? [top] : [], stacked: items.filter((f) => f !== top) };
}

const typeWords: [FlashItem['type'], string, string][] = [
  ['error', 'error', 'errors'],
  ['warning', 'warning', 'warnings'],
  ['info', 'notice', 'notices'],
  ['in-progress', 'in progress', 'in progress'],
  ['success', 'success', 'successes'],
];

/** The stack's count in words: "3 messages: 1 error, 2 notices". */
export function stackSummary(items: Pick<FlashItem, 'type'>[]): string {
  const parts: string[] = [];
  for (const [type, one, many] of typeWords) {
    const n = items.filter((f) => f.type === type).length;
    if (n > 0) {
      parts.push(`${String(n)} ${n === 1 ? one : many}`);
    }
  }
  return `${String(items.length)} messages: ${parts.join(', ')}`;
}
