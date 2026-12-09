import { useQueries } from '@tanstack/react-query';
import { useEffect, useMemo, useState } from 'react';
import { useAllAutomationRuns } from '../api/admin.ts';
import { useAutomations } from '../api/automations.ts';
import { api, type NetworkHost } from '../api/client.ts';
import { useClusterMembers } from '../api/cluster.ts';
import {
  useApprovals,
  useDashboardTokens,
  useDevices,
  useMetricsSparklines,
  useNetworkHosts,
  useNotifyChannels,
  useNetworkScan,
  useRunbookRuns,
  useRunbooks,
} from '../api/hooks.ts';
import { usePluginRegistry } from '../api/pluginregistry.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { pluginPlatformCards } from '../platforms.ts';
import { deviceCounts, pluginStatusWord } from '../devices.ts';
import { pluginDeviceStatus } from '../plugindevicestatus.ts';
import { pluginDeviceHash } from '../pluginui.ts';
import { usePluginDevices } from './pluginDeviceRows.ts';
import { adoptedHosts, hostActionsLegend, hostName } from '../adopt.ts';
import {
  attentionItems,
  connectedPlatforms,
  deviceUsage,
  failingChannels,
  firstSteps,
  health,
  healthLine,
  type AttentionItem,
  type FirstStep,
  type PluginDeviceItem,
} from '../home.ts';
import { hostKinds } from '../hostkinds.ts';
import { overviewKpis, platformHealth, recentRuns, type Kpi, type RecentRun } from '../homeoverview.ts';
import { relativeTime } from '../format.ts';
import { indicatorOf, runStatus } from '../runstatus.ts';
import { navPage } from '../nav.ts';
import { AddDeviceDialog } from './AddDeviceDialog.tsx';
import { NetworkScanButton, NetworkScanResult } from './NetworkScan.tsx';
import { TelemetryPrompt } from './TelemetryPrompt.tsx';
import { HostActions } from './UnmanagedHosts.tsx';
import { buttonClass } from './ui/classes.ts';
import { Icon } from './ui/Icon.tsx';
import { Button, Card, ExpandableSection, PageHeader, StatusIndicator } from './ui/index.tsx';
import './HomePage.css';

