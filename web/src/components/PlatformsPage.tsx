import { useEffect, useState } from 'react';
import { usePlugins } from '../api/plugins.ts';
import { useRemoveInstance, usePluginViews } from '../api/pluginviews.ts';
import { connectHash, parseConnectHash } from '../connect.ts';
import { navPage } from '../nav.ts';
import { platformRows, platformSummary, pluginPlatformCards, rowStatusLabel, type PlatformRow } from '../platforms.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { ConnectPlatformWizard } from './ConnectPlatformWizard.tsx';
import './PlatformsPage.css';
import { TierBadge } from './PluginBits.tsx';
import { Tip } from './Tip.tsx';
import { buttonClass } from './ui/classes.ts';
import { Alert, Button, EmptyState, PageHeader, StatusIndicator, Table, type StatusType, type TableColumn } from './ui/index.tsx';
import { toast } from './ui/toasts.ts';

const statusType: Record<PlatformRow['status'], StatusType> = {
  connected: 'success',
  connecting: 'in-progress',
  unreachable: 'error',
  unset: 'stopped',
};

/**
 * The clusters and devices Hearth reads next to its own devices: the integrations hub plugins
 * provide (Kubernetes, Talos, Proxmox VE, ...), one row per connection. None is built in. Connecting
 * one is the wizard at #/platforms/connect (the same page, under Platforms).
 */
export function PlatformsPage() {
  const query = useConnectQuery();
  if (query) {
    return <ConnectPlatformWizard query={query} />;
  }
  return <PlatformsList />;
}

/** The wizard's options while the URL names it (a link can open it, also with ?category=notify). */
function useConnectQuery() {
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
  return parseConnectHash(hash);
}

function PlatformsList() {
  const views = usePluginViews();
  const runtime = usePlugins();
  const [leaving, setLeaving] = useState<PlatformRow>();
  const cards = pluginPlatformCards(views.data?.plugins ?? [], runtime.data?.plugins ?? []);
  const rows = platformRows(views.data?.plugins ?? [], runtime.data?.plugins ?? []);
  const loading = views.isPending || runtime.isPending;
  const connect = connectHash();
  const all = navPage('integrations');

  const columns: TableColumn<PlatformRow>[] = [
    {
      id: 'platform',
      header: 'Platform',
      alwaysVisible: true,
      sortingField: (r) => `${r.label} ${r.instance}`,
      cell: (r) => (
        <>
          <a href={r.hash}>
            {r.label}
            {r.instance ? <span className="mono"> · {r.instance}</span> : null}
          </a>{' '}
          <TierBadge tier={r.tier} />
        </>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      sortingField: (r) => rowStatusLabel(r.status),
      cell: (r) => (
        <>
          <StatusIndicator type={statusType[r.status]}>{rowStatusLabel(r.status)}</StatusIndicator>
          {r.status === 'unreachable' && r.error ? <div className="muted small">{r.error}</div> : null}
        </>
      ),
    },
    { id: 'detail', header: 'Reaches', sortingField: 'detail', cell: (r) => <span className="mono small">{r.detail}</span> },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (r) => (
        <span className="platform-actions">
          <a className={buttonClass('secondary', true)} href={r.settingsHash} aria-label={`${r.status === 'unset' ? 'Set up' : 'Configure'} ${r.label} ${r.instance}`.trim()}>
            {r.status === 'unset' ? 'Set up' : 'Configure'}
          </a>
          {r.removable ? (
            <Button
              small
              variant="ghost"
              aria-label={`Disconnect ${r.label} ${r.instance}`}
              onClick={() => {
                setLeaving(r);
              }}
            >
              Disconnect
            </Button>
          ) : null}
        </span>
      ),
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Platforms <Tip id="platforms" />
          </>
        }
        counter={loading ? undefined : `(${String(rows.length)})`}
        description={
          <>
            {loading ? undefined : platformSummary(cards.filter((c) => c.setUp))}
            {loading ? null : ' · '}
            <a href={all.hash}>All integrations</a>
            <span className="muted"> (what the hub reads besides plugins, and how each is set up)</span>
          </>
        }
        actions={
          <a className={buttonClass('primary')} href={connect}>
            <span aria-hidden="true">＋</span> Connect platform
          </a>
        }
      />

      {views.data?.partial ? <Alert type="warning">{views.data.partial}</Alert> : null}

      <Table<PlatformRow>
        label="Platforms"
        items={rows}
        columns={columns}
        rowKey={(r) => r.key}
        filterText={(r) => `${r.label} ${r.instance} ${r.detail}`}
        filterPlaceholder="Find a platform"
        preferencesKey="platforms"
        loading={loading}
        error={
          views.isError ? (
            <Alert
              type="error"
              header="Could not load the plugins"
              action={
                <Button
                  onClick={() => {
                    void views.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {views.error.message}
            </Alert>
          ) : undefined
        }
        empty={
          <EmptyState
            title="Connect what you already run"
            action={
              <a className={buttonClass('secondary')} href={connect}>
                Connect platform
              </a>
            }
          >
            See your clusters, servers, routers and ESPHome boards next to your devices. Each is a plugin: Hearth reads it through its own
            API, installs nothing there, and changes something only when you ask.
          </EmptyState>
        }
      />

      {leaving ? (
        <DisconnectDialog
          row={leaving}
          onClose={() => {
            setLeaving(undefined);
          }}
        />
      ) : null}
    </main>
  );
}

/** Removes an instance (the plugin stays installed): its settings and sealed secrets go. */
function DisconnectDialog({ row, onClose }: { row: PlatformRow; onClose: () => void }) {
  const remove = useRemoveInstance(row.plugin);
  const name = row.instance;
  return (
    <ConfirmDialog
      title={`Disconnect ${row.label} ${name}`}
      actionClass="safe"
      confirmLabel="Disconnect"
      pendingLabel="Disconnecting…"
      pending={remove.isPending}
      typeToConfirm={name}
      error={remove.isError ? remove.error.message : undefined}
      onConfirm={() => {
        remove.mutate(name, {
          onSuccess: () => {
            toast(`Disconnected ${row.label} ${name}.`);
            onClose();
          },
        });
      }}
      onClose={() => {
        remove.reset();
        onClose();
      }}
    >
      <p>
        Deletes this connection&apos;s settings and its sealed secrets. {row.label} stays installed, with nothing to connect to, and its devices
        leave the lab until you connect it again.
      </p>
    </ConfirmDialog>
  );
}
