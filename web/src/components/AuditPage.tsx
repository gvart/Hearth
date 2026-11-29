import { Fragment, useDeferredValue, useEffect, useState } from 'react';
import type { ActionClass, AuditEntry, AuditFilter, AuditReport, AuditVerification, Decision } from '../api/client.ts';
import { useAudit, useAuditVerify, useDevices } from '../api/hooks.ts';
import { classHint, classLabel, classTone } from '../actionclass.ts';
import { actionLabel, actorKinds, actorLabel, targetLabel } from '../audit.ts';
import { displayName, relativeTime } from '../format.ts';
import { Tip } from './Tip.tsx';
import { PageHeader } from './ui/index.tsx';
import './AuditPage.css';

const ranges: { id: string; label: string; ms?: number }[] = [
  { id: '1h', label: 'Last hour', ms: 3_600_000 },
  { id: '24h', label: 'Last 24 hours', ms: 86_400_000 },
  { id: '7d', label: 'Last 7 days', ms: 7 * 86_400_000 },
  { id: '30d', label: 'Last 30 days', ms: 30 * 86_400_000 },
  { id: 'all', label: 'All time' },
];

const decisionLabel: Record<Decision, string> = { allow: 'Allowed', confirm: 'Held', deny: 'Denied' };
const decisionTone: Record<Decision, string> = { allow: 'pill-ok', confirm: 'pill-warn', deny: 'pill-bad' };
const verification: Record<AuditVerification, { label: string; tone: string; title: string }> = {
  verified: { label: 'Intact', tone: 'pill-ok', title: 'Sealed when it was written, and unchanged since.' },
  unverified: {
    label: 'Altered',
    tone: 'pill-bad',
    title: 'The seal does not match: the entry was forged or changed, or sealed with a key this hub does not know.',
  },
  legacy: { label: 'Not sealed', tone: 'pill-muted', title: 'Written before entries were sealed: nothing to check.' },
  unchecked: { label: 'Not checked', tone: 'pill-muted', title: 'This hub does not hold the key that checks seals.' },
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
}

const initial: Filters = { range: '24h', actor_kind: '', actor: '', action: '', class: '', decision: '', device: '' };

