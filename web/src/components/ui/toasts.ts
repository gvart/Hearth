// A short confirmation that something went well ("Saved"): a success message in the flashbar
// (flashes.ts, shown by Flashbar in feedback.tsx) at the top of the page. It goes by itself after a
// few seconds (never while hovered or focused) or with its ×, and outlives the page that raised it
// (an editor that moves to its saved file's address); the next one replaces it. What must stay readable, such as a warning, belongs on the
// page or in a flash() of its own, not in a toast.

import { dismissFlash, flash } from './flashes.ts';

let shown: string | undefined;

/** Shows a success message in the flashbar, in place of the last one. */
export function toast(text: string) {
  if (shown !== undefined) {
    dismissFlash(shown);
  }
  shown = flash({ type: 'success', content: text, autoDismiss: true });
}
