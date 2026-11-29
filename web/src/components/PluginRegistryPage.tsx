import { useState } from 'react';
import { ApiError } from '../api/client.ts';
import {
  useInstallRegistryPlugin,
  usePluginRegistry,
  useRegistryReview,
  useRegistrySettings,
  useRemoveRegistryPlugin,
  useUpdateRegistryPlugin,
  type InstalledPlugin,
  type PluginRegistry,
  type RegistryEntry,
  type RegistryReviewRequest,
} from '../api/pluginregistry.ts';
import { usePlugins } from '../api/plugins.ts';
import { formatDateTime } from '../format.ts';
import { classPill } from '../plugincommands.ts';
import {
  accessLines,
  accessSummary,
  browseState,
  buildSettings,
  changeKind,
  checkHost,
  matches,
  normalHost,
  sameSettings,
} from '../pluginregistry.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Tip } from './Tip.tsx';
import './PanelsPage.css';
import './SettingsPage.css';
import './DevicePluginsPage.css';
import { PluginTabs } from './PluginTabs.tsx';
import { PageHeader } from './ui/index.tsx';

/** What a change's errors say, beyond the hub's own message. */
function changeError(err: Error): string | undefined {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'reauth_cancelled':
        return undefined;
      case 'index_changed':
        return 'The plugin index changed since you opened this. Close, review the plugin again and retry.';
      case 'pin_mismatch':
        return `The module downloaded is not the one the signed index pins, so nothing was installed. ${err.message}`;
      case 'index_untrusted':
        return `The plugin index is not signed by a key this hub trusts, so nothing was installed. ${err.message}`;
      case 'forbidden':
        return 'Policy denies this.';
      case 'invalid_settings':
        return `The hub refuses these settings: ${err.message}`;
      case 'settings_unchanged':
        return 'These are the settings it runs with already.';
    }
  }
  return err.message;
}

type Dialog =
  | { kind: 'install'; entry: RegistryEntry }
  /** version is the one picked first; available lists the others. */
  | {
      kind: 'update';
      plugin: InstalledPlugin;
      version: string;
      available?: RegistryEntry;
    }
  | { kind: 'settings'; plugin: InstalledPlugin }
  | { kind: 'remove'; plugin: InstalledPlugin };

/**
 * Settings → Plugins: the WASM plugins of a signed plugin index, to browse
 * and install on this hub, and those installed, to update or remove.
 */
