import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { isNotAPCluster, useClusterMembers } from '../api/cluster.ts';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client.ts';
import { keys, useApprovals, useDeviceEvents, useDevices, useLogout, useRunbooks, useSession } from '../api/hooks.ts';
import { useRunbookFiles } from '../api/admin.ts';
import { useAutomations } from '../api/automations.ts';
import { displayNames } from '../displaynames.ts';
import { ApprovalsPage } from './ApprovalsPage.tsx';
import { AuditPage } from './AuditPage.tsx';
import {
  breadcrumbs,
  documentTitle,
  deviceOfHash,
  deviceTabOfHash,
  isNewPanelHash,
  isUnknownHash,
  listedUnderPlatforms,
  pluginTabOfHash,
  pageOf,
  pagesOf,
  railPages,
  automationNameKey,
  runbookFileNameKey,
  runbookFileOfHash,
  runbookNameKey,
  runNameKey,
  runRunbookKey,
  runOfHash,
  sectionHash,
  sectionOfHash,
  sections,
  markedPageOfHash,
  type Page,
  type Section,
  type SectionId,
} from '../nav.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { parseUI, pluginDeviceOfHash, pluginLabel, pluginNavItems, pluginPageOfHash, pluginPageQuery, type PluginNavItem } from '../pluginui.ts';
import { chooseTheme, themeChoices, useTheme, useThemeChoice } from '../theme.ts';
import { ClusterPage } from './ClusterPage.tsx';
import { CommandBar } from './CommandBar.tsx';
import { ConfigDriftBanner } from './ConfigDriftBanner.tsx';
import { DevicePage } from './DevicePage.tsx';
import { DevicesPage } from './DevicesPage.tsx';
import { HomePage } from './HomePage.tsx';
import { EmptyState } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import { DevicePluginsPage } from './DevicePluginsPage.tsx';
import { PluginRegistryPage } from './PluginRegistryPage.tsx';
import { IntegrationsPage } from './IntegrationsPage.tsx';
import { Logo } from './Logo.tsx';
import { NetworkPage } from './NetworkPage.tsx';
import { NotificationsPage } from './NotificationsPage.tsx';
import { PanelsPage } from './PanelsPage.tsx';
import { PlatformsPage } from './PlatformsPage.tsx';
import { PluginDevicePage, PluginPage } from './PluginPage.tsx';
import { ReauthHost } from './ReauthDialog.tsx';
import { RunbooksPage } from './RunbooksPage.tsx';
import { SettingsPage } from './SettingsPage.tsx';
import { Breadcrumbs } from './ui/Breadcrumbs.tsx';
import { ErrorBoundary } from './ui/ErrorBoundary.tsx';
import { Alert, Flashbar } from './ui/feedback.tsx';
import { Button } from './ui/Button.tsx';
import { HelpPanel } from './ui/HelpPanel.tsx';
import { HelpContext, type HelpApi } from './ui/helpcontext.ts';
import { Icon, type IconName } from './ui/Icon.tsx';
import type { TipId } from '../tips.ts';
import { lazyRetry } from '../pageerror.ts';
import './Shell.css';

// Loaded when opened: the editor brings a YAML parser no other page needs. A load that failed (the
// hub was down) is tried again when the page is drawn again.
const AutomationsPage = lazyRetry(() => import('./AutomationsPage.tsx'));

const icons: Record<SectionId, IconName> = {
  home: 'home',
  devices: 'devices',
  network: 'network',
  integrations: 'integrations',
  automations: 'automations',
  activity: 'activity',
  settings: 'settings',
};

/** What the tab bar at the bottom of a phone holds; the other sections are under More. */
const tabbed: SectionId[] = ['home', 'devices', 'automations', 'activity'];

const navKey = 'hearth.nav';

/** What a browser remembered of the side navigation: whether it is a rail of icons. */
function loadCollapsed(): boolean {
  try {
    return window.localStorage.getItem(`${navKey}.collapsed`) === '1';
  } catch {
    return false;
  }
}

