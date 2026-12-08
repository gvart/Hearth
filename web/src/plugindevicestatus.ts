// The one state of a device a plugin reports, for the Devices table's Status column and its blocks:
// read from the device's own status entity, else from the last read of its instance, else from the
// plugin. Its readings stay on the device's page. Kept apart from the components so node --test can
// check it (web/test/collections.test.mjs).

import type { Plugin, PluginDevice } from './api/plugins.ts';
import { plain, statusOf } from './pluginui.ts';

export interface PluginDeviceStatus {
  type: 'success' | 'warning' | 'error' | 'stopped' | 'info';
  label: string;
  /** What went wrong, as the plugin said it: shown clipped, in full on hover. */
  error?: string;
  /** The hub's status word it counts as, for the Status filter and the sort; none when nothing says. */
  as?: 'online' | 'offline';
}

const typeOf = { ok: 'success', warn: 'warning', error: 'error', off: 'stopped', unknown: 'info' } as const;

function word(v: string): string {
  const s = plain(v, 40);
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** The state of a plugin's device; never Online without the plugin saying so. */
export function pluginDeviceStatus(device: PluginDevice, plugin: Pick<Plugin, 'state' | 'instances'>): PluginDeviceStatus {
  const errEntity = device.entities.find((e) => e.id === 'error');
  const error = typeof errEntity?.state === 'string' && errEntity.state.trim() !== '' ? plain(errEntity.state, 500) : undefined;
  const status = device.entities.find((e) => e.id === 'status') ?? device.entities.find((e) => e.kind === 'status');
  if (status && typeof status.state === 'string' && status.state.trim() !== '') {
    const tone = statusOf(status.state);
    if (error && (tone === 'ok' || tone === 'unknown')) {
      return { type: 'error', label: 'Error', error, as: 'offline' };
    }
    const as = tone === 'ok' || tone === 'warn' ? 'online' : tone === 'error' || tone === 'off' ? 'offline' : undefined;
    return { type: error ? 'error' : typeOf[tone], label: word(status.state), error, as };
  }
  const ready = device.entities.find((e) => e.id === 'ready' && typeof e.state === 'boolean');
  if (ready) {
    return ready.state ? { type: 'success', label: 'Ready', error, as: 'online' } : { type: 'error', label: 'Not ready', error, as: 'offline' };
  }
  if (error) {
    return { type: 'error', label: 'Error', error, as: 'offline' };
  }
  if (plugin.state !== 'running') {
    return { type: 'stopped', label: 'Plugin stopped', as: 'offline' };
  }
  const health = plugin.instances?.find((i) => i.id === device.instance)?.health;
  if (health?.status === 'error') {
    return { type: 'error', label: 'Error', error: health.error ? plain(health.error, 500) : undefined, as: 'offline' };
  }
  return { type: 'info', label: 'No status' };
}
