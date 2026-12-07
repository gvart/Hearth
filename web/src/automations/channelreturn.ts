// The round trip to the notification wizard: the link out, and the channel it hands back in the
// address. No React here: test/ runs this under Node (web/test/automation-channelreturn.test.mjs).

/**
 * The wizard that sets up notifications (plugin, instance and channel in one flow), told to come
 * back to the page it was opened from; it appends channel=<id> to that address.
 */
export const setUpChannelHref = (here: string): string =>
  `#/integrations/connect?category=notify&return=${encodeURIComponent(here)}`;

/** The channel the wizard handed back in the address, if any. */
export function channelFromHash(hash: string): string {
  const q = hash.split('?')[1];
  return q ? (new URLSearchParams(q).get('channel') ?? '') : '';
}

/** The returned channel, only if the hub has a channel of that name: the address is anyone's to write. */
export function knownChannel(name: string, names: readonly string[]): string {
  return names.includes(name) ? name : '';
}
