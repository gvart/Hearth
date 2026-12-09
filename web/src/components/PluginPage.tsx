// A hub plugin's own pages under Platforms (#/integrations/plugins/<name>[/<instance>[/<page>]]),
// drawn from the ui its manifest declares, and its Settings tab: the instance form from its
// settings schema. A device the plugin reports has a page of its own (#/devices/plugin/<name>/<id>)
// with the plugin's device panels. No plugin code runs here: Hearth draws it all.

import { useIsFetching, useQueryClient } from '@tanstack/react-query';
import { Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { ApiError } from '../api/client.ts';
import { lazyRetry } from '../pageerror.ts';
import { usePlugins, type Plugin } from '../api/plugins.ts';
import { usePluginInstances, usePluginReadme, usePluginViews, useRemoveInstance, useViewCommand, type PluginInstance, type PluginInstances, type PluginView } from '../api/pluginviews.ts';
import { addHostOfQuery, hostPrefill } from '../hostplugins.ts';
import { parseUI, pluginPageHash, type PluginUI } from '../pluginui.ts';
import { instanceStatus, platformsHash, rowStatusLabel, statusCommand, type RowStatus } from '../platforms.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { PluginDeviceCharts } from './DeviceCharts.tsx';
import { TierBadge } from './PluginBits.tsx';
import { PluginInstanceForm } from './PluginInstanceForm.tsx';
import { PluginSections, type SectionContext } from './PluginSections.tsx';
import { pluginProblem } from './pluginErrors.ts';
import './PluginPage.css';
import { buttonClass } from './ui/classes.ts';
import { leaveTo } from './ui/leave.ts';
import { Alert, Button, Card, DangerRow, DangerZone, EmptyState, ExpandableSection, PageHeader, StatusIndicator, Table, Tabs, type StatusType } from './ui/index.tsx';

// The README renderer (react-markdown and its plugins) loads with the About tab, not with the app.
const PluginReadme = lazyRetry(() => import('./PluginReadme.tsx'));

const statusType: Record<RowStatus, StatusType> = {
  connected: 'success',
  error: 'error',
  unchecked: 'pending',
  connecting: 'in-progress',
  unreachable: 'error',
  unset: 'stopped',
  running: 'info',
};

/** The About tab's id. */
const readmeTab = 'about';

/** A plugin's view, its runtime, and its checked ui, by name. */
function usePlugin(name: string) {
  const views = usePluginViews();
  const runtime = usePlugins();
  const view = views.data?.plugins.find((p) => p.name === name);
  const ui = useMemo(() => (view ? parseUI(view.ui, view.name, view.commands) : undefined), [view]);
  return {
    views,
    view,
    ui,
    runtime: runtime.data?.plugins.find((p) => p.name === name),
    decisions: runtime.data?.decisions,
  };
}

/**
 * The line under a plugin's title: the status of the connection shown (as Platforms shows it: connected
 * only once its plugin answered a read of it), its tier and version.
 */
function PluginFacts({ view, runtime, instance }: { view: PluginView; runtime?: Plugin; instance?: string }) {
  const health = instanceStatus(view, runtime, instance);
  // Not checked yet while the page's own status read is on its way (the query PluginSections runs):
  // Checking, as Platforms says it, until the hub keeps its answer.
  const command = view.protocol >= 2 ? statusCommand(view) : undefined;
  const reading = useIsFetching({ queryKey: ['plugin-view-data', view.name, instance ?? '', '', command ?? ''] }) > 0 && command !== undefined;
  // Once the page's first status read is answered the hub has kept its health: read it now, not at
  // the next poll, so the line never falls back to "Not checked yet" after a check. Only the first:
  // later polls of the read are kept by the plugins poll itself. Once per connection shown.
  const qc = useQueryClient();
  const wasReading = useRef(false);
  const refreshedFor = useRef<string | undefined>(undefined);
  useEffect(() => {
    const shown = instance ?? '';
    if (wasReading.current && !reading && refreshedFor.current !== shown) {
      refreshedFor.current = shown;
      void qc.invalidateQueries({ queryKey: ['plugins'] });
    }
    wasReading.current = reading;
  }, [reading, qc, instance]);
  const status: RowStatus = health.status === 'unchecked' && reading ? 'connecting' : health.status;
  // Not checked yet (after a save), or failing: check it again now rather than wait for a page to read it.
  const checkable = command !== undefined && view.revoked === undefined && (status === 'unchecked' || status === 'error');
  return (
    <span className="device-facts">
      <span className="device-fact">
        <StatusIndicator type={statusType[status]}>{view.revoked !== undefined ? 'Withdrawn' : rowStatusLabel(status)}</StatusIndicator>
      </span>
      {checkable ? (
        <span className="device-fact">
          <CheckNow plugin={view.name} instance={instance} command={command} />
        </span>
      ) : null}
      <span className="device-fact">
        <TierBadge tier={view.tier} />
      </span>
      <span className="device-fact mono small">
        {view.name} {view.version}
      </span>
    </span>
  );
}

/**
 * Reads the connection's status once more, as its page does (a decided, audited read), so the hub
 * learns whether it answers; the line above then shows what it learned.
 */
function CheckNow({ plugin, instance, command }: { plugin: string; instance?: string; command: string }) {
  const qc = useQueryClient();
  const read = useViewCommand(plugin, command, { instance, enabled: false });
  return (
    <Button
      small
      variant="ghost"
      disabled={read.isFetching}
      onClick={() => {
        void read.refetch().finally(() => qc.invalidateQueries({ queryKey: ['plugins'] }));
      }}
    >
      {read.isFetching ? 'Checking…' : 'Check now'}
    </Button>
  );
}

/** The connection a Configure link names (?edit=<instance>), if any. */
function editOfQuery(query: string): string | undefined {
  return new URLSearchParams(query).get('edit') ?? undefined;
}

function NotFound({ name, loading, error }: { name: string; loading: boolean; error?: Error | null }) {
  // A hub of the cluster is down: the plugins cannot be read until it is back, or removed.
  const clusterDown = error instanceof ApiError && error.code === 'cluster_unavailable';
  return (
    <main className="content">
      <PageHeader title={name} />
      {clusterDown ? (
        <Alert type="error" header="A hub of the cluster cannot be reached">
          <p>So the plugins cannot be read right now. This page loads by itself once the hub is back, or after it is removed.</p>
          <a href="#/cluster">Open Cluster</a>
        </Alert>
      ) : error ? (
        <Alert type="error" header="Could not load the plugin">
          {error.message}
        </Alert>
      ) : loading ? (
        <p className="muted">Loading…</p>
      ) : (
        <EmptyState title="No such plugin">
          No hub plugin called <span className="mono">{name}</span> is installed. It may have been removed.
        </EmptyState>
      )}
    </main>
  );
}

export function PluginPage({ name, instance, page, query = '' }: { name: string; instance?: string; page?: string; query?: string }) {
  const { views, view, ui, runtime, decisions } = usePlugin(name);
  const instances = usePluginInstances(name, view !== undefined && view.protocol >= 2);
  const readme = usePluginReadme(name, view !== undefined);
  if (!view || !ui) {
    return <NotFound name={name} loading={views.isPending} error={views.error} />;
  }
  const list = instances.data?.list ?? [];
  const configured = list.length > 0;
  const current = instance && list.some((i) => i.instance === instance) ? instance : list[0]?.instance;
  const needsSetup = view.settings && instances.isSuccess && !configured;
  // Until it is set up, its pages have nothing to show: only its README and its settings. A
  // README comes first when the plugin has no pages of its own, else after them.
  const about = readme.data || readme.isError ? [{ id: readmeTab, label: 'About' }] : [];
  const pages = needsSetup ? [] : ui.pages.map((p) => ({ id: p.id, label: p.title }));
  const tabs = [...pages, ...about, ...(view.settings ? [{ id: 'settings', label: 'Settings' }] : [])];
  const open =
    needsSetup && page !== readmeTab ? 'settings' : tabs.some((t) => t.id === page) ? (page as string) : (tabs[0]?.id ?? 'settings');
  const ctx: SectionContext = { view, label: ui.nav.label, runtime, decisions, instance: view.protocol >= 2 ? current : undefined };
  const shownPage = ui.pages.find((p) => p.id === open);
  // The connection shown cannot connect: one Alert says why, and its sections stop repeating it.
  const health = instanceStatus(view, runtime, ctx.instance);
  const cannotConnect = health.status === 'error' && shownPage !== undefined;
  // Configure opens the failing connection's form itself, not the list of connections.
  const settingsHref = pluginPageHash(name, current, 'settings') + (view.instances === 'many' && current ? `?edit=${encodeURIComponent(current)}` : '');

  return (
    <main className="content pv-page">
      <PageHeader
        title={view.instances === 'many' && current ? `${ui.nav.label} · ${current}` : ui.nav.label}
        description={
          <PluginFacts view={view} runtime={runtime} instance={ctx.instance} />
        }
        actions={
          view.instances === 'many' && list.length > 1 && open !== 'settings' ? (
            <label className="pv-instance-pick">
              <span className="muted small">Connection</span>
              <select
                value={current}
                onChange={(e) => {
                  window.location.hash = pluginPageHash(name, e.target.value, open);
                }}
              >
                {list.map((i) => (
                  <option key={i.instance} value={i.instance}>
                    {i.instance}
                  </option>
                ))}
              </select>
            </label>
          ) : null
        }
      />
      {tabs.length > 1 ? (
        <Tabs label={ui.nav.label} items={tabs.map((t) => ({ href: pluginPageHash(name, current, t.id), label: t.label, current: t.id === open }))} />
      ) : null}
      {view.revoked ? (
        <Alert type="error" header={`${ui.nav.label} was withdrawn by its publisher`}>
          {view.revoked}
        </Alert>
      ) : runtime?.state !== 'running' && runtime?.error ? (
        <ProblemAlert header={`${ui.nav.label} is ${runtime.state}`} raw={runtime.error} label={ui.nav.label} />
      ) : cannotConnect ? (
        <ProblemAlert
          raw={health.error}
          label={ui.nav.label}
          action={
            <a className={buttonClass('secondary')} href={settingsHref}>
              Configure
            </a>
          }
        />
      ) : null}

      {open === readmeTab ? (
        readme.isError ? (
          <Alert type="error" header="Could not show its README">
            {readme.error.message}
          </Alert>
        ) : readme.data ? (
          <Suspense fallback={<p className="muted">Loading…</p>}>
            <PluginReadme readme={readme.data} ctx={ctx} />
          </Suspense>
        ) : null
      ) : open === 'settings' ? (
        instances.isError ? (
          <Alert type="error" header="Could not load its settings">
            {instances.error.message}
          </Alert>
        ) : instances.data ? (
          <SettingsTab
            key={query}
            view={view}
            label={ui.nav.label}
            data={instances.data}
            needsSetup={needsSetup}
            current={current}
            addHost={addHostOfQuery(query)}
            edit={editOfQuery(query)}
          />
        ) : (
          <p className="muted">Loading…</p>
        )
      ) : shownPage ? (
        shownPage.sections.length > 0 ? (
          <PluginSections sections={shownPage.sections} ctx={ctx} quiet={cannotConnect} />
        ) : (
          <p className="muted">This page has nothing on it yet.</p>
        )
      ) : (
        <EmptyState title="No pages">This plugin declares no pages. Its devices are on the Devices page.</EmptyState>
      )}
      <Problems ui={ui} />
    </main>
  );
}

/** A plugin's failure as one Alert: the reason in a sentence (or header), what to do, the raw error behind Details. */
function ProblemAlert({ header, raw, label, action }: { header?: string; raw: string; label: string; action?: ReactNode }) {
  const problem = pluginProblem(raw, label);
  return (
    <Alert type="error" header={header ?? problem.title} action={action}>
      {header ? <p>{problem.title}</p> : null}
      {problem.hint ? <p>{problem.hint}</p> : null}
      <ExpandableSection header="Show details">
        <pre className="mono small pv-raw-error">{problem.details}</pre>
      </ExpandableSection>
    </Alert>
  );
}

/** What Hearth dropped from the plugin's ui, for whoever wrote it: never drawn, only listed. */
function Problems({ ui }: { ui: PluginUI }) {
  if (ui.problems.length === 0) {
    return null;
  }
  return (
    <details className="pv-problems muted small">
      <summary>
        {String(ui.problems.length)} {ui.problems.length === 1 ? 'part' : 'parts'} of this plugin's page could not be shown
      </summary>
      <ul>
        {ui.problems.map((p, i) => (
          <li key={i}>{p}</li>
        ))}
      </ul>
    </details>
  );
}

/** The instance form, and for a plugin of many instances the list of them. */
function SettingsTab({
  view,
  label,
  data,
  needsSetup,
  current,
  addHost,
  edit,
}: {
  view: PluginView;
  label: string;
  data: PluginInstances;
  needsSetup: boolean;
  current?: string;
  /** The host an Add to <plugin> link brought: a new connection for it, prefilled. */
  addHost?: { ip: string; name: string };
  /** The connection a Configure link opens the form of (?edit=<instance>). */
  edit?: string;
}) {
  // The host's address goes into the field that takes one; a plugin of one instance edits its own.
  const prefill = addHost && data.instances === 'many' ? hostPrefill({ ...view, settings_schema: data.settings_schema }, addHost) : undefined;
  const [adding, setAdding] = useState(prefill !== undefined);
  const linked = edit !== undefined && data.list.some((i) => i.instance === edit) ? edit : undefined;
  const [editing, setEditing] = useState<string | undefined>(linked);
  const [chosen, setChosen] = useState<string[]>(linked ? [linked] : []);
  const editCard = useRef<HTMLDivElement>(null);
  // Opened by a link: the form is shown, not left below the fold, and its first field takes the focus.
  useEffect(() => {
    if (linked === undefined) {
      return;
    }
    const box = editCard.current;
    box?.scrollIntoView({ block: 'start' });
    box?.querySelector<HTMLElement>('input:not([type=hidden]), select, textarea')?.focus({ preventScroll: true });
  }, [linked]);
  // Done with the form a link opened: the address drops ?edit, so a reload does not open it again.
  const closeEdit = () => {
    setEditing(undefined);
    if (linked !== undefined) {
      leaveTo(pluginPageHash(view.name, current, 'settings'));
    }
  };
  const [removing, setRemoving] = useState<string>();
  const remove = useRemoveInstance(view.name);
  const go = (id: string) => {
    window.location.hash = pluginPageHash(view.name, id);
  };

  if (data.instances === 'one' || data.list.length === 0 || adding) {
    const inst = data.instances === 'one' ? data.list[0] : undefined;
    return (
      <Card title={needsSetup ? `Set up ${label}` : inst ? 'Settings' : 'Add a connection'}>
        {needsSetup ? (
          <p className="muted pv-lead">{view.description || `Tell ${label} what to connect to.`} You can change this later.</p>
        ) : null}
        {prefill && addHost ? (
          <p className="muted pv-lead">
            For the host found at <span className="mono">{addHost.ip}</span>: its address is filled in. Add what else it needs, such as
            its key or password.
          </p>
        ) : null}
        <PluginInstanceForm
          key={inst?.instance ?? 'new'}
          view={view}
          label={label}
          data={data}
          instance={inst}
          prefill={inst ? undefined : prefill}
          onSaved={(id) => {
            setAdding(false);
            if (!inst) {
              go(id);
            }
          }}
          onCancel={!adding && !inst && data.list.length === 0 ? () => {
            window.location.hash = platformsHash;
          } : adding ? () => {
            setAdding(false);
            if (prefill) {
              // Off the link: its host is not added.
              window.location.hash = pluginPageHash(view.name, current, 'settings');
            }
          } : undefined}
        />
        {inst ? <RemoveRow onRemove={() => { setRemoving(inst.instance); }} denied={data.decisions.remove === 'deny'} /> : null}
        {removing ? <RemoveDialog name={view.name} id={removing} remove={remove} onClose={() => { setRemoving(undefined); }} /> : null}
      </Card>
    );
  }

  const edited = data.list.find((i) => i.instance === editing);
  return (
    <>
      <Table<PluginInstance>
        label="Connections"
        items={data.list}
        rowKey={(i) => i.instance}
        preferencesKey="plugin-connections"
        actions={
          <Button
            variant="primary"
            disabledReason={data.decisions.create === 'deny' ? 'Policy denies adding connections.' : undefined}
            onClick={() => {
              setAdding(true);
            }}
          >
            Add connection
          </Button>
        }
        selection="single"
        selected={chosen}
        onSelectionChange={setChosen}
        selectionActions={(rows) => {
          // Always shown, so Edit and Remove are found: off, with the reason, until a connection is chosen.
          const i = rows[0];
          const none = i ? undefined : 'Select a connection first.';
          return (
            <>
              <Button
                disabledReason={none ?? (data.decisions.remove === 'deny' ? 'Policy denies removing connections.' : undefined)}
                onClick={() => {
                  if (i) {
                    setRemoving(i.instance);
                  }
                }}
              >
                Remove
              </Button>
              <Button
                disabledReason={none}
                onClick={() => {
                  if (i) {
                    setEditing(i.instance);
                  }
                }}
              >
                Edit
              </Button>
            </>
          );
        }}
        columns={[
          { id: 'name', header: 'Name', alwaysVisible: true, sortingField: 'instance', cell: (i) => i.instance },
          {
            id: 'hosts',
            header: 'Reaches',
            cell: (i) => <span className="mono small">{i.hosts.length > 0 ? i.hosts.join(', ') : '—'}</span>,
          },
          {
            id: 'secrets',
            header: 'Secrets',
            cell: (i) => (
              <span className="small">
                {Object.entries(i.secrets)
                  .map(([k, v]) => `${data.settings_schema?.properties[k]?.title || k}: ${v === 'set' ? 'set' : 'not set'}`)
                  .join(' · ') || '—'}
              </span>
            ),
          },
        ]}
      />
      {edited ? (
        <div ref={editCard}>
          <Card title={`Edit ${edited.instance}`}>
            <PluginInstanceForm
              key={edited.instance}
              view={view}
              label={label}
              data={data}
              instance={edited}
              onSaved={closeEdit}
              onCancel={closeEdit}
            />
          </Card>
        </div>
      ) : null}
      {removing ? <RemoveDialog name={view.name} id={removing} remove={remove} onClose={() => { setRemoving(undefined); }} /> : null}
    </>
  );
}

function RemoveRow({ onRemove, denied }: { onRemove: () => void; denied: boolean }) {
  return (
    <DangerZone>
      <DangerRow
        title="Remove these settings"
        action={
          <Button variant="danger" small disabled={denied} onClick={onRemove}>
            Remove…
          </Button>
        }
      >
        Deletes the settings and their secrets. The plugin stays installed, with nothing to connect to.
      </DangerRow>
    </DangerZone>
  );
}

function RemoveDialog({ name, id, remove, onClose }: { name: string; id: string; remove: ReturnType<typeof useRemoveInstance>; onClose: () => void }) {
  return (
    <ConfirmDialog
      title={`Remove ${id}`}
      typeToConfirm={id}
      actionClass="safe"
      confirmLabel="Remove"
      pendingLabel="Removing…"
      pending={remove.isPending}
      error={remove.isError ? remove.error.message : undefined}
      done={remove.isSuccess ? `Removed ${id}.` : undefined}
      onConfirm={() => {
        remove.mutate(id, {
          onSuccess: () => {
            window.location.hash = pluginPageHash(name);
          },
        });
      }}
      onClose={() => {
        remove.reset();
        onClose();
      }}
    >
      <p>Deletes this connection's settings and secrets. The plugin restarts without it.</p>
    </ConfirmDialog>
  );
}

/** A device a hub plugin reports, with the plugin's device panels. */
export function PluginDevicePage({ name, device: id }: { name: string; device: string }) {
  const { views, view, ui, runtime, decisions } = usePlugin(name);
  const plugins = usePlugins();
  const instances = usePluginInstances(name, view !== undefined && view.protocol >= 2);
  const device = runtime?.devices.find((d) => d.id === id);
  if (!view || !ui) {
    return <NotFound name={name} loading={views.isPending} error={views.error} />;
  }
  if (!device) {
    return (
      <main className="content">
        <PageHeader title={id} description={<PluginFacts view={view} runtime={runtime} />} />
        {plugins.isPending ? (
          <p className="muted">Loading…</p>
        ) : (
          <EmptyState title="No such device">
            {ui.nav.label} reports no device <span className="mono">{id}</span> now. It may be stopped, or the device was removed from its
            settings.
          </EmptyState>
        )}
      </main>
    );
  }
  // The connection that reports this device: the only one of a plugin of one, or the device's own
  // once the hub says. Never the first of many: that could be another connection's device "100".
  const only = view.instances === 'one' ? instances.data?.list[0]?.instance : undefined;
  const ctx: SectionContext = { view, label: ui.nav.label, runtime, decisions, device, instance: view.protocol >= 2 ? (device.instance ?? only) : undefined };
  const panels = ui.panels.length > 0 ? ui.panels : [{ title: 'Entities', sections: [{ type: 'card' as const, source: { kind: 'inventory' as const, view: 'device' as const }, actions: [] }] }];
  return (
    <main className="content pv-page">
      <PageHeader
        title={device.name || device.id}
        description={
          <span className="device-facts">
            <span className="device-fact">
              From <a href={pluginPageHash(name)}>{ui.nav.label}</a>
            </span>
            {device.kind ? <span className="device-fact">{device.kind}</span> : null}
            <span className="device-fact">
              <TierBadge tier={view.tier} />
            </span>
          </span>
        }
      />
      {panels.map((p, i) => (
        <section key={i} className="pv-panel" aria-label={p.title ?? ui.nav.label}>
          {p.title && panels.length > 1 ? <h2 className="pv-panel-title">{p.title}</h2> : null}
          <PluginSections sections={p.sections} ctx={ctx} />
        </section>
      ))}
      {/* A plugin that pushes samples (metrics: write) gets its devices charted, as a device's metrics are. */}
      {view.permissions?.includes('metrics:write') ? (
        <section className="pv-panel" aria-label="Metrics">
          <h2 className="pv-panel-title">Metrics</h2>
          <div className="panel-card">
            <PluginDeviceCharts plugin={name} device={device.id} />
          </div>
        </section>
      ) : null}
      <Problems ui={ui} />
    </main>
  );
}
