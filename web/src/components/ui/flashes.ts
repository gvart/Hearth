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
   * The page it is about (a route such as #/automations/edit/x): it goes once another page opens.
   * Unset, it stays across pages.
   */
  scope?: string;
}

let list: FlashItem[] = [];
let next = 1;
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
export function flash(item: Omit<FlashItem, 'id'> & { id?: string }): string {
  const id = item.id ?? `flash-${String(next++)}`;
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
  emit();
  return id;
}

export function dismissFlash(id: string) {
  list = list.filter((f) => f.id !== id);
  emit();
}

/** The route a scope or a location hash names: without its query, "#/" for none. */
function routeOf(hash: string): string {
  const path = hash.split('?')[0] ?? '';
  return path === '' || path === '#' ? '#/' : path;
}

/** Drops the messages scoped to a page other than route (a location hash): they are about another resource. */
export function dropScopedFlashes(route: string) {
  const here = routeOf(route);
  const kept = list.filter((f) => f.scope === undefined || routeOf(f.scope) === here);
  if (kept.length !== list.length) {
    list = kept;
    emit();
  }
}
