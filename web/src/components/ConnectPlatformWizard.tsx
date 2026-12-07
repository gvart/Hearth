// The Connect platform wizard (#/platforms/connect): choose a plugin, review what it may reach,
// fill its instance, review, connect. With ?category=notify it only offers notifiers and ends by
// naming a notification channel. It calls the calls the Plugins page calls, in the same order, and
// the password is asked by the first of them (the session then holds it for the rest): install
// (plugin.install), instance save (plugin.instance.create), channel save (notify.channel.save).

import { useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useNotifyConfig, useSaveNotifyChannel } from '../api/admin.ts';
import { ApiError } from '../api/client.ts';
import {
  useInstallRegistryPlugin,
  usePluginRegistry,
  useRegistryReview,
  type RegistryEntry,
} from '../api/pluginregistry.ts';
import { usePluginInstances, usePluginViews, useSaveInstance, type PluginInstance } from '../api/pluginviews.ts';
import { classLabel } from '../actionclass.ts';
import {
  categoryLabel,
  channelNameError,
  connectChoices,
  connectRoute,
  filterChoices,
  groupChoices,
  hashOfURL,
  onlyInstance,
  returnTarget,
  withChannel,
  suggestChannelName,
  type ConnectChoice,
  type ConnectQuery,
} from '../connect.ts';
import { configKinds, type ConfigResult } from '../kubeconfig.ts';
import { pluginsHash } from '../nav.ts';
import { platformsHash } from '../platforms.ts';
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
import { pluginPageHash } from '../pluginui.ts';
import { changeError } from './pluginErrors.ts';
import { FieldInput } from './PluginInstanceForm.tsx';
import { CustomNotice, RiskPill, TierBadge } from './PluginBits.tsx';
import { Alert, Button, KeyValuePairs, PageHeader, Wizard, type WizardStep } from './ui/index.tsx';
import { toast } from './ui/toasts.ts';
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
  const [reuse, setReuse] = useState<string>();
  const [channelText, setChannelText] = useState<string>();
  const [busy, setBusy] = useState<string>();
  const [error, setError] = useState<string>();
  const progress = useRef<Progress>({ plugin: '', installed: false });
  // Plugins this wizard installed: what the render reads of the ref's progress.
  const [installedHere, setInstalledHere] = useState<string[]>([]);
  // Instances this wizard saved, by plugin: what was saved is not saved again, so its step is locked.
  const [savedHere, setSavedHere] = useState<Record<string, string>>({});

  const install = useInstallRegistryPlugin();
  const saveChannel = useSaveNotifyChannel();
  // Saving an instance goes through the hook the Plugins page uses.
  const saver = useSaveInstance(selected);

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
  const id = single ? onlyInstance : (ids[selected] ?? onlyInstance);
  const useExisting = notify && existing.length > 0 && reuse !== undefined && reuse !== '';
  const errors = hasSettings && !useExisting ? validate(schema, form) : {};
  const idError = !single && !useExisting && !idRE.test(id) ? 'A name is 1-64 letters, digits, ".", "_" and "-".' : undefined;
  const idTaken = !useExisting && existing.some((i) => i.instance === id);
  const savedInstance = savedHere[selected];
  const settingsReason = useExisting || savedInstance !== undefined
    ? undefined
    : idError ?? (idTaken ? `${id} is taken: name this connection another way.` : undefined) ?? firstProblem(errors, schema);

  const taken = (config.data?.channels ?? []).map((c) => c.name);
  const sendInstance = useExisting ? reuse : id;
  const suggested = suggestChannelName(selected, sendInstance, taken);
  const channel = channelText ?? suggested;
  const channelError = notify ? channelNameError(channel, taken) : undefined;

  const denied = reg.data?.decisions.install === 'deny' && needsInstall;

  const edit = (next: FormState) => {
    setForms({ ...forms, [selected]: next });
    setError(undefined);
  };

  const back = () => {
    go(returnTarget(query, previousHash, platformsHash));
  };

  const pick = (name: string) => {
    setSelected(name);
    setReuse(undefined);
    setError(undefined);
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
        toast(`${choice.label} is connected. Channel ${channel} is ready.`);
        void qc.invalidateQueries({ queryKey: ['notify'] });
        go(withChannel(returnTarget(query, previousHash, platformsHash), channel));
        return;
      }
      toast(`${choice.label} is connected.`);
      go(pluginPageHash(selected, instance));
    } catch (err) {
      setError(failure(err, schema));
    } finally {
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
        error={reg.isError ? reg.error.message : undefined}
        empty={catalogEmpty}
        choices={filterChoices(all, search)}
        total={all.length}
        search={search}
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
    title: notify ? 'Where it sends' : `Set up ${choice?.label ?? 'it'}`,
    description: hasSettings
      ? 'Its settings. Secrets are stored sealed on the hub and never shown again.'
      : `${choice?.label ?? 'It'} has no settings to fill in.`,
    invalidReason: settingsReason,
    content: (
      <Settings
        plugin={selected}
        label={choice?.label ?? ''}
        schema={schema}
        form={form}
        errors={errors}
        touched={touched}
        onTouch={(n) => {
          setTouched({ ...touched, [n]: true });
        }}
        onChange={edit}
        showName={!single && !useExisting}
        id={id}
        idError={idError ?? (idTaken ? `${id} is taken: name this connection another way.` : undefined)}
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
    description: 'Automations and runbooks send to a channel by its name. It sends through the instance you just set up.',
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
      <PageHeader title={notify ? 'Connect a notifier' : 'Connect a platform'} info="platforms" />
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
        review={
          <Summary
            notify={notify}
            choice={choice}
            entry={rv?.entry ?? entry}
            needsInstall={needsInstall}
            schema={schema}
            form={form}
            id={sendInstance}
            reusing={useExisting}
            channel={channel}
            busy={busy}
          />
        }
      />
    </main>
  );
}

