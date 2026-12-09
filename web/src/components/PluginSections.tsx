// The sections a hub plugin's ui declares, drawn with Hearth's own components: figures, a card of
// fields, a table with a button per row, plain text. Everything a plugin sends is text here: no
// markup, and a link only to an http(s) URL (pluginui.ts checks both). Buttons run a command the
// manifest declares through the command API, so through policy, with its declared class.

import { createContext, useContext, type ReactNode } from 'react';
import { classLabel } from '../actionclass.ts';
import { useViewCommand } from '../api/pluginviews.ts';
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
  statusOf,
  type Action,
  type Answer,
  type Column,
  type Row,
  type Section,
  type ViewSource,
  commandInstance,
  viewBlocked,
} from '../pluginui.ts';
import { Button, DataTable, StatusIndicator } from './ui/index.tsx';
import { decisionOf, keyOf, useActionRunner, type Pending, type Runner, type SectionContext } from './pluginActions.tsx';

export type { SectionContext } from './pluginActions.tsx';

/** The page above says the connection cannot connect: sections do not repeat its error. */
const Quiet = createContext(false);

/**
 * A plugin's sections, one after the other. quiet: the page shows why the connection cannot connect,
 * so a section that fails says only that it waits for it, and figures that are only that error go.
 * They still run (and poll), so the page sees the connection come back.
 */
export function PluginSections({ sections, ctx, quiet = false }: { sections: Section[]; ctx: SectionContext; quiet?: boolean }) {
  const runner = useActionRunner(ctx);
  return (
    <Quiet.Provider value={quiet}>
      <div className="pv-sections">
        {sections.map((s, i) => (
          <SectionView key={i} section={s} ctx={ctx} runner={runner} />
        ))}
        {runner.dialog}
      </div>
    </Quiet.Provider>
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
  const quiet = useContext(Quiet);
  return <p className="muted small pv-problem">{quiet ? 'Shown once it connects.' : text}</p>;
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
  const quiet = useContext(Quiet);
  if (quiet && (s.error !== undefined || (s.value ?? []).some((f) => f.status === 'error'))) {
    return null;
  }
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
                <dd className="pv-stat-value" title={s.pending ? undefined : shown.text}>
                  {tone ? <span className={`dot ${toneDot[tone]}`} aria-hidden="true" /> : null}
                  <span className="pv-stat-text">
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
                  </span>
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
const toneType = { ok: 'success', warn: 'warning', error: 'error', off: 'stopped', unknown: 'info' } as const;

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
  // A value the plugin left blank ("—") is no state: plain, not an Unknown icon.
  if (shown.tone && !(shown.tone === 'unknown' && shown.text === '—')) {
    // The app's one status style: an icon and the word, capitalised as everywhere else.
    return (
      <span className="pv-status">
        <StatusIndicator type={toneType[shown.tone]}>{shown.text.charAt(0).toUpperCase() + shown.text.slice(1)}</StatusIndicator>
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
                        unreachable={unreachable(section.columns, row)}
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


/** What a row's own status column says when it is down (offline, error): its commands would not reach it. */
function unreachable(columns: Column[], row: Row): string | undefined {
  const c = columns.find((col) => col.format === 'status' && Object.hasOwn(row, col.field) && statusOf(row[col.field]) === 'error');
  return c ? String(row[c.field]) : undefined;
}

function ActionButtons({
  actions,
  runner,
  ctx,
  row,
  defaultDevice,
  primary,
  inventory,
  unreachable: down,
}: {
  actions: Action[];
  runner: Runner;
  ctx: SectionContext;
  row?: Row;
  defaultDevice?: string;
  primary?: boolean;
  /** The row is one of the plugin's devices, from its inventory. */
  inventory?: boolean;
  /** The row's status says it is down (its word): its commands are off. */
  unreachable?: string;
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
        const offReason = down !== undefined ? `${target || 'It'} is ${down.toLowerCase()}: a command would not reach it.` : undefined;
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
            disabledReason={!revoked && decision !== 'deny' && !stopped ? offReason : undefined}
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