/** How many hosts the tray shows; the rest are a link away, on Network. */
const trayMax = 5;
/** How many inbox rows show before "Show all". */
const inboxMax = 8;
/** The audit actions that send through a channel: a test from the UI and an automation's message. */
const channelSends = ['notify.test', 'automation.notify'];
/** How often Home reads again whether a channel's last send failed. */
const channelSendsEvery = 60_000;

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
  // Runbooks and automations are named by their description, not their id.
  const runbooks = useRunbooks();
  const automations = useAutomations();
  // A hub without automations has no runs to read.
  const automationRuns = useAllAutomationRuns(automations.isSuccess);
  const plugins = usePluginRegistry();
  const dashboardTokens = useDashboardTokens();
  const hosts = useNetworkHosts();
  const channels = useNotifyChannels();
  // The platforms hub plugins provide, such as Pi-hole or Kubernetes, once set up.
  const pluginViews = usePluginViews();
  const pluginRuntime = usePlugins();
  // A hub outside an AP cluster answers 404: it has no hubs to be down.
  const cluster = useClusterMembers();
  // How full each device is, as its page's "Right now" meters read it.
  const sparklines = useMetricsSparklines();
  // Whether each channel's last send failed, from the audit log; a channel set up asks it.
  const hasChannels = (channels.data ?? []).length > 0;
  const sends = useQueries({
    queries: channelSends.map((action) => ({
      queryKey: ['home', 'channel-sends', action],
      queryFn: () => api.audit({ action }),
      enabled: hasChannels,
      refetchInterval: channelSendsEvery,
    })),
  });
  const [adding, setAdding] = useState<{ host?: NetworkHost } | null>(null);
  const [hideSteps, setHideSteps] = useState(stepsHidden);
  const now = useNow();

  const deviceList = devices.data ?? [];
  const platformCards = pluginViews.data && pluginRuntime.data ? pluginPlatformCards(pluginViews.data.plugins, pluginRuntime.data.plugins) : undefined;
  const platforms = platformCards && pluginRuntime.data ? platformHealth(platformCards, pluginRuntime.data.plugins) : undefined;
  // The devices plugins report and adopted hosts are devices too: counted as Devices counts them.
  const pluginRows = usePluginDevices().rows;
  const pluginDevices = useMemo(
    () =>
      pluginRows.map((r): PluginDeviceItem => {
        const status = pluginDeviceStatus(r.device, r.plugin);
        return {
          key: `${r.plugin.name}/${r.device.id}`,
          name: r.device.name || r.device.id,
          word: pluginStatusWord(status),
          label: r.label,
          href: pluginDeviceHash(r.plugin.name, r.device.id),
          as: status.as,
        };
      }),
    [pluginRows],
  );
  const adopted = adoptedHosts(hosts.data ?? []);
  const counts = deviceCounts(deviceList, pluginDevices, adopted);
  const items = attentionItems(
    {
      devices: devices.data,
      approvals: approvals.data,
      runbookRuns: runbookRuns.data,
      automationRuns: automationRuns.data,
      automations: automations.data,
      runbooks: runbooks.data?.runbooks,
      plugins: plugins.data?.installed,
      platforms,
      pluginDevices,
      dashboardTokens: dashboardTokens.data,
      cluster: cluster.data?.members,
      usage: deviceUsage(deviceList, sparklines.data?.devices),
      channels: hasChannels ? failingChannels(sends.flatMap((s) => s.data?.entries ?? []), channels.data ?? [], now) : undefined,
    },
    now,
  );
  const h = health(items, counts);
  // A source that fails (or a hub without it) counts as having none: it never holds the steps back.
  const platformCount = connectedPlatforms(
    pluginViews.isPending || pluginRuntime.isPending ? undefined : pluginPlatformCards(pluginViews.data?.plugins ?? [], pluginRuntime.data?.plugins ?? []),
  );
  const steps = firstSteps({
    devices: devices.isPending || hosts.isPending ? undefined : deviceList.length + adopted.length,
    // A hub that cannot list its channels counts as having none: it never holds the steps back.
    channels: channels.isPending ? undefined : (channels.data ?? []).length,
    platforms: platformCount,
    automations: automations.isPending ? undefined : (automations.data ?? []),
  });
  const showSteps = steps !== undefined && steps.length > 0 && !hideSteps;
  // Before the first device, the first step is the page's one action.
  const fresh = steps?.[0]?.done === false && showSteps;
  // Once the first steps are done or hidden, Home is an overview: key figures, what needs you, the latest runs.
  const overview = steps !== undefined && !showSteps;
  // While the first steps show, anything that needs you comes above them, before the first device too.
  const inboxFirst = showSteps && !devices.isPending && items.length > 0;
  // A hub with no automations has no runs of them: none, not unknown.
  const autoRuns = automations.data?.length === 0 ? [] : automationRuns.data;
  const kpis = overview
    ? overviewKpis({
        devices: devices.data,
        approvals: approvals.data,
        runbookRuns: runbookRuns.data,
        automationRuns: autoRuns,
        platforms,
        pluginDevices,
        adopted,
        items,
      })
    : [];

  return (
    <main className="content home">
      <PageHeader
        title="Home"
        info="home"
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

      {/* Problems come before the first steps: what needs you now goes first. */}
      {inboxFirst ? <Inbox items={items} loading={devices.isPending} /> : null}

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

      {overview ? <Overview kpis={kpis} /> : null}

      {fresh || inboxFirst ? null : <Inbox items={items} loading={devices.isPending} />}

      {overview ? (
        <RecentRuns
          runs={recentRuns({ runbookRuns: runbookRuns.data, automationRuns: autoRuns, automations: automations.data, runbooks: runbooks.data?.runbooks })}
          now={now}
        />
      ) : null}

      <HostTray
        hosts={hosts.data}
        onAdd={(host) => {
          setAdding({ host });
        }}
      />

      {/* The first Home is about the first device: the usage stats question waits until one is in. */}
      {fresh ? null : <TelemetryPrompt />}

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

/** The key figures of the lab, each a link to the list it counts. */
function Overview({ kpis }: { kpis: Kpi[] }) {
  return (
    <section className="home-kpis" aria-labelledby="overview-title">
      <h2 id="overview-title" className="sr-only">
        Overview
      </h2>
      <ul>
        {kpis.map((k) => (
          <li key={k.id}>
            <a className="home-kpi" href={k.href}>
              <span className="home-kpi-label">{k.label}</span>
              <span className="home-kpi-value">{k.value === undefined ? '—' : String(k.value)}</span>
              {k.detail ? (
                <span className="home-kpi-detail">
                  {k.tone === 'attention' ? <span className="dot dot-warn" aria-hidden="true" /> : null}
                  {k.detail}
                </span>
              ) : null}
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}

/** The latest runs of automations and runbooks, newest first. */
function RecentRuns({ runs, now }: { runs: RecentRun[]; now: number }) {
  return (
    <Card className="home-runs" labelledBy="runs-title" title="Recent runs">
      {runs.length === 0 ? (
        <p className="muted small">No runs yet. An automation or a runbook that runs shows up here.</p>
      ) : (
        <ul className="home-items">
          {runs.map((r) => {
            const st = runStatus(r.status);
            return (
              <li key={r.key} className="home-item home-run">
                <StatusIndicator type={indicatorOf(r.status)}>{st.label}</StatusIndicator>
                <span className="home-item-text">
                  <a className="home-item-title" href={r.href}>
                    {r.name}
                  </a>
                  <span className="muted small home-item-detail">
                    {r.kind}
                    {r.id ? ` ${r.id}` : ''} · {relativeTime(r.at, now)}
                  </span>
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </Card>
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
  offline: 'dot dot-offline',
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
                  {i.raw ? (
                    <ExpandableSection header="Show details">
                      <pre className="mono small home-item-raw">{i.raw}</pre>
                    </ExpandableSection>
                  ) : null}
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

/**
 * Hosts discovery found that Hearth does not manage yet, each with the action that fits it
 * (Install agent or Track) and the rest in a menu. The whole list is on Network.
 */
function HostTray({ hosts, onAdd }: { hosts: NetworkHost[] | undefined; onAdd: (h: NetworkHost) => void }) {
  const scan = useNetworkScan();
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
              ? 'See what else is on your network: printers, TVs, NAS boxes, other computers. A scan only looks; nothing is installed.'
              : 'Nothing new. Every host discovery found is a device, or marked known or ignored.'}
          </p>
          <NetworkScanButton scan={scan} />
        </div>
      ) : (
        <>
          <p className="muted small home-tray-legend">{hostActionsLegend}</p>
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
                <HostActions host={h} onInstall={onAdd} />
              </li>
            ))}
          </ul>
        </>
      )}
      {/* The card says what a scan does already. */}
      <NetworkScanResult scan={scan} explain={false} />
      {fresh.length > 0 ? (
        <a className="small" href={navPage('network').hash}>
          {fresh.length > trayMax ? `All ${String(fresh.length)} on Network →` : 'Open Network →'}
        </a>
      ) : null}
    </Card>
  );
}
