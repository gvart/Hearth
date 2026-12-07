import { useEffect, useMemo, useState } from 'react';
import { devicesSummary, latest, rememberView, storedView, type DevicesView } from '../devices.ts';
import {
  deviceFilterActive,
  deviceFilterText,
  deviceStatusType,
  filterChoices,
  matchesDeviceFilter,
  noDeviceFilter,
  statusRank,
  upgradeTargets,
  type DeviceFilter,
  type DeviceSource,
} from '../devicelist.ts';
import { protocolFacts } from '../deviceprotocol.ts';
import { addDeviceHash, deviceHash, devicesHash, navPage } from '../nav.ts';
import type { Device } from '../api/client.ts';
import { adoptedHosts } from '../adopt.ts';
import { useDevices, useMetricsSparklines, useNetworkHosts, useNetworkScan } from '../api/hooks.ts';
import { displayName, formatUptime, osArch, primaryIP, relativeTime, statusLabel } from '../format.ts';
import { AddDeviceDialog } from './AddDeviceDialog.tsx';
import { AddToPanelDialog, BulkUpgradeDialog } from './DevicesBulk.tsx';
import { DeviceSparklines } from './DeviceSparklines.tsx';
import { Meter } from './Meter.tsx';
import { NetworkDevices } from './NetworkDevices.tsx';
import { NetworkScanButton, NetworkScanResult } from './NetworkScan.tsx';
import { PluginDevices } from './PluginDevices.tsx';
import './DevicesPage.css';
import { Alert, Button, EmptyState, PageHeader, SegmentedControl, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';

/** Opens a device's page. */
function open(id: string) {
  window.location.hash = deviceHash(id);
}

/** The current time, re-read every interval so relative times stay fresh. */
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

const sourceOf = (d: Device): DeviceSource => (protocolFacts(d) ? 'protocol' : 'agent');

/** The state of a device, and a second line when its agent is behind the hub. */
function DeviceStatus({ device }: { device: Device }) {
  const v = device.agent_version;
  return (
    <span className="device-status">
      <StatusIndicator type={deviceStatusType(device.status)}>{statusLabel(device.status)}</StatusIndicator>
      {v?.upgrade_available ? (
        <span title={`The agent runs ${v.agent}; the hub runs ${v.hub}`}>
          <StatusIndicator type="warning">Out of date</StatusIndicator>
        </span>
      ) : null}
    </span>
  );
}

/** One fact of a device block: a label, a dotted leader and the value. */
function Pin({ label, value }: { label: string; value: string }) {
  return (
    <span className="pin">
      <span className="pin-label">{label}</span>
      <span className="pin-lead" aria-hidden="true" />
      <span className="pin-value">{value}</span>
    </span>
  );
}

function FilterSelect({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (v: string) => void;
}) {
  return (
    <label className="devices-filter">
      <span className="sr-only">{label}</span>
      <select
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
        }}
      >
        <option value="">{label}: any</option>
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );
}

