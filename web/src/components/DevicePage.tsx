import { useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { diskUse, latest, notAllowed } from '../devices.ts';
import { mainDisks, mainInterfaces } from '../devicepage.ts';
import { Meter } from './Meter.tsx';
import { deviceStatusType, isRevoked } from '../devicelist.ts';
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
import { DeviceUpgrade, UpgradeDialog } from './DeviceUpgrade.tsx';
import { DeviceRelated } from './DeviceRelated.tsx';
import { AddToPanelDialog } from './DevicesBulk.tsx';
import { Menu } from './ui/Menu.tsx';
import { DeviceExplain } from './DeviceExplain.tsx';
import { DeviceRecordings, RecordTerminalButton } from './RecordingRunbook.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Alert, Banner, Button, DangerRow, DangerZone, KeyValuePairs, PageHeader, StatusIndicator, Tabs } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import { addDeviceHash, deviceFocusOfHash, deviceHash, devicesHash, type DeviceTab } from '../nav.ts';
import { toast } from './ui/toasts.ts';
import { protocolFacts } from '../deviceprotocol.ts';
import { shortWhen } from '../devicedetail.ts';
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
  settings: 'Configuration',
};

/**
 * One device on a page of its own (#/devices/<id>[/<tab>]): a header with what matters at a
 * glance and the terminal, then tabs. Overview is what it is doing now and what it is; the long
 * lists stay behind Show all. What the hub may do there, and the actions that cannot be undone,
 * are under Configuration. Only the open tab is drawn, so only its data is fetched.
 */
