// The Connect platform wizard (#/platforms/connect): choose a plugin, review what it may reach,
// fill its instance, review, connect. With ?category=notify it only offers notifiers and ends by
// naming a notification channel (the connection takes the channel's name), back on Notifications.
// It calls the calls the Plugins page calls, in the same order, and the password is asked by the
// first of them (the session then holds it for the rest): install (plugin.install), instance save
// (plugin.instance.create), channel save (notify.channel.save). A platform connected is then read
// once, as its page would read it (a plugin command, decided by policy and audited), so the wizard
// says whether it answers instead of calling it connected.

import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useNotifyConfig, useSaveNotifyChannel } from '../api/admin.ts';
import { ApiError, NetworkError } from '../api/client.ts';
import { useClusterMembers } from '../api/cluster.ts';
import { clusterRefusal, clusterUnavailableText, type DoneSoFar } from '../cluster.ts';
import { usePluginCommand, usePlugins, type Plugins } from '../api/plugins.ts';
import {
  useInstallRegistryPlugin,
  usePluginRegistry,
  useRegistryReview,
  type RegistryEntry,
} from '../api/pluginregistry.ts';
import { usePluginInstances, usePluginViews, useSaveInstance, type PluginInstance, type PluginView } from '../api/pluginviews.ts';
import { classLabel } from '../actionclass.ts';
import {
  categoryLabel,
  channelNameError,
  checkConnection,
  connectChoices,
  connectRoute,
  filterChoices,
  groupChoices,
  hashOfURL,
  instanceForChannel,
  onlyInstance,
  problemLines,
  withChannel,
  wizardEnd,
  suggestChannelName,
  type ConnectChoice,
  type ConnectionCheck,
  type ConnectQuery,
} from '../connect.ts';
import { credentialProblem, fieldGroups, groupOf, type FieldGroups } from '../createflow.ts';
import { configKinds, type ConfigResult } from '../kubeconfig.ts';
import { pluginsHash } from '../nav.ts';
import { statusCommand } from '../platforms.ts';
import { accessLines, commandTitle, isExec } from '../pluginregistry.ts';
import {
  applyFields,
  formFields,
  initialForm,
  instanceBody,
  plainHTTPFields,
  serverFieldError,
  validate,
  visible,
  type FormState,
  type SettingsSchema,
} from '../pluginsettingsform.ts';
import { parseUI, pluginPageHash } from '../pluginui.ts';
import { loadErrorText } from '../pageerror.ts';
import { changeError, pluginProblem } from './pluginErrors.ts';
import { FieldInput } from './PluginInstanceForm.tsx';
import { CustomNotice, RiskPill, TierBadge } from './PluginBits.tsx';
import { Alert, Button, ExpandableSection, KeyValuePairs, PageHeader, Wizard, type WizardStep } from './ui/index.tsx';
import { flash } from './ui/flashes.ts';
import { leaveTo } from './ui/leave.ts';
import { toast } from './ui/toasts.ts';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';
import './ConnectPlatformWizard.css';

/** The page the user was on before the wizard: the wizard goes back there when it ends. */
let previousHash: string | undefined;
if (typeof window !== 'undefined') {
  window.addEventListener('hashchange', (e) => {
    const old = hashOfURL(e.oldURL);
    if (old.startsWith('#/') && !old.startsWith(connectRoute) && !old.startsWith('#/platforms/connect')) {
      previousHash = old;
    }
  });
}

/** Opens a page of the app. */
function go(hash: string) {
  window.location.hash = hash;
}

const idRE = /^[A-Za-z0-9._-]{1,64}$/;

/** What the wizard has done already, so that a retry after a failure does not repeat it. */
interface Progress {
  plugin: string;
  installed: boolean;
  instance?: string;
}

