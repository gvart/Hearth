import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { handleUnauthenticated } from './api/hooks.ts';
// Stylesheets first: their imports order the stylesheet, so tokens and the base rules come before
// the components' own rules (imported with the components below), which may then refine them. The
// two pages loaded on demand would bring theirs last, so those are imported here too.
import './styles/tokens.css';
import './index.css';
import './components/ui/ui.css';
import './components/AutomationsPage.css';
import './components/TerminalPage.css';
import { App } from './App.tsx';
import { canonicalHash } from './nav.ts';
import { initTheme } from './theme.ts';

initTheme();

// Old links (docs, tips, bookmarks) name pages where they used to be: rewrite them in place, before
// any page reads the hash, so the page they meant opens and Back does not loop.
const followMoved = () => {
  const to = canonicalHash(window.location.hash);
  if (to !== undefined) {
    window.history.replaceState(window.history.state, '', to);
  }
};
followMoved();
window.addEventListener('hashchange', followMoved);

const container = document.getElementById('root');
if (!container) {
  throw new Error('root element #root not found');
}

const queryClient: QueryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (err) => {
      handleUnauthenticated(queryClient, err);
    },
  }),
  mutationCache: new MutationCache({
    onError: (err) => {
      handleUnauthenticated(queryClient, err);
    },
  }),
  defaultOptions: {
    // Live data arrives over the event stream; no background polling.
    queries: { retry: 1, refetchOnWindowFocus: false },
  },
});

createRoot(container).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <App />
    </QueryClientProvider>
  </StrictMode>,
);

// Browsers allow service workers (and installing the app) only in a secure
// context: https, or http://localhost.
if ('serviceWorker' in navigator && window.isSecureContext && import.meta.env.PROD) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/sw.js').catch((err: unknown) => {
      console.warn('service worker registration failed', err);
    });
  });
}
