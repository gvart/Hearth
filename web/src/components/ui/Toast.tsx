// Toasts now show in the flashbar (toasts.ts, feedback.tsx), which the shell mounts above the page.
// ToastHost is kept, rendering nothing, until App.tsx stops mounting it.

/** Renders nothing: toast() messages show in the shell's Flashbar. */
export function ToastHost() {
  return null;
}
