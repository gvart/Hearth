import { useEffect, useState } from 'react';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { connectPlatformHash, pluginsHash } from '../nav.ts';
import { pluginLabel } from '../pluginregistry.ts';
import { platformSummary, platformsHash, pluginPlatformCards, stateLabel, type PluginPlatformCard, type PlatformState } from '../platforms.ts';
import { Modal } from './Modal.tsx';
import './PanelsPage.css';
import './PlatformsPage.css';
import { TierBadge } from './PluginBits.tsx';
import { Tip } from './Tip.tsx';
import { buttonClass } from './ui/classes.ts';
import { EmptyState, PageHeader } from './ui/index.tsx';

const stateDot: Record<PlatformState, string> = {
  connecting: 'dot-unknown',
  connected: 'dot-online',
  unreachable: 'dot-error',
};

/**
 * The clusters and devices Hearth reads next to its own devices: the integrations hub plugins
 * provide (Kubernetes, Talos, Proxmox VE, ...), each a card that opens its page. None is built in.
 */
export function PlatformsPage() {
  // The chooser is open while the URL says so (#/integrations/connect), so a link can open it.
  const choosing = useChoosing();
  // Integrations hub plugins provide, from what each declares.
  const views = usePluginViews();
  const runtime = usePlugins();
  const pluginCards = pluginPlatformCards(views.data?.plugins ?? [], runtime.data?.plugins ?? []);
  // Official plugins that come with this hub, not turned on yet.
  const suggested = runtime.data?.suggested ?? [];
  const loading = views.isPending || runtime.isPending;
  const close = () => {
    if (window.location.hash === connectPlatformHash) {
      window.location.hash = platformsHash;
    }
  };

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Platforms <Tip id="platforms" />
          </>
        }
        description={loading ? undefined : platformSummary(pluginCards.filter((c) => c.setUp))}
        actions={
          <a className={buttonClass('primary')} href={connectPlatformHash}>
            <span aria-hidden="true">＋</span> Connect platform
          </a>
        }
      />

      {views.isError ? (
        <div className="error-box" role="alert">
          Could not load the plugins: {views.error.message}
        </div>
      ) : null}
      {views.data?.partial ? (
        <div className="warn-box" role="status">
          {views.data.partial}
        </div>
      ) : null}

      {pluginCards.length > 0 ? (
        <div className="panel-list">
          {pluginCards.map((c) => (
            <PluginPlatformLink key={c.name} card={c} />
          ))}
        </div>
      ) : loading ? (
        <p className="muted">Loading platforms…</p>
      ) : views.isError ? null : (
        <EmptyState
          title="Connect what you already run"
          action={
            <a className={buttonClass('primary')} href={connectPlatformHash}>
              Connect platform
            </a>
          }
        >
          See your clusters, servers, routers and ESPHome boards next to your devices. Each is a plugin: Hearth
          reads it through its own API, installs nothing there, and changes something only when you ask.
        </EmptyState>
      )}

      {choosing ? (
        <Modal className="dialog" labelledBy="connect-title" onClose={close}>
          <header className="dialog-head">
            <h2 id="connect-title">Connect a platform</h2>
            <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={close}>
              ✕
            </button>
          </header>
          <div className="platform-kinds">
            {suggested.map((p) => (
              <a key={p.name} className="platform-kind" href={pluginsHash('browse')}>
                <span className="platform-mark" aria-hidden="true">
                  {markOf(pluginLabel(p))}
                </span>
                <span className="platform-kind-text">
                  <span className="name">
                    {pluginLabel(p)} <TierBadge tier={p.tier} />
                  </span>
                  <span className="muted small">
                    {p.description ? `${p.description} ` : ''}Comes with this hub: turn it on in Plugins, no download needed.
                  </span>
                </span>
              </a>
            ))}
            {pluginCards
              .filter((c) => !c.setUp)
              .map((c) => (
                <a key={c.name} className="platform-kind" href={c.settingsHash}>
                  <span className="platform-mark" aria-hidden="true">
                    {markOf(c.label)}
                  </span>
                  <span className="platform-kind-text">
                    <span className="name">
                      {c.label} <TierBadge tier={c.tier} />
                    </span>
                    <span className="muted small">Installed as a plugin, not set up yet. Fill in its settings to connect it.</span>
                  </span>
                </a>
              ))}
            {suggested.length === 0 && pluginCards.every((c) => c.setUp) ? (
              <p className="muted small">
                Every platform is a plugin. Find more in <a href={pluginsHash('browse')}>Plugins</a>.
              </p>
            ) : null}
          </div>
        </Modal>
      ) : null}
    </main>
  );
}

function useChoosing(): boolean {
  const [choosing, setChoosing] = useState(() => window.location.hash === connectPlatformHash);
  useEffect(() => {
    const onHash = () => {
      setChoosing(window.location.hash === connectPlatformHash);
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);
  return choosing;
}

/** A plugin's mark: the first letters of what it is called. */
function markOf(label: string): string {
  return label.replace(/[^A-Za-z0-9]/g, '').slice(0, 4).toUpperCase() || 'PLUG';
}

/** An integration a hub plugin provides: its page, or its settings while it is not set up. */
function PluginPlatformLink({ card }: { card: PluginPlatformCard }) {
  return (
    <a className="panel-card platform-card" href={card.setUp ? card.hash : card.settingsHash}>
      <span className="platform-head">
        <span className="platform-mark" aria-hidden="true">
          {markOf(card.label)}
        </span>
        <span className="platform-kind-text">
          <span className="name status-line">
            {card.setUp ? (
              <span className={`dot ${stateDot[card.state]}`} role="img" aria-label={stateLabel[card.state]} />
            ) : (
              <span className="dot dot-unknown" role="img" aria-label="Not set up" />
            )}
            {card.label}
          </span>
          <span className="muted small">
            Plugin <TierBadge tier={card.tier} />
          </span>
        </span>
      </span>
      <span className="small">
        {!card.setUp ? (
          <>
            Not set up yet · <span className="link-text">Set it up</span>
          </>
        ) : card.state === 'unreachable' && card.error ? (
          `${stateLabel[card.state]}: ${card.error}`
        ) : (
          card.line
        )}
      </span>
    </a>
  );
}
