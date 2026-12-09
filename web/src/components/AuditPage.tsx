import { useDeferredValue, useEffect, useMemo, useState, type ReactNode } from 'react';
import type { AuditEntry, AuditFilter, AuditReport, AuditVerification, Decision } from '../api/client.ts';
import { useApprovals, useAudit, useAuditVerify, useDevices, usePanels, useRunbooks } from '../api/hooks.ts';
import { useAutomations } from '../api/automations.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { pluginNames } from '../pluginui.ts';
import { classHint, classLabel, classTone } from '../actionclass.ts';
import {
  actionLabel,
  actorKinds,
  actorNames,
  type ActorNames,
  actorSource,
  decisionText,
  entryActionLabel,
  entryActorLabel,
  entryRun,
  entryTargetLabel,
  isIdLike,
  outcomeOf,
  outcomeStatus,
  pluginEntryWords,
  type PluginNames,
  resultText,
  runLabel,
  signInSource,
} from '../audit.ts';
import { displayName, relativeTime } from '../format.ts';
import { auditDeviceOfHash, pageOf } from '../nav.ts';
import { Alert, Button, PageHeader, StatusIndicator, Table, TableFilter, type TableColumn } from './ui/index.tsx';
import { Icon } from './ui/Icon.tsx';
import { Sheet } from './ui/Sheet.tsx';
import './AuditPage.css';
import { loadErrorText } from '../pageerror.ts';

const ranges: { id: string; label: string; ms?: number }[] = [
  { id: '1h', label: 'Last hour', ms: 3_600_000 },
  { id: '24h', label: 'Last 24 hours', ms: 86_400_000 },
  { id: '7d', label: 'Last 7 days', ms: 7 * 86_400_000 },
  { id: '30d', label: 'Last 30 days', ms: 30 * 86_400_000 },
  { id: 'all', label: 'All time' },
];

/** An entry's seal, for its detail. Only an altered seal shows on its row. */
const verification: Record<AuditVerification, { label: string; title: string }> = {
  verified: { label: 'Intact', title: 'Sealed when it was written, and unchanged since.' },
  unverified: {
    label: 'Altered',
    title: 'The seal does not match: the entry was forged or changed, or sealed with a key this hub does not know.',
  },
  legacy: { label: 'Not sealed', title: 'Written before entries were sealed: nothing to check.' },
  unchecked: { label: 'Not checked', title: 'This hub does not hold the key that checks seals.' },
};

interface Filters {
  range: string;
  /** RFC 3339, fixed when the range was chosen so the query stays put. */
  since?: string;
  actor_kind: string;
  actor: string;
  action: string;
  class: string;
  decision: string;
  device: string;
  /** Whether views (reads) are listed: they are most of the log, and change nothing. */
  views: boolean;
}

const initial: Filters = { range: '24h', actor_kind: '', actor: '', action: '', class: '', decision: '', device: '', views: false };

function sinceFor(range: string): string | undefined {
  const ms = ranges.find((r) => r.id === range)?.ms;
  return ms === undefined ? undefined : new Date(Date.now() - ms).toISOString();
}

/**
 * The classes the log is asked for: the Risk filter's, or, while views are hidden and no action
 * is picked, every class but read. Hiding views narrows what is listed only: every read is still
 * audited.
 */
function classesFor(f: Filters): string | undefined {
  if (f.class) {
    return f.class;
  }
  return f.views || f.action ? undefined : 'safe,dangerous';
}

/** The current time, ticking every intervalMs, for relative times. */
function useNow(intervalMs: number) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, intervalMs);
    return () => {
      clearInterval(t);
    };
  }, [intervalMs]);
  return now;
}

/**
 * A filter of the audit log, as every table draws one (TableFilter): its name and its value, filled
 * while it narrows the list.
 */
function Chip(props: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  options: { id: string; label: string }[];
  any?: string;
  /** The value that narrows nothing, when it is not the empty "any". */
  neutral?: string;
}) {
  // The one filter style of every table.
  return (
    <TableFilter
      label={props.label}
      value={props.value}
      neutral={props.neutral}
      any={props.any ?? null}
      options={props.options.map((o) => ({ value: o.id, label: o.label }))}
      onChange={props.onChange}
    />
  );
}

