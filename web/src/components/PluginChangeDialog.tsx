import { useState, type ReactNode } from 'react';
import {
  useInstallRegistryPlugin,
  useRegistryReview,
  useRegistrySettings,
  useUpdateRegistryPlugin,
  type ChangeSource,
  type InstalledPlugin,
  type RegistryReviewRequest,
} from '../api/pluginregistry.ts';
import { classLabel } from '../actionclass.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { classPill } from '../plugincommands.ts';
import {
  accessLines,
  buildSettings,
  changeKind,
  checkHost,
  commandTitle,
  diffLines,
  isExec,
  normalHost,
  permissionDiff,
  permissionsGrew,
  durationWords,
  pluginLabel,
  sameSettings,
  sourceLabel,
} from '../pluginregistry.ts';
import { calmChange } from '../installcalm.ts';
import { pluginLanding } from '../pluginui.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { changeError } from './pluginErrors.ts';
import { CustomNotice, RiskLine, RiskPill, TierBadge } from './PluginBits.tsx';
import { ExpandableSection } from './ui/index.tsx';

/**
 * Installs, updates (to any version the index lists, a downgrade only as one), enables a drop-in or changes
 * the settings of a plugin. The form sets the version, args and hosts; the hub reviews them and answers what
 * the plugin would run, which is what the dialog shows and what confirming sends back, by its digest.
 */

