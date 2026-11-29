// The sections a hub plugin's ui declares, drawn with Hearth's own components: figures, a card of
// fields, a table with a button per row, plain text. Everything a plugin sends is text here: no
// markup, and a link only to an http(s) URL (pluginui.ts checks both). Buttons run a command the
// manifest declares through the command API, so through policy, with its declared class.

import { useQueryClient } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { classHint, classLabel, classTone } from '../actionclass.ts';
import { usePluginCommand, type Plugin, type PluginCommandSpec, type PluginDevice, type PolicyDecision } from '../api/plugins.ts';
import { useViewCommand, type PluginView } from '../api/pluginviews.ts';
import { navPage } from '../nav.ts';
import {
  actionApplies,
  actionRequest,
  deviceFields,
  deviceRows,
  parseCardData,
  parseStatsData,
  parseTableData,
  parseTextData,
  pluginDeviceHash,
  rowName,
  safeLink,
  show,
  type Action,
  type Answer,
  type Column,
  type Row,
  type Section,
  type ViewSource,
  commandInstance,
  viewBlocked,
} from '../pluginui.ts';
import { Modal } from './Modal.tsx';
import { TierBadge } from './PluginBits.tsx';
import { Button, DataTable } from './ui/index.tsx';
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

/** A plugin's sections, one after the other. */
export function PluginSections({ sections, ctx }: { sections: Section[]; ctx: SectionContext }) {
  const runner = useActionRunner(ctx);
  return (
    <div className="pv-sections">
      {sections.map((s, i) => (
        <SectionView key={i} section={s} ctx={ctx} runner={runner} />
      ))}
      {runner.dialog}
    </div>
  );
}

function SectionView({ section, ctx, runner }: { section: Section; ctx: SectionContext; runner: Runner }) {
  switch (section.type) {
    case 'stats':
      return <StatsSection section={section} ctx={ctx} />;
    case 'card':
      return <CardSection section={section} ctx={ctx} runner={runner} />;
    case 'table':
      return <TableSection section={section} ctx={ctx} runner={runner} />;
    case 'text':
      return <TextSection section={section} ctx={ctx} />;
    case 'later':
      return (
        <Frame title={section.title}>
          <p className="muted small">
            This plugin shows {section.component === 'chart' ? 'a chart' : 'a log stream'} here. This version of Hearth
            does not draw {section.component === 'chart' ? 'plugin charts' : 'plugin logs'} yet.
          </p>
        </Frame>
      );
  }
}

/** A section's frame: a flat bordered card, titled when the plugin gave a title. */
function Frame({ title, actions, children, flush }: { title?: string; actions?: ReactNode; children: ReactNode; flush?: boolean }) {
  return (
    <section className={flush ? 'pv-section pv-flush' : 'panel-card pv-section'}>
      {title || actions ? (
        <div className="panel-card-head">
          {title ? <h2>{title}</h2> : <span />}
          {actions}
        </div>
      ) : null}
      {children}
    </section>
  );
}

/** The data of a section: from Hearth's inventory of the plugin, or from one of its read commands. */
function useData(source: ViewSource | undefined, ctx: SectionContext, poll?: number): { data?: unknown; pending: boolean; error?: string } {
  const command = source?.kind === 'command' ? source.command : '';
  const at = commandInstance({ protocol: ctx.view.protocol, instances: ctx.view.instances, page: ctx.instance, onDevice: false });
  const q = useViewCommand(ctx.view.name, command, {
    instance: at.instance,
    device: ctx.device?.id,
    poll,
    // A view is a read command: one policy does not allow outright is not run on its own, or every
    // poll would ask for an approval (or be refused) again.
    enabled: source?.kind === 'command' && ctx.runtime?.state === 'running' && ctx.decisions?.read === 'allow' && !at.blocked,
  });
  if (!source) {
    return { pending: false };
  }
  if (source.kind === 'inventory') {
    const devices = ctx.runtime?.devices ?? [];
    if (source.view === 'devices') {
      return { data: { rows: deviceRows(devices) }, pending: !ctx.runtime };
    }
    return ctx.device ? { data: { fields: deviceFields(ctx.device) }, pending: false } : { pending: false, error: 'This section shows a device: it belongs on a device panel.' };
  }
  if (ctx.runtime?.state !== 'running') {
    return { pending: false, error: `Not shown while the plugin is ${ctx.runtime?.state ?? 'not running'}.` };
  }
  const blocked = at.blocked ?? viewBlocked(ctx.decisions?.read);
  if (blocked) {
    return { pending: false, error: blocked };
  }
  if (q.isError) {
    return { pending: false, error: `The plugin did not answer: ${q.error.message}` };
  }
  return { data: q.data?.data, pending: q.isPending };
}