/** The audit log: every policy decision, newest first, with filters. */
export function AuditPage() {
  // A link may name a device (#/audit?device=<id>, from a device's page): the Device filter starts on it.
  const [filters, setFilters] = useState<Filters>(() => ({
    ...initial,
    device: auditDeviceOfHash(window.location.hash),
    since: sinceFor(initial.range),
  }));
  useEffect(() => {
    // The link says the Device filter, both ways: a bare #/audit (the navigation's) clears it.
    const follow = () => {
      if (pageOf(window.location.hash) === 'audit') {
        const device = auditDeviceOfHash(window.location.hash);
        setFilters((f) => (f.device === device ? f : { ...f, device }));
      }
    };
    window.addEventListener('hashchange', follow);
    return () => {
      window.removeEventListener('hashchange', follow);
    };
  }, []);
  const [open, setOpen] = useState<AuditEntry>();
  const [sheet, setSheet] = useState(false);
  const actor = useDeferredValue(filters.actor.trim());
  const devices = useDevices();
  const panels = usePanels();
  // A target as people know it: a device or a panel by its name, not its id.
  const names = new Map([
    ...(devices.data ?? []).map((d): [string, string] => [d.id, displayName(d)]),
    ...(panels.data ?? []).map((p): [string, string] => [p.id, p.name]),
  ]);
  // Plugin entries read as their pages do: "Turned on", on "Desk (Lamps)".
  const views = usePluginViews().data?.plugins;
  const runtime = usePlugins().data?.plugins;
  const plugins = useMemo(() => pluginNames(views ?? [], runtime ?? []), [views, runtime]);
  const pending = new Set((useApprovals('pending').data ?? []).map((a) => a.id));
  // Automations and runbooks as people know them: their description, the id beside it.
  const automationList = useAutomations().data;
  const runbookList = useRunbooks().data?.runbooks;
  const actors = useMemo(() => actorNames(automationList, runbookList), [automationList, runbookList]);

  const query: AuditFilter = {
    actor_kind: filters.actor_kind || undefined,
    actor: actor || undefined,
    action: filters.action || undefined,
    class: classesFor(filters),
    decision: (filters.decision || undefined) as Decision | undefined,
    device: filters.device || undefined,
    since: filters.since,
  };
  const audit = useAudit(query);
  const verify = useAuditVerify();
  const entries = useMemo(() => audit.data?.pages.flatMap((p) => p.entries) ?? [], [audit.data]);
  const actions = audit.data?.pages[0]?.actions ?? [];
  // In a cluster an id is an HLC, and two hubs' entries may share one: the row's key adds its place.
  const rowKeys = useMemo(() => new Map(entries.map((e, i) => [e, `${e.id}:${String(i)}`])), [entries]);
  const now = useNow(30_000);

  const set = (patch: Partial<Filters>) => {
    setFilters((f) => ({ ...f, ...patch }));
  };
  const narrowing = (['range', 'actor_kind', 'action', 'class', 'decision', 'device'] as const).filter(
    (k) => filters[k] !== initial[k],
  ).length;
  const filtered = narrowing > 0 || filters.actor !== '' || filters.views !== initial.views;
  const clear = () => {
    setFilters({ ...initial, since: sinceFor(initial.range) });
  };

  const chips: ReactNode = (
    <>
      <Chip
        label="When"
        value={filters.range}
        neutral={initial.range}
        options={ranges}
        onChange={(v) => {
          set({ range: v, since: sinceFor(v) });
        }}
      />
      <Chip
        label="Who"
        value={filters.actor_kind}
        any="Anyone"
        options={actorKinds}
        onChange={(v) => {
          set({ actor_kind: v });
        }}
      />
      <Chip
        label="What"
        value={filters.action}
        any="Anything"
        options={actions.map((a) => ({ id: a, label: actionLabel(a) })).sort((x, y) => x.label.localeCompare(y.label))}
        onChange={(v) => {
          set({ action: v });
        }}
      />
      <Chip
        label="Policy"
        value={filters.decision}
        any="Any"
        options={[
          { id: 'allow', label: 'Allowed' },
          { id: 'confirm', label: 'Held for approval' },
          { id: 'deny', label: 'Denied' },
        ]}
        onChange={(v) => {
          set({ decision: v });
        }}
      />
      <Chip
        label="Risk"
        value={filters.class}
        any="Any"
        options={(['read', 'safe', 'dangerous'] as const).map((c) => ({ id: c, label: classLabel(c) }))}
        onChange={(v) => {
          set({ class: v });
        }}
      />
      <Chip
        label="Device"
        value={filters.device}
        any="Any"
        options={(devices.data ?? []).map((d) => ({ id: d.id, label: displayName(d) }))}
        onChange={(v) => {
          set({ device: v });
        }}
      />
      <label
        className={`ui-table-filter chip-toggle${filters.views ? ' is-active' : ''}`}
        title="Views (devices, logs, metrics, this log) change nothing and are most of the log. They are always recorded."
      >
        <input
          type="checkbox"
          checked={filters.views}
          onChange={(e) => {
            set({ views: e.target.checked });
          }}
        />
        Show views
      </label>
    </>
  );

  // The search first, as every table's text filter, then the filters; the hub does the filtering.
  const filterControls = (
    <div className="chip-filters" role="search" aria-label="Audit log filters">
      <label className="ui-table-find chip-search">
        <span className="sr-only">Search who</span>
        <Icon name="search" size={16} />
        <input
          type="search"
          placeholder="Search who: name or address"
          value={filters.actor}
          onChange={(e) => {
            set({ actor: e.target.value });
          }}
        />
      </label>
      <div className="chip-filters-wide">{chips}</div>
      <button
        type="button"
        className={`ui-table-filter chip-filters-open${narrowing > 0 || filters.views ? ' is-active' : ''}`}
        aria-haspopup="dialog"
        onClick={() => {
          setSheet(true);
        }}
      >
        Filters{narrowing + (filters.views ? 1 : 0) > 0 ? ` · ${String(narrowing + (filters.views ? 1 : 0))}` : ''}
      </button>
      {filtered ? (
        <Button variant="ghost" small className="chip-filters-clear" onClick={clear}>
          Clear filters
        </Button>
      ) : null}
    </div>
  );

  const columns: TableColumn<AuditEntry>[] = [
    {
      id: 'when',
      header: 'When',
      sortingField: 'ts',
      alwaysVisible: true,
      cell: (e) => (
        <button
          type="button"
          className="audit-open"
          title={new Date(e.ts).toLocaleString()}
          aria-label={`${relativeTime(e.ts, now)}: details of the entry from ${new Date(e.ts).toLocaleString()}`}
          onClick={() => {
            setOpen(e);
          }}
        >
          {relativeTime(e.ts, now)}
        </button>
      ),
    },
    {
      id: 'who',
      header: 'Who',
      cell: (e) => (
        <span title={actorSource(e.actor_kind, e.actor_id) || `${e.actor_kind}/${e.actor_id}`}>
          {entryActorLabel(e.actor_kind, e.actor_id, e.action, e, actors)}
        </span>
      ),
    },
    {
      id: 'what',
      header: 'What',
      cell: (e) => {
        const words = pluginEntryWords(e, plugins);
        return <span title={e.action}>{words?.what ?? entryActionLabel(e.action, e.actor_kind, e.actor_id)}</span>;
      },
    },
    {
      id: 'outcome',
      header: 'Outcome',
      alwaysVisible: true,
      cell: (e) => {
        const outcome = outcomeOf(e, pending);
        return (
          <span className="audit-outcome">
            <span className="decision-cell" title={outcome.title}>
              <StatusIndicator type={outcomeStatus(outcome.tone)}>{outcome.label}</StatusIndicator>
              {e.verification === 'unverified' ? (
                <span className="pill pill-bad" title={verification.unverified.title}>
                  Seal altered
                </span>
              ) : null}
            </span>
            <Result entry={e} plugins={plugins} />
          </span>
        );
      },
    },
    {
      id: 'on',
      header: 'On',
      cell: (e) => {
        const words = pluginEntryWords(e, plugins);
        const label = words?.on ?? entryTargetLabel(e, names);
        return (
          <span title={e.target || undefined}>
            <Target entry={e} label={label} />
          </span>
        );
      },
    },
    {
      id: 'risk',
      header: 'Risk',
      cell: (e) =>
        e.class ? (
          <span className={`pill ${classTone(e.class)}`} title={classHint(e.class)}>
            {classLabel(e.class)}
          </span>
        ) : (
          <span className="muted">—</span>
        ),
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title="Audit log"
        info="audit"
        description="Everything anyone asked Hearth to do, and how it went."
      />

      {verify.data && !verify.data.ok ? <VerifyBanner report={verify.data} /> : null}
      {verify.data?.ok ? (
        <p className="audit-sealed small muted" role="status">
          {verify.data.can_verify
            ? 'Seals verified: no entry has been changed or removed since it was written.'
            : 'This hub does not hold the key that checks seals: a master of the cluster can check them.'}
        </p>
      ) : null}

      {sheet ? (
        <Sheet
          title="Filters"
          description="Narrow the audit log."
          onClose={() => {
            setSheet(false);
          }}
          footer={
            <>
              <Button variant="ghost" disabled={!filtered} onClick={clear}>
                Clear filters
              </Button>
              <span className="sheet-foot-end">
                <Button
                  variant="primary"
                  onClick={() => {
                    setSheet(false);
                  }}
                >
                  Done
                </Button>
              </span>
            </>
          }
        >
          <div className="chip-filters-sheet">{chips}</div>
        </Sheet>
      ) : null}

      <Table
        label="Audit entries"
        title="Entries"
        items={entries}
        columns={columns}
        rowKey={(e) => rowKeys.get(e) ?? e.id}
        defaultSort={{ id: 'when', desc: true }}
        defaultPageSize={25}
        preferencesKey="audit"
        loading={audit.isPending}
        error={
          audit.isError ? (
            <Alert
              type="error"
              header="Could not load the audit log"
              action={
                <Button
                  onClick={() => {
                    void audit.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {loadErrorText(audit.error)}
            </Alert>
          ) : undefined
        }
        empty={
          <>
            <p>
              <strong>Nothing here</strong>
            </p>
            <p className="muted">
              No entries match these filters.
              {!filters.views && !filters.class && !filters.action ? ' Views are hidden: turn on Show views to list them.' : ''}
            </p>
            {filtered ? (
              <Button onClick={clear}>Clear filters</Button>
            ) : null}
          </>
        }
        propertyFilter={{ controls: filterControls, match: () => true, active: filtered, clear, remote: true }}
        onRowOpen={setOpen}
      />
      {audit.hasNextPage ? (
        <div className="audit-more">
          <Button
            disabled={audit.isFetchingNextPage}
            onClick={() => {
              void audit.fetchNextPage();
            }}
          >
            {audit.isFetchingNextPage ? 'Loading…' : 'Load older entries'}
          </Button>
          <span className="muted small">{`${String(entries.length)} entries loaded; the table pages through them.`}</span>
        </div>
      ) : null}
      {open ? (
        <Sheet
          title="Audit entry"
          description={new Date(open.ts).toLocaleString()}
          onClose={() => {
            setOpen(undefined);
          }}
        >
          <Detail entry={open} actors={actors} />
        </Sheet>
      ) : null}
    </main>
  );
}


/**
 * What an entry acted on: a device's name, the target itself, or a link to the runbook run it
 * answered, retried or started. The link keeps its click and keys from the row, which opens on them.
 */
function Target({ entry: e, label }: { entry: AuditEntry; label: string }) {
  const run = entryRun(e);
  if (run) {
    const text = e.action === 'runbook.start' ? label : runLabel(run);
    return (
      <a
        className="link"
        href={`#/runbooks/run/${encodeURIComponent(run)}`}
        title={`Open run ${run}`}
        onClick={(ev) => {
          ev.stopPropagation();
        }}
        onKeyDown={(ev) => {
          ev.stopPropagation();
        }}
      >
        {text}
      </a>
    );
  }
  if (!label) {
    return <span className="muted">—</span>;
  }
  return label === e.target && isIdLike(label) ? <span className="mono">{label}</span> : <>{label}</>;
}

/** An entry in full: who and from where, how policy decided, the raw fields and the detail. */
function Detail({ entry: e, actors }: { entry: AuditEntry; actors: ActorNames }) {
  const source = actorSource(e.actor_kind, e.actor_id);
  const seal = verification[e.verification];
  return (
    <>
      <dl className="audit-raw small">
        <dt>Who</dt>
        <dd>
          {entryActorLabel(e.actor_kind, e.actor_id, e.action, e, actors)}
          {e.action === 'admin.login' ? (
            signInSource(e) ? <span className="muted"> {signInSource(e)}</span> : null
          ) : source ? (
            <span className="muted"> · {source}</span>
          ) : null}{' '}
          <span className="mono muted">
            ({e.actor_kind}/{e.actor_id})
          </span>
        </dd>
        <dt>Policy</dt>
        <dd>
          {decisionText(e.decision)}
          {e.class ? <span className="muted"> · {classLabel(e.class).toLowerCase()}</span> : null}
        </dd>
        <dt>Action</dt>
        <dd className="mono">{e.action}</dd>
        {e.target ? (
          <>
            <dt>On</dt>
            <dd className="mono">{e.target}</dd>
          </>
        ) : null}
        {e.result ? (
          <>
            <dt>Result</dt>
            <dd className="mono">{e.result}</dd>
          </>
        ) : null}
        <dt>Seal</dt>
        <dd title={seal.title}>{seal.label}</dd>
      </dl>
      <pre className="mono">{JSON.stringify(e.detail, null, 2)}</pre>
    </>
  );
}

/** Why an action failed or was refused, under its outcome; nothing when the outcome says it all. */
function Result({ entry, plugins }: { entry: AuditEntry; plugins: PluginNames }) {
  const result = entry.result;
  if (
    result === 'started' ||
    result === 'read allowed' ||
    result === 'ok' ||
    result === '' ||
    result.startsWith('dry-run') ||
    result.startsWith('pending approval ')
  ) {
    return null;
  }
  const text = resultText(entry, plugins);
  return (
    <span className="muted audit-outcome-text" title={result}>
      {text}
    </span>
  );
}

function entries(n: number): string {
  return n === 1 ? '1 entry' : `${String(n)} entries`;
}

/** What `hearth audit verify` reports, when the log does not verify. */
function VerifyBanner({ report }: { report: AuditReport }) {
  const lines: string[] = [];
  for (const c of report.chains ?? []) {
    for (const m of c.missing ?? []) {
      lines.push(m.from === m.to ? `Entry ${String(m.from)} from ${c.origin} is missing.` : `Entries ${String(m.from)}–${String(m.to)} from ${c.origin} are missing.`);
    }
    if (c.unverified?.length) {
      lines.push(`Seal does not match: ${entries(c.unverified.length)} from ${c.origin} (forged or changed).`);
    }
    if (c.broken?.length) {
      lines.push(`Out of order: ${entries(c.broken.length)} from ${c.origin} (moved or replaced).`);
    }
    if (c.duplicates?.length) {
      lines.push(`${String(c.duplicates.length)} sequence numbers from ${c.origin} have two different entries.`);
    }
  }
  if (report.unsealed > 0) {
    lines.push(`No seal: ${entries(report.unsealed)} written since sealing started.`);
  }
  return (
    <div className="error-box audit-verify" role="alert">
      <strong>The audit log may have been tampered with.</strong>
      <ul>
        {lines.slice(0, 10).map((l) => (
          <li key={l}>{l}</li>
        ))}
      </ul>
      {lines.length > 10 ? <p>…and {lines.length - 10} more. Run hearth audit verify for the full report.</p> : null}
    </div>
  );
}
