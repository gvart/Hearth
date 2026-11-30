import { useState } from 'react';
import type { PluginRegistry } from '../api/pluginregistry.ts';
import { docsURL } from '../docs.ts';
import { pluginsHash } from '../nav.ts';
import { accessSummary, browseState, entryInstallable, indexLabel, indexState, matches, pluginLabel } from '../pluginregistry.ts';
import { classPill } from '../plugincommands.ts';
import { RiskLine, TierBadge } from './PluginBits.tsx';
import type { OpenDialog } from './pluginDialog.ts';
import { Badge, Button, Card, EmptyState } from './ui/index.tsx';

/** Settings, Plugins, Browse: what the indexes offer, each installed only after a review. */
export function BrowseTab({ reg, onDialog }: { reg: PluginRegistry; onDialog: OpenDialog }) {
  const [query, setQuery] = useState('');

  if (reg.indexes.length === 0) {
    return (
      <EmptyState
        title="No plugin catalog is available yet"
        action={
          <div className="empty-actions">
            <a className="btn btn-primary" href={pluginsHash('sources')}>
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

  const shown = reg.available.filter((e) => matches(e, query));
  const bad = reg.indexes.filter((ix) => indexState(ix) !== 'ok');
  return (
    <>
      {bad.map((ix) => (
        <div key={ix.id} className={ix.error ? 'error-box' : 'registry-note'} role={ix.error ? 'alert' : 'note'}>
          <strong title={ix.url}>{indexLabel(ix.name)}</strong>:{' '}
          {ix.error
            ? `cannot be used. ${ix.error}`
            : ix.unpublished
              ? 'not published yet. Its plugins show here once it is.'
              : 'expired. Its plugins stay installed, but nothing new installs or updates from it until its publisher signs it again.'}
        </div>
      ))}
      <Card
        title="Available"
        labelledBy="browse-title"
        actions={
          <input
            type="search"
            className="registry-search"
            placeholder="Search plugins"
            aria-label="Search plugins"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
            }}
          />
        }
      >
        {shown.length === 0 ? (
          <p className="muted small">
            {reg.available.length === 0 ? 'The indexes list no plugins.' : 'No plugin matches.'}
          </p>
        ) : (
          <ul className="registry-list">
            {shown.map((e) => {
              const state = browseState(e, reg.installed);
              const installed = reg.installed.find((p) => p.name === e.name);
              const open = entryInstallable(e, reg.indexes);
              const denied = reg.decisions.install === 'deny';
              const offline = Boolean(e.unavailable);
              return (
                <li key={`${e.index ?? ''}/${e.name}`} className="registry-item">
                  <div className="registry-item-head">
                    <div>
                      <span className="name" title={e.label ? e.name : undefined}>
                        {pluginLabel(e)}
                      </span>{' '}
                      <span className="muted small mono">{e.version}</span>{' '}
                      <TierBadge tier={e.tier} />
                      {e.example ? (
                        <>
                          {' '}
                          <span className="pill pill-muted" title="Shows how plugins work; it does nothing useful">
                            Example
                          </span>
                        </>
                      ) : null}
                      {offline ? (
                        <>
                          {' '}
                          <span className="pill pill-muted" title={e.unavailable}>
                            Not available offline
                          </span>
                        </>
                      ) : null}
                      {e.description ? <div className="small">{e.description}</div> : null}
                      {offline ? (
                        <div className="muted small">
                          Install the plugins archive of this release next to the hub to turn it on (see Plugins in the
                          docs).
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
                    </div>
                    {state === 'install' ? (
                      <Button
                        variant="primary"
                        small
                        disabled={denied || !open || offline}
                        title={
                          denied
                            ? 'Policy denies installing plugins'
                            : !open
                              ? 'Its index has expired: nothing new installs from it'
                              : offline
                                ? e.unavailable
                                : undefined
                        }
                        onClick={() => {
                          onDialog({ kind: 'install', entry: e });
                        }}
                      >
                        Install
                      </Button>
                    ) : state === 'update' && installed ? (
                      <Button
                        small
                        disabled={reg.decisions.update === 'deny' || !open || offline}
                        title={offline ? e.unavailable : undefined}
                        onClick={() => {
                          onDialog({ kind: 'update', plugin: installed, version: e.version, available: e });
                        }}
                      >
                        Update to {e.version}
                      </Button>
                    ) : (
                      <Badge>Installed</Badge>
                    )}
                  </div>
                  <div className="registry-item-meta">
                    <RiskLine entry={e} />
                    {e.http_allow.length > 0 ? <span className="muted small mono">{accessSummary(e)}</span> : null}
                  </div>
                  <div className="device-plugins-commands">
                    {e.commands.map((c) => (
                      <span key={c.name} className={`pill ${classPill[c.class]}`} title={c.description}>
                        {c.name} · {c.class}
                      </span>
                    ))}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </Card>
    </>
  );
}