function Problem({ text }: { text: string }) {
  return <p className="muted small pv-problem">{text}</p>;
}

function useParsed<T>(source: ViewSource | undefined, ctx: SectionContext, parse: (d: unknown) => Answer<T>, poll?: number): { value?: T; pending: boolean; error?: string } {
  const d = useData(source, ctx, poll);
  if (d.error || d.pending) {
    return { pending: d.pending, error: d.error };
  }
  const a = parse(d.data);
  return a.ok ? { value: a.value, pending: false } : { pending: false, error: a.error };
}

function StatsSection({ section, ctx }: { section: Extract<Section, { type: 'stats' }>; ctx: SectionContext }) {
  const s = useParsed(section.source, ctx, parseStatsData, section.poll);
  return (
    <Frame title={section.title} flush={!section.title}>
      {s.error ? (
        <Problem text={s.error} />
      ) : (
        <dl className="pv-stats">
          {(s.value ?? []).map((f, i) => {
            const shown = show(f.value, f.format);
            const tone = f.status ?? shown.tone;
            return (
              <div key={i} className="pv-stat">
                <dt className="muted small">{f.label}</dt>
                <dd className="pv-stat-value" title={shown.compact ? shown.text : undefined}>
                  {tone ? <span className={`dot ${toneDot[tone]}`} aria-hidden="true" /> : null}
                  {s.pending ? (
                    '…'
                  ) : shown.compact ? (
                    // A narrow screen shows the short form (152.8K); the full value stays in the title and for screen readers.
                    <>
                      <span className="pv-stat-full">{shown.text}</span>
                      <span className="pv-stat-compact" aria-hidden="true">
                        {shown.compact}
                      </span>
                    </>
                  ) : (
                    shown.text
                  )}
                </dd>
              </div>
            );
          })}
          {s.pending && !s.value ? <p className="muted small">Loading…</p> : null}
        </dl>
      )}
    </Frame>
  );
}

const toneDot = { ok: 'dot-online', warn: 'dot-warn', error: 'dot-error', off: 'dot-off', unknown: 'dot-unknown' } as const;

function Value({ value, format, link, row, ctx }: { value: unknown; format: Column['format']; link?: Column['link']; row?: Row; ctx: SectionContext }) {
  const shown = show(value, format);
  if (link === 'device' && row && typeof row.id === 'string') {
    return <a href={pluginDeviceHash(ctx.view.name, row.id)}>{shown.text}</a>;
  }
  if (link === 'url') {
    const l = safeLink(value);
    if (l) {
      return (
        <a href={l.href} target="_blank" rel="noopener noreferrer" title={l.href}>
          {l.host}
        </a>
      );
    }
  }
  if (shown.tone) {
    return (
      <span className="status-line pv-status">
        <span className={`dot ${toneDot[shown.tone]}`} aria-hidden="true" />
        {shown.text}
      </span>
    );
  }
  return <>{shown.text}</>;
}

