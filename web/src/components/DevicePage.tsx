import { useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { diskUse, latest, notAllowed } from '../devices.ts';
import { mainDisks, mainInterfaces } from '../devicepage.ts';
import { Meter } from './Meter.tsx';
import './DevicesPage.css';
import './PanelsPage.css';
import './DevicePage.css';
import { useRevokeDevice } from '../api/admin.ts';
import type { Device, Disk, NetInterface } from '../api/client.ts';
import { useAIConfig } from '../api/ai.ts';
import { useDevicePlugins } from '../api/deviceplugins.ts';
import { useDevices, useMetricsSparklines } from '../api/hooks.ts';
import { markTerminalLaunch, terminalHttpsDocs, terminalTransportAllowed } from '../api/terminal.ts';
import {
  displayName,
  formatBytes,
  formatDateTime,
  formatUptime,
  osArch,
  primaryIP,
  relativeTime,
  statusLabel,
} from '../format.ts';
import { DeviceCapabilities } from './DeviceCapabilities.tsx';
import { DeviceCharts } from './DeviceCharts.tsx';
import { DeviceContainers } from './DeviceContainers.tsx';
import { DevicePlugins } from './DevicePlugins.tsx';
import { DeviceHubSection } from './DeviceHub.tsx';
import { DeviceLogSources } from './DeviceLogSources.tsx';
import { DeviceNetEdges } from './DeviceNetEdges.tsx';
import { DeviceUpgrade } from './DeviceUpgrade.tsx';
import { DeviceExplain } from './DeviceExplain.tsx';
import { DeviceRecordings, RecordTerminalButton } from './RecordingRunbook.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Banner, Button, DangerRow, DangerZone, PageHeader, Tabs } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import { deviceFocusOfHash, deviceHash, devicesHash, type DeviceTab } from '../nav.ts';
import { StatusDot } from './StatusDot.tsx';
import { protocolFacts } from '../deviceprotocol.ts';
import { ProtocolDevicePage } from './ProtocolDevicePage.tsx';

/** The current time, re-read every interval so the uptime ticks. */
function useNow(intervalMs: number) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, intervalMs);
    return () => {
      clearInterval(t);
    };
  }, [intervalMs]);
  return now;
}

const tabLabels: Record<DeviceTab, string> = {
  overview: 'Overview',
  metrics: 'Metrics',
  containers: 'Containers',
  logs: 'Logs',
  plugins: 'Plugins',
  settings: 'Settings',
};

/**
 * One device on a page of its own (#/devices/<id>[/<tab>]): a header with what matters at a
 * glance and the terminal, then tabs. Overview is what it is doing now and what it is; the long
 * lists stay behind Show all. What the hub may do there, and the actions that cannot be undone,
 * are under Settings. Only the open tab is drawn, so only its data is fetched.
 */
export function DevicePage({ id, tab = 'overview' }: { id: string; tab?: DeviceTab }) {
  const devices = useDevices();
  const now = useNow(1_000);
  const device = devices.data?.find((d) => d.id === id);

  if (!device) {
    return (
      <main className="content">
        <PageHeader title="Device" back={{ href: devicesHash, label: 'Devices' }} />
        {devices.isError ? (
          <div className="error-box" role="alert">
            Could not load devices: {devices.error.message}
          </div>
        ) : devices.isPending ? (
          <p className="muted">Loading the device…</p>
        ) : (
          <div className="empty">
            <h2>No such device</h2>
            <p className="muted">
              No device has the ID <span className="mono">{id}</span>. It may have been removed.
            </p>
          </div>
        )}
      </main>
    );
  }

  // A Device Protocol device has no agent, so none of an agent's panels.
  const protocol = protocolFacts(device);
  if (protocol) {
    return <ProtocolDevicePage device={device} facts={protocol} now={now} />;
  }
  return <AgentDevicePage device={device} tab={tab} now={now} />;
}