function sinceFor(range: string): string | undefined {
  const ms = ranges.find((r) => r.id === range)?.ms;
  return ms === undefined ? undefined : new Date(Date.now() - ms).toISOString();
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
 * A filter as a chip: its name and its value, a native select underneath. The chip is filled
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
  const active = props.value !== (props.neutral ?? '');
  return (
    <label className={`chip-filter${active ? ' is-active' : ''}`}>
      <span className="chip-filter-name">{props.label}</span>
      <select
        value={props.value}
        onChange={(e) => {
          props.onChange(e.target.value);
        }}
      >
        {props.any !== undefined ? <option value="">{props.any}</option> : null}
        {props.options.map((o) => (
          <option key={o.id} value={o.id}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );
}

/** The audit log: every policy decision, newest first, with filters. */
export function AuditPage() {
  const [filters, setFilters] = useState<Filters>(() => ({ ...initial, since: sinceFor(initial.range) }));
  const [open, setOpen] = useState<number>();
  const actor = useDeferredValue(filters.actor.trim());
  const devices = useDevices();
  const names = new Map((devices.data ?? []).map((d) => [d.id, displayName(d)]));

  const query: AuditFilter = {
    actor_kind: filters.actor_kind || undefined,
    actor: actor || undefined,
    action: filters.action || undefined,
    class: (filters.class || undefined) as ActionClass | undefined,
    decision: (filters.decision || undefined) as Decision | undefined,
    device: filters.device || undefined,
    since: filters.since,
  };
  const audit = useAudit(query);
  const verify = useAuditVerify();
  const entries = audit.data?.pages.flatMap((p) => p.entries) ?? [];
  const actions = audit.data?.pages[0]?.actions ?? [];
  const now = useNow(30_000);

  const set = (patch: Partial<Filters>) => {
    setFilters((f) => ({ ...f, ...patch }));
  };
  const filtered = Object.entries(filters).some(([k, v]) => k !== 'since' && v !== initial[k as keyof Filters]);

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Audit log <Tip id="audit" />
          </>
        }
        description="Everything anyone asked Hearth to do, and whether it was allowed."
      />

      {verify.data && !verify.data.ok ? <VerifyBanner report={verify.data} /> : null}
      {verify.data?.ok && verify.data.can_verify ? (
        <p className="audit-sealed small" role="status">
          <span className="pill pill-ok">Seal verified</span>
          <span className="muted">No entry has been changed or removed since it was written.</span>
        </p>
      ) : null}

      <div className="chip-filters" role="search" aria-label="Audit log filters">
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
          options={actions
            .map((a) => ({ id: a, label: actionLabel(a) }))
            .sort((x, y) => x.label.localeCompare(y.label))}
          onChange={(v) => {
            set({ action: v });
          }}
        />
        <Chip
          label="Result"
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
        <label className="chip-search">
          <span className="sr-only">Search who</span>
          <input
            type="search"
            placeholder="Search who: name or address"
            value={filters.actor}
            onChange={(e) => {
              set({ actor: e.target.value });
            }}
          />
        </label>
        {filtered ? (
          <button
            className="btn btn-ghost btn-small"
            type="button"
            onClick={() => {
              setFilters({ ...initial, since: sinceFor(initial.range) });
            }}
          >
            Clear filters
          </button>
        ) : null}
      </div>

      {audit.isError ? (
        <div className="error-box" role="alert">
          Could not load the audit log: {audit.error.message}
        </div>
      ) : audit.isPending ? (
        <p className="muted">Loading the audit log…</p>
      ) : entries.length === 0 ? (
        <div className="empty">
          <h2>Nothing here</h2>
          <p className="muted">No entries match these filters.</p>
        </div>
      ) : (
        <>
          <div className="table-wrap">
            <table className="devices audit">
              <thead>
                <tr>
                  <th>When</th>
                  <th>Who</th>
                  <th>What</th>
                  <th>On</th>
                  <th>Risk</th>
                  <th>Result</th>
                  <th>Seal</th>
                </tr>
              </thead>
              <tbody>
                {entries.map((e) => (
                  <Fragment key={e.id}>
                    <Row
                      entry={e}
                      now={now}
                      names={names}
                      open={open === e.id}
                      onToggle={() => {
                        setOpen(open === e.id ? undefined : e.id);
                      }}
                    />
                    {open === e.id ? (
                      <tr className="audit-detail">
                        <td colSpan={7}>
                          <dl className="audit-raw small">
                            <dt>Who</dt>
                            <dd className="mono">
                              {e.actor_kind}/{e.actor_id}
                            </dd>
                            <dt>Action</dt>
                            <dd className="mono">{e.action}</dd>
                            {e.target ? (
                              <>
                                <dt>On</dt>
                                <dd className="mono">{e.target}</dd>
                              </>
                            ) : null}
                            {e.class ? (
                              <>
                                <dt>Policy class</dt>
                                <dd className="mono">{e.class}</dd>
                              </>
                            ) : null}
                          </dl>
                          <pre className="mono">{JSON.stringify(e.detail, null, 2)}</pre>
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
          {audit.hasNextPage ? (
            <div className="load-more">
              <button
                className="btn btn-ghost"
                type="button"
                disabled={audit.isFetchingNextPage}
                onClick={() => {
                  void audit.fetchNextPage();
                }}
              >
                {audit.isFetchingNextPage ? 'Loading…' : 'Load older entries'}
              </button>
            </div>
          ) : null}
        </>
      )}
    </main>
  );
}

function Row({
  entry: e,
  now,
  names,
  open,
  onToggle,
}: {
  entry: AuditEntry;
  now: number;
  names: Map<string, string>;
  open: boolean;
  onToggle: () => void;
}) {
  const target = e.target ? targetLabel(e.target, names) : '';
  return (
    <tr
      tabIndex={0}
      aria-expanded={open}
      onClick={onToggle}
      onKeyDown={(ev) => {
        if (ev.key === 'Enter' || ev.key === ' ') {
          ev.preventDefault();
          onToggle();
        }
      }}
    >
      <td className="muted" title={new Date(e.ts).toLocaleString()}>
        {relativeTime(e.ts, now)}
      </td>
      <td className="wrap" title={`${e.actor_kind}/${e.actor_id}`}>
        {actorLabel(e.actor_kind, e.actor_id)}
      </td>
      <td className="wrap" title={e.action}>
        {actionLabel(e.action)}
      </td>
      <td className="wrap" title={e.target || undefined}>
        {target ? (
          target === e.target ? (
            <span className="mono">{target}</span>
          ) : (
            target
          )
        ) : (
          <span className="muted">—</span>
        )}
      </td>
      <td>
        {e.class ? (
          <span className={`pill ${classTone(e.class)}`} title={classHint(e.class)}>
            {classLabel(e.class)}
          </span>
        ) : (
          <span className="muted">—</span>
        )}
      </td>
      <td className="wrap audit-result">
        <span className="audit-outcome">
          <span className="decision-cell">
            <span className={`pill ${decisionTone[e.decision]}`}>{decisionLabel[e.decision]}</span>
            {e.result.startsWith('dry-run') ? <span className="pill pill-muted">dry run</span> : null}
            {e.result.startsWith('error:') ? <span className="pill pill-bad">Failed</span> : null}
          </span>
          <Result result={e.result} />
        </span>
      </td>
      <td>
        <span className={`pill ${verification[e.verification].tone}`} title={verification[e.verification].title}>
          {verification[e.verification].label}
        </span>
      </td>
    </tr>
  );
}

/** What became of an action, beyond the decision. The hub records a started action before it runs. */
function Result({ result }: { result: string }) {
  if (result === 'started') {
    return (
      <span
        className="pill pill-warn"
        title="The action is still running, the hub stopped before it could report the result, or a cluster lost its leader while writing this entry and the action was refused. It may also have run with its result unrecorded."
      >
        No outcome recorded
      </span>
    );
  }
  // A read is recorded before it runs: "read allowed" adds nothing to Allowed.
  if (result === 'read allowed' || result === 'ok' || result === '') {
    return null;
  }
  // Allowed, then failed while it ran: the row says Failed, this says why.
  const text = result.startsWith('error:') ? result.slice('error:'.length).trim() : result;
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
