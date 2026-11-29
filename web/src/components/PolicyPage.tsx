import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { problemsOf, usePolicy, useSavePolicy, useValidatePolicy } from '../api/admin.ts';
import type { AutomationProblem } from '../api/automations.ts';
import { ApiError } from '../api/client.ts';
import {
  actorKinds,
  builtInDefaults,
  classes,
  classInfo,
  decide,
  everyWho,
  modeInfo,
  modes,
  readPolicy,
  replaceRule,
  ruleProblem,
  setApprovalTimeout,
  setGrant,
  setNotify,
  setRule,
  whoInfo,
  type DecidedBy,
  type Mode,
  type PolicyClass,
  type PolicyModel,
  type Rule,
  type Who,
} from '../policydoc.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { ProblemList } from './SettingsPage.tsx';
import { Tip } from './Tip.tsx';
import { Badge, Button, PageHeader, Section, type Tone } from './ui/index.tsx';
import { Sheet } from './ui/Sheet.tsx';
import './PolicyPage.css';
import './SettingsPage.css';

const modeTone: Record<Mode, Tone> = { allow: 'ok', confirm: 'warn', deny: 'danger' };

function ModeBadge({ mode }: { mode: Mode }) {
  return <Badge tone={modeTone[mode]}>{modeInfo[mode].label}</Badge>;
}

/** Settings, Policy: who may do what, as rules; the file itself behind "Edit as YAML". */
export function PolicyPage() {
  const policy = usePolicy();
  const header = (actions?: ReactNode) => (
    <PageHeader
      title={
        <>
          Policy <Tip id="policy" />
        </>
      }
      description="Who may do what. Every action is checked against these rules before it runs."
      actions={actions}
    />
  );
  if (policy.isError) {
    return (
      <main className="content policy-page">
        {header()}
        <p className="error" role="alert">
          {policy.error instanceof ApiError && policy.error.status === 404
            ? 'This hub keeps its configuration in files: upgrade every hub of the cluster to edit it here.'
            : `Could not load the policy: ${policy.error.message}`}
        </p>
      </main>
    );
  }
  if (!policy.data) {
    return (
      <main className="content policy-page">
        {header()}
        <p className="muted">Loading…</p>
      </main>
    );
  }
  return <PolicyEditor initial={policy.data.yaml} revision={policy.data.revision} header={header} />;
}

type Editing = { rule: Rule; isNew: boolean } | null;