/** The side navigation's collapsed state, remembered in this browser. */
function useCollapsed(): [boolean, (v: boolean) => void] {
  const [collapsed, set] = useState(loadCollapsed);
  const choose = (v: boolean) => {
    set(v);
    try {
      window.localStorage.setItem(`${navKey}.collapsed`, v ? '1' : '0');
    } catch {
      // Not remembered; it still holds for this page.
    }
  };
  return [collapsed, choose];
}

/** The URL hash, which chooses the page, so reloads and links keep it. */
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

/** How many approvals wait, beside the name of what leads to them. */
function Waiting({ count }: { count: number }) {
  return count > 0 ? (
    <span className="badge nav-badge" aria-label={`${String(count)} waiting`}>
      {count}
    </span>
  ) : null;
}

/**
 * Warns on a master of a cluster that reads sign-ins and tokens it could
 * not compare with another master since it started: a sign-out, a
 * revocation or a password change made on a master it cannot reach may not
 * be in force here yet.
 */
function UncomparedBanner() {
  if (!useSession().data?.sign_ins_uncompared) {
    return null;
  }
  return (
    <aside className="drift-banner" role="alert" aria-label="Sign-ins not compared">
      <p>
        <strong>This hub could not compare sign-ins with another master.</strong> A sign-out, a revoked token or a
        password change made on a master it cannot reach may not be in force here until that master is back.
      </p>
    </aside>
  );
}

/** What the shell shows while the hub does not answer: the line to say, and a way to try at once. */
export interface HubDown {
  header: string;
  detail: string;
  onRetry: () => void;
}

/** The hub went away after the app opened: said above the page, which keeps its last data. */
function HubDownBanner({ down }: { down: HubDown }) {
  return (
    <div className="hub-down">
      <Alert
        type="error"
        header={down.header}
        action={
          <Button small onClick={down.onRetry}>
            Retry now
          </Button>
        }
      >
        {down.detail} What you see is from before the hub stopped answering.
      </Alert>
    </div>
  );
}

/** Switches between light and dark by hand; Settings, General also offers following the system. */
function ThemeToggle() {
  const theme = useTheme();
  const next = theme === 'dark' ? 'light' : 'dark';
  return (
    <button
      type="button"
      className="btn btn-ghost icon-btn"
      aria-label={`Switch to the ${next} theme`}
      title={`Switch to the ${next} theme`}
      onClick={() => {
        chooseTheme(next);
      }}
    >
      <Icon name={theme === 'dark' ? 'sun' : 'moon'} />
    </button>
  );
}

/** The pages of the open section, on a phone: tabs for a few, a picker for many. */
function SectionPages({
  section,
  shown,
  current,
  waiting,
  plugins = [],
  plugin,
}: {
  section: Section;
  shown: Section['pages'];
  current: Page | undefined;
  /** How many approvals wait: counted on the Approvals page's tab. */
  waiting: number;
  /** Hub plugins' pages, listed after the section's own (Platforms). */
  plugins?: PluginNavItem[];
  /** The plugin whose page is open. */
  plugin?: string;
}) {
  const entries = [
    ...shown.map((p) => ({ key: p.id, label: p.label, hash: p.hash, current: current === p.id && plugin === undefined, approvals: p.id === 'approvals' })),
    ...plugins.map((p) => ({ key: `plugin:${p.name}`, label: p.label, hash: p.hash, current: plugin === p.name, approvals: false })),
  ];
  if (entries.length < 2) {
    return null;
  }
  if (entries.length > 3) {
    return (
      <label className="shell-picker">
        <span className="sr-only">{section.label} page</span>
        <select
          value={entries.find((p) => p.current)?.hash ?? entries[0]?.hash}
          onChange={(e) => {
            window.location.hash = e.target.value;
          }}
        >
          {entries.map((p) => (
            <option key={p.key} value={p.hash}>
              {p.label}
            </option>
          ))}
        </select>
      </label>
    );
  }
  return (
    <nav className="shell-subnav" aria-label={`${section.label} pages`}>
      {entries.map((p) => (
        <a key={p.key} href={p.hash} aria-current={p.current ? 'page' : undefined}>
          {p.label}
          {p.approvals ? <Waiting count={waiting} /> : null}
        </a>
      ))}
    </nav>
  );
}