export function PluginChangeDialog({
  mode,
  name,
  label,
  source,
  versions,
  version: firstVersion,
  installed,
  indexHosts: firstIndexHosts,
  onClose,
}: {
  mode: 'install' | 'update' | 'settings';
  /** Empty for a repo install: the release names the plugin. */
  name: string;
  /** What its ui calls it, such as Pi-hole, when the caller knows: shown until the review names it. */
  label?: string;
  /** Where an install comes from; an update and a settings change go where it was installed from. */
  source?: ChangeSource;
  /** The versions an index lists; none for a repo or drop-in, which offer one. */
  versions: string[];
  /** The version to start with; empty for the newest. */
  version: string;
  installed?: InstalledPlugin;
  indexHosts: string[];
  onClose: () => void;
}) {
  const install = useInstallRegistryPlugin();
  const update = useUpdateRegistryPlugin();
  const settingsChange = useRegistrySettings();
  const m = mode === 'install' ? install : mode === 'update' ? update : settingsChange;
  // Where to go once it is installed: refetched when the install settles.
  const views = usePluginViews();
  const [version, setVersion] = useState(firstVersion);
  const [dropped, setDropped] = useState<string[]>(installed?.settings.drop_hosts ?? []);
  const [added, setAdded] = useState<string[]>(installed?.settings.add_hosts ?? []);
  const [hostText, setHostText] = useState('');
  const [hostError, setHostError] = useState<string>();
  const [overrideArgs, setOverrideArgs] = useState(installed?.settings.args !== undefined);
  const [argsText, setArgsText] = useState((installed?.settings.args ?? []).join('\n'));

  const dropin = source?.dropin === true || installed?.kind === 'dropin';
  const pickable = versions.length > 1;
  const kind = mode === 'settings' ? 'settings' : version === '' ? mode : changeKind(installed?.version, version);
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
            ...(mode === 'install' ? source : {}),
            ...(version !== '' ? { version } : {}),
            allow_downgrade: kind === 'downgrade',
            settings,
          };
  // Once applied, the change is no longer one to review.
  const review = useRegistryReview(m.isSuccess ? undefined : req);
  const rv = review.data;
  const entry = rv?.entry;
  const planSource = rv?.source;
  const planName = entry?.name ?? name;
  // What the dialog calls it: its ui label, its name when it has none.
  const shownName = pluginLabel({ name: planName, label: entry?.label ?? label ?? installed?.label });
  const indexHosts = rv?.index_http_allow ?? firstIndexHosts;
  const indexArgs =
    overrideArgs || (!rv && installed?.settings.args !== undefined) ? undefined : (rv?.entry.args ?? installed?.args);
  const diff = mode === 'update' && installed && entry ? permissionDiff(installed, entry, rv.permissions_added) : undefined;
  const custom = (entry?.tier ?? installed?.tier) === 'custom';
  // An official plugin in the sandbox, installed or updated with no new permissions, confirms with a
  // plain primary: the red one stays for what deserves it (custom, community, unsandboxed, a
  // downgrade, more permissions). Policy and the admin password decide it the same either way.
  const calm = calmChange({
    mode,
    dropin,
    downgrade: kind === 'downgrade',
    tier: entry?.tier,
    exec: entry !== undefined && isExec(entry),
    added: [...added, ...(rv?.added_hosts ?? [])],
    overrideArgs,
    permissionsGrew: diff !== undefined && permissionsGrew(diff),
  });
  // Hosts and start arguments: what few change on an install, behind Technical details then (open
  // once one is changed); the whole point of a settings change, so shown as they are there.
  // Decided once, when the dialog opens: changing a field never closes it under the user.
  const [technicalOpen] = useState(() => (installed?.settings.add_hosts ?? []).length > 0 || (installed?.settings.drop_hosts ?? []).length > 0 || installed?.settings.args !== undefined);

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
  const shown = version || entry?.version || '';
  const title =
    mode === 'settings'
      ? `Settings of ${shownName} ${from}`
      : kind === 'downgrade'
        ? `Downgrade ${shownName} ${from} to ${shown}`
        : mode === 'update'
          ? dropin
            ? `Approve ${shownName} again`
            : `Update ${shownName} ${from} to ${shown}`
          : dropin
            ? `Enable ${shownName}`
            : `Install ${shownName} ${shown}`.trim();
  const confirmLabel =
    mode === 'settings'
      ? 'Apply settings'
      : kind === 'downgrade'
        ? 'Downgrade'
        : dropin
          ? mode === 'update'
            ? 'Approve and enable'
            : 'Enable'
          : mode === 'update'
            ? 'Update'
            : 'Install';
  // Once applied the review is off: what was applied is what the hub answered.
  const applied = m.data;
  const appliedName = applied?.name ?? planName;
  const appliedVersion = applied?.version ?? shown;
  const appliedLabel = applied ? pluginLabel(applied) : shownName;
  const landing = pluginLanding(views.data?.plugins.find((v) => v.name === appliedName));
  const doneText =
    mode === 'settings' ? (
      `Changed the settings of ${shownName}. The hub restarts it with them now.`
    ) : (
      <>
        {kind === 'downgrade' ? 'Downgraded' : dropin ? 'Enabled' : mode === 'update' ? 'Updated' : 'Installed'}{' '}
        {[appliedLabel, appliedVersion].filter(Boolean).join(' ')}. The hub starts it now.
        {landing && mode === 'install' ? (
          <>
            {' '}
            <a className="link" href={landing.hash} onClick={onClose}>
              {landing.action} →
            </a>
          </>
        ) : null}
      </>
    );

  return (
    <ConfirmDialog
      title={title}
      actionClass={calm ? 'safe' : 'dangerous'}
      badge={entry ? <RiskPill entry={entry} /> : null}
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
          return;
        }
        // The hub installs what the review showed: the version and module it answered, from the source it named.
        const e = rv.entry;
        const from: ChangeSource =
          mode === 'update'
            ? {}
            : e.kind === 'repo'
              ? { repo: `${e.repo ?? ''}${e.tag ? `@${e.tag}` : ''}` }
              : e.kind === 'dropin'
                ? { dropin: true }
                : { index: e.index };
        (mode === 'install' ? install : update).mutate({
          name: e.name,
          version: e.version,
          sha256: e.sha256,
          digest: e.digest,
          ...from,
          allow_downgrade: rv.downgrade,
          settings: rv.settings,
        });
      }}
      onClose={onClose}
    >
      {/* The focus starts here, on what the dialog is about, not in a field few need. */}
      <p className="small" tabIndex={-1} data-autofocus>
        {mode === 'settings'
          ? `Change which hosts ${shownName} may reach and what it starts with. It restarts with them.`
          : mode === 'update'
            ? `Review what ${shownName} may do once ${dropin ? 'approved' : 'updated'}.`
            : `Review what ${shownName} may do on this hub before you ${dropin ? 'enable' : 'install'} it.`}
      </p>
      {custom ? (
        <CustomNotice>
          {entry?.kind === 'repo'
            ? 'It comes straight from a GitHub release, not from an index. The hub pins the repo, the tag and the module; nothing else about it is checked.'
            : entry?.kind === 'dropin'
              ? 'It is a directory on this hub’s disk. The hub pins its files and stops it if they change.'
              : undefined}
        </CustomNotice>
      ) : null}
      {entry ? (
        <p className="registry-source small">
          <TierBadge tier={entry.tier} /> <RiskLine entry={entry} pill={false} />
          <br />
          <span className="muted">From </span>
          {entry.kind === 'dropin' ? (
            // A drop-in by its directory under plugins.d, as the Drop-ins tab names it; its full path on hover.
            <span className="mono" title={planSource}>
              Drop-in plugins.d/{(planSource ?? '').split('/').pop()}
            </span>
          ) : (
            <span className="mono">{sourceLabel({ ...entry, source: planSource })}</span>
          )}
          {entry.kind === 'repo' && entry.repo_id ? <span className="muted"> (repo id {entry.repo_id})</span> : null}
        </p>
      ) : null}
      {pickable && mode !== 'settings' ? (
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
      {diff ? (
        permissionsGrew(diff) ? (
          <div className="registry-changed" role="note">
            <strong>Permissions changed.</strong> This version asks for more than {from} had:
            <ul>
              {diffLines(diff).map((l) => (
                <li key={l}>{l}</li>
              ))}
            </ul>
          </div>
        ) : (
          <p className="muted small">Permissions are the same as {from}’s.</p>
        )
      ) : null}

      {!dropin && !(entry && isExec(entry)) && (rv !== undefined || source?.repo === undefined) ? (
        <Technical open={technicalOpen} plain={mode === 'settings'}>
          <fieldset className="field registry-fieldset">
            <legend>Hosts it may reach over HTTP</legend>
            {indexHosts.length === 0 ? (
              <p className="muted small">It asks to reach none.</p>
            ) : null}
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
                <span className="mono">{h}</span> <span className="muted">it asks for</span>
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
            <legend>Start arguments</legend>
            <label className="check-row small">
              <input
                type="checkbox"
                checked={overrideArgs}
                onChange={(e) => {
                  setOverrideArgs(e.target.checked);
                }}
              />
              Start it with other arguments
            </label>
            {overrideArgs ? (
              <textarea
                className="mono"
                rows={3}
                aria-label="Arguments, one per line"
                placeholder="One argument per line"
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
                    ? `Its own: ${indexArgs.join(' ')}`
                    : 'It starts with none.'}
              </p>
            )}
            <p className="muted small">Arguments are recorded in the audit log: put no secrets in them.</p>
          </fieldset>
        </Technical>
      ) : null}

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
            <p>
              {isExec(rv.entry)
                ? `Runs third-party code on this hub, with nothing fencing it in. Once applied, ${shownName} may:`
                : `Runs third-party code in the hub’s WASM sandbox. Once applied, ${shownName} may only:`}
            </p>
            <ul className="registry-access">
              {accessLines(rv.entry, rv.added_hosts).map((l) => (
                <li key={l} className={l.includes('added by you') ? 'registry-added' : undefined}>
                  {l}
                </li>
              ))}
            </ul>
            {rv.dropped_hosts.length > 0 ? (
              <p className="small">Not: {rv.dropped_hosts.join(', ')} (it asks for them; you dropped them)</p>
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
                    <span key={c.name} className={`pill ${classPill[c.class]}`} title={`${c.description || c.name} (${c.name})`}>
                      {commandTitle(c.name)} · {classLabel(c.class)}
                      {c.timeout ? ` · runs up to ${durationWords(c.timeout)}` : ''}
                    </span>
                  ))}
                </div>
              </>
            ) : null}
            <details className="registry-hash-details small">
              <summary className="muted">Module fingerprint</summary>
              <p className="muted mono registry-hash" title="The module's SHA-256, pinned when you confirm">
                sha256 {rv.entry.sha256}
              </p>
            </details>
          </>
        )}
      </section>
    </ConfirmDialog>
  );
}

/** The hosts and start arguments: in Technical details on an install or update, as they are for a settings change. */
function Technical({ open, plain, children }: { open: boolean; plain: boolean; children: ReactNode }) {
  if (plain) {
    return <>{children}</>;
  }
  return (
    <ExpandableSection header="Technical details: hosts and start arguments" defaultExpanded={open}>
      {children}
    </ExpandableSection>
  );
}