function CardSection({ section, ctx, runner }: { section: Extract<Section, { type: 'card' }>; ctx: SectionContext; runner: Runner }) {
  const s = useParsed(section.source, ctx, parseCardData, section.poll);
  return (
    <Frame title={section.title}>
      {s.error ? (
        <Problem text={s.error} />
      ) : s.pending ? (
        <p className="muted small">Loading…</p>
      ) : (s.value ?? []).length === 0 ? (
        <p className="muted small">Nothing reported yet.</p>
      ) : (
        <dl className="registry-facts pv-fields">
          {(s.value ?? []).map((f, i) => (
            <div key={i} className="pv-field">
              <dt>{f.label}</dt>
              <dd>
                <Value value={f.value} format={f.format} ctx={ctx} />
              </dd>
            </div>
          ))}
        </dl>
      )}
      {section.actions.length > 0 ? (
        <div className="pv-actions">
          <ActionButtons actions={section.actions} runner={runner} ctx={ctx} defaultDevice={ctx.device?.id} primary />
        </div>
      ) : null}
    </Frame>
  );
}

function TableSection({ section, ctx, runner }: { section: Extract<Section, { type: 'table' }>; ctx: SectionContext; runner: Runner }) {
  const s = useParsed(section.source, ctx, parseTableData, section.poll);
  const inventory = section.source.kind === 'inventory';
  const rows = s.value?.rows ?? [];
  // A row's actions go to the connection that reports its device, never a guessed one: a plugin of
  // many connections whose devices do not say theirs gets no row actions here.
  const actionable =
    section.rowActions.length > 0 &&
    rows.some(
      (r) =>
        !commandInstance({
          protocol: ctx.view.protocol,
          instances: ctx.view.instances,
          page: ctx.instance,
          onDevice: inventory,
          deviceInstance: deviceInstanceOf(ctx, r, inventory),
        }).blocked,
    );
  return (
    <Frame title={section.title} flush={!section.title}>
      {s.error ? (
        <Problem text={s.error} />
      ) : s.pending ? (
        <p className="muted small">Loading…</p>
      ) : rows.length === 0 ? (
        <p className="muted small">{inventory ? 'The plugin reports no devices yet.' : 'Nothing to show yet.'}</p>
      ) : (
        <>
          <DataTable className="network pv-table" label={section.title ?? ctx.label ?? ctx.view.name}>
            <thead>
              <tr>
                {section.columns.map((c) => (
                  <th key={c.field}>{c.title}</th>
                ))}
                {actionable ? (
                  <th>
                    <span className="sr-only">Actions</span>
                  </th>
                ) : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, i) => (
                <tr key={typeof row.id === 'string' ? row.id : i} className="static">
                  {section.columns.map((c) => (
                    <td key={c.field} className={c.format === 'text' ? undefined : 'pv-cell-fmt'} data-label={c.title}>
                      <Value value={Object.hasOwn(row, c.field) ? row[c.field] : undefined} format={c.format} link={c.link} row={row} ctx={ctx} />
                    </td>
                  ))}
                  {actionable ? (
                    <td className="pv-row-actions">
                      <ActionButtons
                        actions={section.rowActions}
                        runner={runner}
                        ctx={ctx}
                        row={row}
                        defaultDevice={inventory && typeof row.id === 'string' ? row.id : undefined}
                        inventory={inventory}
                      />
                    </td>
                  ) : null}
                </tr>
              ))}
            </tbody>
          </DataTable>
          {section.rowActions.length > 0 && !actionable ? (
            <p className="muted small">Its actions are off here: which connection reports each device is not known yet.</p>
          ) : null}
          {actionable && held(section.rowActions, ctx).length > 0 ? (
            <p className="muted small">{held(section.rowActions, ctx).join(', ')}: policy holds these for approval.</p>
          ) : null}
          {s.value?.cut ? <p className="muted small">Showing the first {String(rows.length)} of {String(s.value.total)} rows.</p> : null}
        </>
      )}
    </Frame>
  );
}

function TextSection({ section, ctx }: { section: Extract<Section, { type: 'text' }>; ctx: SectionContext }) {
  const s = useParsed(section.source, ctx, parseTextData);
  const text = section.text ?? s.value;
  return (
    <Frame title={section.title}>
      {s.error && !section.text ? <Problem text={s.error} /> : <p className="pv-text">{text ?? (s.pending ? 'Loading…' : '')}</p>}
    </Frame>
  );
}

// Actions.

