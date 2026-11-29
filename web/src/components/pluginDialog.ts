// What Settings → Plugins can have open over its tabs: one dialog or sheet at a time.

import type { DropIn, InstalledPlugin, PluginIndex, RegistryEntry } from '../api/pluginregistry.ts';

export type PluginDialog =
  /** Install what an index offers. */
  | { kind: 'install'; entry: RegistryEntry }
  /** Ask for a GitHub repo and tag, then review its release. */
  | { kind: 'github' }
  /** Review a release the repo URL form named. */
  | { kind: 'repo'; repo: string }
  /** Enable a drop-in. */
  | { kind: 'enable'; dropin: DropIn }
  /** An update, to the version picked first; available lists the others. A changed drop-in is approved again. */
  | { kind: 'update'; plugin: InstalledPlugin; version: string; available?: RegistryEntry }
  | { kind: 'settings'; plugin: InstalledPlugin }
  /** What an installed plugin is, with its settings and, apart, its removal. */
  | { kind: 'details'; plugin: InstalledPlugin }
  | { kind: 'remove'; plugin: InstalledPlugin }
  | { kind: 'addIndex' }
  | { kind: 'removeIndex'; index: PluginIndex };

export type OpenDialog = (d: PluginDialog | undefined) => void;
