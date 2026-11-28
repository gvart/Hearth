// Typed client and hooks for the plugin registry (/api/v1/plugin-registry):
// the WASM plugins a signed index offers and those installed on this hub.
// Installing, updating and changing settings are dangerous: they ask for the password again (reauth.ts).
// Each confirms the digest review answered, so the hub installs only what the dialog showed.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { request } from './client.ts';
import type { PluginCommandSpec, PolicyDecision } from './plugins.ts';
import { useWithReauth } from './reauth.ts';

/** A plugin as the index offers it, or as installed. */
export interface RegistryEntry {
  name: string;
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
  /** A newer version the index offers; never an older one. */
  update?: RegistryEntry;
  /** Why the hub does not run it. */
  error?: string;
}

export interface PluginRegistry {
  /** False without a configured index; installed plugins are still listed. */
  enabled: boolean;
  source?: string;
  /** The ids of the trusted index keys. */
  keys: string[];
  installed: InstalledPlugin[];
  /** The newest version of each plugin the index offers. */
  available: RegistryEntry[];
  /** Why the index could not be read or trusted. */
  index_error?: string;
  decisions: Record<'install' | 'update' | 'remove' | 'settings', PolicyDecision>;
}

/** What the caller reviewed: the hub refuses if the signed index now says otherwise. */
export interface RegistryChange {
  name: string;
  version: string;
  sha256: string;
  digest: string;
  allow_downgrade?: boolean;
  settings?: RegistrySettings;
}

/** What to review: an install, an update (to version, the newest if empty) or a settings change. */
export interface RegistryReviewRequest {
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
  previous_version?: string;
  downgrade: boolean;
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

function useChange(path: 'install' | 'update') {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: (c: RegistryChange) => withReauth(() => request<RegistryEntry>('POST', `/plugin-registry/${path}`, c)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ['plugins'] });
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
    },
  });
}

export function useRemoveRegistryPlugin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => request<undefined>('DELETE', `/plugin-registry/${encodeURIComponent(name)}`),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ['plugins'] });
    },
  });
}
