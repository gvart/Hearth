import { useState, type ReactNode } from 'react';
import type { Device } from '../api/client.ts';
import { ApiError } from '../api/client.ts';
import {
  useProtocolCommand,
  useProtocolHistory,
  useRemoveProtocolDevice,
  type ProtocolCommandResult,
} from '../api/deviceprotocol.ts';
import {
  parseParams,
  plotDomain,
  plottable,
  protocolEntityKindLabel,
  protocolValueText,
  stepPoints,
  type ProtocolCommandSpec,
  type ProtocolEntity,
  type ProtocolFacts,
  type ProtocolHistory,
  type ProtocolSeries,
} from '../deviceprotocol.ts';
import { plotPosition } from '../metrics.ts';
import { displayName, relativeTime, statusLabel } from '../format.ts';
import { fullDate } from '../time.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { devicesHash } from '../nav.ts';
import { Alert, PageHeader, StatusIndicator } from './ui/index.tsx';
import { shortWhen } from '../devicedetail.ts';
import { deviceStatusType } from '../devicelist.ts';
import './ProtocolDevicePage.css';

/**
 * The page of a device that joined over MQTT with the Device Protocol
 * (docs/spec/device-protocol-v1.md): it has no agent, so none of an agent's
 * panels. It shows what the device announced, its latest state and readings,
 * which follow the device's events, their recent history as this hub
 * recorded it, a form per command it takes, and its removal.
 */
