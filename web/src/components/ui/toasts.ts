// The toasts on screen, apart from the component that shows them (Toast.tsx).

export interface ToastItem {
  id: number;
  text: string;
}

let list: ToastItem[] = [];
let next = 1;
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) {
    l();
  }
}

export function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

/** Shows a toast for a few seconds. */
export function toast(text: string) {
  list = [...list.slice(-2), { id: next++, text }];
  emit();
}

export function dismiss(id: number) {
  list = list.filter((t) => t.id !== id);
  emit();
}

/** The toasts on screen now. */
export function items(): ToastItem[] {
  return list;
}
