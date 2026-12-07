import { useState } from 'react';
import { useSession, useSetTelemetry, useTelemetry } from '../api/hooks.ts';
import { promptSnoozed, snoozeKey, snoozeMs, telemetryDocsURL, telemetryFields, telemetryView } from '../telemetry.ts';
import { Button, Card } from './ui/index.tsx';

function snoozed(): boolean {
  try {
    return promptSnoozed(localStorage.getItem(snoozeKey), Date.now());
  } catch {
    return false;
  }
}

/** The full list of what an opted-in hub sends, and where to read more. */
function TelemetryDetails({ id, onHome = false }: { id?: string; onHome?: boolean }) {
  return (
    <div id={id} className="telemetry-details small">
      <p>If you say yes, this hub sends once a week, and nothing else:</p>
      <ul>
        {telemetryFields.map((f) => (
          <li key={f}>{f}</li>
        ))}
      </ul>
      <p className="muted">
        No IP addresses, hostnames, device or cluster names, URLs or credentials.{' '}
        <a href={telemetryDocsURL} target="_blank" rel="noreferrer">
          What is sent, and where
        </a>
      </p>
      {onHome ? (
        <p className="muted">
          Not now asks again in 30 days. <a href="#/settings">Change your answer in Settings</a> at any time.
        </p>
      ) : null}
    </div>
  );
}

/**
 * Asks the admin, on Home, whether to share anonymous usage stats: a card until they answer, the
 * full list of what is sent behind Details. Nothing is sent until yes. Not now, its one way to
 * dismiss it, hides it for 30 days in this browser; No, like any change of answer, is in Settings,
 * General, which Details links to quietly.
 */
export function TelemetryPrompt() {
  const view = telemetryView(useTelemetry().data);
  const set = useSetTelemetry();
  const [details, setDetails] = useState(false);
  const [hidden, setHidden] = useState(snoozed);
  if (view !== 'ask' || hidden) {
    return null;
  }
  const snooze = () => {
    try {
      localStorage.setItem(snoozeKey, String(Date.now() + snoozeMs));
    } catch {
      // Private mode: hidden until the page reloads.
    }
    setHidden(true);
  };
  return (
    <Card
      className="telemetry-card"
      labelledBy="telemetry-title"
      title="Share anonymous usage stats?"
    >
      <p className="muted small">
        A weekly count for the Hearth project, to see which versions and integrations are in use. Nothing is sent until
        you say yes.
      </p>
      {details ? <TelemetryDetails id="telemetry-details" onHome /> : null}
      <div className="telemetry-actions telemetry-actions-split">
        <Button
          variant="ghost"
          small
          aria-expanded={details}
          aria-controls="telemetry-details"
          onClick={() => {
            setDetails(!details);
          }}
        >
          {details ? 'Hide details' : 'What is sent'}
        </Button>
        <span className="telemetry-answer">
          <Button variant="ghost" small onClick={snooze}>
            Not now
          </Button>
          {/* No primary: the page's one action is the next getting-started step, and sharing is never urged. */}
          <Button
            small
            disabled={set.isPending}
            onClick={() => {
              set.mutate(true);
            }}
          >
            Yes, share
          </Button>
        </span>
      </div>
      {set.isError ? (
        <p className="error" role="alert">
          {set.error.message}
        </p>
      ) : null}
    </Card>
  );
}

/** Settings, General: the answer, and a way to give or change it. */
export function TelemetryCard() {
  const view = telemetryView(useTelemetry().data);
  const set = useSetTelemetry();
  if (view === 'loading') {
    return null;
  }
  return (
    <Card className="telemetry-card" labelledBy="telemetry-settings-title" title="Anonymous usage stats">
      <p className="muted small">
        {view === 'env-off'
          ? 'Turned off on the hub (HEARTH_TELEMETRY=off).'
          : view === 'on'
            ? 'Shared: this hub sends a weekly count to the Hearth project.'
            : view === 'off'
              ? 'Off: this hub sends nothing.'
              : 'Not answered yet: this hub sends nothing until you say yes.'}
      </p>
      <TelemetryDetails />
      {view === 'env-off' ? null : (
        <div className="telemetry-actions">
          {view !== 'off' ? (
            <Button
              small
              disabled={set.isPending}
              onClick={() => {
                set.mutate(false);
              }}
            >
              {view === 'on' ? 'Stop sharing' : 'No'}
            </Button>
          ) : null}
          {view !== 'on' ? (
            <Button
              small
              disabled={set.isPending}
              onClick={() => {
                set.mutate(true);
              }}
            >
              {view === 'off' ? 'Share' : 'Yes, share'}
            </Button>
          ) : null}
        </div>
      )}
      {set.isError ? (
        <p className="error" role="alert">
          {set.error.message}
        </p>
      ) : null}
    </Card>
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
