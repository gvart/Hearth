// The flashbar's messages, apart from the component that shows them (feedback.tsx), like toasts.ts.

import type { ReactNode } from 'react';

export interface FlashItem {
  id: string;
  /** in-progress: something under way, such as a run starting (an info message with a spinning icon). */
  type: 'info' | 'success' | 'warning' | 'error' | 'in-progress';
  header?: ReactNode;
  content?: ReactNode;
  /** One button at the end of the message. */
  action?: ReactNode;
  /** Default true; false for a message only the app may remove. */
  dismissible?: boolean;
  /** A success that goes by itself after a few seconds, not while hovered or focused (toast()). */
  autoDismiss?: boolean;
  /**
   * The pages it is about (routes such as #/automations/edit/x; a query is ignored; one ending in
   * "/*" names that page and the pages under it, such as a plugin's tabs). Elsewhere a
   * success or a toast goes once another page opens; a failure, a warning or a notice is only hidden
   * there, and shows again on its pages until dismissed. Unset, it shows on every page.
   */
  scope?: string | string[];
}

let list: FlashItem[] = [];
let next = 1;
/** When each message was raised (ms), by id: a toast raised just before a page opens goes along. */
const raised = new Map<string, number>();
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) {
    l();
  }
}

export function subscribeFlashes(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

/** The messages on screen now. */
export function flashes(): FlashItem[] {
  return list;
}

/** Past this many messages, the oldest passing ones (successes, toasts) go first. */
const keep = 3;

/** Two messages of one kind whose header and content are the same text. */
const sameWords = (a: Omit<FlashItem, 'id'>, b: Omit<FlashItem, 'id'>) =>
  a.type === b.type &&
  (typeof a.header === 'string' || a.header === undefined) &&
  (typeof a.content === 'string' || a.content === undefined) &&
  a.header === b.header &&
  a.content === b.content;

/** A message that only says something went by: a success, or a toast that goes by itself. */
const passing = (f: FlashItem) => f.type === 'success' || f.autoDismiss === true;

/**
 * Shows a message that stays until dismissed. An item with an id already shown replaces it. Returns
 * its id. Past three messages the oldest successes and toasts make room; a failure, a warning or a
 * notice that waits on something (a held run) is never dropped: its owner or the viewer removes it,
 * and the flashbar stacks the notices (flashstack.ts).
 */
export function flash(item: Omit<FlashItem, 'id'> & { id?: string }, now: number = Date.now()): string {
  const id = item.id ?? `flash-${String(next++)}`;
  raised.set(id, now);
  const added = { ...item, id };
  // The same id replaces the message shown; so does the same words of the same kind raised without
  // one, so a failure raised again and again stays one message, not a growing list.
  let shown = [...list.filter((f) => f.id !== id && !(item.id === undefined && sameWords(f, item))), added];
  for (let i = 0; shown.length > keep && i < shown.length; ) {
    const f = shown[i];
    if (f !== undefined && f !== added && passing(f)) {
      shown = shown.filter((x) => x !== f);
    } else {
      i++;
    }
  }
  list = shown;
  forgetGone();
  emit();
  return id;
}

export function dismissFlash(id: string) {
  list = list.filter((f) => f.id !== id);
  forgetGone();
  emit();
}

/** Forgets when the messages no longer shown were raised. */
function forgetGone() {
  const ids = new Set(list.map((f) => f.id));
  for (const id of raised.keys()) {
    if (!ids.has(id)) {
      raised.delete(id);
    }
  }
}

/** The route a scope or a location hash names: without its query, "#/" for none. */
function routeOf(hash: string): string {
  const path = hash.split('?')[0] ?? '';
  return path === '' || path === '#' ? '#/' : path;
}

/** Whether a message is about the page of route (a location hash): its scope names it, or it has none. */
export function inScope(f: Pick<FlashItem, 'scope'>, route: string): boolean {
  if (f.scope === undefined) {
    return true;
  }
  const here = routeOf(route);
  return (typeof f.scope === 'string' ? [f.scope] : f.scope).some((s) => {
    const under = s.endsWith('/*') ? s.slice(0, -2) : undefined;
    return under !== undefined ? here === under || here.startsWith(`${under}/`) : routeOf(s) === here;
  });
}

/** Whether two location hashes are the same page: a query alone changes no page. */
export function samePage(a: string, b: string): boolean {
  return routeOf(a) === routeOf(b);
}

/**
 * A toast raised this shortly before a page opens goes along to it: a save that moves to the saved
 * file's address, a revoke that goes back to the list.
 */
export const redirectGrace = 1_500;

/**
 * What changes once the page of route (a location hash) opens: the successes and toasts of the page
 * left go ("Saved" is about that page), apart from those scoped to this page too and a toast raised
 * just before (redirectGrace). A failure, a warning or a notice stays: one scoped elsewhere is only
 * hidden here (inScope), never dropped, and shows again on its pages until dismissed.
 */
export function pageOpened(route: string, now: number = Date.now()) {
  const kept = list.filter((f) => {
    if (!passing(f)) {
      return true;
    }
    if (f.scope !== undefined) {
      return inScope(f, route);
    }
    return now - (raised.get(f.id) ?? 0) < redirectGrace;
  });
  if (kept.length !== list.length) {
    list = kept;
    forgetGone();
    emit();
  }
}
