import { useEffect, useState } from 'react';
import { useAllAutomationRuns } from '../api/admin.ts';
import { useAutomations } from '../api/automations.ts';
import type { NetworkHost } from '../api/client.ts';
import { useESPHomeDevices } from '../api/esphome.ts';
import {
  useApprovals,
  useDashboardTokens,
  useDevices,
  useKubeClusters,
  useNetworkHosts,
  useNetworkScan,
  useRunbookRuns,
} from '../api/hooks.ts';
import { useOpenWrtRouters } from '../api/openwrt.ts';
import { useOPNsenseFirewalls } from '../api/opnsense.ts';
import { usePluginRegistry } from '../api/pluginregistry.ts';
import { useProxmoxServers } from '../api/proxmox.ts';
import { useUniFiControllers } from '../api/unifi.ts';
import { adoptedHosts, hostName } from '../adopt.ts';
import { attentionItems, firstSteps, health, healthLine, type AttentionItem, type FirstStep } from '../home.ts';
import { hostKinds } from '../hostkinds.ts';
import { devicesHash } from '../nav.ts';
import { AddDeviceDialog } from './AddDeviceDialog.tsx';
import { NetworkScanButton, NetworkScanResult } from './NetworkScan.tsx';
import { AdoptForm } from './UnmanagedHosts.tsx';
import { buttonClass } from './ui/classes.ts';
import { Icon } from './ui/Icon.tsx';
import { Button, Card, PageHeader } from './ui/index.tsx';
import './HomePage.css';

/** How many hosts the tray shows; the rest are a link away, on Devices. */
const trayMax = 5;
/** How many inbox rows show before "Show all". */
const inboxMax = 8;

/** The current time, read again every minute so "3 h ago" stays true. */
function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, 60_000);
    return () => {
      clearInterval(t);
    };
  }, []);
  return now;
}

const hideStepsKey = 'hearth.home.steps.hidden';

function stepsHidden(): boolean {
  try {
    return localStorage.getItem(hideStepsKey) === '1';
  } catch {
    return false;
  }
}

/**
 * Home: how the lab is (one line), what needs you, what discovery found that Hearth does not manage
 * yet, and, on a new install, the first steps.
 */
export function HomePage() {
  const devices = useDevices();
  const approvals = useApprovals('pending');
  const runbookRuns = useRunbookRuns();
  const automations = useAutomations();
  // A hub without automations has no runs to read.
  const automationRuns = useAllAutomationRuns(automations.isSuccess);
  const plugins = usePluginRegistry();
  const dashboardTokens = useDashboardTokens();
  const hosts = useNetworkHosts();
  const platforms = [
    useKubeClusters(),
    useProxmoxServers(),
    useESPHomeDevices(),
    useOpenWrtRouters(),
    useOPNsenseFirewalls(),
    useUniFiControllers(),
  ];
  const [adding, setAdding] = useState<{ host?: NetworkHost } | null>(null);
  const [hideSteps, setHideSteps] = useState(stepsHidden);
  const now = useNow();

  const deviceList = devices.data ?? [];
  const items = attentionItems(
    {
      devices: devices.data,
      approvals: approvals.data,
      runbookRuns: runbookRuns.data,
      automationRuns: automationRuns.data,
      automations: automations.data,
      plugins: plugins.data?.installed,
      dashboardTokens: dashboardTokens.data,
    },
    now,
  );
  const h = health(items, deviceList);
  const adopted = adoptedHosts(hosts.data ?? []);
  // A source that fails (or a hub without it) counts as having none: it never holds the steps back.
  const platformCount = platforms.some((q) => q.isPending)
    ? undefined
    : platforms.reduce((n, q) => n + (q.data?.length ?? 0), 0);
  const steps = firstSteps({
    devices: devices.isPending || hosts.isPending ? undefined : deviceList.length + adopted.length,
    platforms: platformCount,
    automations: automations.isPending ? undefined : (automations.data ?? []),
  });
  const showSteps = steps !== undefined && steps.length > 0 && !hideSteps;
  // Before the first device, the first step is the page's one action.
  const fresh = steps?.[0]?.done === false && showSteps;

  return (
    <main className="content home">
      <PageHeader
        title="Home"
        description={
          devices.data ? <HealthLine line={healthLine(h)} attention={h.attention} devices={h.devices} /> : null
        }
        actions={
          fresh ? undefined : (
            <Button
              // The next first step is the page's main action while the steps show.
              variant={showSteps ? 'secondary' : 'primary'}
              onClick={() => {
                setAdding({});
              }}
            >
              <span aria-hidden="true">＋</span> Add device
            </Button>
          )
        }
      />

      {devices.isError ? (
        <div className="error-box" role="alert">
          Could not load devices: {devices.error.message}
        </div>
      ) : null}

      {showSteps ? (
        <FirstSteps
          steps={steps}
          onAdd={() => {
            setAdding({});
          }}
          onHide={() => {
            try {
              localStorage.setItem(hideStepsKey, '1');
            } catch {
              // Private mode: hidden for this page only.
            }
            setHideSteps(true);
          }}
        />
      ) : null}

      {fresh ? null : <Inbox items={items} loading={devices.isPending} />}

      <HostTray
        hosts={hosts.data}
        onAdd={(host) => {
          setAdding({ host });
        }}
      />

      {adding ? (
        <AddDeviceDialog
          host={adding.host}
          onClose={() => {
            setAdding(null);
          }}
        />
      ) : null}
    </main>
  );
}

