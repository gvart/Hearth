// Which flashbar messages show (Flashbar in feedback.tsx), apart from the component so node --test
// can check it (web/test/flashstack.test.mjs). A notice whose one button opens the page already
// open says nothing new there, and notices that pile up stack into one with a count, as
// Cloudscape's Flashbar does. Failures, warnings and successes always show: they are the outcome
// of what someone just did.

import type { FlashItem } from './flashes.ts';

/** From this many messages on, notices stack: the newest shows, the rest behind "Show all". */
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
 * A notice that waits on something (info or in-progress, staying until it is over): the kind that
 * piles up, such as "Waiting for approval". A failure, a warning or a success (a toast, which goes
 * by itself) is the outcome of an action and is never stacked or hidden.
 */
function notice(f: Pick<FlashItem, 'type' | 'autoDismiss'>): boolean {
  return (f.type === 'info' || f.type === 'in-progress') && !f.autoDismiss;
}

/**
 * Whether a notice only points at the page open now (route, a location hash): "Waiting for
 * approval… Review" on Approvals, where the request is listed already. It is hidden there, not
 * dismissed: it shows again on another page while it still applies.
 */
export function pointsHere(f: Pick<FlashItem, 'type' | 'autoDismiss' | 'action'>, route: string): boolean {
  if (!notice(f)) {
    return false;
  }
  const href = actionHref(f);
  return href !== undefined && href.startsWith('#') && routeOf(href) === routeOf(route);
}

/**
 * The messages to show and the notices stacked behind them. With stackFrom messages or more and two
 * notices or more, only the newest notice (top) shows and the other notices wait behind the count;
 * every other message shows. Expanded, all show.
 */
export function stackFlashes<T extends Pick<FlashItem, 'id' | 'type' | 'autoDismiss'>>(items: T[], expanded: boolean): { shown: T[]; stacked: T[]; top?: T } {
  const notices = items.filter(notice);
  if (expanded || items.length < stackFrom || notices.length < 2) {
    return { shown: items, stacked: [] };
  }
  const stacked = notices.slice(0, -1);
  return { shown: items.filter((f) => !stacked.includes(f)), stacked, top: notices[notices.length - 1] };
}

/** The notices of a stack in words: "3 notices", "2 notices, 1 in progress". */
export function stackSummary(items: Pick<FlashItem, 'type' | 'autoDismiss'>[]): string {
  const waiting = items.filter(notice);
  const info = waiting.filter((f) => f.type === 'info').length;
  const going = waiting.length - info;
  const parts = [info > 0 ? `${String(info)} ${info === 1 ? 'notice' : 'notices'}` : '', going > 0 ? `${String(going)} in progress` : ''];
  return parts.filter((p) => p !== '').join(', ');
}