interface Pending {
  action: Action;
  spec: PluginCommandSpec;
  req: ReturnType<typeof actionRequest>;
  target: string;
  /** The instance it goes to: known, never guessed (commandInstance). */
  instance?: string;
}

interface Runner {
  run: (p: Pending) => void;
  busy: string | undefined;
  dialog: ReactNode;
}

/** The decision policy makes now for a command of this class; not known yet, it asks first. */
function decisionOf(ctx: SectionContext, spec: PluginCommandSpec): PolicyDecision {
  return ctx.decisions?.[spec.class] ?? 'confirm';
}

/**
 * Runs actions: a view-only or safe command that policy allows runs at once, with a toast for its
 * answer; one that is risky, or that policy holds for approval, asks first in a dialog, which waits
 * for the approval.
 */
function useActionRunner(ctx: SectionContext): Runner {
  const run = usePluginCommand(ctx.view.name);
  const qc = useQueryClient();
  const [asking, setAsking] = useState<Pending>();
  const [busy, setBusy] = useState<string>();
  const send = (p: Pending, onDone?: () => void) => {
    setBusy(keyOf(p));
    run.mutate(
      { ...p.req, instance: p.instance },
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

/** The labels of actions policy holds for approval, said once under a table. */
function held(actions: Action[], ctx: SectionContext): string[] {
  if (!ctx.decisions) {
    return [];
  }
  return actions.filter((a) => {
    const spec = ctx.view.commands.find((c) => c.name === a.command);
    return spec !== undefined && decisionOf(ctx, spec) === 'confirm';
  }).map((a) => a.label);
}

/**
 * The instance known to report the device a command names: an inventory row's or a panel's
 * device's own (absent until the hub says), or, for a row of a command's view, the connection that
 * view was read from.
 */
function deviceInstanceOf(ctx: SectionContext, row: Row | undefined, inventory: boolean | undefined): string | undefined {
  if (row) {
    if (inventory) {
      return typeof row.instance === 'string' ? row.instance : undefined;
    }
    return ctx.instance;
  }
  return ctx.device ? ctx.device.instance : ctx.instance;
}

const keyOf = (p: Pending) => `${p.action.command}/${p.instance ?? ''}/${p.req.device ?? ''}/${p.target}`;

function ActionButtons({
  actions,
  runner,
  ctx,
  row,
  defaultDevice,
  primary,
  inventory,
}: {
  actions: Action[];
  runner: Runner;
  ctx: SectionContext;
  row?: Row;
  defaultDevice?: string;
  primary?: boolean;
  /** The row is one of the plugin's devices, from its inventory. */
  inventory?: boolean;
}) {
  const target = row ? rowName(row) : ctx.device ? ctx.device.name || ctx.device.id : '';
  // What a when tests: the row, or on a panel the device's entities as its row of a table.
  const state = row ?? (ctx.device ? deviceRows([ctx.device])[0] : undefined);
  return (
    <span className="pv-buttons">
      {actions.map((a) => {
        const spec = ctx.view.commands.find((c) => c.name === a.command);
        if (!spec || !actionApplies(a, state)) {
          return null;
        }
        const req = actionRequest(a, row, defaultDevice);
        const at = commandInstance({
          protocol: ctx.view.protocol,
          instances: ctx.view.instances,
          page: ctx.instance,
          onDevice: req.device !== undefined,
          deviceInstance: deviceInstanceOf(ctx, row, inventory),
        });
        if (at.blocked) {
          // Never sent to a guessed connection: not drawn at all.
          return null;
        }
        const decision = decisionOf(ctx, spec);
        const stopped = ctx.runtime?.state !== 'running';
        const revoked = ctx.view.revoked !== undefined && ctx.view.revoked !== '';
        const p: Pending = { action: a, spec, req, target, instance: at.instance };
        const busy = runner.busy === keyOf(p);
        const title =
          revoked
            ? 'Withdrawn by its publisher: its commands are off'
            : decision === 'deny'
            ? `Policy does not allow ${classLabel(spec.class).toLowerCase()} plugin commands from the web UI`
            : stopped
              ? `The plugin is ${ctx.runtime?.state ?? 'not running'}`
              : `${spec.description || spec.name} · ${classLabel(spec.class)}${decision === 'confirm' ? ' · needs approval' : ''}`;
        return (
          <Button
            key={a.command}
            small
            variant={spec.class === 'dangerous' ? 'danger' : primary ? 'secondary' : 'ghost'}
            title={title}
            aria-label={`${target ? `${a.label}: ${target}` : a.label}${decision === 'confirm' ? ' (needs approval)' : ''}`}
            disabled={revoked || decision === 'deny' || stopped || busy}
            onClick={() => {
              runner.run(p);
            }}
          >
            {busy ? `${a.label}…` : a.label}
            {/* Held commands open a dialog that says so: a tag on every row's button is only noise */}
            {decision === 'confirm' && !row ? <span className="pv-approval">Approval</span> : null}
          </Button>
        );
      })}
    </span>
  );
}

/**
 * Asks before a risky command, or one policy holds: what it does, from the manifest (the plugin's
 * own words only in its description), its class and tier, and on what. Once sent, a held command
 * waits here until an operator approves or denies it.
 */
function ActionDialog({
  ctx,
  pending: p,
  decision,
  state,
  output,
  error,
  onRun,
  onClose,
}: {
  ctx: SectionContext;
  pending: Pending;
  decision: PolicyDecision;
  state: 'idle' | 'running' | 'done' | 'failed';
  output?: string;
  error?: string;
  onRun: () => void;
  onClose: () => void;
}) {
  const held = decision === 'confirm';
  return (
    <Modal className="dialog" labelledBy="pv-action-title" onClose={onClose}>
      <header className="dialog-head">
        <div>
          <h2 id="pv-action-title">
            {p.action.label}
            {p.target ? ` · ${p.target}` : ''}
          </h2>
          <p className="muted small">
            {ctx.label ?? ctx.view.name} {ctx.view.version} <TierBadge tier={ctx.view.tier} />
          </p>
        </div>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          onRun();
        }}
      >
        <section className="plan" aria-label="What this does">
          <div className="plan-head">
            <span className="muted small">
              Runs <span className="mono">{p.spec.name}</span>
              {p.req.device ? (
                <>
                  {' '}
                  on <span className="mono">{p.req.device}</span>
                </>
              ) : null}
              {ctx.view.instances === 'many' && p.instance ? (
                <>
                  {' '}
                  of connection <span className="mono">{p.instance}</span>
                </>
              ) : null}
            </span>
            <span className={`pill ${classTone(p.spec.class)}`} title={classHint(p.spec.class)}>
              {classLabel(p.spec.class)}
            </span>
          </div>
          <p>{p.spec.description || `Sends ${p.spec.name} to the plugin.`}</p>
        </section>
        {state === 'running' ? (
          <div className="warn-box pv-waiting" role="status">
            {held ? (
              <>
                <strong>Waiting for approval.</strong> An operator approves or denies it on the{' '}
                <a href={navPage('approvals').hash} target="_blank" rel="noreferrer">
                  Approvals page
                </a>
                ; this dialog waits for the answer and runs it then.
              </>
            ) : (
              'Waiting for the plugin to answer…'
            )}
          </div>
        ) : state === 'done' ? (
          <div className="ok-box" role="status">
            {output ? <pre className="plugin-output">{output}</pre> : 'Done.'}
          </div>
        ) : state === 'failed' ? (
          <div className="error-box" role="alert">
            {error}
          </div>
        ) : held ? (
          <p className="muted small">Policy holds {classLabel(p.spec.class).toLowerCase()} plugin commands for approval: it runs once an operator approves it.</p>
        ) : null}
        <div className="form-actions">
          <button className="btn btn-ghost" type="button" onClick={onClose}>
            {state === 'idle' ? 'Cancel' : 'Close'}
          </button>
          {state === 'idle' ? (
            <button className={`btn ${p.spec.class === 'dangerous' ? 'btn-danger' : 'btn-primary'}`} type="submit">
              {held ? 'Ask for approval' : p.action.label}
            </button>
          ) : null}
        </div>
      </form>
    </Modal>
  );
}
