import { useEffect, useState } from 'react';
import type { KubeCluster } from '../api/client.ts';
import { useKubeClusters } from '../api/hooks.ts';
import { useESPHomeDevices, type ESPHomeDevice } from '../api/esphome.ts';
import { useOpenWrtRouters, type OpenWrtRouter } from '../api/openwrt.ts';
import { useOPNsenseFirewalls, type OPNsenseFirewall } from '../api/opnsense.ts';
import { useProxmoxServers, type ProxmoxServer } from '../api/proxmox.ts';
import { useUniFiControllers, type UniFiController } from '../api/unifi.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { connectPlatformHash, pluginsHash } from '../nav.ts';
import { pluginLabel } from '../pluginregistry.ts';
import {
  kindLabel,
  platformCards,
  platformHash,
  platformSummary,
  platformsHash,
  pluginPlatformCards,
  stateLabel,
  type PlatformCard,
  type PluginPlatformCard,
  type PlatformKind,
  type PlatformState,
} from '../platforms.ts';
import { AddClusterDialog } from './AddClusterDialog.tsx';
import { AddESPHomeDialog } from './AddESPHomeDialog.tsx';
import { AddOpenWrtDialog } from './AddOpenWrtDialog.tsx';
import { AddOPNsenseDialog } from './AddOPNsenseDialog.tsx';
import { AddProxmoxDialog } from './AddProxmoxDialog.tsx';
import { AddUniFiDialog } from './AddUniFiDialog.tsx';
import { Modal } from './Modal.tsx';
import './PanelsPage.css';
import './PlatformsPage.css';
import { TierBadge } from './PluginBits.tsx';
import { Tip } from './Tip.tsx';
import { buttonClass } from './ui/classes.ts';
import { Button, EmptyState, PageHeader } from './ui/index.tsx';

const stateDot: Record<PlatformState, string> = {
  connecting: 'dot-unknown',
  connected: 'dot-online',
  unreachable: 'dot-error',
};

/** What connecting each kind takes and gives, on the dialog that offers them. */
const kinds: { kind: PlatformKind; mark: string; needs: string }[] = [
  {
    kind: 'kubernetes',
    mark: 'K8S',
    needs: 'Paste a kubeconfig from Talos, k3s or kind. Hearth reads nodes, workloads, pods, events and logs.',
  },
  {
    kind: 'proxmox',
    mark: 'PVE',
    needs: 'Add a Proxmox VE API token. Hearth reads hosts, VMs, LXCs and storage.',
  },
  {
    kind: 'esphome',
    mark: 'ESP',
    needs: "Give a device's address and API encryption key. Hearth reads its sensors and switches, live.",
  },
  {
    kind: 'openwrt',
    mark: 'OWRT',
    needs: "Give a router's URL and an rpcd login. Hearth reads its clients, interfaces and traffic, and feeds discovery.",
  },
  {
    kind: 'opnsense',
    mark: 'OPN',
    needs: "Give a firewall's URL and an API key. Hearth reads its leases, ARP table and traffic, and feeds discovery.",
  },
  {
    kind: 'unifi',
    mark: 'UBNT',
    needs: 'Give a console or controller URL and an API key or local login. Hearth reads its devices, clients and health, and feeds discovery.',
  },
];

/** The names the empty page's buttons use. */
const shortName: Record<PlatformKind, string> = {
  kubernetes: 'Kubernetes',
  proxmox: 'Proxmox',
  esphome: 'ESPHome',
  openwrt: 'OpenWrt',
  opnsense: 'OPNsense',
  unifi: 'UniFi',
};

const mark: Record<PlatformKind, string> = { kubernetes: 'K8S', proxmox: 'PVE', esphome: 'ESP', openwrt: 'OWRT', opnsense: 'OPN', unifi: 'UBNT' };

/**
 * The clusters and servers Hearth reads next to its own devices: Kubernetes
 * clusters and Proxmox servers, each a card that opens its page.
 */
