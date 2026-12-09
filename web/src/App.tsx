import { useQueryClient } from '@tanstack/react-query';
import { Suspense, useCallback, useEffect, useRef, useState } from 'react';
import { useSession } from './api/hooks.ts';
import { Alert } from './components/ui/feedback.tsx';
import { Button } from './components/ui/Button.tsx';
import { ErrorBoundary } from './components/ui/ErrorBoundary.tsx';
import { ApproveLinkPage } from './components/ApproveLinkPage.tsx';
import { GuestPanelPage } from './components/GuestPanelPage.tsx';
import { Shell } from './components/Shell.tsx';
import { Login } from './components/Login.tsx';
import { SecureBanner } from './components/SecureBanner.tsx';
import { hubDownText, retryDelayMs, type HubDownText } from './hubdown.ts';
import { lazyRetry } from './pageerror.ts';
import { isKiosk, panelToken } from './panels.ts';

/** The token of an approval link (#/approve/<token>), opened without a session. */
const approveRoute = '#/approve/';

/** A device's web terminal (#/terminal/<device id>), in a tab of its own. */
const terminalRoute = '#/terminal/';

// Loaded on demand: xterm.js is most of its weight. A load that failed is tried again on the next draw.
const TerminalPage = lazyRetry(() => import('./components/TerminalPage.tsx'));

/** The URL hash, kept current. */
function useHash(): string {
  const [hash, setHash] = useState(() => window.location.hash);
  useEffect(() => {
    const onHash = () => {
      setHash(window.location.hash);
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);
  return hash;
}

export function App() {
  const hash = useHash();
  // A panel's share link (/p/<token>) needs no session: the link is the credential.
  const panel = panelToken(window.location.pathname);
  if (panel !== null) {
    return <GuestPanelPage token={panel} kiosk={isKiosk(window.location.search)} />;
  }
  if (hash.startsWith(approveRoute)) {
    const token = hash.slice(approveRoute.length);
    return <ApproveLinkPage key={token} token={token} />;
  }
  return (
    <>
      {hash.startsWith(terminalRoute) ? null : <SecureBanner />}
      <Main hash={hash} />
    </>
  );
}

/**
 * Tries the session again while it cannot be read, backing off from 2 s to 30 s; Retry tries at once.
 * Once the hub answers again, every query left with an error is refetched, so its page heals by itself.
 */
function useHubRetry(down: boolean, refetch: () => unknown): () => void {
  const qc = useQueryClient();
  const [failures, setFailures] = useState(1);
  const [wasDown, setWasDown] = useState(down);
  if (down !== wasDown) {
    setWasDown(down);
    setFailures(1);
  }
  useEffect(() => {
    if (!down) {
      return;
    }
    const t = setTimeout(() => {
      setFailures((n) => n + 1);
      void refetch();
    }, retryDelayMs(failures));
    return () => {
      clearTimeout(t);
    };
  }, [down, failures, refetch]);
  const back = useRef(false);
  useEffect(() => {
    if (down) {
      back.current = true;
    } else if (back.current) {
      back.current = false;
      void qc.invalidateQueries({ predicate: (q) => q.state.status === 'error' });
    }
  }, [down, qc]);
  return useCallback(() => {
    setFailures(1);
    void refetch();
  }, [refetch]);
}

/** The hub never answered since this page opened: there is no session to draw the app for. */
function Unreachable({ text, onRetry }: { text: HubDownText; onRetry: () => void }) {
  useEffect(() => {
    document.title = 'Cannot reach the hub · Hearth';
  }, []);
  return (
    <main className="login">
      <Alert
        type="error"
        header={text.header}
        action={<Button onClick={onRetry}>Retry now</Button>}
      >
        {text.detail} This page comes back when the hub does.
      </Alert>
    </main>
  );
}

function Main({ hash }: { hash: string }) {
  const session = useSession();
  // The last failure, kept while a retry runs (a query with no data is pending again then) and
  // dropped once the session is read.
  const [failure, setFailure] = useState<Error | null>(null);
  if (session.error && session.error !== failure) {
    setFailure(session.error);
  }
  if (session.isSuccess && failure !== null) {
    setFailure(null);
  }
  const down = failure !== null;
  const retry = useHubRetry(down, session.refetch);

  if (session.isPending && !down) {
    return null;
  }
  // A session read before the hub went away keeps the app on screen, with its last data, under a
  // banner; only a page that never reached the hub has nothing to draw.
  if (session.data === undefined) {
    return <Unreachable text={hubDownText(failure)} onRetry={retry} />;
  }
  if (session.data === null) {
    return <Login />;
  }
  if (hash.startsWith(terminalRoute)) {
    const id = decodeURIComponent(hash.slice(terminalRoute.length));
    // The hub coming back draws a terminal that could not load again.
    return (
      <ErrorBoundary
        resetKey={`${id}|${down ? 'down' : 'up'}`}
        hubDown={down}
        onError={() => {
          if (!down) {
            void session.refetch();
          }
        }}
      >
        <Suspense fallback={null}>
          <TerminalPage key={id} deviceId={id} />
        </Suspense>
      </ErrorBoundary>
    );
  }
  return <Shell hubDown={down ? { ...hubDownText(failure), onRetry: retry } : undefined} />;
}