function PolicyEditor({
  initial,
  revision,
  header,
}: {
  initial: string;
  revision: string;
  header: (actions: ReactNode) => ReactNode;
}) {
  const [source, setSource] = useState(initial);
  const [saved, setSaved] = useState(initial);
  const [view, setView] = useState<'form' | 'yaml'>('form');
  const [editing, setEditing] = useState<Editing>(null);
  const [problems, setProblems] = useState<AutomationProblem[]>([]);
  const [confirming, setConfirming] = useState(false);
  const [note, setNote] = useState('');
  const validate = useValidatePolicy();
  const save = useSavePolicy();
  const read = useMemo(() => readPolicy(source), [source]);
  const dirty = source !== saved;
  const yamlOnly = read.ok ? '' : read.reason;
  const shown = yamlOnly ? 'yaml' : view;

  useEffect(() => {
    if (!dirty) {
      return undefined;
    }
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault();
    };
    window.addEventListener('beforeunload', warn);
    return () => {
      window.removeEventListener('beforeunload', warn);
    };
  }, [dirty]);

  const change = (next: string) => {
    setSource(next);
    setProblems([]);
    setNote('');
    save.reset();
    validate.reset();
  };

  const startSave = () => {
    // Save stays enabled while the file is clean: a field being typed in
    // writes to the file only as this click takes the focus from it.
    if (!dirty) {
      setNote('No changes to save.');
      return;
    }
    setNote('');
    validate.mutate(source, {
      onSuccess: (v) => {
        setProblems(v.valid ? [] : v.problems);
        setConfirming(v.valid);
      },
    });
  };

  const saveProblems = problems.length > 0 ? problems : problemsOf(save.error);

  return (
    <main className="content policy-page">
      {header(
        <>
          <Button
            aria-pressed={shown === 'yaml'}
            disabled={yamlOnly !== ''}
            onClick={() => {
              setView(shown === 'yaml' ? 'form' : 'yaml');
            }}
          >
            {shown === 'yaml' ? 'Edit as rules' : 'Edit as YAML'}
          </Button>
          <Button variant="primary" disabled={validate.isPending || save.isPending} onClick={startSave}>
            {validate.isPending ? 'Checking…' : 'Save'}
          </Button>
        </>,
      )}

      <p className="muted small policy-state" aria-live="polite">
        {dirty ? 'Unsaved changes. Save checks them first and asks for your password.' : 'policy.yaml, as saved.'}
      </p>

      {yamlOnly && view === 'form' ? (
        <div className="notice" role="status">
          <strong>This policy opens as YAML only.</strong> {yamlOnly} Everything in it is kept; fix it here or edit it
          as YAML.
        </div>
      ) : null}
      {saveProblems.length > 0 ? (
        <div className="error-box" role="alert">
          <strong>The hub would refuse this policy</strong>
          <ProblemList problems={saveProblems} />
        </div>
      ) : null}
      {validate.isError ? (
        <div className="error-box" role="alert">
          Could not check the policy: {validate.error.message}
        </div>
      ) : null}
      {save.isError && problemsOf(save.error).length === 0 ? (
        <div className="error-box" role="alert">
          Not saved: {save.error.message}
        </div>
      ) : null}
      {note ? (
        <p className="ok-box" role="status">
          {note}
        </p>
      ) : null}

      {shown === 'yaml' ? (
        <label className="field">
          <span className="field-label">policy.yaml</span>
          <textarea
            className="doc-yaml"
            value={source}
            rows={Math.min(28, Math.max(12, source.split('\n').length + 2))}
            spellCheck={false}
            autoCapitalize="off"
            autoCorrect="off"
            wrap="off"
            aria-invalid={saveProblems.length > 0}
            placeholder="# Empty: the built-in defaults."
            onChange={(e) => {
              change(e.target.value);
            }}
          />
          <span className="muted small">
            {yamlOnly
              ? `The rules cannot show this yet: ${yamlOnly}`
              : 'The same file as the rules. Unknown keys, classes, modes or actor kinds are refused on save.'}
          </span>
        </label>
      ) : read.ok ? (
        <PolicyForm
          model={read.model}
          source={source}
          onChange={change}
          onEdit={(rule, isNew) => {
            setEditing({ rule, isNew });
          }}
        />
      ) : null}

      {editing && read.ok ? (
        <RuleSheet
          model={read.model}
          editing={editing}
          onClose={() => {
            setEditing(null);
          }}
          onApply={(rule) => {
            change(editing.isNew ? setRule(source, rule.who, rule.cls, rule.mode) : replaceRule(source, editing.rule, rule));
            setEditing(null);
          }}
          onRemove={() => {
            change(setRule(source, editing.rule.who, editing.rule.cls, null));
            setEditing(null);
          }}
        />
      ) : null}

      {confirming ? (
        <ConfirmDialog
          title="Save the policy?"
          actionClass="dangerous"
          confirmLabel="Save policy"
          pendingLabel="Saving…"
          pending={save.isPending}
          asksPassword
          error={save.isError && problemsOf(save.error).length === 0 ? save.error.message : undefined}
          onConfirm={() => {
            save.mutate(
              { yaml: source, revision },
              {
                onSuccess: () => {
                  setSaved(source);
                  setConfirming(false);
                  setNote('Saved. Every hub applies the new policy within seconds.');
                },
                onError: (err) => {
                  if (problemsOf(err).length > 0) {
                    setConfirming(false);
                  }
                },
              },
            );
          }}
          onClose={() => {
            setConfirming(false);
          }}
        >
          <p>
            It decides every action of every client, on every hub, from the moment it is applied. Saving is{' '}
            <code>config.import</code>, checked by the current policy and audited.
          </p>
        </ConfirmDialog>
      ) : null}
    </main>
  );
}

