// The devices the hub's plugins report, for the Devices table (PluginDevices.tsx draws their parts).

import { useMemo } from 'react';
import { usePlugins, type Plugin, type PluginCommandSpec, type PluginDevice } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { parseUI, type PluginUI } from '../pluginui.ts';

/** A device a plugin reports, with what the Devices table shows of the plugin. */
export interface PluginDeviceRow {
  plugin: Plugin;
  device: PluginDevice;
  /** What the plugin is called: its ui's name, else its package name. */
  label: string;
}

/** A command a plugin declares, picked for a device. */
export interface PickedCommand {
  plugin: Plugin;
  device: PluginDevice;
  command: PluginCommandSpec;
}

/**
 * The devices the hub's plugins report, the plugins that need setting up first, and those that
 * failed. A notifier or a language model is not a device source.
 */
export function usePluginDevices() {
  const q = usePlugins();
  const views = usePluginViews();
  return useMemo(() => {
    const uis = new Map<string, PluginUI>((views.data?.plugins ?? []).map((v) => [v.name, parseUI(v.ui, v.name, v.commands)]));
    const viewOf = (name: string) => views.data?.plugins.find((v) => v.name === name);
    const plugins = q.data?.plugins ?? [];
    const sources = plugins.filter((p) => {
      const kinds = viewOf(p.name)?.kinds ?? [];
      return p.devices.length > 0 || !(kinds.includes('notifier') || kinds.includes('llm'));
    });
    // A plugin that needs settings and has no connection reports nothing: one line, not a row.
    const unset = sources.filter((p) => {
      const v = viewOf(p.name);
      return p.devices.length === 0 && v?.settings === true && v.configured === 0;
    });
    const label = (p: Plugin) => uis.get(p.name)?.nav.label ?? p.name;
    const rows: PluginDeviceRow[] = sources.flatMap((p) => p.devices.map((device) => ({ plugin: p, device, label: label(p) })));
    return {
      rows,
      unset: unset.map((p) => ({ name: p.name, label: label(p) })),
      failing: sources.filter((p) => p.state !== 'running' && p.error),
      uis,
      decisions: q.data?.decisions,
      error: q.isError ? q.error : undefined,
    };
  }, [q.data, q.isError, q.error, views.data]);
}

export type PluginDevices = ReturnType<typeof usePluginDevices>;
