import { useEffect, useMemo, useState } from 'react';
import { devicesSummary, latest, pluginStatusWord, rememberView, statusFromHash, storedView, upgradeBlocked, type DevicesView } from '../devices.ts';
import {
  deviceFilterActive,
  deviceFilterText,
  deviceStatusType,
  filterChoices,
  matchesDeviceFilter,
  noDeviceFilter,
  statusRank,
  type DeviceFilter,
  type DeviceSource,
} from '../devicelist.ts';
import { protocolFacts } from '../deviceprotocol.ts';
import { addDeviceHash, deviceHash, devicesHash, navPage } from '../nav.ts';
import type { Device } from '../api/client.ts';
import { adoptedHosts } from '../adopt.ts';
import { useDevices, useMetricsSparklines, useNetworkHosts, useNetworkScan } from '../api/hooks.ts';
import { displayName, formatUptime, osArch, primaryIP, relativeTime, statusLabel } from '../format.ts';
import { pluginDeviceStatus, type PluginDeviceStatus } from '../plugindevicestatus.ts';
import { deviceFields, pluginDeviceHash, show } from '../pluginui.ts';
import { AddDeviceDialog } from './AddDeviceDialog.tsx';
import { AddToPanelDialog, BulkUpgradeDialog } from './DevicesBulk.tsx';
import { DeviceSparklines } from './DeviceSparklines.tsx';
import { Meter } from './Meter.tsx';
import { NetworkDevices } from './NetworkDevices.tsx';
import { NetworkScanButton, NetworkScanResult } from './NetworkScan.tsx';
import { PluginCommandDialog } from './PluginCommandDialog.tsx';
import { PluginDeviceCommands, PluginDeviceNotes } from './PluginDevices.tsx';
import { clusterDownPluginsText, errorSummary, splitClusterDown, type FailingPlugin } from './pluginErrors.ts';
import { useClusterMembers } from '../api/cluster.ts';
import { downWord, membersDown } from '../cluster.ts';
import { isClusterUnavailable } from '../pageerror.ts';
import { LoadError } from './LoadError.tsx';
import { usePluginDevices, type PickedCommand, type PluginDeviceRow } from './pluginDeviceRows.ts';
import './DevicesPage.css';
import { Alert, Button, EmptyState, ExpandableSection, PageHeader, SegmentedControl, StatusIndicator, Table, TableFilter, type TableColumn } from './ui/index.tsx';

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

/** A row of the Devices table: a device the hub knows (an agent, a Device Protocol device), or one a plugin reports. */
type Row =
  | { key: string; device: Device; plugin?: undefined; status?: undefined }
  | { key: string; device?: undefined; plugin: PluginDeviceRow; status: PluginDeviceStatus };

const rowName = (r: Row) => (r.device ? displayName(r.device) : r.plugin.device.name || r.plugin.device.id);
const rowHref = (r: Row) => (r.device ? deviceHash(r.device.id) : pluginDeviceHash(r.plugin.plugin.name, r.plugin.device.id));

/** A state the hub reported before it stopped answering: said as the last one known, in muted text. */
function LastKnown({ label }: { label: string }) {
  return <span className="muted nowrap">Last known: {label}</span>;
}

/** The state of a device, and a second line when its agent is behind the hub. */
function DeviceStatus({ device, stale = false }: { device: Device; stale?: boolean }) {
  const v = device.agent_version;
  return (
    <span className="device-status">
      {stale ? (
        <LastKnown label={statusLabel(device.status)} />
      ) : (
        <StatusIndicator type={deviceStatusType(device.status)}>{statusLabel(device.status)}</StatusIndicator>
      )}
      {v?.upgrade_available && device.status !== 'revoked' ? (
        <span title={`The agent runs ${v.agent}; the hub runs ${v.hub}`}>
          <StatusIndicator type="warning">Out of date</StatusIndicator>
        </span>
      ) : null}
    </span>
  );
}

/** The one state of a plugin's device, and what went wrong on a line under it, clipped, in full on hover. */
function PluginStatus({ status, label, stale = false }: { status: PluginDeviceStatus; label: string; stale?: boolean }) {
  return (
    <span className="device-status">
      {stale ? <LastKnown label={pluginStatusWord(status)} /> : <StatusIndicator type={status.type}>{pluginStatusWord(status)}</StatusIndicator>}
      {status.error ? (
        <span className="device-status-error muted small" title={status.error}>
          {errorSummary(status.error, label)}
        </span>
      ) : null}
    </span>
  );
}

