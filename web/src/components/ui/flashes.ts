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

/** Shows a message that stays until dismissed. An item with an id already shown replaces it. Returns its id. */
export function flash(item: Omit<FlashItem, 'id'> & { id?: string }): string {
  const id = item.id ?? `flash-${String(next++)}`;
  list = [...list.filter((f) => f.id !== id), { ...item, id }].slice(-3);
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
