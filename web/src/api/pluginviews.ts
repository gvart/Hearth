// Typed client and hooks for what hub plugins draw in the web UI (plugin-ecosystem.md §4): their
// declared ui (/api/v1/plugin-views), their instances with settings and write-only secrets
// (/api/v1/plugins/{name}/instances), the read commands that answer their views, and their README
// (/api/v1/plugins/{name}/readme), whose images are served under files/<digest>/.
// Creating or updating an instance stores credentials and grants hosts: it asks for the password
// again (reauth.ts).

import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { SettingsSchema } from "../pluginsettingsform.ts";
import { ApiError, request, type DeviceMetrics, type MetricsRange } from "./client.ts";
import type { Tier } from "./pluginregistry.ts";
import type {
  PluginCommandResult,
  PluginCommandSpec,
  PolicyDecision,
} from "./plugins.ts";
import { useWithReauth } from "./reauth.ts";

/** An installed hub plugin, as its pages are drawn. */
export interface PluginView {
  name: string;
  version: string;
  description?: string;
  tier: Tier;
  kinds: string[];
  /** Only protocol 2 takes an instance in a command. */
  protocol: number;
  instances: "one" | "many";
  /** An instance has settings to fill in; configured is how many instances it has. */
  settings: boolean;
  configured: number;
  /** What the plugin declared: checked by pluginui.ts before anything is drawn. */
  ui?: unknown;
  commands: PluginCommandSpec[];
  revoked?: string;
  /** Its permission atoms, such as net:setting:address: which settings field takes a host. */
  permissions?: string[];
  settings_schema?: SettingsSchema;
  /** The discovered hosts its manifest suggests it for: an mDNS service, or a part of the vendor. */
  suggest?: { mdns?: string[]; vendors?: string[] };
  /** The host:port each instance reaches, by instance. */
  instance_hosts?: Record<string, string[]>;
}

/** An instance: never a secret's value, only whether each secret field is set. */
export interface PluginInstance {
  plugin: string;
  instance: string;
  settings: Record<string, unknown>;
  secrets: Record<string, "set" | "unset">;
  /** The host:port its settings grant: it will reach them. */
  hosts: string[];
  created_at: string;
  created_by: string;
  updated_at: string;
  updated_by: string;
}

export interface PluginInstances {
  plugin: string;
  instances: "one" | "many";
  settings_schema?: SettingsSchema;
  list: PluginInstance[];
  decisions: Record<"create" | "update" | "remove", PolicyDecision>;
}

export interface InstanceBody {
  instance?: string;
  settings: Record<string, unknown>;
  clear_secrets?: string[];
}

/** What a save would store and grant. */
export interface InstanceReview {
  action: string;
  settings: Record<string, unknown>;
  hosts: string[];
  hosts_added: string[];
  secrets_set: string[];
  secrets_cleared: string[];
  /** An update that reaches other hosts: the secrets not given again are cleared. */
  hosts_changed: boolean;
  /** The certificate pins it sets: host:port to the fingerprint, AA:BB:… */
  pins?: Record<string, string>;
  /** The hosts whose pin an update sets, changes or removes: the secrets not given again are cleared. */
  pins_changed?: string[];
  /** The trust fields (a CA, a TLS server name) an update changes: the secrets not given again are cleared. */
  trust_changed?: string[];
}

const viewsKey = ["plugin-views"] as const;
const instancesKey = (name: string) => ["plugin-instances", name] as const;

const enc = encodeURIComponent;

