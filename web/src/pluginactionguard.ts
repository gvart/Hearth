// When a plugin's command cannot be sent: the plugin itself cannot act. Only the plugin's own state
// and the health of the connection (instance) the command goes to count, never the status a row or a
// device reports of itself. A command goes to the plugin's API, not to the thing in the row: a
// stopped Proxmox guest must still take Start, a plug that is off must still take Turn on. Kept
// apart from the components so node --test can check it (web/test/collections.test.mjs).

export interface PluginActState {
  /** The plugin's runtime state: running, stopped, starting... */
  state?: string;
  instances?: { id: string; health?: { status: string; error?: string } }[];
}

/**
 * Why a command of plugin cannot be sent to its connection instance now, or undefined when it can.
 * label names the plugin in the reason ("Pi-hole").
 */
export function pluginCannotAct(plugin: PluginActState | undefined, instance: string | undefined, label: string): string | undefined {
  if (!plugin) {
    // Loading, or the hub is out of reach: nothing says it is stopped.
    return `${label}'s state isn't known yet: wait for it before sending a command.`;
  }
  if (plugin.state !== 'running') {
    return `${label} is ${plugin.state ?? 'not running'}: start it before sending a command.`;
  }
  const health = instance === undefined ? undefined : plugin.instances?.find((i) => i.id === instance)?.health;
  if (health?.status === 'error') {
    return `${label} cannot reach ${instance === undefined || instance === '' ? 'its connection' : instance}: a command would not get through. Check its settings.`;
  }
  return undefined;
}
