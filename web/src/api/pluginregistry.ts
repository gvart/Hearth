// Typed client and hooks for the plugin registry (/api/v1/plugin-registry):
// the WASM plugins a signed index offers and those installed on this hub.
// Installing, updating and changing settings are dangerous: they ask for the password again (reauth.ts).
// Each confirms the digest review answered, so the hub installs only what the dialog showed.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { SettingsSchema } from '../pluginsettingsform.ts';
import { request } from './client.ts';
import type { PluginCommandSpec, PolicyDecision } from './plugins.ts';
import { useWithReauth } from './reauth.ts';

/** Where a plugin comes from decides how far it is trusted: the hub records it, a manifest cannot claim one. */
export type Tier = 'official' | 'community' | 'custom';

/** How it was installed: from an index, a GitHub release, or a drop-in directory of plugins.d. */
export type SourceKind = 'index' | 'repo' | 'dropin';

/** A plugin as a source offers it, or as installed. */
export interface RegistryEntry {
  name: string;
  /** What its ui calls it, such as Pi-hole: the UI names it by this, by name when absent (pluginLabel). */
  label?: string;
  version: string;
  description?: string;
  author?: string;
  homepage?: string;
  license?: string;
  runtime: string;
  sha256: string;
  /** Names the whole entry, grants included: an install or update confirms it. */
  digest: string;
  /** Its memory cap, in MiB. */
  memory: number;
  capabilities: string[];
  commands: PluginCommandSpec[];
  /** The hosts it may reach over HTTP: its only access outside its sandbox. */
  http_allow: string[];
  /** What it is started with. */
  args: string[];
  /** Every version the index lists, newest first: on an available entry only. */
  versions?: string[];
  tier: Tier;
  kind: SourceKind;
  /** The index offering it (its name), for kind index. */
  index?: string;
  /** A GitHub release's repo, numeric id and tag. */
  repo?: string;
  repo_id?: number;
  tag?: string;
  /** Its permission atoms (plugin-ecosystem.md §3), such as net:setting:relay or inventory:write. */
  permissions?: string[];
  /** The hub's rating of those permissions, with its reasons. */
  risk?: HubRisk;
  /** The settings of an instance (manifest 2), for the titles of the fields that grant a host. */
  settings_schema?: SettingsSchema;
  /** The names of its secret fields. */
  secret_fields?: string[];
  /** It only shows how plugins work: never suggested. */
  example?: boolean;
  /**
   * Why an official plugin of this release cannot be turned on: it ships in the plugins archive,
   * which this hub does not have (or refused). Install it next to the hub (docs/plugins.md).
   */
  unavailable?: string;
}

/** How much a plugin may do, as the hub rates it: never computed by the UI. */
export interface HubRisk {
  level: 'low' | 'medium' | 'high';
  reasons: string[];
}

/** The operator's settings of a plugin: args, and hosts added to or dropped from the index's. */
export interface RegistrySettings {
  /** Replace the index's args when set; empty runs it with none. */
  args?: string[];
  add_hosts?: string[];
  drop_hosts?: string[];
}

/** An installed plugin: its entry is the one it runs, its settings applied. */
export interface InstalledPlugin extends RegistryEntry {
  settings: RegistrySettings;
  /** The hosts its index entry grants. */
  index_http_allow: string[];
  source: string;
  installed_at: string;
  installed_by: string;
  /** Why an index withdrew it: it is stopped and never runs again. */
  revoked?: string;
  /** A newer version the index offers; never an older one. */
  update?: RegistryEntry;
  /** Why the hub does not run it. */
  error?: string;
}

/** An index the hub reads. */
export interface PluginIndex {
  /** Names it in DELETE .../indexes/{id}. */
  id: string;
  /** What an install names: official, community, or its location. */
  name: string;
  url: string;
  tier: Tier;
  /** Compiled in: it cannot be removed. */
  builtin: boolean;
  /** The ids of its trusted keys. */
  keys: string[];
  serial?: number;
  /** How many plugins it lists. */
  plugins: number;
  /** Set for an index read but expired: nothing new installs from it. */
  warning?: string;
  /** Why it could not be read or trusted. */
  error?: string;
  /** A built-in index its publisher has not published yet: nothing to read, not an error. */
  unpublished?: boolean;
  added_by?: string;
}

/** A directory of <data-dir>/plugins.d. */
export interface DropIn {
  name: string;
  version?: string;
  /** Its manifest's description (manifest 2). */
  description?: string;
  dir: string;
  runtime?: string;
  digest?: string;
  program_sha256?: string;
  /** Installed. */
  enabled: boolean;
  /** Installed, and its files changed on disk since. */
  changed: boolean;
  /** Why it cannot be enabled. */
  error?: string;
}