function PolicyForm({
  model,
  source,
  onChange,
  onEdit,
}: {
  model: PolicyModel;
  source: string;
  onChange: (next: string) => void;
  onEdit: (rule: Rule, isNew: boolean) => void;
}) {
  const defaults = builtInDefaults.filter((d) => decide(model, d.who as Exclude<Who, 'everyone'>, d.cls).by === 'default');
  return (
    <>
      <Section
        title="Rules"
        description="A client’s own rule wins over Everyone; with no rule, the built-in defaults apply."
        actions={
          <Button
            small
            onClick={() => {
              onEdit(firstFree(model), true);
            }}
          >
            Add rule
          </Button>
        }
      >
        <ul className="policy-rules" aria-label="Rules">
          {model.rules.map((r) => (
            <li key={`${r.who}/${r.cls}`}>
              <button
                type="button"
                className="policy-rule"
                aria-label={`${whoInfo[r.who].label}, ${classInfo[r.cls].label}: ${modeInfo[r.mode].label}. Edit`}
                onClick={() => {
                  onEdit(r, false);
                }}
              >
                <RuleText rule={r} />
                <ModeBadge mode={r.mode} />
                <span className="policy-chevron" aria-hidden="true">
                  ›
                </span>
              </button>
            </li>
          ))}
          {defaults.map((r) => (
            <li key={`default/${r.who}/${r.cls}`}>
              <button
                type="button"
                className="policy-rule policy-rule-default"
                aria-label={`Built-in default: ${whoInfo[r.who].label}, ${classInfo[r.cls].label}: ${modeInfo[r.mode].label}. Override`}
                onClick={() => {
                  onEdit(r, true);
                }}
              >
                <RuleText rule={r} builtIn />
                <ModeBadge mode={r.mode} />
                <span className="policy-chevron" aria-hidden="true">
                  ›
                </span>
              </button>
            </li>
          ))}
          <li className="policy-rule-rest muted small">Everything else: Allow.</li>
        </ul>
      </Section>

      <Grants model={model} source={source} onChange={onChange} />
      <ApprovalSettings model={model} source={source} onChange={onChange} />
      <TestRequest model={model} />
    </>
  );
}

function RuleText({ rule, builtIn = false }: { rule: Rule; builtIn?: boolean }) {
  return (
    <span className="policy-rule-text">
      <span className="policy-who">{whoInfo[rule.who].label}</span>
      <span className="policy-arrow" aria-hidden="true">
        →
      </span>
      <span className="policy-what">
        {classInfo[rule.cls].label} <span className="mono muted small">{rule.cls}</span>
      </span>
      {builtIn ? <span className="muted small policy-default-tag">Built-in default</span> : null}
    </span>
  );
}

/** A who and class without a rule yet, to start a new one from. */
function firstFree(m: PolicyModel): Rule {
  for (const who of everyWho) {
    for (const cls of [...classes].reverse()) {
      if (!m.rules.some((r) => r.who === who && r.cls === cls)) {
        return { who, cls, mode: 'confirm' };
      }
    }
  }
  return { who: 'everyone', cls: 'dangerous', mode: 'confirm' };
}

