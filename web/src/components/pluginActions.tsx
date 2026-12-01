// How a hub plugin's buttons run (its pages' sections and its README): a command the manifest
// declares, through the command API, so through policy with its declared class. A risky one, or one
// policy holds, asks first in a dialog that waits for the approval; a risky one then asks for the
// admin password again (usePluginCommand).

import { useQueryClient } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { usePluginCommand, type Plugin, type PluginCommandSpec, type PluginDevice, type PolicyDecision } from '../api/plugins.ts';
import type { PluginView } from '../api/pluginviews.ts';
import type { Action, actionRequest } from '../pluginui.ts';
import { ActionDialog } from './PluginActionDialog.tsx';
import { toast } from './ui/toasts.ts';

/** What every section of a plugin's page or panel is drawn for. */
export interface SectionContext {
  view: PluginView;
  /** What its ui calls the plugin (nav.label), such as Pi-hole: how a dialog names it; its name when absent. */
  label?: string;
  /** The plugin as it runs on this hub: its state, devices and the decisions for commands. */
  runtime?: Plugin;
  decisions?: Record<'read' | 'safe' | 'dangerous', PolicyDecision>;
  /** The instance its commands are for (protocol 2). */
  instance?: string;
  /** The device a panel is drawn for. */
  device?: PluginDevice;
}

export interface Pending {
  action: Action;
  spec: PluginCommandSpec;
  req: ReturnType<typeof actionRequest>;
  target: string;
  /** The instance it goes to: known, never guessed (commandInstance). */
  instance?: string;
}

export interface Runner {
  run: (p: Pending) => void;
  busy: string | undefined;
  dialog: ReactNode;
}

/** The decision policy makes now for a command of this class; not known yet, it asks first. */
export function decisionOf(ctx: SectionContext, spec: PluginCommandSpec): PolicyDecision {
  return ctx.decisions?.[spec.class] ?? 'confirm';
}

/**
 * Runs actions: a view-only or safe command that policy allows runs at once, with a toast for its
 * answer; one that is risky, or that policy holds for approval, asks first in a dialog, which waits
 * for the approval.
 */
export function useActionRunner(ctx: SectionContext): Runner {
  const run = usePluginCommand(ctx.view.name);
  const qc = useQueryClient();
  const [asking, setAsking] = useState<Pending>();
  const [busy, setBusy] = useState<string>();
  const send = (p: Pending, onDone?: () => void) => {
    setBusy(keyOf(p));
    run.mutate(
      { ...p.req, instance: p.instance, class: p.spec.class },
      {
        onSuccess: (res) => {
          if (!onDone) {
            toast(res.output || `${p.action.label}: done.`);
          }
          void qc.invalidateQueries({ queryKey: ['plugin-view-data', ctx.view.name] });
        },
        onError: (err) => {
          if (!onDone) {
            toast(`${p.action.label} failed: ${err.message}`);
          }
        },
        onSettled: () => {
          setBusy(undefined);
          onDone?.();
        },
      },
    );
  };
  return {
    busy,
    run: (p) => {
      if (p.spec.class === 'dangerous' || decisionOf(ctx, p.spec) === 'confirm') {
        run.reset();
        setAsking(p);
        return;
      }
      send(p);
    },
    dialog: asking ? (
      <ActionDialog
        ctx={ctx}
        pending={asking}
        decision={decisionOf(ctx, asking.spec)}
        state={run.isPending ? 'running' : run.isSuccess ? 'done' : run.isError ? 'failed' : 'idle'}
        output={run.data?.output}
        error={run.error?.message}
        onRun={() => {
          send(asking, () => undefined);
        }}
        onClose={() => {
          setAsking(undefined);
        }}
      />
    ) : null,
  };
}

export const keyOf = (p: Pending) => `${p.action.command}/${p.instance ?? ''}/${p.req.device ?? ''}/${p.target}`;