function AgentDevicePage({ device, tab, now }: { device: Device; tab: DeviceTab; now: number }) {
  const plugins = useDevicePlugins(device.id);
  const hasPlugins = (plugins.data?.plugins.length ?? 0) > 0 || plugins.data?.supported === false;
  const shown: DeviceTab[] = ['overview', 'metrics', 'containers', 'logs', ...(hasPlugins ? (['plugins'] as const) : []), 'settings'];
  // A link to a tab this device does not have opens Overview.
  const open: DeviceTab = shown.includes(tab) || (tab === 'plugins' && plugins.isPending) ? tab : 'overview';
  const on = device.status === 'online';
  const ip = primaryIP(device);

  return (
    <main className="content device-page">
      <PageHeader
        back={{ href: devicesHash, label: 'Devices' }}
        title={displayName(device)}
        description={
          <span className="device-facts">
            <span className="device-fact">
              <StatusDot status={device.status} /> {statusLabel(device.status)}
            </span>
            {ip ? <span className="device-fact mono">{ip}</span> : null}
            {osArch(device) ? <span className="device-fact">{osArch(device)}</span> : null}
            {on && device.boot_time ? <span className="device-fact">Up {formatUptime(device, now)}</span> : null}
            {!on && device.status !== 'unknown' ? (
              <span className="device-fact">Last seen {relativeTime(device.last_seen, now)}</span>
            ) : null}
          </span>
        }
        actions={
          <>
            <RecordTerminalButton device={device} />
            <TerminalButton device={device} />
          </>
        }
      />
      <Tabs
        label="Device"
        items={shown.map((t) => ({ href: deviceHash(device.id, t), label: tabLabels[t], current: t === open }))}
      />
      {open === 'overview' ? (
        <Overview device={device} now={now} />
      ) : open === 'metrics' ? (
        <div className="panel-card">
          <DeviceCharts deviceId={device.id} />
        </div>
      ) : open === 'containers' ? (
        <div className="panel-card">
          <DeviceContainers device={device} />
        </div>
      ) : open === 'logs' ? (
        <div className="panel-card">
          <DeviceLogSources device={device} />
        </div>
      ) : open === 'plugins' ? (
        <DevicePlugins device={device} />
      ) : (
        <DeviceSettings device={device} />
      )}
    </main>
  );
}

/** What the device is doing now and what it is: the first thing anyone looks for. */
function Overview({ device, now }: { device: Device; now: number }) {
  const sparklines = useMetricsSparklines();
  const ai = useAIConfig();
  const f = device.facts;
  const charts = sparklines.data?.devices[device.id];
  const on = device.status === 'online';
  const v = device.agent_version;
  return (
    <>
      {v?.upgrade_available || v?.rolled_back_from ? (
        <div className="device-banner">
          <Banner
            label="Agent version"
            tone="warn"
            actions={
              <a className={buttonClass('secondary', true)} href={deviceHash(device.id, 'settings')}>
                {v.rolled_back_from ? 'See why' : 'Upgrade'}
              </a>
            }
          >
            {v.rolled_back_from
              ? `The upgrade to ${v.rolled_back_from} was rolled back.`
              : `A newer agent is available (${v.hub}).`}
          </Banner>
        </div>
      ) : null}
      {device.facts.ceiling?.shell && !terminalTransportAllowed() ? (
        <p className="small muted device-note">
          The terminal needs HTTPS, or a browser on the hub itself.{' '}
          <a href={terminalHttpsDocs} target="_blank" rel="noreferrer">
            Set up HTTPS
          </a>
        </p>
      ) : null}
      <div className="device-grid">
        <Section title="Right now">
          <Meter label="CPU" percent={on ? latest(charts, 'cpu') : undefined} plain />
          <Meter label="Memory" percent={on ? latest(charts, 'memory') : undefined} />
          <Meter label="Disk" percent={on ? latest(charts, 'disk') : undefined} />
          <Row k="Uptime" v={on ? formatUptime(device, now) : undefined} />
          <Row k="Last seen" v={on ? 'Now' : device.status === 'unknown' ? undefined : relativeTime(device.last_seen, now)} />
        </Section>

        <Section title="About">
          <Row k="Address" v={primaryIP(device) ? <span className="mono">{primaryIP(device)}</span> : undefined} />
          <Row k="Hostname" v={f.hostname || device.hostname} />
          <Row k="System" v={osArch(device)} />
          <Row
            k="Hardware"
            v={[f.cpu_model, f.cpu_cores ? `${String(f.cpu_cores)} cores` : '', f.mem_total_bytes ? `${formatBytes(f.mem_total_bytes)} memory` : '']
              .filter(Boolean)
              .join(' · ') || undefined}
          />
          <Row k="Agent" v={f.agent_version} />
        </Section>

        <Disks disks={f.disks ?? []} />
        <Interfaces ifaces={f.interfaces ?? []} />

        {notAllowed(device).netEdges ? null : (
          <Section title="Neighbors and connections" wide>
            <DeviceNetEdges device={device} />
          </Section>
        )}
        {ai.data?.enabled ? <DeviceExplain device={device} /> : null}
        <DeviceRecordings device={device.id} />
      </div>
    </>
  );
}

