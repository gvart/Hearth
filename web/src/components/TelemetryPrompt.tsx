import { useState } from 'react';
import { useSession, useSetTelemetry, useTelemetry } from '../api/hooks.ts';
import { telemetryDocsURL, telemetryFields, telemetryView } from '../telemetry.ts';
import { Banner } from './ui/index.tsx';

/**
 * Asks the admin once, after sign-in, whether to share anonymous usage stats: one line across the
 * top of the page, the full list of what is sent behind Details. Nothing is sent until yes.
 */
export function TelemetryPrompt() {
  const view = telemetryView(useTelemetry().data);
  const set = useSetTelemetry();
  const [details, setDetails] = useState(false);
  if (view !== 'ask') {
    return null;
  }
  return (
    <Banner
      tone="neutral"
      label="Share anonymous usage stats?"
      actions={
        <>
          <button
            className="btn btn-ghost btn-small"
            type="button"
            aria-expanded={details}
            aria-controls="telemetry-details"
            onClick={() => {
              setDetails(!details);
            }}
          >
            {details ? 'Hide details' : 'Details'}
          </button>
          <button
            className="btn btn-small"
            type="button"
            disabled={set.isPending}
            onClick={() => {
              set.mutate(false);
            }}
          >
            No
          </button>
          <button
            className="btn btn-primary btn-small"
            type="button"
            disabled={set.isPending}
            onClick={() => {
              set.mutate(true);
            }}
          >
            Yes, share
          </button>
        </>
      }
    >
      <p>
        <strong>Share anonymous usage stats?</strong>{' '}
        <span className="muted telemetry-lead">A weekly count for the Hearth project. Nothing is sent until you say yes.</span>
      </p>
      {details ? (
        <div id="telemetry-details" className="telemetry-details small">
          <p>If you say yes, this hub sends once a week, and nothing else:</p>
          <ul>
            {telemetryFields.map((f) => (
              <li key={f}>{f}</li>
            ))}
          </ul>
          <p className="muted">
            No IP addresses, hostnames, device or cluster names, URLs or credentials. You can change this later at the
            bottom of the page.{' '}
            <a href={telemetryDocsURL} target="_blank" rel="noreferrer">
              What is sent, and where
            </a>
          </p>
        </div>
      ) : null}
      {set.isError ? (
        <p className="error" role="alert">
          {set.error.message}
        </p>
      ) : null}
    </Banner>
  );
}

/** The answer, with a toggle to change it; or that the hub turned telemetry off. */
export function TelemetryStatus() {
  const view = telemetryView(useTelemetry().data);
  const set = useSetTelemetry();
  const version = useSession().data?.version;
  const hub = version ? <>Hearth {version} · </> : null;
  if (view === 'loading' || view === 'ask') {
    return hub ? <footer className="telemetry-status small muted">Hearth {version}</footer> : null;
  }
  return (
    <footer className="telemetry-status small muted">
      {hub}
      {view === 'env-off' ? (
        <>Anonymous usage stats are turned off on the hub (HEARTH_TELEMETRY=off).</>
      ) : (
        <>
          Anonymous usage stats: {view === 'on' ? 'shared weekly' : 'off'}.{' '}
          <button
            className="link"
            type="button"
            disabled={set.isPending}
            onClick={() => {
              set.mutate(view !== 'on');
            }}
          >
            {view === 'on' ? 'Stop sharing' : 'Share'}
          </button>
        </>
      )}{' '}
      <a href={telemetryDocsURL} target="_blank" rel="noreferrer">
        What is sent
      </a>
      {set.isError ? <span role="alert"> {set.error.message}</span> : null}
    </footer>
  );
}