export function ConnectPlatformWizard({ query }: { query: ConnectQuery }) {
  const notify = query.purpose === 'notify';
  const qc = useQueryClient();
  const reg = usePluginRegistry();
  const views = usePluginViews();
  const config = useNotifyConfig();
  const [search, setSearch] = useState('');
  const [selected, setSelected] = useState('');
  const [forms, setForms] = useState<Record<string, FormState>>({});
  const [ids, setIds] = useState<Record<string, string>>({});
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  // Next was pressed on the settings step: every field says what it lacks.
  const [showAll, setShowAll] = useState(false);
  const [reuse, setReuse] = useState<string>();
  const [channelText, setChannelText] = useState<string>();
  const [busy, setBusy] = useState<string>();
  const [error, setError] = useState<ReactNode>();
  const progress = useRef<Progress>({ plugin: '', installed: false });
  // False once the wizard is gone (Cancel, a link, Back): a check still running stops, and says and opens nothing.
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  // Plugins this wizard installed: what the render reads of the ref's progress.
  const [installedHere, setInstalledHere] = useState<string[]>([]);
  // Instances this wizard saved, by plugin: what was saved is not saved again, so its step is locked.
  const [savedHere, setSavedHere] = useState<Record<string, string>>({});

  const install = useInstallRegistryPlugin();
  const saveChannel = useSaveNotifyChannel();
  // Saving an instance goes through the hook the Plugins page uses.
  const saver = useSaveInstance(selected);
  // The check after connecting: the plugin's runtime (its instances and their health), kept loaded
  // so the check can read it again, and its read.
  usePlugins();
  const reader = usePluginCommand(selected);

  const all = connectChoices(reg.data?.available ?? [], reg.data?.installed ?? [], views.data?.plugins ?? [], { purpose: query.purpose });
  const choice = all.find((c) => c.name === selected);
  const view = views.data?.plugins.find((v) => v.name === selected);
  const installedPlugin = reg.data?.installed.find((p) => p.name === selected);
  const entry: RegistryEntry | undefined = installedPlugin ?? choice?.entry;
  const schema: SettingsSchema | undefined = view?.settings_schema ?? installedPlugin?.settings_schema ?? choice?.entry?.settings_schema;
  const needsInstall = choice !== undefined && !choice.installed && !installedHere.includes(choice.name);
  const instances = usePluginInstances(selected, choice?.installed === true);
  const existing: PluginInstance[] = instances.data?.list ?? [];
  const single = view?.instances === 'one' || (entry as { instances?: string } | undefined)?.instances === 'one';
  const hasSettings = schema !== undefined && Object.keys(schema.properties).length > 0;

  // The review of the install: what the plugin would run with, as the Plugins page's dialog shows it.
  const source = choice?.entry && choice.entry.kind === 'index' ? { index: choice.entry.index } : {};
  const review = useRegistryReview(
    needsInstall && choice.entry && !install.isSuccess
      ? { action: 'install', name: choice.name, ...source, ...(choice.entry.version ? { version: choice.entry.version } : {}), allow_downgrade: false, settings: {} }
      : undefined,
  );
  const rv = review.data;

  const form: FormState = forms[selected] ?? initialForm(schema, undefined, undefined);
  const useExisting = notify && existing.length > 0 && reuse !== undefined && reuse !== '';
  const savedInstance = savedHere[selected];
  const taken = (config.data?.channels ?? []).map((c) => c.name);
  // A notifier's new connection takes the channel's name: the flow asks for one name, the channel's.
  const suggested = suggestChannelName(selected, useExisting ? reuse : notify ? '' : (ids[selected] ?? onlyInstance), taken);
  const channel = channelText ?? suggested;
  const channelError = notify ? channelNameError(channel, taken) : undefined;
  const id = single
    ? onlyInstance
    : notify
      ? (savedInstance ?? instanceForChannel(channel, existing.map((i) => i.instance)))
      : (ids[selected] ?? onlyInstance);
  const errors = hasSettings && !useExisting ? validate(schema, form) : {};
  const named = !single && !useExisting && !notify;
  const idError = named && !idRE.test(id) ? 'A name is 1-64 letters, digits, ".", "_" and "-".' : undefined;
  const idTaken = named && existing.some((i) => i.instance === id);
  const idProblem = idError ?? (idTaken ? `${id} is taken: name this connection another way.` : undefined);
  const groups = hasSettings ? fieldGroups[selected] : undefined;
  const credential = groups && !useExisting ? credentialProblem(groups, (n) => filled(form, n), (n) => schema?.properties[n]?.title ?? n) : undefined;
  const settingsProblems =
    useExisting || savedInstance !== undefined ? [] : [...problemLines(errors, (n) => schema?.properties[n]?.title ?? n, [idProblem]), ...(credential ? [credential] : [])];
  const settingsReason = settingsProblems[0];
  const sendInstance = useExisting ? reuse : id;

  const denied = reg.data?.decisions.install === 'deny' && needsInstall;

  // Something typed or chosen past the first step: leaving (a link, Back, Cancel) asks first. Not while
  // connecting, which ends by opening the next page itself, and keeps no draft to offer back.
  const touchedAny = Object.keys(forms).length > 0 || Object.keys(ids).length > 0 || channelText !== undefined || reuse !== undefined;
  const leaveGuard = useLeaveGuard(touchedAny && busy === undefined, () => undefined, false);

  const edit = (next: FormState) => {
    setForms({ ...forms, [selected]: next });
    setError(undefined);
  };

  const back = () => {
    go(wizardEnd(query, previousHash));
  };

  const pick = (name: string) => {
    setSelected(name);
    setReuse(undefined);
    setError(undefined);
    setShowAll(false);
  };

  // Busy until the page changes: the review stays, its button loading, with nothing to press twice.
  // An address that is the one open already changes no page, so busy ends here then. The wizard's own
  // move once it is done: the leave guard lets it through.
  const leave = (hash: string) => {
    // An address that is open already is no move: leaveTo would leave the guard expecting one.
    if (window.location.hash === hash) {
      setBusy(undefined);
      return;
    }
    leaveTo(hash);
  };

  const run = async () => {
    if (!choice) {
      return;
    }
    if (progress.current.plugin !== choice.name) {
      progress.current = { plugin: choice.name, installed: choice.installed };
    }
    setError(undefined);
    try {
      if (!progress.current.installed) {
        if (!rv) {
          return;
        }
        setBusy(`Installing ${choice.label}…`);
        const e = rv.entry;
        await install.mutateAsync({
          name: e.name,
          version: e.version,
          sha256: e.sha256,
          digest: e.digest,
          ...source,
          allow_downgrade: rv.downgrade,
          settings: rv.settings,
        });
        progress.current.installed = true;
        setInstalledHere((l) => [...l, choice.name]);
      }
      let instance = useExisting ? reuse : progress.current.instance;
      if (!instance && hasSettings) {
        setBusy(`Setting up ${choice.label}…`);
        const saved = await saver.mutateAsync({ body: instanceBody(id, schema, form) });
        instance = saved.instance;
        progress.current.instance = instance;
        setSavedHere((m) => ({ ...m, [selected]: saved.instance }));
      }
      if (notify) {
        setBusy('Creating the channel…');
        await saveChannel.mutateAsync({ name: channel, edit: { plugin: selected, instance: instance ?? '' } });
        toast(`Channel ${channel} is ready. Send it a test from Notifications.`);
        void qc.invalidateQueries({ queryKey: ['notify'] });
        // Left while the channel was saved: it is saved (the toast says so), but the viewer is not pulled back.
        if (!alive.current) {
          return;
        }
        leave(withChannel(wizardEnd(query, previousHash), channel));
        return;
      }
      setBusy(`Checking that ${choice.label} answers…`);
      const checked = await checkConnection(instance, {
        view: async () => {
          await qc.refetchQueries({ queryKey: ['plugin-views'] });
          return qc.getQueryData<{ plugins: PluginView[] }>(['plugin-views'])?.plugins.find((v) => v.name === selected);
        },
        runtime: async () => {
          await qc.refetchQueries({ queryKey: ['plugins'] });
          return qc.getQueryData<Plugins>(['plugins'])?.plugins.find((p) => p.name === selected);
        },
        readAllowed: () => qc.getQueryData<Plugins>(['plugins'])?.decisions.read === 'allow',
        read: (command, at) => reader.mutateAsync({ command, instance: at, class: 'read' }),
        // Not running yet (it restarts with the new settings), or busy: the hub sent it nothing.
        retryable: (err) => err instanceof ApiError && err.code === 'unavailable',
        sleep: (ms) =>
          new Promise((resolve, reject) => {
            setTimeout(() => {
              if (alive.current) {
                resolve();
              } else {
                reject(new Gone());
              }
            }, ms);
          }),
        within: (p, ms) => {
          let timer: ReturnType<typeof setTimeout> | undefined;
          const late = new Promise<undefined>((r) => {
            timer = setTimeout(() => {
              r(undefined);
            }, ms);
          });
          return Promise.race([p, late]).finally(() => {
            clearTimeout(timer);
          });
        },
        now: () => Date.now(),
      });
      // A plugin with pages of its own opens on one, under an alert that says why a check failed.
      // A plugin installed in the same go has a view only once the views are read again.
      const shownView = view ?? (await views.refetch().catch(() => undefined))?.data?.plugins.find((v) => v.name === selected);
      // Left while the check or that read ran: no flash, and no pulling the viewer to the plugin's page.
      if (!alive.current) {
        return;
      }
      const alertShown = shownView ? parseUI(shownView.ui, shownView.name, shownView.commands).pages.length > 0 : false;
      announce(choice.label, instance, checked, alertShown, `${pluginPageHash(selected, instance)}/*`);
      leave(pluginPageHash(selected, instance));
    } catch (err) {
      if (!alive.current) {
        return;
      }
      // A hub of the cluster is down: which, and what was done, in an Alert that links to Cluster.
      const refused = err instanceof ApiError ? clusterRefusal(err.status, err.code, err.body) : undefined;
      if (refused) {
        const done = { label: choice.label, installed: progress.current.installed, setUp: useExisting || progress.current.instance !== undefined };
        setError(<ClusterUnavailable done={done} kind={refused} />);
      } else {
        setError(failure(err, schema));
      }
      setBusy(undefined);
    }
  };

  const catalogEmpty = reg.isSuccess && (reg.data.indexes.length === 0 || all.length === 0);

  const chooseStep: WizardStep = {
    title: notify ? 'Choose a notifier' : 'Choose a platform',
    description: notify
      ? 'Where a notification goes: an app on your phone, or a chat. Automations send to a channel you name at the end.'
      : 'What Hearth should read next to your own devices. Each is a plugin: it reaches only what you set up, and changes something only when you ask.',
    invalidReason: choice ? undefined : 'Pick one to go on.',
    content: (
      <Choose
        loading={reg.isPending || views.isPending}
        error={reg.isError ? loadErrorText(reg.error) : undefined}
        empty={catalogEmpty}
        choices={filterChoices(all, search)}
        total={all.length}
        search={search}
        placeholder={notify ? 'ntfy, Telegram…' : 'Kubernetes, Pi-hole, Proxmox…'}
        onSearch={setSearch}
        selected={selected}
        onPick={pick}
      />
    ),
  };

  const accessStep: WizardStep = {
    title: 'Review access',
    description: `${choice?.label ?? 'It'} is not installed on this hub yet. Installing it is the first thing you confirm at the end.`,
    invalidReason: review.isError ? 'The hub could not review it.' : rv ? undefined : 'Reviewing what it would run with…',
    content: (
      <Access
        label={choice?.label ?? ''}
        loading={review.isPending}
        error={review.isError ? (changeError(review.error) ?? review.error.message) : undefined}
        entry={rv?.entry}
        added={rv?.added_hosts ?? []}
      />
    ),
  };

  const settingsStep: WizardStep = {
    title: notify ? 'Where it sends' : choice ? `Set up ${choice.label}` : 'Set it up',
    description: hasSettings
      ? 'Its settings. Secrets are stored sealed on the hub and never shown again.'
      : `${choice?.label ?? 'It'} has no settings to fill in.`,
    invalidReason: settingsReason,
    problems: settingsProblems,
    content: (
      <Settings
        plugin={selected}
        label={choice?.label ?? ''}
        schema={schema}
        form={form}
        errors={errors}
        touched={touched}
        showAll={showAll}
        groups={groups}
        credential={credential}
        onTouch={(n) => {
          setTouched({ ...touched, [n]: true });
        }}
        onChange={edit}
        showName={named}
        id={id}
        idError={idProblem}
        onId={(v) => {
          setIds({ ...ids, [selected]: v });
        }}
        existing={notify ? existing : []}
        saved={savedInstance}
        reuse={reuse}
        onReuse={setReuse}
      />
    ),
  };

  const channelStep: WizardStep = {
    title: 'Name the channel',
    description: useExisting || single || savedInstance !== undefined
      ? 'Automations and runbooks send to a channel by its name.'
      : 'Automations and runbooks send to a channel by its name. The connection you set up takes the same name.',
    invalidReason: channelError,
    content: (
      <label className="field">
        <span className="field-label">Channel name</span>
        <input
          value={channel}
          autoComplete="off"
          spellCheck={false}
          maxLength={64}
          aria-invalid={channelError ? 'true' : undefined}
          onChange={(e) => {
            setChannelText(e.target.value);
          }}
        />
        {channelError ? (
          <span className="error" role="alert">
            {channelError}
          </span>
        ) : (
          <span className="muted small">How automations name it, such as phone.</span>
        )}
        <span className="field-constraint">Lowercase letters, digits, - and _, up to 64.</span>
      </label>
    ),
  };

  const steps: WizardStep[] = [chooseStep, ...(needsInstall ? [accessStep] : []), settingsStep, ...(notify ? [channelStep] : [])];

  return (
    <main className="content">
      <PageHeader title={notify ? 'Connect a notifier' : 'Connect a platform'} info={notify ? 'notifications' : 'platforms'} />
      {denied ? (
        <Alert type="error" header="Policy does not allow installing plugins.">
          {choice.label} is not installed on this hub. Ask an admin, or pick one that is.
        </Alert>
      ) : null}
      <Wizard
        label={notify ? 'Connect a notifier' : 'Connect a platform'}
        steps={steps}
        reviewTitle="Review and connect"
        submitLabel={notify ? 'Connect and create channel' : 'Connect'}
        submitting={busy !== undefined}
        error={error}
        onSubmit={() => {
          if (denied) {
            setError('Policy does not allow installing plugins.');
            return;
          }
          void run();
        }}
        onCancel={back}
        onNextBlocked={(title) => {
          if (title === settingsStep.title) {
            setShowAll(true);
          }
        }}
        review={(editStep) => (
          <Summary
            notify={notify}
            sections={[
              { title: chooseStep.title, number: steps.indexOf(chooseStep) + 1 },
              ...(needsInstall ? [{ title: accessStep.title, number: steps.indexOf(accessStep) + 1 }] : []),
              { title: settingsStep.title, number: steps.indexOf(settingsStep) + 1 },
              ...(notify ? [{ title: channelStep.title, number: steps.indexOf(channelStep) + 1 }] : []),
            ]}
            onEdit={busy === undefined ? editStep : undefined}
            choice={choice}
            entry={rv?.entry ?? entry}
            needsInstall={needsInstall}
            schema={schema}
            form={form}
            id={sendInstance}
            reusing={useExisting}
            channel={channel}
            busy={busy}
            // A plugin installed in the same go has no view yet: the check runs if it offers a status read.
            checks={!notify && (view ? view.protocol >= 2 && statusCommand(view) !== undefined : needsInstall)}
            namedAfterChannel={notify && !single && !useExisting && savedInstance === undefined}
          />
        )}
      />
      {leaveGuard}
    </main>
  );
}

