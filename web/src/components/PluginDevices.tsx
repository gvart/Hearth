import { classLabel } from '../actionclass.ts';
import { useMemo, useState } from 'react';
import {
  usePlugins,
  type Plugin,
  type PluginCommandSpec,
  type PluginDevice,
  type PluginState,
  type PolicyDecision,
} from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import {
  actionApplies,
  commandLabels,
  deviceFields,
  deviceRows,
  parseUI,
  pluginDeviceHash,
  show,
  type PluginUI,
} from '../pluginui.ts';
import { connectHash } from '../connect.ts';
import { PluginCommandDialog } from './PluginCommandDialog.tsx';
import { Alert, Button, StatusIndicator, Table, type StatusType, type TableColumn } from './ui/index.tsx';
import './PluginDevices.css';

const stateLabels: Record<PluginState, string> = {
  running: 'Running',
  starting: 'Starting',
  restarting: 'Restarting',
  stopped: 'Stopped',
};

const stateType: Record<PluginState, StatusType> = {
  running: 'success',
  starting: 'in-progress',
  restarting: 'in-progress',
  stopped: 'stopped',
};

const toneDot = {
  ok: 'dot-online',
  warn: 'dot-warn',
  error: 'dot-error',
  off: 'dot-off',
  unknown: 'dot-unknown',
} as const;

/** A device's entities as it reads: "State ● Off · Switched 29/11/2026, 14:04", times in local time. */
function DeviceState({ device }: { device: PluginDevice }) {
  const fields = deviceFields(device);
  if (fields.length === 0) {
    return <span className="muted">—</span>;
  }
  return (
    <span className="plugin-device-state">
      {fields.map((f, i) => {
        const shown = show(f.value, f.format);
        return (
          <span key={i} className="plugin-device-field">
            <span className="muted">{f.label}</span>{' '}
            {shown.tone ? <span className={`dot ${toneDot[shown.tone]}`} aria-hidden="true" /> : null}
            {shown.text}
          </span>
        );
      })}
    </span>
  );
}

/** What a plugin is called, and its ui, from its declared views: its package name until they load. */
function usePluginUIs(): Map<string, PluginUI> {
  const views = usePluginViews();
  return useMemo(
    () => new Map((views.data?.plugins ?? []).map((v) => [v.name, parseUI(v.ui, v.name, v.commands)])),
    [views.data],
  );
}

/** A row of the table: a plugin's device, or the plugin itself when it reports none. */
interface Row {
  plugin: Plugin;
  device?: PluginDevice;
}

interface Picked {
  plugin: Plugin;
  device?: PluginDevice;
  command: PluginCommandSpec;
}

/**
 * The devices and entities the hub's exec plugins report, with the commands
 * each plugin declares. Renders nothing when the hub runs no plugins.
 */