function RuleSheet({
  model,
  editing,
  onClose,
  onApply,
  onRemove,
}: {
  model: PolicyModel;
  editing: { rule: Rule; isNew: boolean };
  onClose: () => void;
  onApply: (rule: Rule) => void;
  onRemove: () => void;
}) {
  const [rule, setRuleState] = useState(editing.rule);
  const others = model.rules.filter((r) => editing.isNew || !(r.who === editing.rule.who && r.cls === editing.rule.cls));
  const clash = others.find((r) => r.who === rule.who && r.cls === rule.cls);
  const problem = ruleProblem({ ...model, rules: others }, rule);
  const set = (patch: Partial<Rule>) => {
    setRuleState({ ...rule, ...patch });
  };

  return (
    <Sheet
      title={editing.isNew ? 'Add a rule' : 'Edit rule'}
      description="Applies once you save the policy."
      onClose={onClose}
      footer={
        <>
          {!editing.isNew ? (
            <Button variant="ghost" className="policy-remove" onClick={onRemove}>
              Remove rule
            </Button>
          ) : null}
          <span className="sheet-foot-end">
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button
              variant="primary"
              disabled={problem !== ''}
              onClick={() => {
                onApply(rule);
              }}
            >
              {editing.isNew ? 'Add rule' : 'Apply'}
            </Button>
          </span>
        </>
      }
    >
      <label className="field">
        <span className="field-label">Who</span>
        <select
          value={rule.who}
          onChange={(e) => {
            set({ who: e.target.value as Who });
          }}
        >
          {everyWho.map((w) => (
            <option key={w} value={w}>
              {whoInfo[w].label}
            </option>
          ))}
        </select>
        <span className="muted small">{whoInfo[rule.who].hint}</span>
      </label>

      <fieldset className="policy-choice">
        <legend className="field-label">Can do</legend>
        {classes.map((c) => (
          <label key={c} className="policy-option">
            <input
              type="radio"
              name="policy-class"
              checked={rule.cls === c}
              onChange={() => {
                set({ cls: c });
              }}
            />
            <span>
              <span className="policy-option-title">
                {classInfo[c].label} <span className="mono muted small">{c}</span>
              </span>
              <span className="muted small">{classInfo[c].hint}</span>
            </span>
          </label>
        ))}
      </fieldset>

      <fieldset className="policy-choice">
        <legend className="field-label">Decision</legend>
        {modes.map((m) => (
          <label key={m} className="policy-option">
            <input
              type="radio"
              name="policy-mode"
              checked={rule.mode === m}
              onChange={() => {
                set({ mode: m });
              }}
            />
            <span>
              <span className="policy-option-title">
                {modeInfo[m].label} <span className="mono muted small">{m}</span>
              </span>
              <span className="muted small">{modeInfo[m].hint}</span>
            </span>
          </label>
        ))}
      </fieldset>

      {problem ? (
        <p className="error" role="alert">
          {problem}
        </p>
      ) : clash ? (
        <p className="muted small" role="status">
          {whoInfo[rule.who].label} already has a rule for {classInfo[rule.cls].label.toLowerCase()} (
          {modeInfo[clash.mode].label}): this one replaces it.
        </p>
      ) : null}
    </Sheet>
  );
}