/** The wizard was left while its check ran: the check stops there. */
class Gone extends Error {}

/**
 * Says how connecting ended, on the page the wizard opens next: connected only once the plugin
 * answered a read of it; a warning, with the reason in a sentence and the raw error behind Show
 * details, when that read failed; else that it was saved and is not checked yet. When the page it
 * opens says why the read failed (`alertShown`), the flash only says it is set up and points there.
 */
function announce(label: string, instance: string | undefined, checked: ConnectionCheck, alertShown: boolean, scope: string) {
  const name = instance && instance !== onlyInstance ? `${label} ${instance}` : label;
  if (checked.status === 'connected') {
    toast(`${name} is connected.`);
    return;
  }
  if (checked.status === 'error' && alertShown) {
    flash({
      id: 'connect-result',
      scope,
      type: 'warning',
      content: `${name} is set up, but its first check failed. The reason, and what to do, is below.`,
    });
    return;
  }
  if (checked.status === 'error') {
    const problem = pluginProblem(checked.error, label);
    flash({
      id: 'connect-result',
      scope,
      type: 'warning',
      header: `${name} is set up, but its first check failed`,
      content: (
        <>
          <p>{problem.title}</p>
          {problem.hint ? <p>{problem.hint}</p> : null}
          <ExpandableSection header="Show details">
            <pre className="mono small platform-popover-raw">{problem.details}</pre>
          </ExpandableSection>
        </>
      ),
    });
    return;
  }
  flash({
    id: 'connect-result',
    scope,
    type: 'info',
    content: `${name} is set up. Hearth has not read it yet: its status shows here once it does.`,
  });
}