/** Every installed hub plugin's ui. One audited read per page load: not refetched on focus. */
export function usePluginViews() {
  return useQuery({
    queryKey: viewsKey,
    // partial: some installed plugins could not be read, so the list may miss some.
    queryFn: () =>
      request<{ plugins: PluginView[]; partial?: string }>(
        "GET",
        "/plugin-views",
      ),
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
}

/**
 * The samples a plugin pushed for one of its devices (metrics.put), charted as a device's metrics
 * are: from the metrics of the hub that ran it. Refreshed every 15 s while shown.
 */
export function usePluginDeviceMetrics(name: string, device: string, range: MetricsRange, enabled = true) {
  return useQuery({
    queryKey: ["plugin-metrics", name, device, range],
    queryFn: () =>
      request<DeviceMetrics>(
        "GET",
        `/plugins/${enc(name)}/devices/${enc(device)}/metrics?range=${enc(range)}`,
      ),
    enabled,
    refetchInterval: 15_000,
    staleTime: 15_000,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

export function usePluginInstances(name: string, enabled = true) {
  return useQuery({
    queryKey: instancesKey(name),
    queryFn: () =>
      request<PluginInstances>("GET", `/plugins/${enc(name)}/instances`),
    enabled,
    retry: false,
  });
}

/** What saving body would grant, asked before the password. */
export function reviewInstance(name: string, body: InstanceBody) {
  return request<InstanceReview>(
    "POST",
    `/plugins/${enc(name)}/instances/review`,
    body,
  );
}

/** Creates (no id) or updates (id) an instance, with the password again. */
export function useSaveInstance(name: string) {
  const qc = useQueryClient();
  const withReauth = useWithReauth();
  return useMutation({
    mutationFn: ({ id, body }: { id?: string; body: InstanceBody }) =>
      withReauth(() =>
        id
          ? request<PluginInstance>(
              "PUT",
              `/plugins/${enc(name)}/instances/${enc(id)}`,
              body,
            )
          : request<PluginInstance>(
              "POST",
              `/plugins/${enc(name)}/instances`,
              body,
            ),
      ),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: instancesKey(name) });
      void qc.invalidateQueries({ queryKey: ["plugins"] });
      // How many instances it has decides whether it is set up, on its card and its page.
      void qc.invalidateQueries({ queryKey: viewsKey });
    },
  });
}

export function useRemoveInstance(name: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      request<undefined>(
        "DELETE",
        `/plugins/${enc(name)}/instances/${enc(id)}`,
      ),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: instancesKey(name) });
      void qc.invalidateQueries({ queryKey: ["plugins"] });
      // How many instances it has decides whether it is set up, on its card and its page.
      void qc.invalidateQueries({ queryKey: viewsKey });
    },
  });
}

/**
 * The data of a view a read command answers: run once per page load and after an action, and
 * every poll (at least 30 s) when the section asks. Each run is a decided, audited read.
 */
export function useViewCommand(
  plugin: string,
  command: string,
  opts: { instance?: string; device?: string; poll?: number; enabled: boolean },
) {
  return useQuery({
    queryKey: [
      "plugin-view-data",
      plugin,
      opts.instance ?? "",
      opts.device ?? "",
      command,
    ],
    queryFn: () =>
      request<PluginCommandResult>("POST", `/plugins/${enc(plugin)}/commands`, {
        command,
        instance: opts.instance,
        device: opts.device,
      }),
    enabled: opts.enabled,
    refetchInterval: opts.poll ?? false,
    refetchOnWindowFocus: false,
    staleTime: 30_000,
    retry: false,
  });
}

/** An installed plugin's README, from its package, which the digest pins. */
export interface PluginReadme {
  plugin: string;
  digest: string;
  readme: string;
  /** The images of its package (docs/a.png), the only ones a README shows. */
  images: string[];
}

/**
 * A plugin's README, or null when its package has none. One audited read per page load: a
 * package's README changes only with its digest, when the plugin is updated.
 */
export function usePluginReadme(name: string, enabled = true) {
  return useQuery({
    queryKey: ['plugin-readme', name],
    queryFn: async () => {
      try {
        return await request<PluginReadme>('GET', `/plugins/${enc(name)}/readme`);
      } catch (err) {
        if (err instanceof ApiError && err.code === 'no_readme') {
          return null;
        }
        throw err;
      }
    },
    enabled,
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: false,
    retry: false,
  });
}
