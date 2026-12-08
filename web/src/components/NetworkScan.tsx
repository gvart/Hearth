import { ApiError } from '../api/client.ts';
import { useNetworkHosts, type useNetworkScan } from '../api/hooks.ts';
import { scanSummary } from '../networkscan.ts';

type Scan = ReturnType<typeof useNetworkScan>;

/**
 * What a scan does, said before the first one: where it looks and how. The web does not know the
 * subnets themselves (no API says them), so they are named by where they come from.
 */
const scanMethod =
  "Scans the hub's own subnet, or the ones set with --discover-subnet: an ARP sweep, then mDNS and reverse DNS for names. It only looks; nothing is installed.";

/** Starts a scan of the hub's network; disabled while one runs. */
export function NetworkScanButton({ scan, primary = false }: { scan: Scan; primary?: boolean }) {
  const running = scan.state.running || scan.start.isPending;
  return (
    <button
      className={primary ? 'btn btn-primary' : 'btn'}
      type="button"
      title={running ? undefined : scanMethod}
      disabled={running}
      onClick={() => {
        scan.start.mutate();
      }}
    >
      {running ? 'Scanning…' : 'Scan my network'}
    </button>
  );
}

/**
 * How the last scan asked for from this UI went, or why it could not start; before any scan found a
 * host, what a scan does, unless the page says it already (explain false).
 */
export function NetworkScanResult({ scan, explain = true }: { scan: Scan; explain?: boolean }) {
  const { state, start } = scan;
  const neverFound = useNetworkHosts().data?.length === 0;
  let text: string | undefined;
  if (start.error && !(start.error instanceof ApiError && start.error.code === 'scan_running')) {
    text = `Could not scan: ${start.error.message}`;
  } else if (state.running) {
    text = 'Scanning your network…';
  } else if (state.done) {
    text = scanSummary(state.done);
  } else if (neverFound && explain) {
    return (
      <p className="muted" role="status">
        Scans the hub&apos;s own subnet, or the ones set with <code>--discover-subnet</code>: an ARP sweep, then mDNS and
        reverse DNS for names. It only looks; nothing is installed.
      </p>
    );
  }
  return (
    <p className="muted" role="status">
      {text}
    </p>
  );
}