export function DevicePage({ id, tab = 'overview' }: { id: string; tab?: DeviceTab }) {
  const devices = useDevices();
  const now = useNow(1_000);
  const device = devices.data?.find((d) => d.id === id);

  if (!device) {
    return (
      <main className="content">
        <PageHeader title="Device" />
        {devices.isError ? (
          <Alert type="error" header="Could not load devices">
            {devices.error.message}
          </Alert>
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
  const revoked = isRevoked(device);
  const ip = primaryIP(device);
  const offlineSince = device.status === 'offline' ? shortWhen(device.last_seen, now) : '';

  return (
    <main className="content device-page">
      <PageHeader
        title={displayName(device)}
        description={
          <span className="device-facts">
            <span className="device-fact">
              <StatusIndicator type={deviceStatusType(device.status)}>{statusLabel(device.status)}</StatusIndicator>
            </span>
            {device.agent_version?.upgrade_available && !revoked ? (
              <span className="device-fact">
                <StatusIndicator type="warning">Out of date</StatusIndicator>
              </span>
            ) : null}
            {ip ? <span className="device-fact mono">{ip}</span> : null}
            {osArch(device) ? <span className="device-fact">{osArch(device)}</span> : null}
            {on && device.boot_time ? <span className="device-fact">Up {formatUptime(device, now)}</span> : null}
            {!on && device.status !== 'unknown' ? (
              <span className="device-fact">Last seen {relativeTime(device.last_seen, now)}</span>
            ) : null}
          </span>
        }
        // A revoked device can never connect again: nothing to open or change on it.
        actions={
          revoked ? undefined : (
            <>
              <RecordTerminalButton device={device} />
              <DeviceActions device={device} />
              <TerminalButton device={device} />
            </>
          )
        }
      />
      {revoked ? (
        <div className="device-banner">
          <Alert
            type="info"
            header={`${displayName(device)} is revoked`}
            action={
              <a className={buttonClass('secondary')} href={addDeviceHash}>
                Add device
              </a>
            }
          >
            It is cut off and cannot connect again. What the hub knew of it stays here for reference. To bring it back, add it
            again.
          </Alert>
        </div>
      ) : device.status === 'offline' ? (
        <div className="device-banner">
          <Alert
            type="info"
            header={offlineSince ? `${displayName(device)} has been offline since ${offlineSince}` : `${displayName(device)} is offline`}
          >
            Its agent stopped reporting, so what this page shows is as of its last report. Check that the device is powered
            on and on the network, and that <span className="mono">hearth agent</span> runs on it.
          </Alert>
        </div>
      ) : null}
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
  const revoked = isRevoked(device);
  // Offline, the volumes and addresses are the last report's: each card says when that was.
  const since = device.status === 'offline' ? shortWhen(device.last_seen, now) : '';
  const asOf = since ? `As of ${since}` : undefined;
  return (
    <>
      {!revoked && (v?.upgrade_available || v?.rolled_back_from) ? (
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
      {!revoked && device.facts.ceiling?.shell && !terminalTransportAllowed() ? (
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
          <KeyValuePairs
            columns={1}
            items={[
              { label: 'Uptime', value: on ? formatUptime(device, now) : undefined },
              { label: 'Last seen', value: on ? 'Now' : device.status === 'unknown' ? undefined : relativeTime(device.last_seen, now) },
            ]}
          />
        </Section>

        <Section title="About">
          <KeyValuePairs
            columns={1}
            items={[
              { label: 'Address', value: primaryIP(device) ? <span className="mono">{primaryIP(device)}</span> : undefined },
              { label: 'Hostname', value: f.hostname || device.hostname },
              { label: 'System', value: osArch(device) },
              {
                label: 'Hardware',
                value:
                  [f.cpu_model, f.cpu_cores ? `${String(f.cpu_cores)} cores` : '', f.mem_total_bytes ? `${formatBytes(f.mem_total_bytes)} memory` : '']
                    .filter(Boolean)
                    .join(' · ') || undefined,
              },
              { label: 'Agent', value: f.agent_version },
            ]}
          />
        </Section>

        <Disks disks={f.disks ?? []} stale={revoked} asOf={asOf} />
        <Interfaces ifaces={f.interfaces ?? []} asOf={asOf} />

        {notAllowed(device).netEdges ? null : (
          <Section title="Neighbors and connections" wide>
            <DeviceNetEdges device={device} />
          </Section>
        )}
        {ai.data?.enabled ? <DeviceExplain device={device} /> : null}
        <DeviceRelated device={device} now={now} />
        <DeviceRecordings device={device.id} />
      </div>
    </>
  );
}

/**
 * The disks that matter, the system's own volumes behind Show all. On a revoked device (stale) the
 * volumes stay for reference, but how full they were is old news: no bar, as CPU and Memory have none.
 * On an offline device (asOf) the bars stay, under the time of the report they come from.
 */
function Disks({ disks, stale = false, asOf }: { disks: Disk[]; stale?: boolean; asOf?: string }) {
  const [all, setAll] = useState(false);
  const { shown, hidden } = mainDisks(disks);
  const list = all ? disks : shown;
  return (
    <Section title="Storage" note={asOf}>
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
                    <Meter label={`${d.mountpoint} used`} percent={stale ? undefined : diskUse(d)} />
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
function Interfaces({ ifaces, asOf }: { ifaces: NetInterface[]; asOf?: string }) {
  const [all, setAll] = useState(false);
  const { shown, hidden } = mainInterfaces(ifaces);
  const list = all ? ifaces : shown;
  return (
    <Section title="Network" note={asOf}>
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
 * Brings the capability a link names (#/devices/<id>/configuration?focus=shell) into view once its row
 * is drawn: scrolled to the middle, highlighted for a moment, its switch focused. The link is then
 * rewritten without ?focus=, so following it again (Turn on terminal, in the header) runs again.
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
  // A revoked device keeps its details for reference; what the hub may do there no longer applies.
  const revoked = isRevoked(device);
  return (
    <div className="device-settings" ref={ref}>
      {revoked ? null : (
        <>
          <DeviceCapabilities device={device} />
          <DeviceUpgrade device={device} />
        </>
      )}
      <details className="panel-card device-details" open={revoked || undefined}>
        <summary>Device details</summary>
        <KeyValuePairs
          columns={2}
          items={[
            { label: 'Device ID', value: <span className="mono">{device.id}</span> },
            { label: 'Kernel', value: f.kernel },
            { label: 'Added', value: formatDateTime(device.first_seen) },
            { label: 'Started', value: formatDateTime(device.boot_time) },
            {
              label: 'Labels',
              value: labels.length ? (
                <span className="chips">
                  {labels.map(([k, v]) => (
                    <span className="chip" key={k}>
                      {k}={v}
                    </span>
                  ))}
                </span>
              ) : undefined,
            },
            {
              label: 'Reports',
              value: caps.length ? (
                <span className="chips">
                  {caps.map((c) => (
                    <span className="chip" key={c}>
                      {c}
                    </span>
                  ))}
                </span>
              ) : undefined,
            },
          ]}
        />
      </details>
      {revoked ? null : (
        <>
          <DeviceHubSection device={device} />
          <DangerZone>
            <RevokeDevice device={device} />
          </DangerZone>
        </>
      )}
    </div>
  );
}

/** The Danger zone's row: revokes the device through the one dialog the header menu opens too. */
function RevokeDevice({ device }: { device: Device }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <DangerRow
        title="Revoke this device"
        action={
          <Button
            variant="danger"
            small
            onClick={() => {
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
        <RevokeDialog
          device={device}
          onClose={() => {
            setOpen(false);
          }}
        />
      ) : null}
    </>
  );
}

/**
 * Revokes the device's certificates, as `hearth device revoke` does: its name typed, the password
 * again, then policy decides. The one way to revoke here, from the Danger zone or the header menu;
 * mounted on open, so each opening starts without the last one's error.
 */
function RevokeDialog({ device, onClose }: { device: Device; onClose: () => void }) {
  const revoke = useRevokeDevice();
  return (
    <ConfirmDialog
      title={`Revoke ${displayName(device)}`}
      actionClass="dangerous"
      confirmLabel="Revoke"
      pendingLabel="Revoking…"
      pending={revoke.isPending}
      error={revoke.isError ? revoke.error.message : undefined}
      asksPassword
      typeToConfirm={displayName(device)}
      onConfirm={() => {
        // The device is gone for good: back to the list, which says so. A promise, not mutate's
        // onSuccess: the refetch that shows it revoked unmounts this dialog before that would run.
        revoke.mutateAsync(device.id).then(
          () => {
            onClose();
            toast(`${displayName(device)} revoked`);
            window.location.hash = devicesHash;
          },
          () => {
            // The dialog shows the error (revoke.error).
          },
        );
      }}
      onClose={onClose}
    >
      <p>
        <strong>{displayName(device)}</strong> (<span className="mono">{device.id}</span>) is cut off within 10 seconds and
        cannot connect again. Its agent stops. This cannot be undone: to bring the device back, add it again.
      </p>
    </ConfirmDialog>
  );
}

/**
 * The device's other actions, each an existing one: upgrading its agent (the dialog of the
 * Configuration tab), adding it to a panel, its containers' actions when Containers is on and, last,
 * revoking it (the Danger zone's dialog). Each keeps its own confirmation and password prompt. There
 * is no generic restart: services are restarted by runbooks and panels.
 */
function DeviceActions({ device }: { device: Device }) {
  const [dialog, setDialog] = useState<'upgrade' | 'panel' | 'revoke' | undefined>();
  const v = device.agent_version;
  const containers = Boolean(device.facts.ceiling?.docker || device.facts.ceiling?.docker_read);
  const canUpgrade = v?.upgrade_available === true;
  return (
    <>
      <Menu
        label={`Actions for ${displayName(device)}`}
        items={[
          {
            label: 'Upgrade agent…',
            hint: canUpgrade ? `To ${v.hub}` : 'The agent is up to date',
            disabled: !canUpgrade,
            onSelect: () => {
              if (v?.remote_upgrade && device.status === 'online') {
                setDialog('upgrade');
              } else {
                window.location.hash = deviceHash(device.id, 'settings');
              }
            },
          },
          {
            label: 'Add to panel…',
            hint: 'Show it on a guest or kiosk panel',
            onSelect: () => {
              setDialog('panel');
            },
          },
          ...(containers
            ? [
                {
                  label: 'Container actions…',
                  hint: 'Start, stop or restart a container',
                  onSelect: () => {
                    window.location.hash = deviceHash(device.id, 'containers');
                  },
                },
              ]
            : []),
          {
            label: 'Revoke device…',
            hint: 'Cut it off for good',
            danger: true,
            onSelect: () => {
              setDialog('revoke');
            },
          },
        ]}
      />
      {dialog === 'revoke' ? (
        <RevokeDialog
          device={device}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : null}
      {dialog === 'upgrade' && v ? (
        <UpgradeDialog
          device={device}
          version={v}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : null}
      {dialog === 'panel' ? (
        <AddToPanelDialog
          devices={[device]}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : null}
    </>
  );
}

/**
 * Opens the device's web terminal in a new tab, if its agent allows shells. While the terminal is
 * off, and the hub may turn it on, the way to turn it on instead: Configuration, where the capabilities
 * are (it asks for the password again there).
 */
function TerminalButton({ device }: { device: Device }) {
  if (!device.facts.ceiling?.shell && !device.facts.ceiling_locked) {
    // Offline, a terminal could not open anyway: no header action leads to turning one on. The
    // Configuration tab still can.
    if (device.status !== 'online') {
      return null;
    }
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
      <Button variant="primary" disabledReason={why}>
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
      <svg className="icon" width={14} height={14} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <path d="M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5" />
      </svg>
      <span className="sr-only"> (opens in a new tab)</span>
    </a>
  );
}

/** A card of the Overview; note, when set, sits quietly beside the title ("As of 16:20"). */
function Section({ title, wide = false, note, children }: { title: string; wide?: boolean; note?: string; children: ReactNode }) {
  return (
    <section className={wide ? 'panel-card card-wide' : 'panel-card'}>
      <h2 className="card-label">
        {title}
        {note ? <span className="card-note">{note}</span> : null}
      </h2>
      {children}
    </section>
  );
}