/** The cluster could not take a write: the hub that is down, what was done, and a way to Cluster. */
function ClusterUnavailable({ done, kind }: { done: DoneSoFar; kind: 'unavailable' | 'isolated' }) {
  const members = useClusterMembers();
  const { header, text } = clusterUnavailableText(members.data?.members, done, kind);
  return (
    <>
      <strong>{header}</strong>
      <p>{text}</p>
      <a href="#/cluster">Open Cluster</a>
    </>
  );
}

/** What a failed call says. */
function failure(err: unknown, schema: SettingsSchema | undefined): string {
  if (err instanceof ApiError && err.code === 'reauth_cancelled') {
    return 'Cancelled: connecting needs your password. Nothing further was changed.';
  }
  if (err instanceof ApiError) {
    const fe = serverFieldError(err.message, schema);
    if (fe.field) {
      return `${schema?.properties[fe.field]?.title ?? fe.field}: ${fe.message} Go back to that step to change it.`;
    }
    return changeError(err) ?? err.message;
  }
  // Never reached the hub (the browser says "Failed to fetch"): connecting again skips what is done.
  if (err instanceof NetworkError) {
    return 'The hub did not answer. Check that it runs, then connect again: what is done already is not done twice.';
  }
  return err instanceof Error ? err.message : 'Something went wrong.';
}

