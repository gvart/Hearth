// The devices the hub's plugins report, as rows of the Devices table (its Source filter says
// "Plugin"), with the commands each plugin declares for the table's row actions, and the notes above
// the table: a plugin not set up yet, a plugin that failed. A device's state is plugindevicestatus.ts;
// its readings are on its own page.

import { classLabel } from '../actionclass.ts';
import type { PolicyClass, PolicyDecision } from '../api/plugins.ts';
import { actionApplies, commandLabels, deviceRows, type PluginUI } from '../pluginui.ts';
import type { PickedCommand, PluginDeviceRow, PluginDevices } from './pluginDeviceRows.ts';
import { connectHash } from '../connect.ts';
import { pluginDeviceStatus } from '../plugindevicestatus.ts';
import { Alert, Button } from './ui/index.tsx';
import './PluginDevices.css';

/** The lines above the Devices table about plugins: one not set up yet, one that failed, one that cannot be read. */
export function PluginDeviceNotes({ unset, failing, error }: Pick<PluginDevices, 'unset' | 'failing' | 'error'>) {
  return (
    <>
      {error ? <Alert type="error">Could not load the devices plugins report: {error.message}</Alert> : null}
      {unset.map((p) => (
        <p key={p.name} className="muted small">
          {p.label} is not set up yet: <a href={connectHash()}>Set up</a>
        </p>
      ))}
      {failing.map((p) => (
        <Alert key={p.name} type="error">
          Plugin {p.name} is {p.state}: {p.error}
        </Alert>
      ))}
    </>
  );
}

/**
 * The commands of a plugin's device, as buttons of the table's row actions. The command's own
 * when, from the ui, applies (Turn on only on a lamp that is off); a plugin whose ui names its
 * actions shows those only.
 */
export function PluginDeviceCommands({
  row,
  ui,
  decisions,
  onPick,
}: {
  row: PluginDeviceRow;
  ui: PluginUI | undefined;
  decisions: Record<PolicyClass, PolicyDecision> | undefined;
  onPick: (p: PickedCommand) => void;
}) {
  const { plugin, device } = row;
  const labels = commandLabels(ui ?? { nav: { label: plugin.name }, pages: [], panels: [], problems: [] }, plugin.commands);
  const actions = ui
    ? [...ui.pages.flatMap((p) => p.sections), ...ui.panels.flatMap((p) => p.sections)].flatMap((s) =>
        s.type === 'table' ? s.rowActions : s.type === 'card' ? s.actions : [],
      )
    : [];
  const values = deviceRows([device])[0];
  const shown = plugin.commands.filter((c) => {
    const a = actions.find((x) => x.command === c.name);
    return a ? actionApplies(a, values) : actions.length === 0;
  });
  if (shown.length === 0) {
    return null;
  }
  // A device its plugin says is down (or cannot read) would not get the command: it is off, and says why.
  const status = pluginDeviceStatus(device, plugin);
  const down = status.as === 'offline' ? `${device.name || device.id} is ${status.label.toLowerCase()}: a command would not reach it.` : undefined;
  return (
    <>
      {shown.map((c) => {
        const decision = decisions?.[c.class] ?? 'deny';
        const title =
          decision === 'deny'
            ? `Policy denies ${classLabel(c.class).toLowerCase()} plugin commands`
            : `${c.description ?? c.name} (${classLabel(c.class)}${decision === 'confirm' ? ', needs approval' : ''})`;
        return (
          <Button
            key={c.name}
            small
            className={c.class === 'dangerous' ? 'btn-danger-ghost' : undefined}
            title={title}
            aria-label={`${labels[c.name] ?? c.name}: ${device.name || device.id}. ${title}`}
            disabledReason={decision === 'deny' ? title : down}
            onClick={() => {
              onPick({ plugin, device, command: c });
            }}
          >
            {labels[c.name] ?? c.name}
            {decision === 'confirm' ? <span className="badge badge-quiet">approval</span> : null}
          </Button>
        );
      })}
    </>
  );
}
