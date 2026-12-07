import { useState } from 'react';
import type { PluginRegistry, RegistryEntry } from '../api/pluginregistry.ts';
import { classLabel } from '../actionclass.ts';
import { categoryLabel, categoryOf, categoryOrder, type ConnectCategory } from '../connect.ts';
import { docsURL } from '../docs.ts';
import { pluginsHash } from '../nav.ts';
import { accessSummary, browseState, commandTitle, entryInstallable, indexLabel, indexState, pluginLabel } from '../pluginregistry.ts';
import { classPill } from '../plugincommands.ts';
import { RiskLine, TierBadge } from './PluginBits.tsx';
import type { OpenDialog } from './pluginDialog.ts';
import { Alert, Badge, Button, EmptyState, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';

/** Settings, Plugins, Browse: what the indexes offer, each installed only after a review. Install is secondary: the page's one way in is its header. */
export function BrowseTab({ reg, onDialog }: { reg: PluginRegistry; onDialog: OpenDialog }) {
  const [category, setCategory] = useState<ConnectCategory | ''>('');

  if (reg.indexes.length === 0) {
    return (
      <EmptyState
        title="No plugin catalog is available yet"
        action={
          <div className="empty-actions">
            <a className="btn" href={pluginsHash('sources')}>
              Add your own index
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
        This hub reads no official or community catalog: it is set to read none (HEARTH_BUILTIN_PLUGIN_INDEXES=off),
        or its build carries no key to check them with, and the hub trusts no catalog it cannot check. You can still install a plugin from a GitHub release,
        or add an index you trust under Sources. <a href={docsURL('plugins.md')}>Read more</a>
      </EmptyState>
    );
  }

  const bad = reg.indexes.filter((ix) => indexState(ix) !== 'ok');
  const denied = reg.decisions.install === 'deny';

  const columns: TableColumn<RegistryEntry>[] = [
    {
      id: 'plugin',
      header: 'Plugin',
      alwaysVisible: true,
      sortingField: (e) => pluginLabel(e).toLowerCase(),
      cell: (e) => (
        <>
          <span className="name" title={e.label ? e.name : undefined}>
            {pluginLabel(e)}
          </span>{' '}
          <span className="muted small mono">{e.version}</span> <TierBadge tier={e.tier} />
          {e.example ? (
            <>
              {' '}
              <span className="pill pill-muted" title="Shows how plugins work; it does nothing useful">
                Example
              </span>
            </>
          ) : null}
          {e.description ? <div className="small">{e.description}</div> : null}
          {e.unavailable ? (
            <div className="muted small">
              Not available offline: install the plugins archive of this release next to the hub to turn it on (see Plugins in the docs).
            </div>
          ) : null}
          <div className="muted small">
            {[e.author, e.license, e.index ? indexLabel(e.index) : ''].filter(Boolean).join(' · ')}
            {e.homepage ? (
              <>
                {e.author || e.license ? ' · ' : ''}
                <a href={e.homepage} target="_blank" rel="noreferrer">
                  homepage
                </a>
              </>
            ) : null}
          </div>
        </>
      ),
    },
    {
      id: 'category',
      header: 'Category',
      sortingField: (e) => categoryLabel[categoryOf(e.name)],
      cell: (e) => categoryLabel[categoryOf(e.name)],
    },
    {
      id: 'access',
      header: 'Access',
      cell: (e) => (
        <>
          <RiskLine entry={e} />
          {e.http_allow.length > 0 ? <div className="muted small mono">{accessSummary(e)}</div> : null}
        </>
      ),
    },
    {
      id: 'commands',
      header: 'Commands',
      defaultVisible: false,
      cell: (e) => (
        <div className="device-plugins-commands">
          {e.commands.map((c) => (
            <span key={c.name} className={`pill ${classPill[c.class]}`} title={c.description}>
              {commandTitle(c.name)} · {classLabel(c.class)}
            </span>
          ))}
        </div>
      ),
    },
    {
      id: 'state',
      header: 'Status',
      sortingField: (e) => browseState(e, reg.installed),
      cell: (e) => {
        const state = browseState(e, reg.installed);
        return state === 'install' ? (
          <StatusIndicator type="stopped">Not installed</StatusIndicator>
        ) : state === 'update' ? (
          <StatusIndicator type="info">Update to {e.version}</StatusIndicator>
        ) : (
          <StatusIndicator type="success">Installed</StatusIndicator>
        );
      },
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (e) => {
        const state = browseState(e, reg.installed);
        const installed = reg.installed.find((p) => p.name === e.name);
        const open = entryInstallable(e, reg.indexes);
        const offline = Boolean(e.unavailable);
        if (state === 'install') {
          const reason = denied
            ? 'Policy denies installing plugins'
            : !open
              ? 'Its index has expired: nothing new installs from it'
              : offline
                ? e.unavailable
                : undefined;
          return (
            <Button
              small
              disabledReason={reason}
              aria-label={`Install ${pluginLabel(e)}`}
              onClick={() => {
                onDialog({ kind: 'install', entry: e });
              }}
            >
              Install
            </Button>
          );
        }
        if (state === 'update' && installed) {
          const reason = reg.decisions.update === 'deny' ? 'Policy denies updating plugins' : !open ? 'Its index has expired: nothing new updates from it' : offline ? e.unavailable : undefined;
          return (
            <Button
              small
              disabledReason={reason}
              aria-label={`Update ${pluginLabel(e)} to ${e.version}`}
              onClick={() => {
                onDialog({ kind: 'update', plugin: installed, version: e.version, available: e });
              }}
            >
              Update
            </Button>
          );
        }
        return <Badge>Installed</Badge>;
      },
    },
  ];

  return (
    <>
      {bad.map((ix) =>
        ix.error ? (
          <Alert key={ix.id} type="error">
            <strong title={ix.url}>{indexLabel(ix.name)}</strong>: cannot be used. {ix.error}
          </Alert>
        ) : (
          <Alert key={ix.id} type="warning">
            <strong title={ix.url}>{indexLabel(ix.name)}</strong>:{' '}
            {ix.unpublished
              ? 'not published yet. Its plugins show here once it is.'
              : 'expired. Its plugins stay installed, but nothing new installs or updates from it until its publisher signs it again.'}
          </Alert>
        ),
      )}
      <Table<RegistryEntry>
        label="Available plugins"
        title="Available"
        items={reg.available}
        columns={columns}
        rowKey={(e) => `${e.index ?? ''}/${e.name}`}
        filterText={(e) => `${e.name} ${e.label ?? ''} ${e.description ?? ''} ${e.author ?? ''}`}
        filterPlaceholder="Search plugins"
        preferencesKey="plugins-browse"
        propertyFilter={{
          active: category !== '',
          match: (e) => category === '' || categoryOf(e.name) === category,
          clear: () => {
            setCategory('');
          },
          controls: (
            <label>
              <span className="sr-only">Category</span>
              <select
                value={category}
                onChange={(e) => {
                  setCategory(e.target.value as ConnectCategory | '');
                }}
              >
                <option value="">All categories</option>
                {categoryOrder.map((c) => (
                  <option key={c} value={c}>
                    {categoryLabel[c]}
                  </option>
                ))}
              </select>
            </label>
          ),
        }}
        empty={<p className="muted small">The indexes list no plugins.</p>}
      />
    </>
  );
}

