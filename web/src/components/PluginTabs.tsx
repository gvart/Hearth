import { navPage, pluginTabs, pluginsHash, type PluginTab } from '../nav.ts';
import { Tabs } from './ui/index.tsx';

const labels: Record<PluginTab, string> = {
  installed: 'Installed',
  browse: 'Browse',
  sources: 'Sources',
  dropins: 'Drop-ins',
};

/** Settings, Plugins: what the hub runs (installed, browse, sources, drop-ins), and the plugins sent to devices. */
export function PluginTabs({ current }: { current: PluginTab | 'deviceplugins' }) {
  const items = [
    ...pluginTabs.map((t) => ({ href: pluginsHash(t), label: labels[t], current: t === current })),
    { href: navPage('deviceplugins').hash, label: 'Device plugins', current: current === 'deviceplugins' },
  ];
  return <Tabs label="Plugins" items={items} />;
}
