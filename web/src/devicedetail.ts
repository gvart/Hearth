// What a device's page and its terminal say about a device that is not online: since when, and
// why a terminal cannot open. Kept apart from the components so node --test can check it
// (web/test/devicedetail.test.mjs).

const timeOnly: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit' };
const dayAndTime: Intl.DateTimeFormatOptions = { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' };

/**
 * A moment in the recent past, as short as it can be read: "16:20" today, "Dec 8, 16:20" on another
 * day. Empty when there is no such moment (never seen, or not a time).
 */
export function shortWhen(iso: string | null | undefined, now: number): string {
  const t = iso ? Date.parse(iso) : NaN;
  if (Number.isNaN(t) || t <= 0) {
    return '';
  }
  const at = new Date(t);
  const today = new Date(now);
  const sameDay =
    at.getFullYear() === today.getFullYear() && at.getMonth() === today.getMonth() && at.getDate() === today.getDate();
  return at.toLocaleString(undefined, sameDay ? timeOnly : dayAndTime);
}

/**
 * Why a terminal cannot open on the device right now, or '' when it may try: only a device the
 * hub hears from can start a shell, so asking for the password first would lead nowhere.
 */
export function terminalBlocked(device: { status: string } | undefined, name: string): string {
  switch (device?.status) {
    case 'offline':
      return `${name} is offline: a terminal opens once its agent reconnects`;
    case 'unknown':
      return `${name} has never connected: a terminal opens once its agent does`;
    case 'revoked':
      return `${name} is revoked: it cannot connect again`;
    default:
      return '';
  }
}
