// The flashbar's messages, apart from the component that shows them (feedback.tsx), like toasts.ts.

import type { ReactNode } from 'react';

export interface FlashItem {
  id: string;
  type: 'info' | 'success' | 'warning' | 'error';
  header?: ReactNode;
  content?: ReactNode;
  /** One button at the end of the message. */
  action?: ReactNode;
  /** Default true; false for a message only the app may remove. */
  dismissible?: boolean;
  /** A success that goes by itself after a few seconds, not while hovered or focused (toast()). */
  autoDismiss?: boolean;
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