export function PluginDevices() {
  const q = usePlugins();
  const uis = usePluginUIs();
  const [picked, setPicked] = useState<Picked>();
  const data = q.data;
  const views = usePluginViews();
  const viewOf = (name: string) => views.data?.plugins.find((v) => v.name === name);
  if (q.isError) {
    return (
      <section className="unmanaged" aria-labelledby="plugins-title">
        <div className="section-head">
          <h2 id="plugins-title">From plugins</h2>
        </div>
        <div className="error-box" role="alert">
          Could not load plugins: {q.error.message}
        </div>
      </section>
    );
  }
  if (!data || data.plugins.length === 0) {
    return null;
  }
  // Device sources are the plugins that report devices; a notifier or a language model is not one.
  const sources = data.plugins.filter((p) => {
    const kinds = viewOf(p.name)?.kinds ?? [];
    return p.devices.length > 0 || !(kinds.includes('notifier') || kinds.includes('llm'));
  });
  // A plugin that needs settings and has no instance reports nothing: one line, not a row.
  const unset = sources.filter((p) => {
    const v = viewOf(p.name);
    return p.devices.length === 0 && v?.settings === true && v.configured === 0;
  });
  const rows: Row[] = sources.flatMap((p) => p.devices.map((d) => ({ plugin: p, device: d })));
  const devices = rows.length;
  const decisionOf = (c: PluginCommandSpec): PolicyDecision => data.decisions[c.class];

  const columns: TableColumn<Row>[] = [
    {
      id: 'name',
      header: 'Name',
      alwaysVisible: true,
      sortingField: (r) => (r.device?.name ?? r.device?.id ?? '').toLowerCase(),
      cell: ({ plugin, device }) =>
        device ? (
          <span className="name-cell">
            <a className="name" href={pluginDeviceHash(plugin.name, device.id)}>
              {device.name || device.id}
            </a>
            {device.kind ? <span className="badge badge-quiet">{device.kind}</span> : null}
          </span>
        ) : null,
    },
    {
      id: 'plugin',
      header: 'Plugin',
      sortingField: (r) => uis.get(r.plugin.name)?.nav.label ?? r.plugin.name,
      cell: ({ plugin }) => {
        const ui = uis.get(plugin.name);
        return (
          <span title={`${plugin.name} ${plugin.version}`}>
            {ui ? ui.nav.label : <span className="mono">{plugin.name}</span>} <span className="muted small">
              <StatusIndicator type={stateType[plugin.state]}>{stateLabels[plugin.state]}</StatusIndicator>
            </span>
          </span>
        );
      },
    },
    {
      id: 'state',
      header: 'State',
      cell: ({ device }) => (device ? <DeviceState device={device} /> : <span className="muted">—</span>),
    },
    {
      id: 'actions',
      header: 'Actions',
      alwaysVisible: true,
      cell: ({ plugin, device }) => {
        const ui = uis.get(plugin.name);
        const labels = commandLabels(ui ?? { nav: { label: plugin.name }, pages: [], panels: [], problems: [] }, plugin.commands);
        // The command's own when, from the ui: Turn on only on a lamp that is off.
        const actions = ui
          ? [...ui.pages.flatMap((p) => p.sections), ...ui.panels.flatMap((p) => p.sections)].flatMap((s) =>
              s.type === 'table' ? s.rowActions : s.type === 'card' ? s.actions : [],
            )
          : [];
        const row = device ? deviceRows([device])[0] : undefined;
        // A plugin whose ui names its actions shows those only: a read command behind a view is not a button.
        const shownCommands = plugin.commands.filter((c) => {
          const a = actions.find((x) => x.command === c.name);
          return a ? actionApplies(a, row) : actions.length === 0;
        });
        return shownCommands.length > 0 ? (
          <span className="plugin-commands">
            {shownCommands.map((c) => {
              const decision = decisionOf(c);
              const title =
                decision === 'deny'
                  ? `Policy denies ${classLabel(c.class).toLowerCase()} plugin commands`
                  : `${c.description ?? c.name} (${classLabel(c.class)}${decision === 'confirm' ? ', needs approval' : ''})`;
              return (
                <Button
                  key={c.name}
                  variant="ghost"
                  small
                  className={c.class === 'dangerous' ? 'btn-danger-ghost' : undefined}
                  title={title}
                  aria-label={`${labels[c.name] ?? c.name}${device ? `: ${device.name || device.id}` : ''}. ${title}`}
                  disabledReason={decision === 'deny' ? title : undefined}
                  onClick={() => {
                    setPicked({ plugin, device, command: c });
                  }}
                >
                  {labels[c.name] ?? c.name}
                  {decision === 'confirm' ? <span className="badge badge-quiet">approval</span> : null}
                </Button>
              );
            })}
          </span>
        ) : (
          <span className="muted">—</span>
        );
      },
    },
  ];

  return (
    <section className="unmanaged" aria-labelledby="plugins-title">
      <div className="section-head">
        <h2 id="plugins-title">From plugins</h2>
        <p className="muted">
          {String(devices)} {devices === 1 ? 'device' : 'devices'} from {String(sources.length - unset.length)}{' '}
          {sources.length - unset.length === 1 ? 'plugin' : 'plugins'}
        </p>
      </div>
      {unset.map((p) => (
        <p key={p.name} className="muted">
          {uis.get(p.name)?.nav.label ?? p.name} is not set up yet: <a href={connectHash()}>Set up</a>
        </p>
      ))}
      {sources
        .filter((p) => p.state !== 'running' && p.error)
        .map((p) => (
          <Alert key={p.name} type="error">
            Plugin {p.name} is {p.state}: {p.error}
          </Alert>
        ))}
      <Table<Row>
        label="Devices from plugins"
        items={rows}
        columns={columns}
        rowKey={(r) => `${r.plugin.name}/${r.device?.id ?? ''}`}
        filterText={(r) => `${r.device?.name ?? ''} ${r.device?.id ?? ''} ${r.plugin.name}`}
        filterPlaceholder="Find a device"
        preferencesKey="plugin-devices"
        empty={<p className="muted small">No plugin reports a device yet.</p>}
      />
      {picked ? (
        <PluginCommandDialog
          plugin={picked.plugin}
          device={picked.device}
          command={picked.command}
          decision={decisionOf(picked.command)}
          onClose={() => {
            setPicked(undefined);
          }}
        />
      ) : null}
    </section>
  );
}
