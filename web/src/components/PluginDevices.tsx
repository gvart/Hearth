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
import { PluginCommandDialog } from './PluginCommandDialog.tsx';
import './PluginDevices.css';

const stateLabels: Record<PluginState, string> = {
  running: 'Running',
  starting: 'Starting',
  restarting: 'Restarting',
  stopped: 'Stopped',
};

function stateDot(s: PluginState) {
  if (s === 'running') {
    return 'dot dot-online';
  }
  return s === 'stopped' ? 'dot dot-offline' : 'dot dot-unknown';
}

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
  const rows: Row[] = data.plugins.flatMap((p) =>
    p.devices.length > 0 ? p.devices.map((d) => ({ plugin: p, device: d })) : [{ plugin: p }],
  );
  const devices = data.plugins.reduce((n, p) => n + p.devices.length, 0);
  const decisionOf = (c: PluginCommandSpec): PolicyDecision => data.decisions[c.class];

  return (
    <section className="unmanaged" aria-labelledby="plugins-title">
      <div className="section-head">
        <h2 id="plugins-title">From plugins</h2>
        <p className="muted">
          {String(devices)} {devices === 1 ? 'device' : 'devices'} from {String(data.plugins.length)}{' '}
          {data.plugins.length === 1 ? 'plugin' : 'plugins'}
        </p>
      </div>
      {data.plugins
        .filter((p) => p.state !== 'running' && p.error)
        .map((p) => (
          <div key={p.name} className="error-box" role="alert">
            Plugin {p.name} is {p.state}: {p.error}
          </div>
        ))}
      <div className="table-wrap">
        <table className="devices network plugin-devices">
          <thead>
            <tr>
              <th>Name</th>
              <th>Plugin</th>
              <th>State</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {rows.map(({ plugin, device }) => {
              const ui = uis.get(plugin.name);
              const labels = ui
                ? commandLabels(ui, plugin.commands)
                : commandLabels(
                    {
                      nav: { label: plugin.name },
                      pages: [],
                      panels: [],
                      problems: [],
                    },
                    plugin.commands,
                  );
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
              return (
                <tr
                  key={`${plugin.name}/${device?.id ?? ''}`}
                  aria-label={`${device ? device.name || device.id : plugin.name}, plugin ${stateLabels[plugin.state]}`}
                >
                  <td>
                    <span className="name-cell">
                      <span
                        className={stateDot(plugin.state)}
                        role="img"
                        aria-label={stateLabels[plugin.state]}
                        title={`Plugin ${stateLabels[plugin.state].toLowerCase()}`}
                      />
                      {device ? (
                        <>
                          <a className="name" href={pluginDeviceHash(plugin.name, device.id)}>
                            {device.name || device.id}
                          </a>
                          {device.kind ? <span className="badge badge-quiet">{device.kind}</span> : null}
                        </>
                      ) : (
                        <span className="muted">No devices reported</span>
                      )}
                    </span>
                  </td>
                  <td title={`${plugin.name} ${plugin.version}`}>
                    {ui ? ui.nav.label : <span className="mono">{plugin.name}</span>}
                  </td>
                  <td>{device ? <DeviceState device={device} /> : <span className="muted">—</span>}</td>
                  <td>
                    {shownCommands.length > 0 ? (
                      <span className="plugin-commands">
                        {shownCommands.map((c) => {
                          const decision = decisionOf(c);
                          const title =
                            decision === 'deny'
                              ? `Policy denies ${classLabel(c.class).toLowerCase()} plugin commands`
                              : `${c.description ?? c.name} (${classLabel(c.class)}${decision === 'confirm' ? ', needs approval' : ''})`;
                          return (
                            <button
                              key={c.name}
                              className={`btn btn-ghost btn-small${c.class === 'dangerous' ? ' btn-danger-ghost' : ''}`}
                              type="button"
                              title={title}
                              aria-label={`${labels[c.name] ?? c.name}${device ? `: ${device.name || device.id}` : ''}. ${title}`}
                              disabled={decision === 'deny'}
                              onClick={() => {
                                setPicked({ plugin, device, command: c });
                              }}
                            >
                              {labels[c.name] ?? c.name}
                              {decision === 'confirm' ? <span className="badge badge-quiet">approval</span> : null}
                              {decision === 'deny' ? <span className="badge badge-quiet">denied</span> : null}
                            </button>
                          );
                        })}
                      </span>
                    ) : (
                      <span className="muted">—</span>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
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
