import { navPage, type Page } from '../nav.ts';
import { Tabs } from './ui/index.tsx';

/** Settings, Plugins holds two pages: the hub's WASM plugins and the exec plugins sent to devices. */
export function PluginTabs({ current }: { current: Extract<Page, 'plugins' | 'deviceplugins'> }) {
  const items = (['plugins', 'deviceplugins'] as const).map((id) => ({
    href: navPage(id).hash,
    label: id === 'plugins' ? 'Hub plugins' : 'Device plugins',
    current: id === current,
  }));
  return <Tabs label="Plugins" items={items} />;
}
