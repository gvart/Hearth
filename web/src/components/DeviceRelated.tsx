// What else touches a device, on its page: the automations that name it and the last five audit
// entries about it. Both are existing reads (the automation files, and the audit log filtered by
// device); nothing here changes anything.

import { useQueries } from '@tanstack/react-query';
import { request, type AuditEntry, type Device } from '../api/client.ts';
import { useAudit } from '../api/hooks.ts';
import { useAutomations, type AutomationSource } from '../api/automations.ts';
import { automationMentions } from '../devicelist.ts';
import { relativeTime } from '../format.ts';
import { StatusIndicator } from './ui/index.tsx';

/** More automations than this are not read one by one; the page then says so. */
const maxRead = 30;
const shownEntries = 5;

function outcome(e: AuditEntry): { type: 'success' | 'error' | 'pending'; text: string } {
  if (e.decision === 'deny') {
    return { type: 'error', text: 'Denied' };
  }
  if (e.result.startsWith('error:')) {
    return { type: 'error', text: 'Failed' };
  }
  return e.result.startsWith('pending approval') ? { type: 'pending', text: 'Waiting for approval' } : { type: 'success', text: 'Allowed' };
}

export function DeviceRelated({ device, now }: { device: Device; now: number }) {
  const list = useAutomations();
  const files = (list.data ?? []).slice(0, maxRead);
  const sources = useQueries({
    queries: files.map((a) => ({
      queryKey: ['automations', 'related', a.id],
      queryFn: () => request<AutomationSource>('GET', `/automations/${encodeURIComponent(a.id)}`),
      enabled: a.id !== '',
      staleTime: 60_000,
    })),
  });
  const mine = files.filter((_, i) => {
    const y = sources[i]?.data?.yaml;
    return y !== undefined && automationMentions(y, device);
  });
  const reading = list.isPending || sources.some((s) => s.isPending && s.fetchStatus !== 'idle');

  const audit = useAudit({ device: device.id });
  const entries = (audit.data?.pages[0]?.entries ?? []).slice(0, shownEntries);

  return (
    <>
      <section className="panel-card" aria-label="Automations that name this device">
        <h2 className="card-label">Automations</h2>
        {list.isError ? (
          <p className="muted small">Could not read the automations: {list.error.message}</p>
        ) : reading ? (
          <p className="muted small">Looking…</p>
        ) : mine.length === 0 ? (
          <p className="muted small">No automation names this device.</p>
        ) : (
          <ul className="related-list">
            {mine.map((a) => (
              <li key={a.id}>
                <a href={`#/automations/edit/${encodeURIComponent(a.id)}`}>{a.id}</a>
                {a.description ? <span className="muted small"> {a.description}</span> : null}
              </li>
            ))}
          </ul>
        )}
        {(list.data?.length ?? 0) > maxRead ? <p className="muted small">Only the first {String(maxRead)} automations were read.</p> : null}
      </section>
      <section className="panel-card" aria-label="Recent activity on this device">
        <h2 className="card-label">Recent activity</h2>
        {audit.isError ? (
          <p className="muted small">Could not read the audit log: {audit.error.message}</p>
        ) : audit.isPending ? (
          <p className="muted small">Looking…</p>
        ) : entries.length === 0 ? (
          <p className="muted small">Nothing in the audit log is about this device yet.</p>
        ) : (
          <ul className="related-list">
            {entries.map((e) => {
              const o = outcome(e);
              return (
                <li key={e.id}>
                  <span className="mono">{e.action}</span> <span className="muted small">{relativeTime(e.ts, now)}</span>{' '}
                  <StatusIndicator type={o.type}>{o.text}</StatusIndicator>
                </li>
              );
            })}
          </ul>
        )}
        <p className="small">
          <a href="#/activity">All activity</a>
        </p>
      </section>
    </>
  );
}
