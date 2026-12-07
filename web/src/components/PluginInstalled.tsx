import { useRemoveRegistryPlugin, type InstalledPlugin, type PluginRegistry } from '../api/pluginregistry.ts';
import { usePlugins, type Plugin } from '../api/plugins.ts';
import { docsURL } from '../docs.ts';
import { usePluginInstances, usePluginViews } from '../api/pluginviews.ts';
import { startedByLabel } from '../audit.ts';
import { formatDateTime } from '../format.ts';
import { pluginsHash } from '../nav.ts';
import { accessSummary, mayReach, pluginLabel, sourceLabel, tierInfo } from '../pluginregistry.ts';
import { pluginLanding } from '../pluginui.ts';
import { changeError } from './pluginErrors.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { RiskLine, TierBadge } from './PluginBits.tsx';
import type { OpenDialog } from './pluginDialog.ts';
import { Badge, Button, DangerRow, DangerZone, EmptyState, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';
import { Sheet } from './ui/Sheet.tsx';

/** Settings, Plugins, Installed: the hub plugins every master of the cluster runs. */
export function InstalledTab({ reg, onDialog }: { reg: PluginRegistry; onDialog: OpenDialog }) {
  const status = usePlugins();
  const stateOf = (name: string) => status.data?.plugins.find((p) => p.name === name);
  const availableOf = (name: string) => reg.available.find((e) => e.name === name);
  const revoked = reg.installed.filter((p) => p.revoked !== undefined);

  if (reg.installed.length === 0) {
    // A drop-in on disk waits to be enabled: say so first, it is what the person put there.
    const waiting = reg.dropins.filter((d) => !d.enabled && !d.error);
    return (
      <EmptyState
        title={waiting.length > 0 ? 'No plugins enabled yet' : 'No plugins yet'}
        action={
          <div className="empty-actions">
            {waiting.length > 0 ? (
              <a className="btn" href={pluginsHash('dropins')}>
                Review {waiting.length === 1 ? 'the drop-in' : `${String(waiting.length)} drop-ins`}
              </a>
            ) : null}
            <a className="btn" href={pluginsHash('browse')}>
              Browse plugins
            </a>
            <Button
              onClick={() => {
                onDialog({ kind: 'github' });
              }}
            >
              Install from GitHub
            </Button>
          </div>
        }
      >
        {waiting.length > 0 ? (
          <>
            {waiting.map((d) => d.name).join(', ')} {waiting.length === 1 ? 'is' : 'are'} in this hub’s{' '}
            <code>plugins.d</code>, waiting for you to review and enable {waiting.length === 1 ? 'it' : 'them'} on
            Drop-ins.{' '}
          </>
        ) : null}
        A plugin teaches the hub about a kind of device it does not know: a smart plug, a router, a lamp. A WASM
        plugin runs in a sandbox on the hub, reaches only the hosts you saw before you enabled it, and every command
        it offers goes through policy. <a href={docsURL('plugins.md')}>How plugins work</a>
      </EmptyState>
    );
  }

  return (
    <>
      {revoked.map((p) => (
        <RevokedNotice key={p.name} plugin={p} newer={availableOf(p.name)?.version} onDialog={onDialog} />
      ))}
      <Table<InstalledPlugin>
        label="Installed plugins"
        title="Installed"
        items={reg.installed}
        rowKey={(p) => p.name}
        filterText={(p) => `${p.name} ${p.label ?? ''} ${p.description ?? ''} ${p.tier}`}
        filterPlaceholder="Find a plugin"
        preferencesKey="plugins-installed"
        columns={installedColumns(reg, stateOf, onDialog)}
      />
    </>
  );
}

/** The columns of the installed plugins table. */
function installedColumns(
  reg: PluginRegistry,
  stateOf: (name: string) => Plugin | undefined,
  onDialog: OpenDialog,
): TableColumn<InstalledPlugin>[] {
  return [
    {
      id: 'plugin',
      header: 'Plugin',
      alwaysVisible: true,
      sortingField: (p) => pluginLabel(p).toLowerCase(),
      cell: (p) => (
        <>
          <span className="name" title={p.label ? p.name : undefined}>
            {pluginLabel(p)}
          </span>{' '}
          <span className="muted small mono">{p.version}</span> <TierBadge tier={p.tier} />
          {p.update ? (
            <div>
              <Badge tone="warn">Update available: {p.update.version}</Badge>
            </div>
          ) : null}
        </>
      ),
    },
    {
      id: 'source',
      header: 'Source',
      cell: (p) => (
        <span className="small registry-source-cell">
          <span className="mono" title={sourceLabel(p)}>
            {sourceLabel(p, true)}
          </span>
          <div className="muted" title={`The module's SHA-256: ${p.sha256}`}>
            module <span className="mono">{p.sha256.slice(0, 12)}</span>
          </div>
        </span>
      ),
    },
    {
      id: 'access',
      header: 'Access',
      cell: (p) => (
        <span className="small registry-access-cell">
          {accessSummary(p)}
          {p.settings.add_hosts?.length ? <div className="muted">Added by you: {p.settings.add_hosts.join(', ')}</div> : null}
          {p.settings.args ? <div className="muted">Args set by you</div> : null}
        </span>
      ),
    },
    {
      id: 'state',
      header: 'State',
      sortingField: (p) => stateOf(p.name)?.state ?? '',
      cell: (p) => {
        const s = stateOf(p.name);
        const diskChanged = p.kind === 'dropin' && reg.dropins.some((d) => d.name === p.name && d.changed);
        return (
          <span className="small">
            {p.revoked !== undefined ? (
              <StatusIndicator type="error">Withdrawn: stopped</StatusIndicator>
            ) : diskChanged ? (
              <StatusIndicator type="warning">Changed on disk: stopped</StatusIndicator>
            ) : p.error ? (
              <StatusIndicator type="error">Not run</StatusIndicator>
            ) : s ? (
              <StatusIndicator type={s.state === 'running' ? 'success' : 'warning'}>{s.state === 'running' ? 'Running' : s.state}</StatusIndicator>
            ) : (
              <StatusIndicator type="in-progress">Starting</StatusIndicator>
            )}
            {p.error && p.revoked === undefined ? <div className="muted">{p.error}</div> : null}
          </span>
        );
      },
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (p) => {
        const diskChanged = p.kind === 'dropin' && reg.dropins.some((d) => d.name === p.name && d.changed);
        return (
          <div className="row-actions">
            <RowUpdate plugin={p} reg={reg} diskChanged={diskChanged} onDialog={onDialog} />
            <Button
              variant="ghost"
              small
              aria-label={`Details of ${pluginLabel(p)}`}
              onClick={() => {
                onDialog({ kind: 'details', plugin: p });
              }}
            >
              Details
            </Button>
          </div>
        );
      },
    },
  ];
}

/** The one update action a row offers, by where the plugin came from. */
function RowUpdate({
  plugin: p,
  reg,
  diskChanged,
  onDialog,
}: {
  plugin: InstalledPlugin;
  reg: PluginRegistry;
  diskChanged: boolean;
  onDialog: OpenDialog;
}) {
  const denied = reg.decisions.update === 'deny';
  const available = reg.available.find((e) => e.name === p.name);
  if (p.kind === 'dropin') {
    return diskChanged ? (
      <Button
        small
        disabled={denied}
        onClick={() => {
          onDialog({ kind: 'update', plugin: p, version: '' });
        }}
      >
        Review…
      </Button>
    ) : null;
  }
  if (p.kind === 'repo') {
    return (
      <Button
        variant="ghost"
        small
        disabled={denied}
        title="Look for a newer release of the repo"
        onClick={() => {
          onDialog({ kind: 'update', plugin: p, version: '' });
        }}
      >
        Check for update
      </Button>
    );
  }
  if (p.update) {
    const update = p.update;
    return (
      <Button
        small
        disabled={denied}
        onClick={() => {
          onDialog({ kind: 'update', plugin: p, version: update.version, available });
        }}
      >
        Update…
      </Button>
    );
  }
  return null;
}

/** A plugin its publisher withdrew: stopped for good, and what to do about it. */
function RevokedNotice({ plugin: p, newer, onDialog }: { plugin: InstalledPlugin; newer?: string; onDialog: OpenDialog }) {
  return (
    <section className="registry-revoked" aria-label={`${pluginLabel(p)} was withdrawn`}>
      <h2>
        {pluginLabel(p)} {p.version}: withdrawn by its publisher, stopped
      </h2>
      <p>
        The index it came from says: <q>{p.revoked}</q>. The hub stopped it on every master and will never start it
        again, whatever its source.
      </p>
      <p className="muted small">
        What to do next:{' '}
        {newer && newer !== p.version ? `update it to ${newer}, the version the index offers now, or remove it` : 'remove it, or ask its author for a fixed release'}
        . Automations that use its commands fail until then.
      </p>
      <Button
        variant="danger"
        small
        onClick={() => {
          onDialog({ kind: 'remove', plugin: p });
        }}
      >
        Remove {pluginLabel(p)}
      </Button>
    </section>
  );
}

/** What an installed plugin is and what it may do; its settings, and its removal, set apart. */
export function PluginDetails({
  plugin: p,
  reg,
  onDialog,
  onClose,
}: {
  plugin: InstalledPlugin;
  reg: PluginRegistry;
  onDialog: OpenDialog;
  onClose: () => void;
}) {
  const available = reg.available.find((e) => e.name === p.name);
  const other = available?.versions?.find((v) => v !== p.version);
  const view = usePluginViews().data?.plugins.find((v) => v.name === p.name);
  const landing = pluginLanding(view);
  // The addresses its settings grant, once set: only a plugin with instances has them.
  const instances = usePluginInstances(p.name, view !== undefined && view.protocol >= 2 && view.settings);
  const configured = [...new Set((instances.data?.list ?? []).flatMap((i) => i.hosts))];
  return (
    <Sheet
      title={`${pluginLabel(p)} ${p.version}`}
      description={p.description}
      onClose={onClose}
    >
      <dl className="registry-facts">
        <dt>Tier</dt>
        <dd>
          <TierBadge tier={p.tier} /> <span className="muted small">{tierInfo(p.tier).about}</span>
        </dd>
        <dt>Risk</dt>
        <dd>
          <RiskLine entry={p} />
        </dd>
        <dt>From</dt>
        <dd className="mono small">{sourceLabel(p)}</dd>
        {p.repo_id ? (
          <>
            <dt>Repo id</dt>
            <dd className="mono small">{p.repo_id}</dd>
          </>
        ) : null}
        <dt>Module</dt>
        <dd className="mono small registry-hash" title="The module's SHA-256">
          {p.sha256}
        </dd>
        <dt>May reach</dt>
        <dd className="small">{mayReach(p, configured)}</dd>
        <dt>Installed</dt>
        <dd className="small">
          {formatDateTime(p.installed_at)}
          {p.installed_by ? ` by ${startedByLabel(p.installed_by)}` : ''}
        </dd>
        {p.author || p.license ? (
          <>
            <dt>Author</dt>
            <dd className="small">{[p.author, p.license].filter(Boolean).join(' · ')}</dd>
          </>
        ) : null}
      </dl>
      {landing ? (
        <div className="registry-sheet-actions">
          <a className={landing.setUp ? 'btn' : 'btn btn-primary'} href={landing.hash} onClick={onClose}>
            {landing.action}
          </a>
        </div>
      ) : null}
      {p.kind !== 'dropin' ? (
        <div className="registry-sheet-actions">
          <Button
            disabled={reg.decisions.settings === 'deny'}
            title="Its args, and the hosts it may reach"
            onClick={() => {
              onDialog({ kind: 'settings', plugin: p });
            }}
          >
            Settings…
          </Button>
          {p.kind === 'index' && other && !p.update && p.revoked === undefined ? (
            <Button
              variant="ghost"
              disabled={reg.decisions.update === 'deny'}
              title="Pick another version the index lists, an older one too"
              onClick={() => {
                onDialog({ kind: 'update', plugin: p, version: other, available });
              }}
            >
              Other version…
            </Button>
          ) : null}
        </div>
      ) : null}
      <DangerZone>
        <DangerRow
          title="Remove from this hub"
          action={
            <Button
              variant="danger"
              small
              disabled={reg.decisions.remove === 'deny'}
              onClick={() => {
                onDialog({ kind: 'remove', plugin: p });
              }}
            >
              Remove…
            </Button>
          }
        >
          Stops it on every master and deletes its module. Automations that use its commands fail until it is back.
        </DangerRow>
      </DangerZone>
    </Sheet>
  );
}

export function RemoveDialog({ plugin, onClose }: { plugin: InstalledPlugin; onClose: () => void }) {
  const del = useRemoveRegistryPlugin();
  return (
    <ConfirmDialog
      title={`Remove ${pluginLabel(plugin)} ${plugin.version}`}
      actionClass="safe"
      confirmLabel="Remove"
      typeToConfirm={plugin.name}
      pendingLabel="Removing…"
      asksPassword
      pending={del.isPending}
      error={del.isError ? changeError(del.error) : undefined}
      done={del.isSuccess ? `Removed ${pluginLabel(plugin)}.` : undefined}
      onConfirm={() => {
        del.mutate(plugin.name);
      }}
      onClose={onClose}
    >
      <p>
        Stops the plugin and deletes its module from this hub. Automations that use its commands fail until it is back.
      </p>
    </ConfirmDialog>
  );
}
