// Typed client and hooks for the hub's exec plugins (/api/v1/plugins).

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { needsPassword } from '../plugincommands.ts';
import { request } from './client.ts';
import { useWithReauth } from './reauth.ts';

export type PolicyClass = 'read' | 'safe' | 'dangerous';

/** What policy decides now for a command of a class: it runs, is held for approval, or is refused. */
export type PolicyDecision = 'allow' | 'confirm' | 'deny';

export interface PluginCommandSpec {
  name: string;
  /** The class the plugin's manifest declares: the hub decides on it, never the caller. */
  class: PolicyClass;
  description?: string;
  /** How long the hub waits for it, as a Go duration (10m), when not its 30 s. */
  timeout?: string;
}

export interface PluginEntity {
  id: string;
  name: string;
  kind?: string;
  unit?: string;
  /** The entity's last state: any JSON value, null if none yet. */
  state: unknown;
}

export interface PluginDevice {
  id: string;
  name: string;
  kind?: string;
  /** The instance (connection) that reports it, once the hub says; absent until then. */
  instance?: string;
  entities: PluginEntity[];
}

export type PluginState = 'starting' | 'running' | 'restarting' | 'stopped';

/** What the last read of an instance (one with no device and no args) was answered: error when it failed or its data named an error. */
export interface InstanceHealth {
  status: 'ok' | 'error';
  error?: string;
  command: string;
  at: string;
}

export interface Plugin {
  name: string;
  version: string;
  state: PluginState;
  error?: string;
  restarts: number;
  started_at: string | null;
  capabilities: string[];
  commands: PluginCommandSpec[];
  devices: PluginDevice[];
  /** A protocol 2 plugin's instances, each with the master that runs it, and its health once a read of it was answered. */
  instances?: { id: string; master?: string; here?: boolean; health?: InstanceHealth }[];
  stderr: string[];
}

/** An official plugin that comes with the hub and is not turned on yet: turning it on needs no download. */
export interface SuggestedPlugin {
  name: string;
  /** What its ui calls it, such as Pi-hole. */
  label?: string;
  version: string;
  description?: string;
  tier: string;
  /** The index to install it from: bundled. */
  index: string;
}

export interface Plugins {
  plugins: Plugin[];
  /** What policy decides now for this session's commands, by class. */
  decisions: Record<PolicyClass, PolicyDecision>;
  /** Bundled official plugins not turned on yet. */
  suggested?: SuggestedPlugin[];
}

export interface PluginCommand {
  command: string;
  device?: string;
  args?: Record<string, unknown>;
  /** The instance of a protocol 2 plugin the command is for. */
  instance?: string;
  /** Say what the command would do, and do nothing: only where its spec has dry_run. */
  dry_run?: boolean;
}

/** A command to run, with the class its manifest declares: a dangerous one asks for the password again first. */
export type PluginCommandRun = PluginCommand & { class?: PolicyClass };

/** What a plugin's command did. */
export interface PluginCommandResult {
  output: string;
  /** A protocol 2 plugin's JSON result. */
  data?: unknown;
  /** done (also when absent), unknown or partial. */
  outcome?: 'done' | 'unknown' | 'partial';
}

const pluginsApi = {
  /** The hub's plugins: an empty list when it runs none. */
  list: () => request<Plugins>('GET', '/plugins'),
  command: (plugin: string, cmd: PluginCommand) =>
    request<PluginCommandResult>('POST', `/plugins/${encodeURIComponent(plugin)}/commands`, cmd),
};

const key = ['plugins'] as const;

/** Plugins push state as it changes; this keeps the page close behind it. */
const refreshMs = 5000;

/** enabled false reads nothing: the command bar asks only once something is typed. */
export function usePlugins(enabled = true) {
  return useQuery({ queryKey: key, queryFn: pluginsApi.list, refetchInterval: refreshMs, enabled });
}

/**
 * Runs a plugin command. It answers once policy decided (and, if held, an operator approved) and the plugin answered.
 * A dangerous one asks for the admin password again first; any one the hub refuses with reauth_required asks then (reauth.ts).
 */
export function usePluginCommand(plugin: string) {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: ({ class: cls, ...cmd }: PluginCommandRun) =>
      withReauth(() => pluginsApi.command(plugin, cmd), needsPassword(cls)),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: key });
    },
  });
}
