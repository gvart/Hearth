// Typed client and hooks for the automation editor (/api/v1/automations).

import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, request } from './client.ts';
import { useWithReauth } from './reauth.ts';

export interface AutomationProblem {
  /** 0 when the problem has no line. */
  line: number;
  message: string;
}

export interface AutomationSummary {
  /** Empty for a file that declares no id. */
  id: string;
  file: string;
  description: string;
  mode: string;
  triggers: number;
  actions: number;
  /** It has a manual ("Run by hand") trigger: Run now starts it. */
  manual: boolean;
  /** The file's revision, which Run now names: it runs what the list showed. Absent for an invalid file. */
  revision?: string;
  /** Why the hub cannot load the file; empty when it can. */
  problems: AutomationProblem[];
}

/** A run by hand of the automation id, as the person saw it at revision. */
export interface RunAutomation {
  id: string;
  revision: string;
}

export interface AutomationSource {
  id: string;
  file: string;
  yaml: string;
  revision: string;
  /** The file, as saved, has a manual ("Run by hand") trigger. */
  manual: boolean;
  problems: AutomationProblem[];
}

/** A run started by hand: it shows in the automation's runs once it has finished. */
export interface AutomationRunStarted {
  id: string;
  automation_id: string;
  /** The manual trigger that fired. */
  trigger_id: string;
  /** What to know about a run that started. */
  warning?: string;
}

export type PolicyDecision = 'allow' | 'confirm' | 'deny';

export interface AutomationActionDecision {
  step: string;
  type: string;
  action: string;
  class: string;
  target: string;
  decision: PolicyDecision;
  reason?: string;
}

export interface AutomationDryRun {
  valid: boolean;
  problems: AutomationProblem[];
  /** Why a valid file could not be saved now. */
  blocked?: string;
  plan?: string;
  save?: { action: string; class: string; decision: PolicyDecision; reason?: string };
  actions: AutomationActionDecision[];
}

export interface SavedAutomation {
  id: string;
  file: string;
  revision: string;
  /** The address of the hub that holds the file now. */
  hub: string;
  /** This hub is one of several. */
  cluster: boolean;
  /** This hub runs automations now. */
  leader: boolean;
  /** The automation is in the cluster's store, on every hub. */
  stored?: boolean;
  /** What to know about a save that worked. */
  warning?: string;
}

export interface SaveAutomation {
  /** The automation being replaced; undefined creates a new one. */
  id?: string;
  yaml: string;
  revision: string;
}

const automationsApi = {
  list: async () => (await request<{ automations: AutomationSummary[] }>('GET', '/automations')).automations,
  get: (id: string) => request<AutomationSource>('GET', `/automations/${encodeURIComponent(id)}`),
  save: ({ id, yaml, revision }: SaveAutomation) =>
    id === undefined
      ? request<SavedAutomation>('POST', '/automations', { yaml, revision })
      : request<SavedAutomation>('PUT', `/automations/${encodeURIComponent(id)}`, { yaml, revision }),
  dryRun: (body: SaveAutomation) => request<AutomationDryRun>('POST', '/automations/dry-run', body),
  // The hub refuses (revision_conflict) if the file changed since it was shown.
  run: ({ id, revision }: RunAutomation) =>
    request<AutomationRunStarted>('POST', `/automations/${encodeURIComponent(id)}/run`, { revision }),
};

const keys = {
  all: ['automations'] as const,
  list: ['automations', 'list'] as const,
  one: (id: string) => ['automations', 'one', id] as const,
};

export function useAutomations(enabled = true) {
  return useQuery({ queryKey: keys.list, queryFn: automationsApi.list, enabled });
}

/** Several files at once, read-only and cached briefly, for a page that searches them (a device's related automations). */
export function useAutomationSources(ids: string[]) {
  return useQueries({
    queries: ids.map((id) => ({
      queryKey: ['automations', 'source', id],
      queryFn: () => automationsApi.get(id),
      enabled: id !== '',
      staleTime: 60_000,
    })),
  });
}

/** The file as it is on the hub. An open editor keeps its own copy. */
export function useAutomation(id: string) {
  return useQuery({
    queryKey: keys.one(id),
    queryFn: () => automationsApi.get(id),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: Infinity,
    gcTime: 0,
  });
}

/**
 * Saves a file, with the admin password again: asked before policy may hold
 * the save for approval, which answers once it is decided.
 */
export function useSaveAutomation() {
  const withReauth = useWithReauth();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: SaveAutomation) => withReauth(() => automationsApi.save(body)),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.list });
    },
  });
}

/** Validates a file and asks policy about it. Nothing is written or run. */
export function useDryRunAutomation() {
  return useMutation({ mutationFn: automationsApi.dryRun });
}

/** How long after a run by hand starts its runs are read again: most runs are over by then. */
const runSettles = 2_000;

/**
 * Runs an automation now, by its manual trigger, as `hearth automation run` does. Policy decides
 * (automation.run) and may hold it for approval, which answers once it is decided; the password
 * is asked for again only if policy wants it.
 */
export function useRunAutomation() {
  const withReauth = useWithReauth();
  const qc = useQueryClient();
  // A run is in its history once it has finished: its runs are read again at once and once it has
  // likely finished; every automation's (an audited read) only then.
  const refresh = (id: string, all: boolean) =>
    qc.invalidateQueries({
      predicate: (q) =>
        q.queryKey[0] === 'automations' && ((all && q.queryKey[1] === 'all-runs') || (q.queryKey[1] === 'runs' && q.queryKey[2] === id)),
    });
  return useMutation({
    mutationFn: (run: RunAutomation) => withReauth(() => automationsApi.run(run)),
    onSuccess: (_, { id }) => {
      void refresh(id, false);
      setTimeout(() => void refresh(id, true), runSettles);
    },
    // The file changed since the list showed it: the list shows it as it is now.
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'revision_conflict') {
        void qc.invalidateQueries({ queryKey: keys.list });
      }
    },
  });
}