/** The sections a phone's tab bar has no room for, and the theme and sign-out. */
function MoreSheet({ current, onClose, onSignOut }: { current: SectionId; onClose: () => void; onSignOut: () => void }) {
  const choice = useThemeChoice();
  const version = useSession().data?.version;
  const sheet = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // Focus moves into the sheet, and back to the More button when it closes.
    const back = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    sheet.current?.querySelector('a')?.focus();
    return () => {
      back?.focus();
    };
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, [onClose]);
  return (
    <>
      <div className="more-backdrop" aria-hidden="true" onClick={onClose} />
      <div ref={sheet} className="more-sheet" role="dialog" aria-modal="true" aria-label="More">
        <nav aria-label="More sections">
          {sections
            .filter((s) => !tabbed.includes(s.id))
            .map((s) => (
              <a
                key={s.id}
                className="more-link"
                href={sectionHash(s)}
                aria-current={s.id === current ? 'true' : undefined}
                onClick={onClose}
              >
                <Icon name={icons[s.id]} />
                {s.label}
              </a>
            ))}
        </nav>
        <div className="more-theme range-picker" role="group" aria-label="Theme">
          {themeChoices.map((t) => (
            <button
              key={t.id}
              type="button"
              className="range-option"
              aria-pressed={choice === t.id}
              onClick={() => {
                chooseTheme(t.id);
              }}
            >
              {t.label}
            </button>
          ))}
        </div>
        <button type="button" className="more-link" onClick={onSignOut}>
          <Icon name="signout" />
          Sign out
        </button>
        {version ? <p className="muted small more-version">Hearth {version}</p> : null}
      </div>
    </>
  );
}

/** A link to no page: said so, with the way Home, instead of Home in its place. */
function NotFound() {
  return (
    <main className="content">
      <EmptyState
        title="Page not found"
        action={
          <a className={buttonClass('primary')} href="#/">
            Go to Home
          </a>
        }
      >
        There is no page at this link. It may be mistyped, or from an older version of Hearth.
      </EmptyState>
    </main>
  );
}

/**
 * The signed-in app: the top bar with the command bar, the sections down the
 * left (the open one listing its pages), the page, and the live event stream.
 * On a phone the sections are a tab bar at the bottom with More for the rest,
 * and the command bar opens from a button in the top bar.
 */