/** The health line: what needs you first, in the warning colour only when something does. */
function HealthLine({ line, attention, devices }: { line: string; attention: number; devices: number }) {
  return (
    <span className="home-health">
      {devices > 0 || attention > 0 ? (
        <span className={attention > 0 ? 'dot dot-warn' : 'dot dot-online'} aria-hidden="true" />
      ) : null}
      {line}
    </span>
  );
}

/** The three steps of a new install, the next one with its button. */
function FirstSteps({ steps, onAdd, onHide }: { steps: FirstStep[]; onAdd: () => void; onHide: () => void }) {
  const next = steps.find((s) => !s.done)?.id;
  const done = steps.filter((s) => s.done).length;
  return (
    <Card
      className="home-steps"
      labelledBy="steps-title"
      title="Get started"
      actions={
        <span className="home-steps-meta">
          <span className="muted small">
            {done} of {steps.length} done
          </span>
          <Button variant="ghost" small onClick={onHide}>
            Hide
          </Button>
        </span>
      }
    >
      <ol className="home-step-list">
        {steps.map((s, i) => (
          <li key={s.id} className={s.done ? 'home-step done' : s.id === next ? 'home-step next' : 'home-step'}>
            <span className="home-step-mark" aria-hidden="true">
              {s.done ? <Icon name="check" size={14} /> : i + 1}
            </span>
            <span className="home-step-text">
              <span className="home-step-title">
                {s.title}
                {s.done ? <span className="sr-only"> (done)</span> : null}
              </span>
              {s.done ? null : <span className="muted small">{s.detail}</span>}
            </span>
            {s.done ? null : s.id === 'device' ? (
              <Button variant={s.id === next ? 'primary' : 'secondary'} small onClick={onAdd}>
                {s.action}
              </Button>
            ) : (
              <a className={buttonClass(s.id === next ? 'primary' : 'secondary', true)} href={s.href}>
                {s.action}
              </a>
            )}
          </li>
        ))}
      </ol>
    </Card>
  );
}

const toneDot: Record<AttentionItem['tone'], string> = {
  danger: 'dot dot-danger',
  warn: 'dot dot-warn',
  accent: 'dot dot-accent',
};