export function PluginRegistryPage() {
  const q = usePluginRegistry();
  const [dialog, setDialog] = useState<Dialog>();
  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Plugins <Tip id="plugins" />
          </>
        }
        description="WASM plugins from a signed plugin index, run in the hub’s sandbox."
      />
      <PluginTabs current="plugins" />
      <div className="settings">
        {q.isError ? (
          <div className="error-box" role="alert">
            Could not load the plugins: {q.error.message}
          </div>
        ) : !q.data ? (
          <p className="muted small">Loading…</p>
        ) : (
          <>
            <InstalledCard reg={q.data} onDialog={setDialog} />
            <BrowseCard reg={q.data} onDialog={setDialog} />
          </>
        )}
      </div>
      {dialog?.kind === 'install' ? (
        <ChangeDialog
          mode="install"
          name={dialog.entry.name}
          versions={dialog.entry.versions ?? [dialog.entry.version]}
          version={dialog.entry.version}
          indexHosts={dialog.entry.http_allow}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : dialog?.kind === 'update' ? (
        <ChangeDialog
          mode="update"
          name={dialog.plugin.name}
          versions={dialog.available?.versions ?? [dialog.version]}
          version={dialog.version}
          installed={dialog.plugin}
          indexHosts={dialog.plugin.index_http_allow}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : dialog?.kind === 'settings' ? (
        <ChangeDialog
          mode="settings"
          name={dialog.plugin.name}
          versions={[dialog.plugin.version]}
          version={dialog.plugin.version}
          installed={dialog.plugin}
          indexHosts={dialog.plugin.index_http_allow}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : dialog?.kind === 'remove' ? (
        <RemoveDialog
          plugin={dialog.plugin}
          onClose={() => {
            setDialog(undefined);
          }}
        />
      ) : null}
    </main>
  );
}

function InstalledCard({ reg, onDialog }: { reg: PluginRegistry; onDialog: (d: Dialog) => void }) {
  const status = usePlugins();
  const stateOf = (name: string) => status.data?.plugins.find((p) => p.name === name);
  const availableOf = (name: string) => reg.available.find((e) => e.name === name);
  return (
    <section className="panel-card" aria-labelledby="installed-title">
      <h2 id="installed-title" className="card-label">
        Installed
      </h2>
      {reg.installed.length === 0 ? (
        <p className="muted small">None yet. Install one from the index below.</p>
      ) : (
        <div className="table-wrap">
          <table className="devices network device-plugins registry-installed">
            <thead>
              <tr>
                <th>Plugin</th>
                <th>Access</th>
                <th>State</th>
                <th>Installed</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {reg.installed.map((p) => {
                const s = stateOf(p.name);
                return (
                  <tr key={p.name}>
                    <td>
                      <span className="name">{p.name}</span> <span className="muted small mono">{p.version}</span>
                      {p.update ? (
                        <div>
                          <span className="pill pill-warn">Update available: {p.update.version}</span>
                        </div>
                      ) : null}
                      <div className="muted mono small" title={`SHA-256 ${p.sha256}`}>
                        {p.sha256.slice(0, 12)}
                      </div>
                    </td>
                    <td className="small registry-access-cell">
                      {accessSummary(p)}
                      {p.settings.add_hosts?.length ? (
                        <div className="muted">Added by you: {p.settings.add_hosts.join(', ')}</div>
                      ) : null}
                      {p.settings.args ? <div className="muted">Args set by you</div> : null}
                    </td>
                    <td className="small">
                      {p.error ? (
                        <span className="pill pill-bad" title={p.error}>
                          not run
                        </span>
                      ) : s ? (
                        <span className={`pill ${s.state === 'running' ? 'pill-ok' : 'pill-warn'}`} title={s.error}>
                          {s.state}
                        </span>
                      ) : (
                        <span className="muted">starting…</span>
                      )}
                      {p.error ? <div className="muted">{p.error}</div> : null}
                    </td>
                    <td className="small">
                      {formatDateTime(p.installed_at)}
                      {p.installed_by ? <div className="muted">by {p.installed_by}</div> : null}
                    </td>
                    <td>
                      <div className="row-actions">
                        {p.update ? (
                          <button
                            type="button"
                            className="btn btn-small"
                            disabled={reg.decisions.update === 'deny'}
                            onClick={() => {
                              if (p.update) {
                                onDialog({
                                  kind: 'update',
                                  plugin: p,
                                  version: p.update.version,
                                  available: availableOf(p.name),
                                });
                              }
                            }}
                          >
                            Update…
                          </button>
                        ) : null}
                        {!p.update && (availableOf(p.name)?.versions ?? []).some((v) => v !== p.version) ? (
                          <button
                            type="button"
                            className="btn btn-ghost btn-small"
                            disabled={reg.decisions.update === 'deny'}
                            title="Pick another version the index lists, an older one too"
                            onClick={() => {
                              const available = availableOf(p.name);
                              const other = available?.versions?.find((v) => v !== p.version) ?? p.version;
                              onDialog({
                                kind: 'update',
                                plugin: p,
                                version: other,
                                available,
                              });
                            }}
                          >
                            Version…
                          </button>
                        ) : null}
                        <button
                          type="button"
                          className="btn btn-ghost btn-small"
                          disabled={reg.decisions.settings === 'deny'}
                          title="Its args, and the hosts it may reach"
                          onClick={() => {
                            onDialog({ kind: 'settings', plugin: p });
                          }}
                        >
                          Settings
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-small"
                          disabled={reg.decisions.remove === 'deny'}
                          onClick={() => {
                            onDialog({ kind: 'remove', plugin: p });
                          }}
                        >
                          Remove
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function BrowseCard({ reg, onDialog }: { reg: PluginRegistry; onDialog: (d: Dialog) => void }) {
  const [query, setQuery] = useState('');
  if (!reg.enabled) {
    return (
      <section className="panel-card" aria-labelledby="browse-title">
        <h2 id="browse-title" className="card-label">
          Browse
        </h2>
        <p className="muted small">
          No plugin index is configured, so there is nothing to browse. Start the hub with{' '}
          <code>--plugin-index URL-or-file</code> and <code>--plugin-index-key KEY</code>: the hub installs only from
          an index signed with a key you trust.
        </p>
      </section>
    );
  }
  const shown = reg.available.filter((e) => matches(e, query));
  return (
    <section className="panel-card" aria-labelledby="browse-title">
      <div className="panel-card-head">
        <h2 id="browse-title" className="card-label">
          Browse
        </h2>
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
      </div>
      <p className="muted small">
        From <span className="mono">{reg.source}</span>, signed with key{reg.keys.length > 1 ? 's' : ''}{' '}
        <span className="mono">{reg.keys.join(', ')}</span>.
      </p>
      {reg.index_error ? (
        <div className="error-box" role="alert">
          The plugin index cannot be used: {reg.index_error}
        </div>
      ) : shown.length === 0 ? (
        <p className="muted small">{reg.available.length === 0 ? 'The index lists no plugins.' : 'No plugin matches.'}</p>
      ) : (
        <ul className="registry-list">
          {shown.map((e) => {
            const state = browseState(e, reg.installed);
            const installed = reg.installed.find((p) => p.name === e.name);
            return (
              <li key={e.name} className="registry-item">
                <div className="registry-item-head">
                  <div>
                    <span className="name">{e.name}</span> <span className="muted small mono">{e.version}</span>
                    {e.description ? <div className="small">{e.description}</div> : null}
                    <div className="muted small">
                      {[e.author, e.license].filter(Boolean).join(' · ')}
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
                    <button
                      type="button"
                      className="btn btn-primary btn-small"
                      disabled={reg.decisions.install === 'deny'}
                      title={reg.decisions.install === 'deny' ? 'Policy denies installing plugins' : undefined}
                      onClick={() => {
                        onDialog({ kind: 'install', entry: e });
                      }}
                    >
                      Install
                    </button>
                  ) : state === 'update' && installed ? (
                    <button
                      type="button"
                      className="btn btn-small"
                      disabled={reg.decisions.update === 'deny'}
                      onClick={() => {
                        onDialog({
                          kind: 'update',
                          plugin: installed,
                          version: e.version,
                          available: e,
                        });
                      }}
                    >
                      Update to {e.version}
                    </button>
                  ) : (
                    <span className="pill pill-muted">Installed</span>
                  )}
                </div>
                <div className="device-plugins-commands">
                  <span className="pill pill-muted">{accessSummary(e)}</span>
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
    </section>
  );
}

/**
 * Installs, updates (to any version the index lists, a downgrade only as one) or changes the settings
 * of a plugin. The form sets the version, args and hosts; the hub reviews them and answers what the
 * plugin would run, which is what the dialog shows and what confirming sends back, by its digest.
 */
function ChangeDialog({
  mode,
  name,
  versions,
  version: firstVersion,
  installed,
  indexHosts: firstIndexHosts,
  onClose,
}: {
  mode: 'install' | 'update' | 'settings';
  name: string;
  versions: string[];
  version: string;
  installed?: InstalledPlugin;
  indexHosts: string[];
  onClose: () => void;
}) {
  const install = useInstallRegistryPlugin();
  const update = useUpdateRegistryPlugin();
  const settingsChange = useRegistrySettings();
  const m = mode === 'install' ? install : mode === 'update' ? update : settingsChange;
  const [version, setVersion] = useState(firstVersion);
  const [dropped, setDropped] = useState<string[]>(installed?.settings.drop_hosts ?? []);
  const [added, setAdded] = useState<string[]>(installed?.settings.add_hosts ?? []);
  const [hostText, setHostText] = useState('');
  const [hostError, setHostError] = useState<string>();
  const [overrideArgs, setOverrideArgs] = useState(installed?.settings.args !== undefined);
  const [argsText, setArgsText] = useState((installed?.settings.args ?? []).join('\n'));

  const kind = mode === 'settings' ? 'settings' : changeKind(installed?.version, version);
  const settings = buildSettings({ dropped, added, overrideArgs, argsText });
  // Settings as they are: nothing to review or apply.
  const unchanged = mode === 'settings' && installed !== undefined && sameSettings(settings, installed.settings);
  const req: RegistryReviewRequest | undefined =
    kind === 'installed' || unchanged
      ? undefined
      : mode === 'settings'
        ? { action: 'settings', name, settings }
        : {
            action: mode,
            name,
            version,
            allow_downgrade: kind === 'downgrade',
            settings,
          };
  // Once applied, the change is no longer one to review.
  const review = useRegistryReview(m.isSuccess ? undefined : req);
  const rv = review.data;
  const indexHosts = rv?.index_http_allow ?? firstIndexHosts;
  const indexArgs =
    overrideArgs || (!rv && installed?.settings.args !== undefined) ? undefined : (rv?.entry.args ?? installed?.args);

  const addHost = () => {
    const r = checkHost(hostText);
    if ('error' in r) {
      setHostError(r.error);
      return;
    }
    setHostError(undefined);
    setHostText('');
    if (indexHosts.map(normalHost).includes(r.host)) {
      setDropped(dropped.filter((h) => h !== r.host));
    } else if (!added.includes(r.host)) {
      setAdded([...added, r.host]);
    }
  };

  const from = installed?.version ?? '';
  const title =
    mode === 'settings'
      ? `Settings of ${name} ${from}`
      : kind === 'downgrade'
        ? `Downgrade ${name} ${from} to ${version}`
        : mode === 'update'
          ? `Update ${name} ${from} to ${version}`
          : `Install ${name} ${version}`;
  const confirmLabel =
    mode === 'settings'
      ? 'Apply settings'
      : kind === 'downgrade'
        ? 'Downgrade'
        : mode === 'update'
          ? 'Update'
          : 'Install';
  const doneText =
    mode === 'settings'
      ? `Changed the settings of ${name}. The hub restarts it with them now.`
      : `${kind === 'downgrade' ? 'Downgraded' : mode === 'update' ? 'Updated' : 'Installed'} ${name} ${version}. The hub starts it now.`;

  return (
    <ConfirmDialog
      title={title}
      actionClass="dangerous"
      confirmLabel={confirmLabel}
      pendingLabel="Applying…"
      pending={m.isPending}
      asksPassword
      confirmDisabled={!rv || review.isFetching}
      error={m.isError ? changeError(m.error) : undefined}
      done={m.isSuccess ? doneText : undefined}
      onConfirm={() => {
        if (!rv) {
          return;
        }
        if (mode === 'settings') {
          settingsChange.mutate({
            name,
            sha256: rv.entry.sha256,
            digest: rv.entry.digest,
            settings: rv.settings,
          });
        } else {
          (mode === 'install' ? install : update).mutate({
            name,
            version: rv.entry.version,
            sha256: rv.entry.sha256,
            digest: rv.entry.digest,
            allow_downgrade: rv.downgrade,
            settings: rv.settings,
          });
        }
      }}
      onClose={onClose}
    >
      {mode !== 'settings' ? (
        <label className="field">
          Version
          <select
            className="registry-select"
            value={version}
            onChange={(e) => {
              setVersion(e.target.value);
            }}
          >
            {versions.map((v) => {
              const k = changeKind(installed?.version, v);
              return (
                <option key={v} value={v} disabled={k === 'installed'}>
                  {v}
                  {v === versions[0] ? ' (newest)' : ''}
                  {k === 'installed' ? ' (installed)' : k === 'downgrade' ? ' (older: a downgrade)' : ''}
                </option>
              );
            })}
          </select>
        </label>
      ) : null}
      {kind === 'downgrade' ? (
        <div className="registry-downgrade small" role="note">
          <strong>Downgrade.</strong> {version} is older than {from}, the version installed. An older release may lack
          fixes; the hub installs it only because you ask for it here.
        </div>
      ) : null}
      {kind === 'installed' ? (
        <p className="muted small">That version is installed. Pick another, or use Settings to change its settings.</p>
      ) : null}

      <fieldset className="field registry-fieldset">
        <legend>Hosts it may reach over HTTP</legend>
        {indexHosts.length === 0 ? <p className="muted small">The index grants none.</p> : null}
        {indexHosts.map((h) => (
          <label key={h} className="check-row small">
            <input
              type="checkbox"
              checked={!dropped.includes(normalHost(h))}
              onChange={(e) => {
                const n = normalHost(h);
                setDropped(e.target.checked ? dropped.filter((x) => x !== n) : [...dropped, n]);
              }}
            />
            <span className="mono">{h}</span> <span className="muted">from the index</span>
          </label>
        ))}
        {added.map((h) => (
          <div key={h} className="check-row small">
            <span className="pill pill-warn">added by you</span> <span className="mono">{h}</span>
            <button
              type="button"
              className="btn btn-ghost btn-small"
              aria-label={`Remove ${h}`}
              onClick={() => {
                setAdded(added.filter((x) => x !== h));
              }}
            >
              Remove
            </button>
          </div>
        ))}
        <div className="registry-add-host">
          <input
            type="text"
            className="mono"
            placeholder="host:port, such as 192.168.1.50:80"
            aria-label="Add a host"
            aria-invalid={hostError ? 'true' : undefined}
            value={hostText}
            onChange={(e) => {
              setHostText(e.target.value);
              setHostError(undefined);
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                addHost();
              }
            }}
          />
          <button type="button" className="btn btn-small" disabled={hostText.trim() === ''} onClick={addHost}>
            Add host
          </button>
        </div>
        {hostError ? <p className="error">{hostError}</p> : null}
      </fieldset>

      <fieldset className="field registry-fieldset">
        <legend>Args</legend>
        <label className="check-row small">
          <input
            type="checkbox"
            checked={overrideArgs}
            onChange={(e) => {
              setOverrideArgs(e.target.checked);
            }}
          />
          Set its args instead of the index’s
        </label>
        {overrideArgs ? (
          <textarea
            className="mono"
            rows={3}
            aria-label="Args, one per line"
            placeholder="One arg per line"
            value={argsText}
            onChange={(e) => {
              setArgsText(e.target.value);
            }}
          />
        ) : (
          <p className="muted small">
            {indexArgs === undefined
              ? '…'
              : indexArgs.length > 0
                ? `The index’s: ${indexArgs.join(' ')}`
                : 'The index sets none.'}
          </p>
        )}
        <p className="muted small">Args are audited and shown: no secrets.</p>
      </fieldset>

      <section className="registry-review" aria-label="What it would run with" aria-busy={review.isFetching}>
        {review.isError ? (
          <div className="error-box" role="alert">
            {changeError(review.error) ?? review.error.message}
          </div>
        ) : !rv ? (
          kind === 'installed' ? null : unchanged ? (
            <p className="muted small">These are the settings it runs with. Add or drop a host, or set its args.</p>
          ) : (
            <p className="muted small">Reviewing…</p>
          )
        ) : (
          <>
            <p>Runs third-party code in the hub’s WASM sandbox. Once applied, {name} may only:</p>
            <ul className="registry-access">
              {accessLines(rv.entry, rv.added_hosts).map((l) => (
                <li key={l} className={l.includes('added by you') ? 'registry-added' : undefined}>
                  {l}
                </li>
              ))}
            </ul>
            {rv.dropped_hosts.length > 0 ? (
              <p className="small">Not: {rv.dropped_hosts.join(', ')} (the index grants them; you dropped them)</p>
            ) : null}
            {rv.entry.args.length > 0 ? (
              <p className="small">
                Started with <span className="mono">{rv.entry.args.join(' ')}</span>
              </p>
            ) : null}
            {rv.entry.commands.length > 0 ? (
              <>
                <p className="small">Commands it offers, each decided by policy at its class:</p>
                <div className="device-plugins-commands">
                  {rv.entry.commands.map((c) => (
                    <span key={c.name} className={`pill ${classPill[c.class]}`} title={c.description}>
                      {c.name} · {c.class}
                    </span>
                  ))}
                </div>
              </>
            ) : null}
            <p className="muted small mono" title="The module's SHA-256, pinned by the signed index">
              sha256 {rv.entry.sha256}
            </p>
          </>
        )}
      </section>
    </ConfirmDialog>
  );
}

function RemoveDialog({ plugin, onClose }: { plugin: InstalledPlugin; onClose: () => void }) {
  const del = useRemoveRegistryPlugin();
  return (
    <ConfirmDialog
      title={`Remove ${plugin.name} ${plugin.version}`}
      actionClass="safe"
      confirmLabel="Remove"
      pendingLabel="Removing…"
      pending={del.isPending}
      error={del.isError ? changeError(del.error) : undefined}
      done={del.isSuccess ? `Removed ${plugin.name}.` : undefined}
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