export function PlatformsPage() {
  const clusters = useKubeClusters();
  const servers = useProxmoxServers();
  const esp = useESPHomeDevices();
  const owrt = useOpenWrtRouters();
  const opn = useOPNsenseFirewalls();
  const ufi = useUniFiControllers();
  // The chooser is open while the URL says so (#/platforms/connect), so a link can open it.
  const choosing = useChoosing();
  const [kind, setKind] = useState<PlatformKind | null>(null);
  const cards = platformCards(clusters.data ?? [], servers.data ?? [], esp.data ?? [], owrt.data ?? [], opn.data ?? [], ufi.data ?? []);
  // Integrations hub plugins provide, from what each declares: next to the built-in ones.
  const views = usePluginViews();
  const runtime = usePlugins();
  const pluginCards = pluginPlatformCards(views.data?.plugins ?? [], runtime.data?.plugins ?? []);
  // Official plugins that come with this hub, not turned on yet.
  const suggested = runtime.data?.suggested ?? [];
  const loading = clusters.isPending || servers.isPending || esp.isPending || owrt.isPending || opn.isPending || ufi.isPending;
  const close = () => {
    setKind(null);
    if (window.location.hash === connectPlatformHash) {
      window.location.hash = platformsHash;
    }
  };
  const opened = (k: PlatformKind) => (p: KubeCluster | ProxmoxServer | ESPHomeDevice | OpenWrtRouter | OPNsenseFirewall | UniFiController) => {
    setKind(null);
    window.location.hash = platformHash(k, p.id);
  };

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Platforms <Tip id="platforms" />
          </>
        }
        description={loading ? undefined : platformSummary([...cards, ...pluginCards.filter((c) => c.setUp)])}
        actions={
          <a className={buttonClass('primary')} href={connectPlatformHash}>
            <span aria-hidden="true">＋</span> Connect platform
          </a>
        }
      />

      {clusters.isError ? (
        <div className="error-box" role="alert">
          Could not load the Kubernetes clusters: {clusters.error.message}
        </div>
      ) : null}
      {servers.isError ? (
        <div className="error-box" role="alert">
          Could not load the Proxmox servers: {servers.error.message}
        </div>
      ) : null}
      {esp.isError ? (
        <div className="error-box" role="alert">
          Could not load the ESPHome devices: {esp.error.message}
        </div>
      ) : null}
      {owrt.isError ? (
        <div className="error-box" role="alert">
          Could not load the OpenWrt routers: {owrt.error.message}
        </div>
      ) : null}
      {opn.isError ? (
        <div className="error-box" role="alert">
          Could not load the OPNsense firewalls: {opn.error.message}
        </div>
      ) : null}
      {ufi.isError ? (
        <div className="error-box" role="alert">
          Could not load the UniFi controllers: {ufi.error.message}
        </div>
      ) : null}
      {views.data?.partial ? (
        <div className="warn-box" role="status">
          {views.data.partial}
        </div>
      ) : null}

      {cards.length > 0 || pluginCards.length > 0 ? (
        <div className="panel-list">
          {cards.map((c) => (
            <PlatformLink key={`${c.kind}/${c.id}`} card={c} />
          ))}
          {pluginCards.map((c) => (
            <PluginPlatformLink key={c.name} card={c} />
          ))}
        </div>
      ) : loading ? (
        <p className="muted">Loading platforms…</p>
      ) : clusters.isError || servers.isError || esp.isError || owrt.isError || opn.isError || ufi.isError ? null : (
        <EmptyState
          title="Connect what you already run"
          action={
            <div className="platform-quick">
              {kinds.map((k) => (
                <Button
                  key={k.kind}
                  onClick={() => {
                    setKind(k.kind);
                  }}
                >
                  {shortName[k.kind]}
                </Button>
              ))}
            </div>
          }
        >
          See your clusters, servers, routers and ESPHome boards next to your devices. Hearth reads them through
          their own API, installs nothing there, and changes something only when you ask.
        </EmptyState>
      )}

      {kind === 'kubernetes' ? (
        <AddClusterDialog onClose={close} onAdded={opened('kubernetes')} />
      ) : kind === 'proxmox' ? (
        <AddProxmoxDialog onClose={close} onAdded={opened('proxmox')} />
      ) : kind === 'esphome' ? (
        <AddESPHomeDialog onClose={close} onAdded={opened('esphome')} />
      ) : kind === 'openwrt' ? (
        <AddOpenWrtDialog onClose={close} onAdded={opened('openwrt')} />
      ) : kind === 'opnsense' ? (
        <AddOPNsenseDialog onClose={close} onAdded={opened('opnsense')} />
      ) : kind === 'unifi' ? (
        <AddUniFiDialog onClose={close} onAdded={opened('unifi')} />
      ) : choosing ? (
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
            {kinds.map((k) => (
              <button
                key={k.kind}
                type="button"
                className="platform-kind"
                onClick={() => {
                  setKind(k.kind);
                }}
              >
                <span className="platform-mark" aria-hidden="true">
                  {k.mark}
                </span>
                <span className="platform-kind-text">
                  <span className="name">{kindLabel[k.kind]}</span>
                  <span className="muted small">{k.needs}</span>
                </span>
              </button>
            ))}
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

function PlatformLink({ card }: { card: PlatformCard }) {
  return (
    <a className="panel-card platform-card" href={card.hash}>
      <span className="platform-head">
        <span className="platform-mark" aria-hidden="true">
          {mark[card.kind]}
        </span>
        <span className="platform-kind-text">
          <span className="name status-line">
            <span className={`dot ${stateDot[card.state]}`} role="img" aria-label={stateLabel[card.state]} />
            {card.name}
          </span>
          <span className="muted small">{kindLabel[card.kind]}</span>
        </span>
      </span>
      <span className="muted small mono platform-address">{card.address}</span>
      <span className="small">
        {card.state === 'unreachable' ? `${stateLabel[card.state]}: ${card.error || 'no answer'}` : card.line}
      </span>
    </a>
  );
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