export function ProtocolDevicePage({ device, facts, now }: { device: Device; facts: ProtocolFacts; now: number }) {
  const labels = Object.entries(device.labels);
  const history = useProtocolHistory(device.id).data;
  const seriesOf = (kind: ProtocolSeries['kind'], key: string) =>
    history?.series.find((s) => s.kind === kind && s.key === key);
  const telemetry = Object.entries(facts.telemetry).sort(([a], [b]) => a.localeCompare(b));
  const about = [facts.manufacturer, facts.model].filter(Boolean).join(' ');
  // Offline, what the page shows is the device's last report: its cards say from when.
  const offlineSince = device.status === 'offline' ? shortWhen(device.last_seen, now) : '';
  const asOf = offlineSince ? `As of ${offlineSince}` : undefined;
  return (
    <main className="content device-page">
      <PageHeader
        title={displayName(device)}
        description={
          <span className="status-line">
            <StatusIndicator type={deviceStatusType(device.status)}>{statusLabel(device.status)}</StatusIndicator>
            <span> · Device Protocol</span>
            {about ? <span> · {about}</span> : null}
          </span>
        }
      />

      {device.status === 'offline' ? (
        <div className="device-banner">
          <Alert
            type="info"
            header={offlineSince ? `${displayName(device)} has been offline since ${offlineSince}` : `${displayName(device)} is offline`}
          >
            It stopped reporting, so what this page shows is as of its last report. Check that the device is powered on and
            on the network, and that it can reach the hub's MQTT broker.
          </Alert>
        </div>
      ) : null}

      <div className="device-grid">
        <Section title={`Entities (${String(facts.entities.length)})`} wide note={asOf}>
          {facts.entities.length ? (
            <table className="mini">
              <thead>
                <tr>
                  <th>Entity</th>
                  <th>Kind</th>
                  <th className="num">Value</th>
                  <th className="protocol-recent">Recent</th>
                </tr>
              </thead>
              <tbody>
                {facts.entities.map((e) => (
                  <tr key={e.id}>
                    <td>
                      {e.name || e.id}
                      {e.name ? <span className="disk-sub mono">{e.id}</span> : null}
                    </td>
                    <td className="muted">{protocolEntityKindLabel[e.kind]}</td>
                    <td className="num mono">{protocolValueText(e, facts.state[e.id])}</td>
                    <td className="protocol-recent">
                      {e.kind === 'button' ? null : <Trend series={seriesOf('state', e.id)} entity={e} now={now} />}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="muted small">The device announced no entities.</p>
          )}
          <p className="muted small">
            Updated <span title={fullDate(facts.updated_at)}>{relativeTime(facts.updated_at, now)}</span>.
            {' '}
            {keptText(history)}
          </p>
        </Section>

        <RecentValues history={history} entities={facts.entities} now={now} />

        <Section title={`Commands (${String(facts.commands.length)})`} wide>
          {facts.commands.length ? (
            <>
              <p className="muted small">
                Each command is a{' '}
                <span className={`pill pill-${facts.command_class === 'dangerous' ? 'warn' : 'ok'}`}>
                  {facts.command_class || 'dangerous'}
                </span>{' '}
                action: Hearth cannot know what the device does with it, so it asks for the admin password again, and
                audits it.
              </p>
              {device.status !== 'online' ? (
                <p className="muted small">The device is offline: it gets no commands until it connects again.</p>
              ) : null}
              {facts.commands.map((c) => (
                <CommandForm key={c.name} device={device} spec={c} />
              ))}
            </>
          ) : (
            <p className="muted small">The device announced no commands.</p>
          )}
        </Section>

        <Section title="Device">
          <Row k="ID" v={<span className="mono">{device.id}</span>} />
          <Row k="Protocol id" v={<span className="mono">{facts.id}</span>} />
          <Row k="Model" v={facts.model} />
          <Row k="Manufacturer" v={facts.manufacturer} />
          <Row k="Software" v={facts.sw_version} />
          <Row k="First seen" v={<span title={fullDate(device.first_seen)}>{relativeTime(device.first_seen, now)}</span>} />
          <Row
            k="Last seen"
            v={
              device.status === 'online' ? (
                'now'
              ) : device.status === 'unknown' ? undefined : (
                <span title={fullDate(device.last_seen)}>{relativeTime(device.last_seen, now)}</span>
              )
            }
          />
          <Row
            k="Labels"
            v={
              labels.length ? (
                <span className="chips">
                  {labels.map(([k, v]) => (
                    <span className="chip" key={k}>
                      {k}={v}
                    </span>
                  ))}
                </span>
              ) : undefined
            }
          />
        </Section>

        <Section title={`Telemetry (${String(telemetry.length)})`} note={asOf}>
          {telemetry.length ? (
            telemetry.map(([k, v]) => (
              <Row
                key={k}
                k={k}
                v={
                  <span className="protocol-telemetry">
                    <Trend series={seriesOf('telemetry', k)} entity={{ kind: 'sensor' }} now={now} />
                    <span className="mono">{v ?? '—'}</span>
                  </span>
                }
              />
            ))
          ) : (
            <p className="muted small">Not reported yet.</p>
          )}
        </Section>

        <Section title="Access">
          <RemoveProtocolDevice device={device} facts={facts} />
        </Section>
      </div>
    </main>
  );
}

/** How much history this hub keeps, once it said. */
function keptText(history: ProtocolHistory | undefined): string {
  if (!history) {
    return 'Hearth keeps the latest value of each.';
  }
  const hours = Math.round(history.retention / 3600);
  return `This hub keeps the last ${String(history.max_points)} values of each, up to ${String(hours)} hours, from its own MQTT broker.`;
}

const trendW = 120;
const trendH = 28;

/**
 * A small trend of a series: a line for numbers, a step line for On/Off, the
 * last few values for text. Nothing while there is no history.
 */
function Trend({
  series,
  entity,
  now,
}: {
  series: ProtocolSeries | undefined;
  entity: Pick<ProtocolEntity, 'kind' | 'unit'>;
  now: number;
}) {
  const first = series?.points[0];
  if (!series || !first) {
    return <span className="muted small">—</span>;
  }
  const pts = plottable(series.points);
  if (!pts) {
    const recent = changes(series.points.map(([, v]) => protocolValueText(entity, v))).slice(-3);
    return <span className="muted small protocol-trend-text">{recent.join(' → ')}</span>;
  }
  const onOff = series.points.every(([, v]) => v === null || typeof v === 'boolean');
  const start = first[0];
  const end = Math.max(now, series.points.at(-1)?.[0] ?? now);
  const domain = plotDomain(pts, onOff);
  const line = (onOff ? stepPoints(pts, end) : pts)
    .map((p) => {
      const [x, y] = plotPosition(p, start, end, domain);
      // A margin, so a line at the top or the bottom shows whole.
      return `${(x * trendW).toFixed(1)},${(2 + y * (trendH - 4)).toFixed(1)}`;
    })
    .join(' ');
  return (
    <svg
      className="protocol-trend"
      viewBox={`0 0 ${String(trendW)} ${String(trendH)}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={`${String(series.points.length)} recent values since ${fullDate(start)}`}
    >
      <title>{`${String(series.points.length)} values since ${fullDate(start)}`}</title>
      {pts.length > 1 || onOff ? (
        <polyline points={line} className="metric-line" />
      ) : (
        <path d={`M${line.replace(',', ' ')}h0.01`} className="metric-dots" />
      )}
    </svg>
  );
}

/** Values without their repeats: what changed. */
function changes(values: string[]): string[] {
  return values.filter((v, i) => i === 0 || v !== values[i - 1]);
}

/** The newest values of one series, newest first, as `hearth device history` prints them. */
function RecentValues({
  history,
  entities,
  now,
}: {
  history: ProtocolHistory | undefined;
  entities: ProtocolEntity[];
  now: number;
}) {
  const [picked, setPicked] = useState('');
  // The entities in the order the device announced them, then its readings.
  const order = (s: ProtocolSeries) => (s.kind === 'state' ? entities.findIndex((e) => e.id === s.key) : entities.length);
  const series = (history?.series ?? []).slice().sort((a, b) => order(a) - order(b));
  if (series.length === 0) {
    return null;
  }
  const id = (s: ProtocolSeries) => `${s.kind}/${s.key}`;
  const current = series.find((s) => id(s) === picked) ?? series[0];
  if (!current) {
    return null;
  }
  const entity: Pick<ProtocolEntity, 'kind' | 'unit'> =
    current.kind === 'state' ? (entities.find((e) => e.id === current.key) ?? { kind: 'sensor' }) : { kind: 'sensor' };
  const rows = current.points.slice(-20).reverse();
  return (
    <Section title="Recent values" wide>
      <label className="protocol-recent-pick small">
        <span className="muted">Entity or reading</span>
        <select
          value={id(current)}
          onChange={(e) => {
            setPicked(e.target.value);
          }}
        >
          {series.map((s) => (
            <option key={id(s)} value={id(s)}>
              {s.kind === 'state' ? (entities.find((e) => e.id === s.key)?.name ?? s.key) : `${s.key} (telemetry)`}
            </option>
          ))}
        </select>
      </label>
      <table className="mini">
        <thead>
          <tr>
            <th>Time</th>
            <th className="num">Value</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(([t, v]) => (
            <tr key={t}>
              <td className="muted" title={fullDate(t)}>
                {relativeTime(new Date(t).toISOString(), now)}
              </td>
              <td className="num mono">{protocolValueText(entity, v)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="muted small">
        The newest {String(rows.length)} of {String(current.points.length)} kept.
      </p>
    </Section>
  );
}

/** One command the device announced: its params, if it takes any, and its last result. */
function CommandForm({ device, spec }: { device: Device; spec: ProtocolCommandSpec }) {
  const [params, setParams] = useState('');
  const [invalid, setInvalid] = useState('');
  const send = useProtocolCommand(device.id);
  const fieldId = `params-${spec.name}`;
  const failed = send.isError ? failedResult(send.error) : undefined;
  return (
    <form
      className="protocol-command"
      onSubmit={(e) => {
        e.preventDefault();
        const p = parseParams(params);
        if (!p.ok) {
          setInvalid(p.error);
          return;
        }
        setInvalid('');
        send.mutate({ command: spec.name, params: p.params });
      }}
    >
      <div className="protocol-command-name">
        <span className="mono">{spec.name}</span>
        {spec.description ? <span className="muted small">{spec.description}</span> : null}
      </div>
      <input
        id={fieldId}
        className="mono"
        type="text"
        aria-label={`Params of ${spec.name} (optional JSON object)`}
        placeholder="params, optional JSON object"
        value={params}
        onChange={(e) => {
          setParams(e.target.value);
        }}
        spellCheck={false}
        autoComplete="off"
      />
      <button className="btn btn-small" type="submit" disabled={send.isPending || device.status !== 'online'}>
        {send.isPending ? 'Sending…' : 'Send'}
      </button>
      {invalid ? (
        <p className="error-box small protocol-command-result" role="alert">
          {invalid}
        </p>
      ) : null}
      {send.isSuccess ? (
        <p className="ok-box small protocol-command-result" role="status">
          OK{send.data.message ? `: ${send.data.message}` : ''}
        </p>
      ) : null}
      {send.isError ? (
        <p className="error-box small protocol-command-result" role="alert">
          {failed ? `The device answered that it failed${failed.message ? `: ${failed.message}` : ''}.` : send.error.message}
        </p>
      ) : null}
    </form>
  );
}

/** The device's own answer, when it said the command failed (a 502 that carries it). */
function failedResult(err: Error): ProtocolCommandResult | undefined {
  if (err instanceof ApiError && err.code === 'command_failed') {
    return err.body as ProtocolCommandResult;
  }
  return undefined;
}

/** Removes the device and its MQTT user, as `hearth device remove` does. */
function RemoveProtocolDevice({ device, facts }: { device: Device; facts: ProtocolFacts }) {
  const [open, setOpen] = useState(false);
  const remove = useRemoveProtocolDevice();
  return (
    <>
      <p className="muted small">
        Removing takes the device&apos;s MQTT user out of this hub&apos;s clients file, which disconnects it and refuses its
        next login, then the device itself.
      </p>
      <div>
        <button
          className="btn btn-danger btn-small"
          type="button"
          onClick={() => {
            remove.reset();
            setOpen(true);
          }}
        >
          Remove device
        </button>
      </div>
      {open ? (
        <ConfirmDialog
          title={`Remove ${displayName(device)}`}
          actionClass="dangerous"
          confirmLabel="Remove"
          pendingLabel="Removing…"
          pending={remove.isPending}
          error={remove.isError ? remove.error.message : undefined}
          done={
            remove.isSuccess ? (
              remove.data.mqtt_user_removed ? (
                <>
                  Removed. Its MQTT user <span className="mono">{facts.id}</span> is gone from this hub&apos;s clients file:
                  the device cannot log in again until you give it a user anew.
                </>
              ) : (
                <>
                  Removed, but this hub&apos;s clients file had no MQTT user <span className="mono">{facts.id}</span>. Remove
                  it from the clients file of the hub the device connects to, or it announces itself again.
                </>
              )
            ) : undefined
          }
          asksPassword
          typeToConfirm={displayName(device)}
          onConfirm={() => {
            remove.mutate(device.id);
          }}
          onClose={() => {
            setOpen(false);
            if (remove.isSuccess) {
              window.location.hash = devicesHash;
              void remove.forget();
            }
          }}
        >
          <p>
            <strong>{displayName(device)}</strong> (<span className="mono">{facts.id}</span>) is removed from Hearth, and
            its MQTT user from this hub&apos;s clients file. To bring it back, give it a user again and restart the hub.
          </p>
        </ConfirmDialog>
      ) : null}
    </>
  );
}

/** A card; note, when set, sits quietly beside the title ("As of 16:20"). */
function Section({ title, wide = false, note, children }: { title: string; wide?: boolean; note?: string; children: ReactNode }) {
  return (
    <section className={wide ? 'panel-card card-wide' : 'panel-card'}>
      <h2 className="card-label">
        {title}
        {note ? <span className="card-note">{note}</span> : null}
      </h2>
      {children}
    </section>
  );
}

function Row({ k, v }: { k: string; v: ReactNode }) {
  return (
    <div className="kv">
      <span className="muted">{k}</span>
      <span>{v ?? '—'}</span>
    </div>
  );
}