/** dangerous_automations: the automations trusted with risky changes without approval. */
function Grants({ model, source, onChange }: { model: PolicyModel; source: string; onChange: (s: string) => void }) {
  const [id, setId] = useState('');
  const valid = /^[a-z0-9_-]+$/.test(id.trim());
  const add = () => {
    if (valid) {
      onChange(setGrant(source, id.trim(), true));
      setId('');
    }
  };
  return (
    <Section
      title="Trusted automations"
      description="These automations may take risky changes without anyone approving them, whatever the rules say."
    >
      {model.grants.length > 0 ? (
        <ul className="policy-chips" aria-label="Trusted automations">
          {model.grants.map((g) => (
            <li key={g} className="policy-chip">
              <span className="mono">{g}</span>
              <button
                type="button"
                className="btn btn-ghost btn-small icon-btn"
                aria-label={`Stop trusting ${g}`}
                onClick={() => {
                  onChange(setGrant(source, g, false));
                }}
              >
                ✕
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="muted small policy-none">None. Risky actions of automations follow the rules above.</p>
      )}
      <form
        className="policy-inline"
        onSubmit={(e) => {
          e.preventDefault();
          add();
        }}
      >
        <label className="field">
          <span className="sr-only">Automation id</span>
          <input
            type="text"
            className="mono"
            placeholder="automation-id"
            value={id}
            spellCheck={false}
            autoCapitalize="off"
            aria-invalid={id !== '' && !valid}
            onChange={(e) => {
              setId(e.target.value);
            }}
          />
          {id !== '' && !valid ? <span className="error small">Lowercase letters, digits, - and _.</span> : null}
        </label>
        <Button type="submit" disabled={!valid}>
          Trust
        </Button>
      </form>
    </Section>
  );
}

/** A text setting written to the file when it loses focus. */
function SettingField({
  label,
  hint,
  value,
  placeholder,
  mono = false,
  onCommit,
}: {
  label: string;
  hint: string;
  value: string;
  placeholder?: string;
  mono?: boolean;
  onCommit: (v: string) => void;
}) {
  const [draft, setDraft] = useState(value);
  const [seen, setSeen] = useState(value);
  if (seen !== value) {
    setSeen(value);
    setDraft(value);
  }
  return (
    <label className="field">
      <span className="field-label">{label}</span>
      <input
        type="text"
        className={mono ? 'mono' : undefined}
        value={draft}
        placeholder={placeholder}
        spellCheck={false}
        autoCapitalize="off"
        onChange={(e) => {
          setDraft(e.target.value);
        }}
        onBlur={() => {
          if (draft.trim() !== value) {
            onCommit(draft);
          }
        }}
      />
      <span className="muted small">{hint}</span>
    </label>
  );
}

function ApprovalSettings({ model, source, onChange }: { model: PolicyModel; source: string; onChange: (s: string) => void }) {
  return (
    <Section title="Approvals" description="What happens to an action that needs approval.">
      <div className="policy-settings">
        <SettingField
          label="Wait for an answer"
          hint="Then it is denied. Empty: 10m."
          placeholder="10m"
          value={model.approvalTimeout}
          mono
          onCommit={(v) => {
            onChange(setApprovalTimeout(source, v));
          }}
        />
        <SettingField
          label="Send to channel"
          hint="A notification channel, with a link that approves or denies. Empty: none."
          value={model.notifyChannel}
          onCommit={(v) => {
            onChange(setNotify(source, 'channel', v));
          }}
        />
        <SettingField
          label="Link address"
          hint="This UI as your phone reaches it. Empty: the hub’s own address."
          placeholder="https://hearth.lan:8443"
          value={model.notifyUrl}
          mono
          onCommit={(v) => {
            onChange(setNotify(source, 'url', v));
          }}
        />
      </div>
    </Section>
  );
}

const byWords: Record<DecidedBy, (who: string) => string> = {
  grant: () => 'This automation is trusted with risky changes.',
  rule: (who) => `The rule for ${who}.`,
  everyone: () => 'The rule for Everyone.',
  default: () => 'The built-in default.',
  'allow-default': () => 'No rule says otherwise.',
};

/** Asks the rules as written here what they decide: the action table and token scopes still apply on the hub. */
function TestRequest({ model }: { model: PolicyModel }) {
  const [who, setWho] = useState<Exclude<Who, 'everyone'>>('automation');
  const [cls, setCls] = useState<PolicyClass>('dangerous');
  const [id, setId] = useState('');
  const d = decide(model, who, cls, who === 'automation' ? id.trim() : '');
  return (
    <Section title="Test a request" description="What these rules, as edited here, decide for one client and kind of action.">
      <div className="policy-test">
        <label className="field">
          <span className="field-label">Who</span>
          <select
            value={who}
            onChange={(e) => {
              setWho(e.target.value as Exclude<Who, 'everyone'>);
            }}
          >
            {actorKinds.map((w) => (
              <option key={w} value={w}>
                {whoInfo[w].label}
              </option>
            ))}
          </select>
        </label>
        {who === 'automation' ? (
          <label className="field">
            <span className="field-label">Automation id</span>
            <input
              type="text"
              className="mono"
              placeholder="optional"
              value={id}
              spellCheck={false}
              autoCapitalize="off"
              onChange={(e) => {
                setId(e.target.value);
              }}
            />
          </label>
        ) : null}
        <label className="field">
          <span className="field-label">Wants to</span>
          <select
            value={cls}
            onChange={(e) => {
              setCls(e.target.value as PolicyClass);
            }}
          >
            {classes.map((c) => (
              <option key={c} value={c}>
                {classInfo[c].label}
              </option>
            ))}
          </select>
        </label>
      </div>
      <p className="policy-verdict" role="status" aria-live="polite">
        <ModeBadge mode={d.mode} />
        <span className="small">
          {byWords[d.by](whoInfo[who].label)} The hub still checks that this client may take the action at all.
        </span>
      </p>
    </Section>
  );
}