/** The disks that matter, the system's own volumes behind Show all. */
function Disks({ disks }: { disks: Disk[] }) {
  const [all, setAll] = useState(false);
  const { shown, hidden } = mainDisks(disks);
  const list = all ? disks : shown;
  return (
    <Section title="Storage">
      {disks.length ? (
        <>
          <table className="mini">
            <thead>
              <tr>
                <th>Mount</th>
                <th className="num">Size</th>
                <th className="disk-use">Used</th>
              </tr>
            </thead>
            <tbody>
              {list.map((d) => (
                <tr key={d.mountpoint + d.device}>
                  <td className="mono">
                    {d.mountpoint}
                    {all ? (
                      <span className="disk-sub">
                        {d.device} · {d.fstype}
                      </span>
                    ) : null}
                  </td>
                  <td className="num">{formatBytes(d.total_bytes)}</td>
                  <td className="disk-use">
                    <Meter label={`${d.mountpoint} used`} percent={diskUse(d)} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <ShowAll all={all} hidden={hidden} total={disks.length} what="volumes" onToggle={setAll} />
        </>
      ) : (
        <p className="muted small">Not reported yet.</p>
      )}
    </Section>
  );
}

/** The interfaces with a reachable address, the rest behind Show all. */
function Interfaces({ ifaces }: { ifaces: NetInterface[] }) {
  const [all, setAll] = useState(false);
  const { shown, hidden } = mainInterfaces(ifaces);
  const list = all ? ifaces : shown;
  return (
    <Section title="Network">
      {ifaces.length ? (
        <>
          {list.length ? (
            <table className="mini ifaces">
              <thead>
                <tr>
                  <th>Interface</th>
                  <th>Addresses</th>
                </tr>
              </thead>
              <tbody>
                {list.map((i) => (
                  <tr key={i.name}>
                    <td className="mono">
                      {i.name}
                      {all && i.mac ? <span className="disk-sub">{i.mac}</span> : null}
                    </td>
                    <td className="mono">{i.ips.length ? i.ips.map((ip) => <div key={ip}>{ip}</div>) : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="muted small">No interface has an address on the network.</p>
          )}
          <ShowAll all={all} hidden={hidden} total={ifaces.length} what="interfaces" onToggle={setAll} />
        </>
      ) : (
        <p className="muted small">Not reported yet.</p>
      )}
    </Section>
  );
}

function ShowAll({
  all,
  hidden,
  total,
  what,
  onToggle,
}: {
  all: boolean;
  hidden: number;
  total: number;
  what: string;
  onToggle: (all: boolean) => void;
}) {
  if (hidden === 0) {
    return null;
  }
  return (
    <button
      type="button"
      className="link small show-all"
      aria-expanded={all}
      onClick={() => {
        onToggle(!all);
      }}
    >
      {all ? 'Show fewer' : `Show all ${String(total)} ${what}`}
    </button>
  );
}

/** How long a row a link brought into view may take to appear: the capabilities load first. */
const focusWaitMs = 5_000;

/**
 * Brings the capability a link names (#/devices/<id>/settings?focus=shell) into view once its row
 * is drawn: scrolled to the middle, highlighted for a moment, its switch focused. The link is then
 * rewritten without ?focus=, so following it again (Turn on terminal, from Settings) runs again.
 */
function useFocusRow(container: RefObject<HTMLElement | null>) {
  useEffect(() => {
    let stop = () => {};
    const run = () => {
      stop();
      const key = deviceFocusOfHash(window.location.hash);
      const root = container.current;
      if (!key || !root) {
        return;
      }
      // Once handled (shown, or not found in time), the link loses its ?focus=.
      const done = () => {
        const h = window.location.hash;
        if (h.includes('?')) {
          window.history.replaceState(window.history.state, '', h.slice(0, h.indexOf('?')));
        }
      };
      const reveal = (row: HTMLElement) => {
        done();
        const still = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        row.scrollIntoView({ block: 'center', behavior: still ? 'auto' : 'smooth' });
        // Restarts the highlight when the row was highlighted a moment ago.
        row.classList.remove('is-focused');
        requestAnimationFrame(() => {
          row.classList.add('is-focused');
        });
        const control = row.querySelector<HTMLElement>('[role="switch"]:not(:disabled), button:not(:disabled)');
        if (control) {
          control.focus({ preventScroll: true });
        } else {
          row.tabIndex = -1;
          row.focus({ preventScroll: true });
        }
      };
      const find = () => root.querySelector<HTMLElement>(`#cap-${CSS.escape(key)}`);
      const row = find();
      if (row) {
        reveal(row);
        return;
      }
      const seen = new MutationObserver(() => {
        const r = find();
        if (r) {
          stop();
          reveal(r);
        }
      });
      seen.observe(root, { childList: true, subtree: true });
      const timer = setTimeout(() => {
        stop();
        done();
      }, focusWaitMs);
      stop = () => {
        seen.disconnect();
        clearTimeout(timer);
      };
    };
    run();
    window.addEventListener('hashchange', run);
    return () => {
      stop();
      window.removeEventListener('hashchange', run);
    };
  }, [container]);
}

/** What the hub may do on the device, its agent, its hub role and the actions that cannot be undone. */
function DeviceSettings({ device }: { device: Device }) {
  const f = device.facts;
  const labels = Object.entries(device.labels);
  const caps = f.capabilities ?? [];
  const ref = useRef<HTMLDivElement>(null);
  useFocusRow(ref);
  return (
    <div className="device-settings" ref={ref}>
      <DeviceCapabilities device={device} />
      <DeviceUpgrade device={device} />
      <details className="panel-card device-details">
        <summary>Device details</summary>
        <Row k="Device ID" v={<span className="mono">{device.id}</span>} />
        <Row k="Kernel" v={f.kernel} />
        <Row k="Added" v={formatDateTime(device.first_seen)} />
        <Row k="Started" v={formatDateTime(device.boot_time)} />
        <Row
          k="Labels"
          v={
            labels.length ? (
              <span className="chips">
                {labels.map(([k, v]) => (
                  <span className="chip" key={k}>
                    {k}={v}
                  </span>
                ))}
              </span>
            ) : undefined
          }
        />
        <Row
          k="Reports"
          v={
            caps.length ? (
              <span className="chips">
                {caps.map((c) => (
                  <span className="chip" key={c}>
                    {c}
                  </span>
                ))}
              </span>
            ) : undefined
          }
        />
      </details>
      <DeviceHubSection device={device} />
      <DangerZone>
        <RevokeDevice device={device} />
      </DangerZone>
    </div>
  );
}

/** Revokes the device's certificates, as `hearth device revoke` does. */
function RevokeDevice({ device }: { device: Device }) {
  const [open, setOpen] = useState(false);
  const revoke = useRevokeDevice();
  return (
    <>
      <DangerRow
        title="Revoke this device"
        action={
          <Button
            variant="danger"
            small
            onClick={() => {
              revoke.reset();
              setOpen(true);
            }}
          >
            Revoke device
          </Button>
        }
      >
        Cuts the device off within 10 seconds. To bring it back, add it again.
      </DangerRow>
      {open ? (
        <ConfirmDialog
          title={`Revoke ${displayName(device)}`}
          actionClass="dangerous"
          confirmLabel="Revoke"
          pendingLabel="Revoking…"
          pending={revoke.isPending}
          error={revoke.isError ? revoke.error.message : undefined}
          done={
            revoke.isSuccess ? (
              <>
                Revoked {revoke.data.revoked} certificate{revoke.data.revoked === 1 ? '' : 's'}. The agent is cut
                off within 10 seconds; enroll it again with <code>hearth agent join</code> to bring it back.
              </>
            ) : undefined
          }
          asksPassword
          onConfirm={() => {
            revoke.mutate(device.id);
          }}
          onClose={() => {
            setOpen(false);
          }}
        >
          <p>
            Every certificate of <strong>{displayName(device)}</strong> (<span className="mono">{device.id}</span>) is
            revoked. Its agent stops and does not reconnect. This cannot be undone: the device has to be enrolled
            again.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}

/**
 * Opens the device's web terminal in a new tab, if its agent allows shells. While the terminal is
 * off, and the hub may turn it on, the way to turn it on instead: Settings, where the capabilities
 * are (it asks for the password again there).
 */
function TerminalButton({ device }: { device: Device }) {
  if (!device.facts.ceiling?.shell && !device.facts.ceiling_locked) {
    return (
      <a className={buttonClass('secondary')} href={deviceHash(device.id, 'settings', 'shell')}>
        Turn on terminal
      </a>
    );
  }
  const why =
    device.status !== 'online'
      ? 'The device is not online'
      : !device.facts.ceiling?.shell
        ? 'The terminal is off on the device: its agent runs with --local-ceiling, so turn it on there with --allow-shell'
        : !terminalTransportAllowed()
          ? 'The terminal needs HTTPS, or a browser on the hub itself'
          : '';
  if (why) {
    return (
      <Button variant="primary" disabled title={why}>
        Open terminal
      </Button>
    );
  }
  return (
    <a
      className={buttonClass('primary')}
      href={`#/terminal/${encodeURIComponent(device.id)}`}
      target="_blank"
      rel="noopener"
      onClick={() => {
        markTerminalLaunch(device.id);
      }}
    >
      Open terminal
    </a>
  );
}

function Section({ title, wide = false, children }: { title: string; wide?: boolean; children: ReactNode }) {
  return (
    <section className={wide ? 'panel-card card-wide' : 'panel-card'}>
      <h2 className="card-label">{title}</h2>
      {children}
    </section>
  );
}

function Row({ k, v }: { k: string; v: ReactNode }) {
  return (
    <div className="kv">
      <span className="muted">{k}</span>
      <span>{v ?? '—'}</span>
    </div>
  );
}