export interface PluginRegistry {
  /** False without any index; installed plugins, repos and drop-ins still work. */
  enabled: boolean;
  source?: string;
  /** The ids of every index's trusted keys. */
  keys: string[];
  indexes: PluginIndex[];
  installed: InstalledPlugin[];
  /** The newest version of each plugin each index offers. */
  available: RegistryEntry[];
  dropins: DropIn[];
  /** Why an index could not be read or trusted. */
  index_error?: string;
  decisions: Record<'install' | 'update' | 'remove' | 'settings' | 'index_add' | 'index_remove', PolicyDecision>;
}

/** Where a change comes from: an index (its name), a GitHub release (github.com/owner/repo[@tag]) or a drop-in. */
export interface ChangeSource {
  index?: string;
  repo?: string;
  dropin?: boolean;
}

/** What the caller reviewed: the hub refuses if the signed index now says otherwise. */
export interface RegistryChange extends ChangeSource {
  name: string;
  version: string;
  sha256: string;
  digest: string;
  allow_downgrade?: boolean;
  settings?: RegistrySettings;
}

/** What to review: an install, an update (to version, the newest if empty) or a settings change. */
export interface RegistryReviewRequest extends ChangeSource {
  action: 'install' | 'update' | 'settings';
  name: string;
  version?: string;
  allow_downgrade?: boolean;
  settings: RegistrySettings;
}

/** What a change would run, and the digest that confirms it. */
export interface RegistryReview {
  /** The entry with the settings applied; its digest confirms the change. */
  entry: RegistryEntry;
  /** The settings, as the hub normalized them. */
  settings: RegistrySettings;
  index_http_allow: string[];
  added_hosts: string[];
  dropped_hosts: string[];
  /** The index's name, the repo or the drop-in's directory. */
  source: string;
  previous_version?: string;
  downgrade: boolean;
  /** The atoms the change grants that the release installed does not (every atom of an install). */
  permissions_added?: string[];
}

export interface RegistrySettingsChange {
  name: string;
  sha256: string;
  digest: string;
  settings: RegistrySettings;
}

const key = ['plugin-registry'] as const;

export function usePluginRegistry() {
  return useQuery({ queryKey: key, queryFn: () => request<PluginRegistry>('GET', '/plugin-registry'), retry: false });
}

/** Reads the registry again: the hub scans plugins.d and the indexes as it answers. */
export function useReloadPluginRegistry() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: key });
}

function useChange(path: 'install' | 'update') {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (c: RegistryChange) => withReauth(() => request<RegistryEntry>('POST', `/plugin-registry/${path}`, c)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ['plugins'] });
      // Its pages, its nav entry and its Platforms card come from the views.
      void qc.invalidateQueries({ queryKey: ['plugin-views'] });
    },
  });
}

export const useInstallRegistryPlugin = () => useChange('install');
export const useUpdateRegistryPlugin = () => useChange('update');

/** What req would run; refetched whenever req changes, so a stale review is never confirmed. */
export function useRegistryReview(req: RegistryReviewRequest | undefined) {
  return useQuery({
    queryKey: ['plugin-registry-review', req],
    queryFn: () => request<RegistryReview>('POST', '/plugin-registry/review', req),
    enabled: req !== undefined,
    retry: false,
    staleTime: Infinity,
  });
}

export function useRegistrySettings() {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (c: RegistrySettingsChange) =>
      withReauth(() => request<RegistryEntry>('POST', '/plugin-registry/settings', c)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ['plugins'] });
      // Its pages, its nav entry and its Platforms card come from the views.
      void qc.invalidateQueries({ queryKey: ['plugin-views'] });
    },
  });
}

export function useRemoveRegistryPlugin() {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (name: string) =>
      withReauth(() => request<undefined>('DELETE', `/plugin-registry/${encodeURIComponent(name)}`)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ['plugins'] });
      // Its pages, its nav entry and its Platforms card come from the views.
      void qc.invalidateQueries({ queryKey: ['plugin-views'] });
    },
  });
}

/** Adds an index: its location (an https URL or an absolute file path) and the keys that sign it. */
export interface AddIndexRequest {
  url: string;
  keys: string[];
}

export function useAddPluginIndex() {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (r: AddIndexRequest) => withReauth(() => request<PluginIndex>('POST', '/plugin-registry/indexes', r)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
    },
  });
}

export function useRemovePluginIndex() {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (id: string) =>
      withReauth(() => request<undefined>('DELETE', `/plugin-registry/indexes/${encodeURIComponent(id)}`)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
    },
  });
}
