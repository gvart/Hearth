// The one way the UI writes a moment in full: "Dec 9, 2026, 8:21 PM" in the browser's locale.
// Lists say how long ago ("5 min ago", format.ts relativeTime) and give this on hover.

const full: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'short' };

/** A moment in full, "Dec 9, 2026, 8:21 PM", or "—" when iso is not a time. */
export function fullDate(iso: string | number | null | undefined): string {
  const t = typeof iso === 'number' ? iso : iso ? Date.parse(iso) : NaN;
  return Number.isNaN(t) || t <= 0 ? '—' : new Date(t).toLocaleString(undefined, full);
}