/** The first problem of a form, as the reason Next is dead. */
function firstProblem(errors: Record<string, string>, schema: SettingsSchema | undefined): string | undefined {
  const name = Object.keys(errors)[0];
  if (name === undefined) {
    return undefined;
  }
  return `${schema?.properties[name]?.title ?? name}: ${errors[name] ?? ''}`;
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
  return err instanceof Error ? err.message : 'Something went wrong.';
}

function Choose({
  loading,
  error,
  empty,
  choices,
  total,
  search,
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
          placeholder="Kubernetes, Pi-hole, ntfy…"
          autoComplete="off"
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
          : `Runs third-party code in the hub’s WASM sandbox. Once connected, ${label} may only:`}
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
  if (saved !== undefined) {
    return (
      <Alert type="info" header="Already saved">
        {label} <span className="mono">{saved}</span> is saved with the settings you entered. They are not changed here: edit it from Platforms once
        you are done.
      </Alert>
    );
  }
  const fields = formFields(schema);
  const reusing = reuse !== undefined && reuse !== '';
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
              The one set up already: <span className="mono">{i.instance}</span>
            </label>
          ))}
        </fieldset>
      ) : null}
      {reusing ? (
        <p className="muted">
          {label} <span className="mono">{reuse}</span> is set up already: its settings stay as they are.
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
          {fields
            .filter((f) => visible(f, form))
            .map((f) => (
              <div
                key={f.name}
                onBlurCapture={() => {
                  onTouch(f.name);
                }}
              >
                <FieldInput f={f} state={form} error={touched[f.name] || form.values[f.name] ? errors[f.name] : undefined} onChange={onChange} />
              </div>
            ))}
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
          {filled ?? `Fills the fields below from your ${kind.label}, in this browser. Or fill them in yourself.`}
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
          Read in this browser only: never sent anywhere until you save the instance, and then only the fields below, sealed. Run{' '}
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

/** The last step: what will happen when the user confirms, and with what. */
function Summary({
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
}: {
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
        return { label: f.label, value: typeof v === 'boolean' ? (v ? 'Yes' : 'No') : typeof v === 'string' ? <span className="mono connect-value">{v}</span> : '' };
      });
  const plain = reusing ? [] : plainHTTPFields(formValues(form), schema);
  return (
    <div className="connect-summary">
      <KeyValuePairs
        columns={2}
        items={[
          { label: 'Platform', value: <>{choice.label} {entry ? <RiskPill entry={entry} /> : null}</> },
          { label: 'On this hub', value: needsInstall ? 'Will be installed' : 'Installed' },
          { label: reusing ? 'Connection' : 'Name', value: <span className="mono">{id}</span> },
          ...(notify ? [{ label: 'Channel', value: <span className="mono">{channel}</span> }] : []),
        ]}
      />
      {shown.length > 0 ? <KeyValuePairs columns={2} label="Settings" items={shown} /> : null}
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

/** The plain values of a form, for the checks that read what the settings say. */
function formValues(form: FormState): Record<string, unknown> {
  return { ...form.values };
}