export function DevicesPage() {
  const devices = useDevices();
  const sparklines = useMetricsSparklines();
  const scan = useNetworkScan();
  const hosts = useNetworkHosts();
  const now = useNow(1_000); // uptime ticks in seconds
  // An add-device link (#/add-device, as the command bar makes) opens the dialog.
  const [adding, setAdding] = useState(() => window.location.hash === addDeviceHash);
  const [view, setView] = useState<DevicesView>(storedView);
  const [filter, setFilter] = useState<DeviceFilter>(noDeviceFilter);
  const [bulk, setBulk] = useState<{ what: 'upgrade' | 'panel'; rows: Device[] } | undefined>();

  const list = useMemo(
    () => (devices.data ?? []).slice().sort((a, b) => statusRank(a.status) - statusRank(b.status) || displayName(a).localeCompare(displayName(b))),
    [devices.data],
  );
  // Adopted network hosts are devices too: with one, the page is not empty.
  const adopted = adoptedHosts(hosts.data ?? []);
  const empty = list.length === 0 && adopted.length === 0 && !hosts.isPending;
  // Hosts discovery found that are not devices: listed, with what to do with them, on Network.
  const found = (hosts.data ?? []).filter((h) => h.device_id === '' && h.state === '').length;
  const choices = useMemo(() => filterChoices(list), [list]);
  const online = list.filter((d) => d.status === 'online').length;

  const openAdd = () => {
    setAdding(true);
  };
  const closeAdd = () => {
    setAdding(false);
    if (window.location.hash === addDeviceHash) {
      window.location.hash = devicesHash;
    }
  };
  useEffect(() => {
    const onHash = () => {
      if (window.location.hash === addDeviceHash) {
        setAdding(true);
      }
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);

  const columns: TableColumn<Device>[] = [
    {
      id: 'name',
      header: 'Name',
      alwaysVisible: true,
      sortingField: (d) => displayName(d).toLowerCase(),
      cell: (d) => (
        <a className="name nowrap" href={deviceHash(d.id)}>
          {displayName(d)}
        </a>
      ),
    },
    { id: 'status', header: 'Status', sortingField: (d) => statusRank(d.status), cell: (d) => <DeviceStatus device={d} /> },
    { id: 'os', header: 'OS / arch', sortingField: (d) => osArch(d), cell: (d) => <span className="nowrap">{osArch(d)}</span> },
    { id: 'ip', header: 'IP', sortingField: (d) => primaryIP(d), cell: (d) => <span className="mono">{primaryIP(d) ?? '—'}</span> },
    {
      id: 'last_seen',
      header: 'Last seen',
      sortingField: (d) => (d.status === 'unknown' ? undefined : d.last_seen),
      cell: (d) => (
        <span className="muted">{d.status === 'online' ? 'now' : d.status === 'unknown' ? '—' : relativeTime(d.last_seen, now)}</span>
      ),
    },
    {
      id: 'uptime',
      header: 'Uptime',
      sortingField: (d) => (d.status === 'online' && d.boot_time ? -Date.parse(d.boot_time) : undefined),
      cell: (d) => <span className="muted uptime">{formatUptime(d, now)}</span>,
    },
    {
      id: 'labels',
      header: 'Labels',
      defaultVisible: false,
      cell: (d) => {
        const l = Object.entries(d.labels);
        return l.length ? (
          <span className="chips">
            {l.map(([k, v]) => (
              <span className="chip" key={k}>
                {k}={v}
              </span>
            ))}
          </span>
        ) : (
          <span className="muted">—</span>
        );
      },
    },
    {
      id: 'agent',
      header: 'Agent',
      defaultVisible: false,
      sortingField: (d) => d.facts.agent_version,
      cell: (d) => <span className="mono">{d.facts.agent_version ?? '—'}</span>,
    },
    {
      id: 'spark',
      defaultVisible: false,
      header: 'Last hour',
      label: 'Last hour (sparklines)',
      cell: (d) => (
        <DeviceSparklines charts={sparklines.data?.devices[d.id]} start={sparklines.data?.start ?? 0} end={sparklines.data?.end ?? 0} />
      ),
    },
  ];

  const set = (k: keyof DeviceFilter) => (v: string) => {
    setFilter({ ...filter, [k]: v });
  };
  const propertyFilter = {
    controls: (
      <>
        <FilterSelect
          label="Status"
          value={filter.status}
          options={[
            { value: 'online', label: 'Online' },
            { value: 'offline', label: 'Offline' },
            { value: 'unknown', label: 'Never connected' },
          ]}
          onChange={set('status')}
        />
        {choices.os.length > 1 ? (
          <FilterSelect label="OS" value={filter.os} options={choices.os.map((o) => ({ value: o, label: o }))} onChange={set('os')} />
        ) : null}
        <FilterSelect
          label="Source"
          value={filter.source}
          options={[
            { value: 'agent', label: 'Agent' },
            { value: 'protocol', label: 'Device Protocol' },
          ]}
          onChange={set('source')}
        />
        {choices.labels.length > 0 ? (
          <FilterSelect label="Label" value={filter.label} options={choices.labels.map((l) => ({ value: l, label: l }))} onChange={set('label')} />
        ) : null}
      </>
    ),
    match: (d: Device) => matchesDeviceFilter(d, sourceOf(d), filter),
    active: deviceFilterActive(filter),
    clear: () => {
      setFilter(noDeviceFilter);
    },
  };

  const showView = (
    <SegmentedControl
      label="View"
      value={view}
      options={[
        { id: 'table', label: 'Table' },
        { id: 'blocks', label: 'Blocks' },
      ]}
      onChange={(v) => {
        rememberView(v);
        setView(v);
      }}
    />
  );

  const emptyState = (
    <EmptyState
      title="Bring your first device home"
      action={
        <>
          <div className="devices-tools">
            <Button onClick={openAdd}>Add device</Button>
            <NetworkScanButton scan={scan} />
          </div>
          <NetworkScanResult scan={scan} />
        </>
      }
    >
      Run one command on a Raspberry Pi, a NAS, a laptop or a cluster node: it shows up here within seconds. Or scan your
      network to see what is already on it.
    </EmptyState>
  );

  return (
    <>
      <main className="content">
        <PageHeader
          title="Devices"
          counter={devices.data ? `(${String(list.length + adopted.length)})` : undefined}
          info="devices"
          description={
            devices.data ? (
              <span className="devices-summary">
                {devicesSummary(list, adopted)}
                {found > 0 ? (
                  <>
                    {' · '}
                    <a href={navPage('network').hash}>{String(found)} found on your network</a>
                  </>
                ) : null}
              </span>
            ) : undefined
          }
          // The empty state has its own action: one primary action on the page.
          actions={
            devices.isSuccess && empty ? undefined : (
              <Button variant="primary" onClick={openAdd}>
                Add device
              </Button>
            )
          }
        />

        {devices.isError ? (
          <Alert type="error" header="Could not load devices">
            {devices.error.message}
          </Alert>
        ) : devices.isPending ? (
          <p className="muted">Loading devices…</p>
        ) : empty ? (
          emptyState
        ) : list.length === 0 ? null : view === 'blocks' ? (
          <>
            <div className="devices-blocks-tools">
              <span className="muted small">
                {String(online)} online of {String(list.length)}
              </span>
              {showView}
            </div>
            <div className="dev-block-grid">
              {list.map((d) => {
                const charts = sparklines.data?.devices[d.id];
                const on = d.status === 'online';
                return (
                  <a
                    key={d.id}
                    href={deviceHash(d.id)}
                    className={on ? 'dev-block' : 'dev-block dev-block-off'}
                    aria-label={`${displayName(d)}, ${statusLabel(d.status)}`}
                  >
                    <span className="dev-block-head">
                      <DeviceStatus device={d} />
                    </span>
                    <span className="dev-block-name">{displayName(d)}</span>
                    <span className="pins">
                      <Pin label="Addr" value={primaryIP(d) ?? '—'} />
                      <Pin label="OS" value={osArch(d)} />
                      {on ? (
                        <Pin label="Up" value={formatUptime(d, now)} />
                      ) : (
                        <Pin label="Seen" value={d.status === 'unknown' ? '—' : relativeTime(d.last_seen, now)} />
                      )}
                    </span>
                    <Meter label="CPU" percent={on ? latest(charts, 'cpu') : undefined} plain />
                    <Meter label="Mem" percent={on ? latest(charts, 'memory') : undefined} />
                    <Meter label="Disk" percent={on ? latest(charts, 'disk') : undefined} />
                  </a>
                );
              })}
            </div>
          </>
        ) : (
          <Table
            label="Devices"
            title="All devices"
            items={list}
            columns={columns}
            rowKey={(d) => d.id}
            filterText={(d) => deviceFilterText(d, (d.facts.interfaces ?? []).flatMap((i) => i.ips).join(' '))}
            filterPlaceholder="Find a device by name, address or label"
            propertyFilter={propertyFilter}
            selection="multi"
            selectionActions={(rows) => (
              <>
                <Button
                  small
                  disabledReason={
                    upgradeTargets(rows).upgradable.length === 0
                      ? 'None of the chosen devices is online with an agent behind the hub that upgrades itself'
                      : undefined
                  }
                  onClick={() => {
                    setBulk({ what: 'upgrade', rows });
                  }}
                >
                  Upgrade
                </Button>
                <Button
                  small
                  onClick={() => {
                    setBulk({ what: 'panel', rows });
                  }}
                >
                  Add to panel
                </Button>
              </>
            )}
            preferencesKey="devices"
            pageSizes={[10, 20, 50]}
            defaultPageSize={20}
            actions={showView}
            onRowOpen={(d) => {
              open(d.id);
            }}
          />
        )}
        <NetworkDevices now={now} />
        <PluginDevices />
      </main>

      {adding ? <AddDeviceDialog onClose={closeAdd} /> : null}
      {bulk?.what === 'upgrade' ? (
        <BulkUpgradeDialog
          devices={bulk.rows}
          onClose={() => {
            setBulk(undefined);
          }}
        />
      ) : null}
      {bulk?.what === 'panel' ? (
        <AddToPanelDialog
          devices={bulk.rows}
          onClose={() => {
            setBulk(undefined);
          }}
        />
      ) : null}
    </>
  );
}