function Choose({
  loading,
  error,
  empty,
  choices,
  total,
  search,
  placeholder,
  onSearch,
  selected,
  onPick,
}: {
  loading: boolean;
  error?: string;
  empty: boolean;
  choices: ConnectChoice[];
  total: number;
  search: string;
  placeholder: string;
  onSearch: (q: string) => void;
  selected: string;
  onPick: (name: string) => void;
}) {
  if (loading) {
    return <p className="muted">Loading what can be connected…</p>;
  }
  if (error) {
    return <Alert type="error" header="Could not load the plugin catalog">{error}</Alert>;
  }
  if (empty) {
    return (
      <Alert type="info" header="Nothing to connect yet">
        This hub reads no plugin catalog, or it lists nothing for this. Add an index under{' '}
        <a href={pluginsHash('sources')}>Plugins, Sources</a>, or install a plugin from GitHub there.
      </Alert>
    );
  }
  const groups = groupChoices(choices);
  return (
    <div className="connect-choose">
      <label className="field connect-search">
        <span className="field-label">Search</span>
        <input
          type="search"
          value={search}
          placeholder={placeholder}
          autoComplete="off"
          onKeyDown={(e) => {
            // Enter filters, it does not press Next.
            if (e.key === 'Enter') {
              e.preventDefault();
            }
          }}
          onChange={(e) => {
            onSearch(e.target.value);
          }}
        />
        <span className="muted small" role="status">
          {search ? `${String(choices.length)} of ${String(total)} shown` : `${String(total)} available`}
        </span>
      </label>
      {groups.length === 0 ? <p className="muted">Nothing matches “{search}”.</p> : null}
      {groups.map((g) => (
        <fieldset key={g.category} className="connect-group">
          <legend>{categoryLabel[g.category]}</legend>
          <div className="connect-grid">
            {g.choices.map((c) => (
              <label key={c.name} className="connect-card" data-selected={c.name === selected || undefined} data-disabled={c.unavailable ? true : undefined}>
                <input
                  type="radio"
                  name="platform"
                  value={c.name}
                  checked={c.name === selected}
                  disabled={Boolean(c.unavailable)}
                  onChange={() => {
                    onPick(c.name);
                  }}
                />
                <span className="connect-card-text">
                  <span className="name">
                    {c.label} <TierBadge tier={c.tier} />
                  </span>
                  <span className="muted small">{c.description || 'A plugin.'}</span>
                  <span className="muted small">
                    {c.unavailable ? 'Not available offline: install the plugins archive next to the hub.' : c.installed ? 'Installed' : 'Will be installed'}
                  </span>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      ))}
    </div>
  );
}

function Access({
  label,
  loading,
  error,
  entry,
  added,
}: {
  label: string;
  loading: boolean;
  error?: string;
  entry?: RegistryEntry;
  added: string[];
}) {
  if (error) {
    return <Alert type="error" header="Could not review it">{error}</Alert>;
  }
  if (loading || !entry) {
    return <p className="muted">Reviewing what {label} would run with…</p>;
  }
  return (
    <div className="connect-access">
      <p>
        <TierBadge tier={entry.tier} /> <RiskPill entry={entry} /> <span className="muted small mono">{entry.version}</span>
      </p>
      {entry.tier === 'custom' ? <CustomNotice /> : null}
      <p>
        {isExec(entry)
          ? `Runs third-party code on this hub, with nothing fencing it in. Once connected, ${label} may:`
          : `Runs third-party code in a sandbox on the hub. Once connected, ${label} may only:`}
      </p>
      <ul className="registry-access">
        {accessLines(entry, added).map((l) => (
          <li key={l}>{l}</li>
        ))}
      </ul>
      {entry.commands.length > 0 ? (
        <>
          <p className="small">Commands it offers, each decided by policy at its class:</p>
          <p className="muted small">
            {entry.commands.map((c) => `${commandTitle(c.name)} · ${classLabel(c.class)}`).join(', ')}
          </p>
        </>
      ) : null}
    </div>
  );
}

function Settings({
  plugin,
  label,
  schema,
  form,
  errors,
  touched,
  showAll,
  groups,
  credential,
  onTouch,
  onChange,
  showName,
  id,
  idError,
  onId,
  existing,
  reuse,
  onReuse,
  saved,
}: {
  plugin: string;
  label: string;
  schema: SettingsSchema | undefined;
  form: FormState;
  errors: Record<string, string>;
  touched: Record<string, boolean>;
  showAll: boolean;
  groups?: FieldGroups;
  credential?: string;
  onTouch: (name: string) => void;
  onChange: (s: FormState) => void;
  showName: boolean;
  id: string;
  idError?: string;
  onId: (id: string) => void;
  existing: PluginInstance[];
  reuse?: string;
  onReuse: (instance: string | undefined) => void;
  saved?: string;
}) {
  const [advancedOpen, setAdvancedOpen] = useState(false);
  if (saved !== undefined) {
    return (
      <Alert type="info" header="Already saved">
        {label} {saved} is saved with the settings you entered. They are not changed here: edit it from Platforms once
        you are done.
      </Alert>
    );
  }
  const fields = formFields(schema).filter((f) => visible(f, form));
  const reusing = reuse !== undefined && reuse !== '';
  const draw = (list: typeof fields) =>
    list.map((f) => (
      <div
        key={f.name}
        onBlurCapture={() => {
          onTouch(f.name);
        }}
      >
        <FieldInput f={f} state={form} error={showAll || touched[f.name] || form.values[f.name] ? errors[f.name] : undefined} onChange={onChange} />
      </div>
    ));
  const of = (group: string) => fields.filter((f) => groups !== undefined && groupOf(groups, f.name) === group);
  const additional = of('additional');
  // Open once one of them has a value (typed, or from a pasted kubeconfig), and open it stays.
  if (!advancedOpen && additional.some((f) => filled(form, f.name))) {
    setAdvancedOpen(true);
  }
  // The credentials in the order the rule names them, none "optional": one set of them is needed.
  const authOrder = groups?.authentication.flat() ?? [];
  const credentials = of('authentication')
    .sort((a, b) => authOrder.indexOf(a.name) - authOrder.indexOf(b.name))
    .map((f) => ({ ...f, required: true }));
  const authTouched = groups?.authentication.some((set) => set.some((n) => touched[n])) ?? false;
  return (
    <>
      {existing.length > 0 ? (
        <fieldset className="field connect-reuse">
          <legend>Send through</legend>
          <label className="check-row">
            <input
              type="radio"
              name="reuse"
              checked={!reusing}
              onChange={() => {
                onReuse(undefined);
              }}
            />
            A new {label} connection
          </label>
          {existing.map((i) => (
            <label key={i.instance} className="check-row">
              <input
                type="radio"
                name="reuse"
                checked={reuse === i.instance}
                onChange={() => {
                  onReuse(i.instance);
                }}
              />
              The one set up already: {i.instance}
            </label>
          ))}
        </fieldset>
      ) : null}
      {reusing ? (
        <p className="muted">
          {label} {reuse} is set up already: its settings stay as they are.
        </p>
      ) : (
        <>
          {configKinds[plugin] && schema ? <PasteConfig plugin={plugin} schema={schema} form={form} onChange={onChange} /> : null}
          {showName ? (
            <label className="field">
              <span className="field-label">Name</span>
              <input
                className="mono"
                value={id}
                autoComplete="off"
                spellCheck={false}
                aria-invalid={idError ? 'true' : undefined}
                onChange={(e) => {
                  onId(e.target.value);
                }}
              />
              {idError ? (
                <span className="error" role="alert">
                  {idError}
                </span>
              ) : (
                <span className="muted small">Tells this connection from the others of {label}, such as home or lab.</span>
              )}
              <span className="field-constraint">1-64 letters, digits, ".", "_" and "-".</span>
            </label>
          ) : null}
          {groups ? (
            <>
              <fieldset className="connect-section">
                <legend>Connection</legend>
                {draw(of('connection'))}
              </fieldset>
              <fieldset className="connect-section" aria-describedby="connect-auth-rule">
                <legend>Authentication</legend>
                <p id="connect-auth-rule" className="field-constraint">
                  One of:{' '}
                  {groups.authentication
                    .map((set) => set.map((n) => (schema?.properties[n]?.title ?? n).toLowerCase()).join(' and '))
                    .join(', or ')}
                  .
                </p>
                {draw(credentials)}
                {credential && (showAll || authTouched) ? (
                  <span className="error" role="alert">
                    {credential}
                  </span>
                ) : null}
              </fieldset>
              {additional.length > 0 ? (
                <ExpandableSection header="Additional settings" defaultExpanded={advancedOpen}>
                  <div className="ui-form-fields">{draw(additional)}</div>
                </ExpandableSection>
              ) : null}
            </>
          ) : (
            draw(fields)
          )}
        </>
      )}
    </>
  );
}

/**
 * Fills the form from a pasted kubeconfig or talosconfig. Parsing is done here, in the browser: the
 * text is dropped from the page the moment it fills the form, never sent, never logged. The values
 * then travel only in the instance's save, as the typed ones do.
 */
function PasteConfig({
  plugin,
  schema,
  form,
  onChange,
}: {
  plugin: string;
  schema: SettingsSchema;
  form: FormState;
  onChange: (s: FormState) => void;
}) {
  const kind = configKinds[plugin];
  const [text, setText] = useState('');
  const [context, setContext] = useState<string>();
  const [open, setOpen] = useState(false);
  const [filled, setFilled] = useState<string>();
  const result: ConfigResult | undefined = kind && text.trim() !== '' ? kind.parse(text, context) : undefined;

  if (!kind) {
    return null;
  }
  if (!open) {
    return (
      <div className="connect-paste">
        <Button
          onClick={() => {
            setOpen(true);
          }}
        >
          Paste a {kind.label}
        </Button>
        <span className="muted small">
          {filled ?? `Fill in the fields below from your ${kind.label}, or type them yourself. It is read in this browser only.`}
        </span>
      </div>
    );
  }
  return (
    <div className="connect-paste connect-paste-open">
      <label className="field">
        <span className="field-label">Your {kind.label}</span>
        <textarea
          className="pv-textarea pv-masked mono"
          rows={6}
          value={text}
          autoComplete="off"
          spellCheck={false}
          aria-describedby="connect-paste-note"
          onChange={(e) => {
            setText(e.target.value);
            setContext(undefined);
          }}
        />
        <span id="connect-paste-note" className="field-constraint">
          Read in this browser only: nothing is sent until you connect, and then only the fields below, sealed. Run{' '}
          <code>{kind.command}</code> and paste what it prints.
        </span>
      </label>
      {result && !result.ok ? (
        <Alert type="error" header="Cannot use this">
          {result.error}
        </Alert>
      ) : null}
      {result?.ok ? (
        <>
          {result.contexts.length > 1 ? (
            <label className="field">
              <span className="field-label">Context</span>
              <select
                value={result.context}
                onChange={(e) => {
                  setContext(e.target.value);
                }}
              >
                {result.contexts.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </label>
          ) : null}
          {result.notes.map((n) => (
            <Alert key={n} type="warning">
              {n}
            </Alert>
          ))}
        </>
      ) : null}
      <div className="connect-paste-actions">
        <Button
          variant="ghost"
          onClick={() => {
            setText('');
            setOpen(false);
          }}
        >
          Cancel
        </Button>
        <Button
          disabledReason={result?.ok ? undefined : 'Paste a readable ' + kind.label + ' first.'}
          onClick={() => {
            if (result?.ok) {
              onChange(applyFields(schema, form, result.fields));
              setFilled(`Filled in from context ${result.context}. Check the fields below.`);
              setText('');
              setOpen(false);
            }
          }}
        >
          Fill in the fields
        </Button>
      </div>
    </div>
  );
}

/** A section of the review: the step it comes from, and Edit, which opens that step. */
function ReviewSection({
  step,
  onEdit,
  children,
}: {
  step?: { title: string; number: number };
  onEdit?: (title: string) => void;
  children: ReactNode;
}) {
  return (
    <section className="connect-review-section" aria-label={step?.title}>
      {step ? (
        <header className="connect-review-head">
          <h3>
            Step {step.number}: {step.title}
          </h3>
          {onEdit ? (
            <Button
              small
              aria-label={`Edit ${step.title}`}
              onClick={() => {
                onEdit(step.title);
              }}
            >
              Edit
            </Button>
          ) : null}
        </header>
      ) : null}
      {children}
    </section>
  );
}

/** The last step: what will happen when the user confirms, and with what. */
function Summary({
  sections,
  onEdit,
  notify,
  choice,
  entry,
  needsInstall,
  schema,
  form,
  id,
  reusing,
  channel,
  busy,
  checks,
  namedAfterChannel,
}: {
  /** The steps reviewed, in order: choose, review access when it installs, settings, then the channel's for a notifier. */
  sections: { title: string; number: number }[];
  onEdit?: (title: string) => void;
  notify: boolean;
  choice?: ConnectChoice;
  entry?: RegistryEntry;
  needsInstall: boolean;
  schema?: SettingsSchema;
  form: FormState;
  id: string;
  reusing: boolean;
  channel: string;
  busy?: string;
  /** Connecting ends with a read of it, to say whether it answers. */
  checks: boolean;
  /** The new connection takes the channel's name. */
  namedAfterChannel: boolean;
}) {
  if (!choice) {
    return <p className="muted">Pick a platform first.</p>;
  }
  const fields = formFields(schema).filter((f) => visible(f, form));
  const shown = reusing
    ? []
    : fields.map((f) => {
        if (f.field.secret) {
          const s = form.secrets[f.name];
          return { label: f.label, value: s?.mode === 'replace' && s.value !== '' ? <span className="muted">Set, sealed on the hub</span> : '' };
        }
        const v = form.values[f.name];
        // An empty value is left empty, so the list shows "-" for it as for any other.
        return {
          label: f.label,
          value: typeof v === 'boolean' ? (v ? 'Yes' : 'No') : typeof v === 'string' && v.trim() !== '' ? <span className="mono connect-value">{v}</span> : '',
        };
      });
  const plain = reusing ? [] : plainHTTPFields(formValues(form), schema);
  const [chooseSec, ...rest] = sections;
  const accessSec = needsInstall ? rest.shift() : undefined;
  const [settingsSec, channelSec] = rest;
  return (
    <div className="connect-summary">
      <ReviewSection step={chooseSec} onEdit={onEdit}>
        <KeyValuePairs
          columns={2}
          items={[
            { label: notify ? 'Notifier' : 'Platform', value: <>{choice.label} {entry ? <RiskPill entry={entry} /> : null}</> },
            { label: 'On this hub', value: needsInstall ? 'Will be installed' : 'Installed' },
          ]}
        />
      </ReviewSection>
      {accessSec ? (
        <ReviewSection step={accessSec} onEdit={onEdit}>
          <KeyValuePairs
            columns={2}
            items={[
              { label: 'Install', value: `${choice.label} ${entry?.version ?? ''}`.trim() },
              { label: 'Access', value: 'As reviewed in this step: its sandbox, the hosts it may reach and its commands' },
            ]}
          />
        </ReviewSection>
      ) : null}
      <ReviewSection step={settingsSec} onEdit={onEdit}>
        <KeyValuePairs
          columns={2}
          label="Settings"
          items={[{ label: reusing || notify ? 'Connection' : 'Name', value: id ? (namedAfterChannel ? `${id} (new, named after the channel)` : id) : '' }, ...shown]}
        />
      </ReviewSection>
      {notify ? (
        <ReviewSection step={channelSec} onEdit={onEdit}>
          <KeyValuePairs columns={2} items={[{ label: 'Channel', value: channel }]} />
        </ReviewSection>
      ) : null}
      {plain.length > 0 ? (
        <Alert type="warning" header="Plain HTTP">
          {plain.join(', ')} {plain.length === 1 ? 'is' : 'are'} http://: what the plugin sends there, its tokens too, crosses the network
          unencrypted. Go back and use https:// unless it stays on a network you trust.
        </Alert>
      ) : null}
      <section className="plan" aria-label="What this does">
        <p>When you confirm, the hub, in this order:</p>
        <ol>
          {needsInstall ? <li>Installs {choice.label} {entry?.version ?? ''}, as reviewed.</li> : null}
          {reusing ? null : <li>Stores these settings sealed and hands them to the plugin, which restarts with them.</li>}
          {notify ? <li>Creates the channel {channel || '…'} that sends through it.</li> : null}
          {checks ? <li>Reads {choice.label} once, as its page does, to check that it answers.</li> : null}
        </ol>
        <p className="muted small">
          Each step is decided by policy and recorded in the audit log. You are asked for the admin password once, unless you entered it in the
          last few minutes.
        </p>
      </section>
      {busy ? (
        <p className="muted" role="status">
          {busy}
        </p>
      ) : null}
    </div>
  );
}

/** Whether a field has a value: a secret typed in, or a plain value not blank. */
function filled(form: FormState, name: string): boolean {
  const s = form.secrets[name];
  if (s) {
    return s.mode === 'replace' && s.value.trim() !== '';
  }
  const v = form.values[name];
  return typeof v === 'string' ? v.trim() !== '' : v === true;
}

/** The plain values of a form, for the checks that read what the settings say. */
function formValues(form: FormState): Record<string, unknown> {
  return { ...form.values };
}