export function Shell({ hubDown }: { hubDown?: HubDown }) {
  useDeviceEvents();
  const logout = useLogout();
  const hash = useHash();
  const page = pageOf(hash);
  // A device link (#/devices/<id>) opens that device's page inside Devices.
  // A hub plugin's device (#/devices/plugin/<name>/<id>) has a page of its own.
  const pluginDevice = page === 'devices' ? pluginDeviceOfHash(hash) : undefined;
  const deviceId = page === 'devices' && !pluginDevice ? deviceOfHash(hash) : undefined;
  // A hub plugin's pages (#/integrations/plugins/<name>/...) are drawn from its declared ui.
  const pluginPage = page === 'platforms' ? pluginPageOfHash(hash) : undefined;
  const section = sectionOfHash(hash);
  // A link to no page marks no page as open, though its section stays expanded.
  const marked = markedPageOfHash(hash);
  const waiting = useApprovals('pending').data?.length ?? 0;
  // The Cluster page is offered on a member of an AP cluster only.
  const cluster = useClusterMembers();
  const apCluster = cluster.isSuccess || (cluster.isError && !isNotAPCluster(cluster.error));
  const shown = pagesOf(section, { cluster: apCluster, current: page });
  // Hub plugins that are platforms are listed under Platforms, by the name their ui gives them.
  const views = usePluginViews();
  const openPlugin = pluginPage?.name;
  const pluginNav =
    section.id === 'integrations'
      ? pluginNavItems(
          (views.data?.plugins ?? []).filter((v) =>
            listedUnderPlatforms({ kinds: v.kinds, pages: parseUI(v.ui, v.name, v.commands).pages.length, open: v.name === openPlugin }),
          ),
        )
      : [];
  const [searching, setSearching] = useState(false);
  const [more, setMore] = useState(false);
  const [collapsed, setCollapsed] = useCollapsed();
  // Groups the viewer flipped from their default (open section expanded, the rest not); reset when another section opens.
  const [flippedAt, setFlippedAt] = useState<{ at: SectionId; ids: SectionId[] }>({ at: section.id, ids: [] });
  const flipped = flippedAt.at === section.id ? flippedAt.ids : [];
  const setFlipped = (ids: SectionId[]) => {
    setFlippedAt({ at: section.id, ids });
  };
  const [helpState, setHelpOn] = useState<{ id: TipId; opener: HTMLElement | null; hash: string } | null>(null);
  // A page has its own help: the panel is for the page it was opened on.
  const helpOn = helpState?.hash === hash ? helpState : null;
  const closeHelp = useCallback(() => {
    setHelpOn(null);
  }, []);
  const help = useMemo<HelpApi>(
    () => ({
      open: (id, opener) => {
        setHelpOn({ id, opener, hash });
      },
      close: closeHelp,
      current: helpOn?.id,
    }),
    [closeHelp, helpOn?.id, hash],
  );
  const deviceList = useDevices().data;
  // A runbook run's crumb says when it started: the run page reads the same query.
  const runId = runOfHash(hash);
  const run = useQuery({
    queryKey: keys.runbookRun(runId),
    queryFn: () => api.runbookRun(runId),
    enabled: runId !== '',
  }).data;
  const runStarted = run?.started_at;
  const runRunbook = run?.runbook_id;
  // Automations and runbooks are named in the trail by their description: read where one is open.
  const crumbPage = pageOf(hash);
  const automationList = useAutomations(crumbPage === 'automations').data;
  const runbookList = useRunbooks(crumbPage === 'runbooks').data?.runbooks;
  const editedFile = runbookFileOfHash(hash);
  const runbookFiles = useRunbookFiles(editedFile !== undefined).data;
  const crumbs = useMemo(() => {
    const names: Record<string, string> = {};
    const started = runStarted ? Date.parse(runStarted) : NaN;
    if (runId && !Number.isNaN(started)) {
      names[runNameKey(runId)] = `Run of ${new Date(started).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}`;
    }
    if (runId && runRunbook) {
      names[runRunbookKey(runId)] = runRunbook;
    }
    for (const [id, label] of displayNames(automationList ?? [])) {
      names[automationNameKey(id)] = label;
    }
    const runbookNames = displayNames(runbookList ?? []);
    for (const [id, label] of runbookNames) {
      names[runbookNameKey(id)] = label;
    }
    for (const f of runbookFiles ?? []) {
      const label = f.id ? runbookNames.get(f.id) : undefined;
      if (label) {
        names[runbookFileNameKey(f.file)] = label;
      }
    }
    for (const d of deviceList ?? []) {
      names[d.id] = d.name || d.hostname || d.id;
    }
    const plugins = views.data?.plugins ?? [];
    for (const v of plugins) {
      names[v.name] = pluginLabel(plugins, v.name);
    }
    return breadcrumbs(hash, names);
  }, [hash, deviceList, views.data, runId, runStarted, runRunbook, automationList, runbookList, runbookFiles]);
  const notFound = isUnknownHash(hash);
  const title = documentTitle(crumbs, notFound);
  useEffect(() => {
    document.title = title;
  }, [title]);
  const signOut = () => {
    logout.mutate();
  };
  // A page that failed to draw may be the first sign the hub is gone: ask it, unless already known.
  const recheck = useSession().refetch;
  const onPageError = useCallback(() => {
    if (!hubDown) {
      void recheck();
    }
  }, [hubDown, recheck]);

  return (
    <HelpContext.Provider value={help}>
    <div className="app" data-help={helpOn ? 'open' : undefined}>
      <a
        className="skip-link"
        href={hash || '#/'}
        onClick={(e) => {
          e.preventDefault();
          const main = document.querySelector<HTMLElement>('.shell-main main');
          main?.setAttribute('tabindex', '-1');
          main?.focus();
        }}
      >
        Skip to content
      </a>
      <header className="topbar">
        {/* Named on a phone too, where the word is hidden and only the logo shows. */}
        <a className="brand" href="#/" aria-label="Hearth home">
          <Logo size={24} />
          <span>Hearth</span>
        </a>
        <CommandBar cluster={apCluster} className="cmd-top" />
        <div className="topbar-right">
          <button
            type="button"
            className="btn btn-ghost icon-btn search-btn"
            aria-label="Search"
            aria-expanded={searching}
            onClick={() => {
              setSearching(!searching);
            }}
          >
            <Icon name="search" />
          </button>
          <ThemeToggle />
          <button className="btn btn-ghost signout-btn" type="button" onClick={signOut}>
            Sign out
          </button>
        </div>
      </header>
      {searching ? (
        <div className="shell-search">
          <CommandBar
            cluster={apCluster}
            autoFocus
            onClose={() => {
              setSearching(false);
            }}
          />
        </div>
      ) : null}
      <div className="shell-body">
        <nav className="shell-rail" aria-label="Side navigation" data-collapsed={collapsed || undefined}>
          <button
            type="button"
            className="btn btn-ghost icon-btn rail-toggle"
            aria-expanded={!collapsed}
            aria-label={collapsed ? 'Expand navigation' : 'Collapse navigation'}
            title={collapsed ? 'Expand navigation' : 'Collapse navigation'}
            onClick={() => {
              setCollapsed(!collapsed);
            }}
          >
            <Icon name={collapsed ? 'chevron-right' : 'menu'} />
          </button>
          {sections.map((s) => {
            const open = s.id === section.id;
            const own = open ? shown : pagesOf(s, { cluster: apCluster, current: page });
            const pages = own.length > 1 ? railPages(s, own) : [];
            // The entry is a page of its own when its first page is not listed under it again.
            const entryIsPage = own.length > 1 && pages.length < own.length;
            // The open section is expanded and the others are not, until the viewer flips one.
            const expanded = pages.length > 0 && !collapsed && open !== flipped.includes(s.id);
            return (
              <div key={s.id} className="rail-group">
                <div className="rail-head">
                  <a
                    className="rail-link"
                    href={sectionHash(s)}
                    title={collapsed ? s.label : undefined}
                    aria-current={open ? (entryIsPage && marked === own[0]?.id && openPlugin === undefined ? 'page' : 'true') : undefined}
                  >
                    <Icon name={icons[s.id]} />
                    <span className="rail-label">{s.label}</span>
                    {/* Open, the section counts the waiting approvals on their page's entry instead. */}
                    {s.id === 'activity' && !(open && expanded) ? <Waiting count={waiting} /> : null}
                  </a>
                  {pages.length > 0 && !collapsed ? (
                    <button
                      type="button"
                      className="btn btn-ghost icon-btn rail-expand"
                      aria-expanded={expanded}
                      aria-label={`${expanded ? 'Collapse' : 'Expand'} ${s.label}`}
                      onClick={() => {
                        setFlipped(flipped.includes(s.id) ? flipped.filter((id) => id !== s.id) : [...flipped, s.id]);
                      }}
                    >
                      <Icon name={expanded ? 'chevron-up' : 'chevron-down'} size={14} />
                    </button>
                  ) : null}
                </div>
                {expanded
                  ? pages.map((p) => (
                      <a
                        key={p.id}
                        className="rail-sub"
                        href={p.hash}
                        aria-current={open && marked === p.id && openPlugin === undefined ? 'page' : undefined}
                      >
                        {p.label}
                        {p.id === 'approvals' ? <Waiting count={waiting} /> : null}
                      </a>
                    ))
                  : null}
                {open && !collapsed
                  ? pluginNav.map((p) => (
                      <a
                        key={p.name}
                        className="rail-sub"
                        href={p.hash}
                        title={`${p.label}: a plugin`}
                        aria-current={openPlugin === p.name ? 'page' : undefined}
                      >
                        {p.label}
                      </a>
                    ))
                  : null}
              </div>
            );
          })}
        </nav>
        <div className="shell-main">
          {hubDown ? <HubDownBanner down={hubDown} /> : null}
          <ConfigDriftBanner />
          <UncomparedBanner />
          <Breadcrumbs crumbs={crumbs} />
          <Flashbar />
          <div className="shell-pages">
            <SectionPages section={section} shown={shown} current={marked} waiting={waiting} plugins={pluginNav} plugin={openPlugin} />
          </div>
          {/* Another page, or the hub coming back, draws a page that failed again. */}
          <ErrorBoundary resetKey={`${hash}|${hubDown ? 'down' : 'up'}`} hubDown={hubDown !== undefined} onError={onPageError}>
          {notFound ? (
            <NotFound />
          ) : page === 'approvals' ? (
            <ApprovalsPage />
          ) : page === 'network' ? (
            <NetworkPage />
          ) : page === 'platforms' ? (
            pluginPage ? (
              <PluginPage key={pluginPage.name} name={pluginPage.name} instance={pluginPage.instance} page={pluginPage.page} query={pluginPageQuery(hash)} />
            ) : (
              <PlatformsPage />
            )
          ) : page === 'runbooks' ? (
            <RunbooksPage />
          ) : page === 'automations' ? (
            <Suspense fallback={<main className="content muted">Loading automations…</main>}>
              <AutomationsPage />
            </Suspense>
          ) : page === 'panels' ? (
            <PanelsPage creating={isNewPanelHash(hash)} />
          ) : page === 'notifications' ? (
            <NotificationsPage />
          ) : page === 'audit' ? (
            <AuditPage />
          ) : page === 'cluster' ? (
            <ClusterPage />
          ) : page === 'integrations' ? (
            <IntegrationsPage />
          ) : page === 'deviceplugins' ? (
            <DevicePluginsPage />
          ) : page === 'plugins' ? (
            <PluginRegistryPage tab={pluginTabOfHash(hash)} />
          ) : page === 'settings' || page === 'access' || page === 'policy' || page === 'backup' || page === 'ai' ? (
            <SettingsPage section={page} />
          ) : pluginDevice ? (
            <PluginDevicePage key={`${pluginDevice.name}/${pluginDevice.device}`} name={pluginDevice.name} device={pluginDevice.device} />
          ) : deviceId !== undefined ? (
            <DevicePage key={deviceId} id={deviceId} tab={deviceTabOfHash(hash)} />
          ) : page === 'devices' ? (
            <DevicesPage hubDown={hubDown !== undefined} />
          ) : (
            <HomePage />
          )}
          </ErrorBoundary>
        </div>
      </div>
      <nav className="tabbar" aria-label="Tab bar">
        {sections
          .filter((s) => tabbed.includes(s.id))
          .map((s) => (
            <a key={s.id} className="tab-link" href={sectionHash(s)} aria-current={s.id === section.id ? 'true' : undefined}>
              <Icon name={icons[s.id]} size={20} />
              <span>{s.label}</span>
              {s.id === 'activity' ? <Waiting count={waiting} /> : null}
            </a>
          ))}
        <button
          type="button"
          className="tab-link"
          aria-expanded={more}
          aria-current={!tabbed.includes(section.id) ? 'true' : undefined}
          onClick={() => {
            setMore(!more);
          }}
        >
          <Icon name="more" size={20} />
          <span>More</span>
        </button>
      </nav>
      {more ? (
        <MoreSheet
          current={section.id}
          onClose={() => {
            setMore(false);
          }}
          onSignOut={signOut}
        />
      ) : null}
      {helpOn ? <HelpPanel key={helpOn.id} id={helpOn.id} opener={helpOn.opener} onClose={closeHelp} /> : null}
      <ReauthHost />
    </div>
    </HelpContext.Provider>
  );
}
