// Whether the Add device dialog's install command can work on another device. The hub writes the
// command for the address the browser used, unless that address works on the hub machine only
// (loopback) and its certificate names a better one (lan_origin). Kept apart from the components
// so node --test can check it (web/test/installhost.test.mjs).

/** Whether host (a URL's hostname) names this machine only: localhost, *.localhost or a loopback IP. */
export function isLoopbackHost(host: string): boolean {
  const h = host.toLowerCase().replace(/\.$/, '').replace(/^\[(.*)\]$/, '$1');
  return (
    h === 'localhost' ||
    h.endsWith('.localhost') ||
    /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h) ||
    h === '::1' ||
    h === '0:0:0:0:0:0:0:1'
  );
}

/**
 * ok: the command names the address this page is open at, which other devices can use.
 * rewritten: this page is open at a loopback address, and the command names the hub's address on
 * the network instead (origin). local: the command names a loopback address, as the hub knows no
 * other: it works on the hub machine only.
 */
export type InstallReach = { kind: 'ok' } | { kind: 'rewritten'; host: string } | { kind: 'local' };

/** How far the install command reaches, from this page's hostname and GET /tls's lan_origin. */
export function installReach(pageHost: string, lanOrigin: string | undefined): InstallReach {
  if (!isLoopbackHost(pageHost)) {
    return { kind: 'ok' };
  }
  if (lanOrigin) {
    try {
      return { kind: 'rewritten', host: new URL(lanOrigin).hostname.replace(/^\[(.*)\]$/, '$1') };
    } catch {
      return { kind: 'local' };
    }
  }
  return { kind: 'local' };
}

/** This page's origin with its host replaced by address, bracketed when IPv6. */
export function originAt(location: { protocol: string; port: string }, address: string): string {
  const host = address.includes(':') ? `[${address}]` : address;
  return `${location.protocol}//${host}${location.port ? `:${location.port}` : ''}`;
}