/** What needs you, most urgent first, or a quiet line when nothing does. */
function Inbox({ items, loading }: { items: AttentionItem[]; loading: boolean }) {
  const [all, setAll] = useState(false);
  const shown = all ? items : items.slice(0, inboxMax);
  return (
    <Card
      className="home-inbox"
      labelledBy="inbox-title"
      title="Needs attention"
      actions={items.length > 0 ? <span className="muted small">{items.length}</span> : undefined}
    >
      {loading ? (
        <p className="muted small">Loading…</p>
      ) : items.length === 0 ? (
        <p className="home-calm">
          <Icon name="check" size={16} />
          Nothing needs you. Failed runs, offline devices and approvals show up here.
        </p>
      ) : (
        <>
          <ul className="home-items">
            {shown.map((i) => (
              <li key={i.key} className="home-item">
                <span className={toneDot[i.tone]} aria-hidden="true" />
                <span className="home-item-text">
                  <span className="home-item-title">{i.title}</span>
                  {i.detail ? <span className="muted small home-item-detail">{i.detail}</span> : null}
                </span>
                <a className={buttonClass('ghost', true)} href={i.href} aria-label={`${i.action}: ${i.title}`}>
                  {i.action}
                </a>
              </li>
            ))}
          </ul>
          {items.length > inboxMax ? (
            <Button
              variant="ghost"
              small
              onClick={() => {
                setAll(!all);
              }}
            >
              {all ? 'Show fewer' : `Show all ${String(items.length)}`}
            </Button>
          ) : null}
        </>
      )}
    </Card>
  );
}

/** Hosts discovery found that Hearth does not manage yet, each one click from an agent or adoption. */
function HostTray({ hosts, onAdd }: { hosts: NetworkHost[] | undefined; onAdd: (h: NetworkHost) => void }) {
  const scan = useNetworkScan();
  const [adopting, setAdopting] = useState<string | null>(null);
  if (!hosts) {
    return null;
  }
  // Hosts marked known or ignored were looked at already.
  const fresh = hosts
    .filter((h) => h.device_id === '' && h.state === '')
    .sort((a, b) => b.last_seen.localeCompare(a.last_seen));
  return (
    <Card
      className="home-tray"
      labelledBy="tray-title"
      title="Found on your network"
      actions={fresh.length > 0 ? <NetworkScanButton scan={scan} /> : undefined}
    >
      {fresh.length === 0 ? (
        <div className="home-tray-empty">
          <p className="muted small">
            {hosts.length === 0
              ? 'See what else is on your network: printers, TVs, NAS boxes, other computers.'
              : 'Nothing new. Every host discovery found is a device, or marked known or ignored.'}
          </p>
          <NetworkScanButton scan={scan} />
        </div>
      ) : (
        <ul className="home-items">
          {fresh.slice(0, trayMax).map((h) => (
            <li key={h.mac} className="home-item">
              <svg className="home-host-kind" width="16" height="16" viewBox="0 0 16 16" aria-hidden="true">
                <path d={hostKinds[h.kind].path} />
              </svg>
              <span className="home-item-text">
                <span className="home-item-title">{hostName(h)}</span>
                <span className="muted small home-item-detail">
                  {hostKinds[h.kind].label} · <span className="mono">{h.ip}</span>
                  {h.vendor ? ` · ${h.vendor}` : ''}
                </span>
              </span>
              {adopting === h.mac ? (
                <AdoptForm
                  host={h}
                  onDone={() => {
                    setAdopting(null);
                  }}
                />
              ) : (
                <span className="home-item-actions">
                  <Button
                    small
                    variant="ghost"
                    title="List it with your devices, without an agent"
                    onClick={() => {
                      setAdopting(h.mac);
                    }}
                  >
                    Adopt
                  </Button>
                  {h.agent_capable ? (
                    <Button
                      small
                      onClick={() => {
                        onAdd(h);
                      }}
                    >
                      Add device
                    </Button>
                  ) : null}
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      <NetworkScanResult scan={scan} />
      {fresh.length > trayMax ? (
        <a className="small" href={devicesHash}>
          All {fresh.length} on Devices →
        </a>
      ) : null}
    </Card>
  );
}
