// The UI theme: light or dark. By default the page follows the system (prefers-color-scheme in
// styles/tokens.css); a theme picked by hand is the data-theme attribute on <html>, remembered in
// this browser.

import { useSyncExternalStore } from 'react';

/** What the viewer chose: follow the system, or one theme. */
export type ThemeChoice = 'system' | 'light' | 'dark';

/** The theme the page is drawn in. */
export type Theme = 'light' | 'dark';

export const themeChoices: { id: ThemeChoice; label: string }[] = [
  { id: 'system', label: 'System' },
  { id: 'light', label: 'Light' },
  { id: 'dark', label: 'Dark' },
];

const storageKey = 'hearth.theme';
const changed = 'hearth-theme';
const darkQuery = '(prefers-color-scheme: dark)';

/** The choice this browser remembers. Anything else, the old Blueprint and Paper included, follows the system. */
export function storedChoice(): ThemeChoice {
  try {
    const v = localStorage.getItem(storageKey);
    return v === 'light' || v === 'dark' ? v : 'system';
  } catch {
    return 'system';
  }
}

/** A design token's value under the current theme, such as token('accent'). */
export function token(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(`--${name}`).trim();
}

function systemTheme(): Theme {
  return window.matchMedia(darkQuery).matches ? 'dark' : 'light';
}

/** The theme in use. */
export function currentTheme(): Theme {
  const set = document.documentElement.dataset.theme;
  return set === 'light' || set === 'dark' ? set : systemTheme();
}

function syncChrome(): void {
  const bg = token('bg');
  if (bg) {
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content', bg);
  }
  window.dispatchEvent(new Event(changed));
}

/** Draws the page in a choice: a theme by hand, or the system's. */
export function applyTheme(choice: ThemeChoice): void {
  if (choice === 'system') {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = choice;
  }
  syncChrome();
}

/** Starts the theme: the remembered choice, and the browser chrome following the system's changes. */
export function initTheme(): void {
  applyTheme(storedChoice());
  window.matchMedia(darkQuery).addEventListener('change', syncChrome);
}

function subscribe(onChange: () => void): () => void {
  window.addEventListener(changed, onChange);
  return () => {
    window.removeEventListener(changed, onChange);
  };
}

/** The theme the page is drawn in, re-read whenever it changes. */
export function useTheme(): Theme {
  return useSyncExternalStore(subscribe, currentTheme);
}

/** The viewer's choice, re-read whenever it changes. */
export function useThemeChoice(): ThemeChoice {
  return useSyncExternalStore(subscribe, storedChoice);
}

/** Applies a choice and remembers it. */
export function chooseTheme(choice: ThemeChoice): void {
  try {
    if (choice === 'system') {
      localStorage.removeItem(storageKey);
    } else {
      localStorage.setItem(storageKey, choice);
    }
  } catch {
    // Private mode: the choice lasts for this page only.
  }
  applyTheme(choice);
}
