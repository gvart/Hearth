import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useId, useLayoutEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { createPortal } from 'react-dom';
import { usePlugins } from '../api/plugins.ts';
import { useRemoveInstance, usePluginViews, useViewCommand, type PluginView } from '../api/pluginviews.ts';
import { connectHash, parseConnectHash } from '../connect.ts';
import { navPage } from '../nav.ts';
import { platformRows, platformSummary, rowStatusLabel, statusCommand, type PlatformRow, type RowStatus } from '../platforms.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { ConnectPlatformWizard } from './ConnectPlatformWizard.tsx';
import './PlatformsPage.css';
import { TierBadge } from './PluginBits.tsx';
import { pluginProblem } from './pluginErrors.ts';
import { Tip } from './Tip.tsx';
import { buttonClass } from './ui/classes.ts';
import { Alert, Button, EmptyState, ExpandableSection, PageHeader, StatusIndicator, Table, type StatusType, type TableColumn } from './ui/index.tsx';
import { toast } from './ui/toasts.ts';

const statusType: Record<RowStatus, StatusType> = {
  connected: 'success',
  error: 'error',
  unchecked: 'pending',
  connecting: 'in-progress',
  unreachable: 'error',
  unset: 'stopped',
  running: 'info',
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

/** The status read a row not checked yet gets, as its plugin's page would run it; none when there is none to run. */
function probeOf(row: PlatformRow, views: PluginView[], readAllowed: boolean): string | undefined {
  if (row.status !== 'unchecked' || !row.instance || !readAllowed) {
    return undefined;
  }
  const v = views.find((x) => x.name === row.plugin);
  return v && v.protocol >= 2 ? statusCommand(v) : undefined;
}

function PlatformsList() {
  const views = usePluginViews();
  const runtime = usePlugins();
  const [leaving, setLeaving] = useState<PlatformRow>();
  const [chosen, setChosen] = useState<string[]>([]);
  const viewList = views.data?.plugins ?? [];
  const rows = platformRows(viewList, runtime.data?.plugins ?? []);
  const loading = views.isPending || runtime.isPending;
  const readAllowed = runtime.data?.decisions.read === 'allow';
  const connect = connectHash();
  const all = navPage('integrations');
  // The rows whose status read ran and settled: each is probed once per visit.
  const [probed, setProbed] = useState<ReadonlySet<string>>(() => new Set());
  const checking = (r: PlatformRow) => !probed.has(r.key) && probeOf(r, viewList, readAllowed) !== undefined;
  const probes = rows.flatMap((r) => {
    const command = checking(r) ? probeOf(r, viewList, readAllowed) : undefined;
    return command ? [{ key: r.key, plugin: r.plugin, instance: r.instance, command }] : [];
  });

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
            {r.instance ? ` · ${r.instance}` : null}
          </a>{' '}
          <TierBadge tier={r.tier} />
        </>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      sortingField: (r) => rowStatusLabel(r.status),
      cell: (r) =>
        (r.status === 'error' || r.status === 'unreachable') && r.error ? (
          <StatusPopover row={r} />
        ) : r.status === 'unchecked' && checking(r) ? (
          <StatusIndicator type="in-progress">Checking</StatusIndicator>
        ) : (
          <StatusIndicator type={statusType[r.status]}>{rowStatusLabel(r.status)}</StatusIndicator>
        ),
    },
    {
      id: 'detail',
      header: 'Reaches',
      sortingField: 'detail',
      cell: (r) => (r.hosts.length > 0 ? <span className="mono small">{r.detail}</span> : <span className="muted">{r.detail}</span>),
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
        description={
          <>
            {loading ? undefined : platformSummary(rows)}
            {loading ? null : ' · '}
            <a href={all.hash}>All integrations</a>
            <span className="muted"> (what the hub reads besides plugins, and how each is set up)</span>
          </>
        }
        actions={
          <a className={buttonClass('primary')} href={connect}>
            Connect platform
          </a>
        }
      />

      {views.data?.partial ? <Alert type="warning">{views.data.partial}</Alert> : null}

      <Table<PlatformRow>
        label="Platforms"
        items={rows}
        columns={columns}
        rowKey={(r) => r.key}
        filterText={(r) => `${r.label} ${r.instance} ${r.detail} ${rowStatusLabel(r.status)}`}
        filterPlaceholder="Find a platform"
        preferencesKey="platforms"
        loading={loading}
        selection="single"
        selected={chosen}
        onSelectionChange={setChosen}
        selectionActions={(picked) => {
          const r = picked[0];
          if (!r) {
            return null;
          }
          return (
            <>
              {r.removable ? (
                <Button
                  aria-label={`Disconnect ${r.label} ${r.instance}`}
                  onClick={() => {
                    setLeaving(r);
                  }}
                >
                  Disconnect
                </Button>
              ) : null}
              <a className={buttonClass('secondary')} href={r.settingsHash}>
                {r.status === 'unset' ? 'Set up' : 'Configure'}
              </a>
            </>
          );
        }}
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

      {probes.map((p) => (
        <StatusProbe
          key={p.key}
          rowKey={p.key}
          plugin={p.plugin}
          instance={p.instance}
          command={p.command}
          setProbed={setProbed}
        />
      ))}

      {leaving ? (
        <DisconnectDialog
          row={leaving}
          onClose={() => {
            setLeaving(undefined);
            setChosen([]);
          }}
        />
      ) : null}
    </main>
  );
}