/**
 * The plugins a hub cluster keeps from starting while a hub is down, as one message: how many, which
 * hub, a way to Cluster, and each plugin's raw error behind Show details. The members are read only
 * while this shows.
 */
function ClusterDownPlugins({ failing }: { failing: FailingPlugin[] }) {
  const members = useClusterMembers();
  const down = membersDown(members.data?.members ?? []).map((m) => ({ id: m.id, word: downWord(m) }));
  const { header, text } = clusterDownPluginsText(
    failing.map((p) => p.name),
    down,
  );
  return (
    <Alert type="error" header={header}>
      <p>
        {text} <a href="#/cluster">Open Cluster</a>
      </p>
      <ExpandableSection header="Show details">
        <pre className="mono small devices-raw-error">{failing.map((p) => `${p.name}: ${p.error ?? ''}`).join('\n\n')}</pre>
      </ExpandableSection>
    </Alert>
  );
}

/** Phones: the table folds into cards, and the search box is narrow. */
const phoneQuery = '(max-width: 600px)';

/** Whether a media query matches, kept in step as the window changes. */
function useMedia(query: string): boolean {
  const [on, setOn] = useState(() => window.matchMedia(query).matches);
  useEffect(() => {
    const m = window.matchMedia(query);
    const change = () => {
      setOn(m.matches);
    };
    m.addEventListener('change', change);
    return () => {
      m.removeEventListener('change', change);
    };
  }, [query]);
  return on;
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

const none = <span className="muted">—</span>;

/**
 * Every device, the hub's and the ones plugins report. While the hub does not answer (`hubDown`, the
 * shell's banner says so) the rows keep their last data, their states said as the last known.
 */
export function DevicesPage({ hubDown = false }: { hubDown?: boolean }) {
  const devices = useDevices();
  const sparklines = useMetricsSparklines();
  const scan = useNetworkScan();
  const hosts = useNetworkHosts();
  const fromPlugins = usePluginDevices();
  const now = useNow(1_000); // uptime ticks in seconds
  // An add-device link (#/add-device, as the command bar makes) opens the dialog.
  const [adding, setAdding] = useState(() => window.location.hash === addDeviceHash);
  const [view, setView] = useState<DevicesView>(storedView);
  // A link may ask for a status (Home's offline figure opens #/devices?status=offline).
  const [filter, setFilter] = useState<DeviceFilter>(() => ({ ...noDeviceFilter, status: statusFromHash(window.location.hash) }));
  const [bulk, setBulk] = useState<{ what: 'upgrade' | 'panel'; rows: Device[] } | undefined>();
  const [picked, setPicked] = useState<PickedCommand>();
  const narrow = useMedia(phoneQuery);
  // Plugins that cannot start only because a hub is down read as one message, not one alert each.
  const clusterDown = useMemo(() => splitClusterDown(fromPlugins.failing), [fromPlugins.failing]);
  // While the hub does not answer, the shell's banner says so once: no second alert for the same cause.
  const pluginsError = hubDown ? undefined : fromPlugins.error;

  const list = useMemo(
    () => (devices.data ?? []).slice().sort((a, b) => statusRank(a.status) - statusRank(b.status) || displayName(a).localeCompare(displayName(b))),
    [devices.data],
  );
  // The devices plugins report are rows of the same table, after the hub's own.
  const rows = useMemo<Row[]>(
    () => [
      ...list.map((d) => ({ key: d.id, device: d })),
      ...fromPlugins.rows.map((p) => ({
        key: `plugin/${p.plugin.name}/${p.device.id}`,
        plugin: p,
        status: pluginDeviceStatus(p.device, p.plugin),
      })),
    ],
    [list, fromPlugins.rows],
  );
  const pluginStatuses = useMemo(() => rows.flatMap((r) => (r.status ? [r.status] : [])), [rows]);
  // Adopted network hosts are devices too: with one, the page is not empty.
  const adopted = adoptedHosts(hosts.data ?? []);
  const empty = devices.isSuccess && rows.length === 0 && adopted.length === 0 && !hosts.isPending;
  // Hosts discovery found that are not devices: listed, with what to do with them, on Network.
  const found = (hosts.data ?? []).filter((h) => h.device_id === '' && h.state === '').length;
  const choices = useMemo(() => filterChoices(list), [list]);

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
      } else if (window.location.hash.startsWith(`${devicesHash}?`)) {
        setFilter({ ...noDeviceFilter, status: statusFromHash(window.location.hash) });
      }
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);

  const columns: TableColumn<Row>[] = [
    {
      id: 'name',
      header: 'Name',
      alwaysVisible: true,
      sortingField: (r) => rowName(r).toLowerCase(),
      cell: (r) => (
        <span className="name-cell">
          <a className="name nowrap" href={rowHref(r)}>
            {rowName(r)}
          </a>
          {r.plugin?.device.kind ? <span className="badge badge-quiet">{r.plugin.device.kind}</span> : null}
        </span>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      sortingField: (r) => statusRank(r.device ? r.device.status : (r.status.as ?? 'unknown')),
      cell: (r) => (r.device ? <DeviceStatus device={r.device} stale={hubDown} /> : <PluginStatus status={r.status} label={r.plugin.label} stale={hubDown} />),
    },
    {
      id: 'source',
      header: 'Source',
      sortingField: (r) => (r.device ? sourceOf(r.device) : r.plugin.label),
      cell: (r) =>
        r.device ? (
          <span className="nowrap">{sourceOf(r.device) === 'protocol' ? 'Device Protocol' : 'Agent'}</span>
        ) : (
          <span className="nowrap" title={`${r.plugin.plugin.name} ${r.plugin.plugin.version}`}>
            {r.plugin.label}
          </span>
        ),
    },
    {
      id: 'os',
      header: 'OS / arch',
      sortingField: (r) => (r.device ? osArch(r.device) : undefined),
      cell: (r) => (r.device ? <span className="nowrap">{osArch(r.device)}</span> : none),
    },
    {
      id: 'ip',
      header: 'IP',
      sortingField: (r) => (r.device ? primaryIP(r.device) : undefined),
      cell: (r) => (r.device ? <span className="mono">{primaryIP(r.device) ?? '—'}</span> : none),
    },
    {
      id: 'last_seen',
      header: 'Last seen',
      sortingField: (r) => (r.device && r.device.status !== 'unknown' ? r.device.last_seen : undefined),
      cell: ({ device: d }) =>
        d ? (
          <span className="muted">
            {/* Online when the hub stopped answering: when it was last seen is not known. */}
            {d.status === 'unknown' || (d.status === 'online' && hubDown) ? '—' : d.status === 'online' ? 'now' : relativeTime(d.last_seen, now)}
          </span>
        ) : (
          none
        ),
    },
    {
      id: 'uptime',
      header: 'Uptime',
      sortingField: ({ device: d }) => (d?.status === 'online' && d.boot_time ? -Date.parse(d.boot_time) : undefined),
      cell: ({ device: d }) => (d ? <span className="muted uptime">{formatUptime(d, now)}</span> : none),
    },
    {
      id: 'labels',
      header: 'Labels',
      defaultVisible: false,
      cell: ({ device: d }) => {
        const l = Object.entries(d?.labels ?? {});
        return l.length ? (
          <span className="chips">
            {l.map(([k, v]) => (
              <span className="chip" key={k}>
                {k}={v}
              </span>
            ))}
          </span>
        ) : (
          none
        );
      },
    },
    {
      id: 'agent',
      header: 'Agent',
      defaultVisible: false,
      sortingField: ({ device: d }) => d?.facts.agent_version,
      cell: ({ device: d }) => <span className="mono">{d?.facts.agent_version ?? '—'}</span>,
    },
    {
      id: 'spark',
      defaultVisible: false,
      header: 'Last hour',
      label: 'Last hour (sparklines)',
      cell: ({ device: d }) =>
        d ? <DeviceSparklines charts={sparklines.data?.devices[d.id]} start={sparklines.data?.start ?? 0} end={sparklines.data?.end ?? 0} /> : null,
    },
  ];

  const set = (k: keyof DeviceFilter) => (v: string) => {
    setFilter({ ...filter, [k]: v });
  };
  const propertyFilter = {
    controls: (
      <>
        <TableFilter
          label="Status"
          value={filter.status}
          options={[
            { value: 'online', label: 'Online' },
            { value: 'offline', label: 'Offline' },
            { value: 'unknown', label: 'Never connected' },
            { value: 'revoked', label: 'Revoked' },
          ]}
          onChange={set('status')}
        />
        {choices.os.length > 1 ? (
          <TableFilter label="OS" value={filter.os} options={choices.os.map((o) => ({ value: o, label: o }))} onChange={set('os')} />
        ) : null}
        <TableFilter
          label="Source"
          value={filter.source}
          options={[
            { value: 'agent', label: 'Agent' },
            { value: 'protocol', label: 'Device Protocol' },
            ...(fromPlugins.rows.length > 0 ? [{ value: 'plugin', label: 'Plugins' }] : []),
          ]}
          onChange={set('source')}
        />
        {choices.labels.length > 0 ? (
          <TableFilter label="Label" value={filter.label} options={choices.labels.map((l) => ({ value: l, label: l }))} onChange={set('label')} />
        ) : null}
      </>
    ),
    match: (r: Row) =>
      r.device
        ? matchesDeviceFilter(r.device, sourceOf(r.device), filter)
        : // A plugin's device has no system or labels of the hub's: Status and Source reach it.
          (filter.source === '' || filter.source === 'plugin') &&
          (filter.status === '' || filter.status === r.status.as) &&
          filter.os === '' &&
          filter.label === '',
    active: deviceFilterActive(filter),
    value: JSON.stringify(filter),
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
      Run one command on a Raspberry Pi, a NAS, a laptop or a cluster node: it shows up here within seconds. Or scan your network to see what is
      already on it.
    </EmptyState>
  );

  /**
   * The actions on the rows chosen, in the table's header: bulk actions on the hub's devices, or the
   * commands of one plugin's device. With none chosen they stay, disabled.
   */
  const selectionActions = (chosen: Row[]) => {
    const hubDevices = chosen.flatMap((r) => (r.device ? [r.device] : []));
    const choose = chosen.length === 0 ? 'Choose devices in the table first' : undefined;
    const pluginRows = chosen.flatMap((r) => (r.plugin ? [r.plugin] : []));
    if (pluginRows.length > 0) {
      const [one] = pluginRows;
      return pluginRows.length === 1 && hubDevices.length === 0 && one ? (
        <PluginDeviceCommands row={one} ui={fromPlugins.uis.get(one.plugin.name)} decisions={fromPlugins.decisions} onPick={setPicked} />
      ) : (
        <span className="muted small">Choose one plugin device for its commands, or only the hub&apos;s devices for bulk actions</span>
      );
    }
    return (
      <>
        <Button
          small
          disabledReason={
            choose ?? upgradeBlocked(hubDevices)
          }
          onClick={() => {
            setBulk({ what: 'upgrade', rows: hubDevices });
          }}
        >
          Upgrade
        </Button>
        <Button
          small
          disabledReason={choose}
          onClick={() => {
            setBulk({ what: 'panel', rows: hubDevices });
          }}
        >
          Add to panel
        </Button>
      </>
    );
  };

  return (
    <>
      <main className="content">
        <PageHeader
          title="Devices"
          info="devices"
          description={
            devices.data ? (
              <span className="devices-summary">
                {hubDown ? `Last known: ${devicesSummary(list, adopted, pluginStatuses)}` : devicesSummary(list, adopted, pluginStatuses)}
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

        {pluginsError && isClusterUnavailable(pluginsError) ? (
          <Alert type="error" header="Could not load devices from plugins">
            <LoadError error={pluginsError} />
          </Alert>
        ) : null}
        {clusterDown.cluster.length > 0 ? <ClusterDownPlugins failing={clusterDown.cluster} /> : null}
        <PluginDeviceNotes
          unset={fromPlugins.unset}
          failing={clusterDown.other}
          error={pluginsError && !isClusterUnavailable(pluginsError) ? pluginsError : undefined}
        />

        {devices.isError && !(hubDown && devices.data) ? (
          <Alert type="error" header="Could not load devices">
            {devices.error.message}
          </Alert>
        ) : empty ? (
          emptyState
        ) : rows.length === 0 && !devices.isPending ? null : (
          <Table<Row>
            label="Devices"
            title="All devices"
            items={rows}
            columns={columns}
            rowKey={(r) => r.key}
            loading={devices.isPending}
            filterText={(r) =>
              r.device
                ? deviceFilterText(r.device, (r.device.facts.interfaces ?? []).flatMap((i) => i.ips).join(' '))
                : `${rowName(r)} ${r.plugin.device.id} ${r.plugin.label} ${r.plugin.plugin.name}`
            }
            filterPlaceholder={narrow ? 'Find a device' : 'Find a device by name, address or label'}
            propertyFilter={propertyFilter}
            selection="multi"
            selectionActions={selectionActions}
            preferencesKey="devices"
            pageSizes={[10, 20, 50]}
            defaultPageSize={20}
            actions={showView}
            onRowOpen={(r) => {
              window.location.hash = rowHref(r);
            }}
            view={view === 'blocks' ? 'cards' : 'table'}
            card={(r) =>
              r.device ? (
                <HubBlock device={r.device} now={now} charts={sparklines.data?.devices[r.device.id]} stale={hubDown} />
              ) : (
                <PluginBlock row={r.plugin} status={r.status} stale={hubDown} />
              )
            }
          />
        )}
        <NetworkDevices now={now} />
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
      {picked && fromPlugins.decisions ? (
        <PluginCommandDialog
          plugin={picked.plugin}
          device={picked.device}
          command={picked.command}
          decision={fromPlugins.decisions[picked.command.class]}
          onClose={() => {
            setPicked(undefined);
          }}
        />
      ) : null}
    </>
  );
}

/** A device of the hub as a block: its state, name, facts on leaders and levels on meters. */
function HubBlock({ device: d, now, charts, stale }: { device: Device; now: number; charts: Parameters<typeof latest>[0]; stale: boolean }) {
  const on = d.status === 'online';
  return (
    <a href={deviceHash(d.id)} className={on ? 'dev-block' : 'dev-block dev-block-off'} aria-label={`${displayName(d)}, ${stale ? 'last known ' : ''}${statusLabel(d.status)}`}>
      <span className="dev-block-head">
        <DeviceStatus device={d} stale={stale} />
      </span>
      <span className="dev-block-name">{displayName(d)}</span>
      <span className="pins">
        <Pin label="Addr" value={primaryIP(d) ?? '—'} />
        <Pin label="OS" value={osArch(d)} />
        {on ? <Pin label="Up" value={formatUptime(d, now)} /> : <Pin label="Seen" value={d.status === 'unknown' ? '—' : relativeTime(d.last_seen, now)} />}
      </span>
      <Meter label="CPU" percent={on ? latest(charts, 'cpu') : undefined} plain />
      <Meter label="Mem" percent={on ? latest(charts, 'memory') : undefined} />
      <Meter label="Disk" percent={on ? latest(charts, 'disk') : undefined} />
    </a>
  );
}

/** How many of a plugin device's readings its block shows; the rest are on its page. */
const blockReadings = 3;

/** A device a plugin reports as a block: its state, name, the plugin, and its first readings. */
function PluginBlock({ row, status, stale }: { row: PluginDeviceRow; status: PluginDeviceStatus; stale: boolean }) {
  const name = row.device.name || row.device.id;
  const readings = deviceFields({ ...row.device, entities: row.device.entities.filter((e) => e.id !== 'status' && e.id !== 'error') }).slice(
    0,
    blockReadings,
  );
  return (
    <a
      href={pluginDeviceHash(row.plugin.name, row.device.id)}
      className={status.as === 'online' ? 'dev-block' : 'dev-block dev-block-off'}
      aria-label={`${name}, ${stale ? 'last known ' : ''}${pluginStatusWord(status)}`}
    >
      <span className="dev-block-head">
        <PluginStatus status={status} label={row.label} stale={stale} />
      </span>
      <span className="dev-block-name">{name}</span>
      <span className="pins">
        <Pin label="From" value={row.label} />
        {readings.map((f, i) => (
          <Pin key={i} label={f.label} value={show(f.value, f.format).text} />
        ))}
      </span>
    </a>
  );
}
