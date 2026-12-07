import { lazy, Suspense, useCallback, useEffect, useState } from 'react';
import { useSession } from './api/hooks.ts';
import { Alert } from './components/ui/feedback.tsx';
import { Button } from './components/ui/Button.tsx';
import { ApproveLinkPage } from './components/ApproveLinkPage.tsx';
import { GuestPanelPage } from './components/GuestPanelPage.tsx';
import { Shell } from './components/Shell.tsx';
import { Login } from './components/Login.tsx';
import { SecureBanner } from './components/SecureBanner.tsx';
import { ToastHost } from './components/ui/Toast.tsx';
import { isKiosk, panelToken } from './panels.ts';

/** The token of an approval link (#/approve/<token>), opened without a session. */
const approveRoute = '#/approve/';

/** A device's web terminal (#/terminal/<device id>), in a tab of its own. */
const terminalRoute = '#/terminal/';

// Loaded on demand: xterm.js is most of its weight.
const TerminalPage = lazy(() => import('./components/TerminalPage.tsx'));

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

/** How long to wait before trying the hub again after this many failures: 2 s, doubling, up to 30 s. */
function retryDelayMs(failures: number): number {
  return Math.min(30_000, 2_000 * 2 ** Math.max(0, failures - 1));
}

/** The hub does not answer: what it was, a Retry, and an automatic try again that backs off. */
function Unreachable({ message, retrying, onRetry }: { message: string; retrying: boolean; onRetry: () => void }) {
  const [failures, setFailures] = useState(1);
  useEffect(() => {
    const t = setTimeout(() => {
      setFailures((n) => n + 1);
      onRetry();
    }, retryDelayMs(failures));
    return () => {
      clearTimeout(t);
    };
  }, [failures, onRetry]);
  return (
    <main className="login">
      <Alert
        type="error"
        header="Cannot reach the hub"
        action={
          <Button
            onClick={() => {
              setFailures(1);
              onRetry();
            }}
          >
            {retrying ? 'Retrying…' : 'Retry'}
          </Button>
        }
      >
        {message}. Hearth tries again by itself, and this page comes back when the hub does.
      </Alert>
    </main>
  );
}

function Main({ hash }: { hash: string }) {
  const session = useSession();
  const refetch = session.refetch;
  const retry = useCallback(() => {
    void refetch();
  }, [refetch]);

  if (session.isPending) {
    return null;
  }
  if (session.isError) {
    return (
      <Unreachable message={session.error.message} retrying={session.isFetching} onRetry={retry} />
    );
  }
  if (!session.data) {
    return <Login />;
  }
  if (hash.startsWith(terminalRoute)) {
    const id = decodeURIComponent(hash.slice(terminalRoute.length));
    return (
      <Suspense fallback={null}>
        <TerminalPage key={id} deviceId={id} />
      </Suspense>
    );
  }
  return (
    <>
      <Shell />
      <ToastHost />
    </>
  );
}
