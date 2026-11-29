// A short confirmation that something went well ("Saved"), at the bottom of the screen for a few
// seconds. One host, mounted above the routes, so a toast outlives the page that raised it (an
// editor that moves to its saved file's address). What must stay readable, such as a warning,
// belongs on the page, not in a toast.

import { useEffect, useSyncExternalStore } from 'react';
import './toast.css';

interface ToastItem {
  id: number;
  text: string;
}

let items: ToastItem[] = [];
let next = 1;
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) {
    l();
  }
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

/** Shows a toast for a few seconds. */
export function toast(text: string) {
  items = [...items.slice(-2), { id: next++, text }];
  emit();
}

function dismiss(id: number) {
  items = items.filter((t) => t.id !== id);
  emit();
}

const shownFor = 4000;

function ToastLine({ item }: { item: ToastItem }) {
  useEffect(() => {
    const t = setTimeout(() => {
      dismiss(item.id);
    }, shownFor);
    return () => {
      clearTimeout(t);
    };
  }, [item.id]);
  return (
    <div className="toast">
      <span className="toast-mark" aria-hidden="true">
        ✓
      </span>
      <span>{item.text}</span>
      <button
        type="button"
        className="toast-close"
        aria-label="Dismiss"
        onClick={() => {
          dismiss(item.id);
        }}
      >
        ✕
      </button>
    </div>
  );
}

/** Where toasts appear: mount once, above the routes. */
export function ToastHost() {
  const shown = useSyncExternalStore(subscribe, () => items);
  return (
    <div className="toasts" role="status" aria-live="polite">
      {shown.map((t) => (
        <ToastLine key={t.id} item={t} />
      ))}
    </div>
  );
}
