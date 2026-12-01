// What the plugin command dialogs share: the arguments a person types, and how a class shows.
// Kept apart from the components so fast refresh keeps working.

import type { PolicyClass } from './api/plugins.ts';

/** The pill of a command's policy class. */
export const classPill: Record<PolicyClass, string> = { read: 'pill-ok', safe: 'pill-ok', dangerous: 'pill-bad' };

/**
 * Whether running a command of this class from the web asks for the admin password again first:
 * the hub refuses a risky one (reauth_required) unless the session entered it in the last 5 minutes.
 */
export const needsPassword = (cls: PolicyClass | undefined): boolean => cls === 'dangerous';

/** What a command's dialog says about the password before it runs; none when it does not ask. */
export function passwordNote(cls: PolicyClass | undefined): string | undefined {
  return needsPassword(cls)
    ? 'It asks for your admin password again before it runs, unless you entered it in the last 5 minutes.'
    : undefined;
}

/** The parsed arguments, or an error: they must be a JSON object, or nothing. */
export function parseArgs(text: string): { args?: Record<string, unknown>; error?: string } {
  if (text.trim() === '') {
    return {};
  }
  try {
    const v: unknown = JSON.parse(text);
    if (v === null || typeof v !== 'object' || Array.isArray(v)) {
      return { error: 'Arguments must be a JSON object, such as {"level": 3}.' };
    }
    return { args: v as Record<string, unknown> };
  } catch {
    return { error: 'Arguments are not valid JSON.' };
  }
}