/**
 * Runs a connection's status read once, as its plugin's page would (a decided, audited read), so the
 * hub learns whether it answers; the list then reads that from the hub.
 */
function StatusProbe({
  rowKey,
  plugin,
  instance,
  command,
  setProbed,
}: {
  rowKey: string;
  plugin: string;
  instance: string;
  command: string;
  setProbed: Dispatch<SetStateAction<ReadonlySet<string>>>;
}) {
  const qc = useQueryClient();
  const q = useViewCommand(plugin, command, { instance, enabled: true });
  const settled = !q.isPending;
  useEffect(() => {
    if (!settled) {
      return;
    }
    // Once the hub was read again: the row shows what it learned, or Not checked yet when the read
    // taught it nothing (busy, refused, the caller gone).
    void qc.invalidateQueries({ queryKey: ['plugins'] }).finally(() => {
      setProbed((s) => new Set(s).add(rowKey));
    });
  }, [settled, qc, rowKey, setProbed]);
  return null;
}

/** An error status that opens why: the reason in a sentence, what to do, the raw error behind Details. */
function StatusPopover({ row }: { row: PlatformRow }) {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<{ top: number; left: number }>();
  const button = useRef<HTMLButtonElement>(null);
  const box = useRef<HTMLDivElement>(null);
  const id = useId();
  const problem = pluginProblem(row.error, row.label);
  const label = rowStatusLabel(row.status);

  // Under the button, kept on screen; drawn in document.body, so a table that scrolls never clips it.
  useLayoutEffect(() => {
    if (!open || !button.current || !box.current) {
      return;
    }
    const b = button.current.getBoundingClientRect();
    const w = box.current.offsetWidth;
    const h = box.current.offsetHeight;
    const gap = 4;
    const below = b.bottom + gap + h <= window.innerHeight;
    setPos({ top: below ? b.bottom + gap : Math.max(gap, b.top - gap - h), left: Math.max(gap, Math.min(b.left, window.innerWidth - w - gap)) });
  }, [open]);

  useEffect(() => {
    if (!open) {
      return;
    }
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!box.current?.contains(t) && !button.current?.contains(t)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
        button.current?.focus();
      }
    };
    const onMove = (e: Event) => {
      if (!(e.target instanceof Node) || !box.current?.contains(e.target)) {
        setOpen(false);
      }
    };
    document.addEventListener('pointerdown', onDown);
    document.addEventListener('keydown', onKey);
    window.addEventListener('resize', onMove);
    window.addEventListener('scroll', onMove, true);
    return () => {
      document.removeEventListener('pointerdown', onDown);
      document.removeEventListener('keydown', onKey);
      window.removeEventListener('resize', onMove);
      window.removeEventListener('scroll', onMove, true);
    };
  }, [open]);

  return (
    <>
      <button
        ref={button}
        type="button"
        className="platform-status-button"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-label={`${label}: ${problem.title} Show why`}
        onClick={() => {
          setOpen(!open);
        }}
      >
        <StatusIndicator type={statusType[row.status]}>{label}</StatusIndicator>
      </button>
      {open
        ? createPortal(
            <div
              ref={box}
              id={id}
              role="dialog"
              aria-label={`${row.label}${row.instance ? ` ${row.instance}` : ''}: ${label}`}
              className="platform-popover"
              style={pos ? { top: pos.top, left: pos.left } : { visibility: 'hidden' }}
            >
              <p className="platform-popover-title">{problem.title}</p>
              {problem.hint ? <p className="muted small">{problem.hint}</p> : null}
              <ExpandableSection header="Show details">
                <pre className="mono small platform-popover-raw">{problem.details}</pre>
              </ExpandableSection>
              <a className={buttonClass('secondary', true)} href={row.settingsHash}>
                Configure
              </a>
            </div>,
            document.body,
          )
        : null}
    </>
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
