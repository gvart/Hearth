import { useState, type ReactNode } from 'react';
import type { AutomationProblem } from '../api/automations.ts';
import {
  problemsOf,
  useChangePassword,
  useDownloadBackup,
  usePolicy,
  useSavePolicy,
  useValidatePolicy,
  type Validation,
} from '../api/admin.ts';
import { ApiError } from '../api/client.ts';
import { useSession, useTailscaleInfo, useTlsInfo } from '../api/hooks.ts';
import { formatDateTime } from '../format.ts';
import { chooseTheme, themeChoices, useThemeChoice } from '../theme.ts';
import { AISettingsCard } from './AISettings.tsx';
import { McpTokens } from './McpTokens.tsx';
import { PendingTokens } from './PendingTokens.tsx';
import { Tip } from './Tip.tsx';
import { Modal } from './Modal.tsx';
import './PanelsPage.css';
import './SettingsPage.css';
import { PageHeader } from './ui/index.tsx';

export type SettingsSection = 'settings' | 'access' | 'policy' | 'backup' | 'ai';

const sections: Record<SettingsSection, { title: string; lead: string }> = {
  settings: { title: 'General', lead: 'How this browser shows Hearth, and which hub it talks to.' },
  access: {
    title: 'Access & tokens',
    lead: 'Who and what may sign in to the hub: the admin password, enrollment tokens not used yet and the tokens of MCP clients.',
  },
  policy: { title: 'Policy', lead: 'What every action is checked against before it runs.' },
  backup: { title: 'Backup', lead: 'The hub’s state as one encrypted archive.' },
  ai: { title: 'AI', lead: 'The language model that explains what is wrong with a device. Off until you set one up.' },
};

/** One page of the hub's own settings: what `hearth` does on the hub host, behind your session. */
export function SettingsPage({ section }: { section: SettingsSection }) {
  const { title, lead } = sections[section];
  return (
    <main className="content">
      <PageHeader
        title={
          <>
            {title} {section === 'policy' ? <Tip id="policy" /> : section === 'ai' ? <Tip id="ai" /> : null}
          </>
        }
        description={lead}
      />
      <div className="settings">
        {section === 'settings' ? (
          <>
            <AppearanceCard />
            <HubCard />
            <TailscaleCard />
          </>
        ) : section === 'access' ? (
          <>
            <PasswordCard />
            <PendingTokens />
            <McpTokens />
          </>
        ) : section === 'policy' ? (
          <PolicyCard />
        ) : section === 'ai' ? (
          <AISettingsCard />
        ) : (
          <BackupCard />
        )}
      </div>
    </main>
  );
}

/** Which hub this is and how the browser reaches it. */
function HubCard() {
  const session = useSession();
  const tls = useTlsInfo(true);
  return (
    <section className="panel-card" aria-labelledby="hub-title">
      <h2 id="hub-title">This hub</h2>
      <div>
        <Fact k="Version" v={session.data?.version} />
        <Fact k="Signed in as" v={session.data?.user} />
        <Fact k="Session ends" v={session.data ? formatDateTime(session.data.expires_at) : undefined} />
        <Fact k="HTTPS port" v={tls.data?.port} />
        <Fact k="Certificate for" v={tls.data?.hosts.join(', ')} />
        <Fact k="CA fingerprint" v={tls.data ? <span className="mono">{tls.data.ca_fingerprint}</span> : undefined} />
      </div>
      <p className="muted small">
        An enrollment token carries this fingerprint, and <code>hearth agent join</code> pins the hub CA by it. Compare
        it before you trust the hub’s CA certificate on a new machine.
      </p>
    </section>
  );
}

/** The hub's node on a tailnet: read-only, as flags on the hub set it. */
function TailscaleCard() {
  const ts = useTailscaleInfo();
  const d = ts.data;
  return (
    <section className="panel-card" aria-labelledby="tailscale-title">
      <h2 id="tailscale-title">
        Tailscale <Tip id="tailscale" />
      </h2>
      {ts.isError ? (
        <p className="error" role="alert">
          Could not load the Tailscale status: {ts.error.message}
        </p>
      ) : !d ? (
        <p className="muted small">Loading…</p>
      ) : !d.enabled ? (
        <p className="muted small">
          Off. Start the hub with <code>--tailscale</code> and an auth key in <code>HEARTH_TS_AUTHKEY</code> to reach it
          from anywhere on your tailnet.
        </p>
      ) : (
        <>
          <div>
            <Fact k="Status" v={d.state === 'running' ? 'On the tailnet' : d.state === 'starting' ? 'Connecting…' : 'Not connected'} />
            <Fact k="Node name" v={d.hostname} />
            <Fact
              k="Tailnet URL"
              v={
                d.url ? (
                  <a className="mono" href={d.url}>
                    {d.url}
                  </a>
                ) : undefined
              }
            />
            <Fact k="Agent address" v={d.agent_url ? <span className="mono">{d.agent_url}</span> : undefined} />
            <Fact k="Tailnet IPs" v={d.ips?.length ? <span className="mono">{d.ips.join(', ')}</span> : undefined} />
            <Fact
              k="Cluster address"
              v={d.cluster_address ? <span className="mono">{d.cluster_address}</span> : undefined}
            />
          </div>
          {d.error ? (
            <p className="error" role="alert">
              {d.error}
            </p>
          ) : null}
          {d.https_note ? (
            <p className="muted small">
              No tailnet HTTPS certificate ({d.https_note}), so the UI is at the hub CA’s port: turn on MagicDNS and
              HTTPS certificates in the Tailscale admin console and restart the hub for a URL every browser trusts.
            </p>
          ) : null}
        </>
      )}
    </section>
  );
}

function Fact({ k, v }: { k: string; v: ReactNode }) {
  return (
    <div className="kv">
      <span className="muted">{k}</span>
      <span>{v ?? '—'}</span>
    </div>
  );
}

/** Picks the theme, for this browser. */
function AppearanceCard() {
  const choice = useThemeChoice();
  return (
    <section className="panel-card" aria-labelledby="appearance-title">
      <div className="panel-card-head">
        <h2 id="appearance-title">Appearance</h2>
        <div className="range-picker theme-picker" role="group" aria-label="Theme">
          {themeChoices.map((t) => (
            <button
              key={t.id}
              type="button"
              className="range-option"
              aria-pressed={choice === t.id}
              onClick={() => {
                chooseTheme(t.id);
              }}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>
      <p className="muted small">
        {choice === 'system' ? 'Light or dark, as your system is set.' : `Always ${choice}.`} Remembered in this browser.
      </p>
    </section>
  );
}

export function ProblemList({ problems }: { problems: AutomationProblem[] }) {
  return (
    <ul className="problem-list">
      {problems.map((p) => (
        <li key={`${String(p.line)}:${p.message}`}>
          {p.line > 0 ? `Line ${String(p.line)}: ` : ''}
          {p.message}
        </li>
      ))}
    </ul>
  );
}

/** policy.yaml: read-only for anyone signed in, editable behind the password again. */
function PolicyCard() {
  const policy = usePolicy();
  const [editing, setEditing] = useState(false);
  return (
    <section className="panel-card" aria-labelledby="policy-title">
      <div className="panel-card-head">
        <h2 id="policy-title">Policy</h2>
        <div className="row-actions">
          <button
            className="btn btn-small"
            type="button"
            disabled={!policy.data}
            onClick={() => {
              setEditing(true);
            }}
          >
            Edit policy
          </button>
        </div>
      </div>
      <p className="muted small">
        <code>policy.yaml</code> decides every action: <code>allow</code>, hold for approval (<code>confirm</code>) or{' '}
        <code>deny</code>, per class and actor kind. Empty means the defaults: everything allowed, except dangerous
        actions of automations (denied) and of MCP clients (held).
      </p>
      {policy.isError ? (
        <p className="error" role="alert">
          {policy.error instanceof ApiError && policy.error.status === 404
            ? 'This hub keeps its configuration in files: upgrade every hub of the cluster to edit it here.'
            : `Could not load the policy: ${policy.error.message}`}
        </p>
      ) : policy.data ? (
        <label className="field">
          <span className="sr-only">policy.yaml</span>
          <textarea
            className="doc-yaml"
            readOnly
            value={policy.data.yaml || '# empty: the built-in defaults'}
            rows={Math.min(16, Math.max(4, policy.data.yaml.split('\n').length + 1))}
            wrap="off"
          />
        </label>
      ) : (
        <p className="muted small">Loading…</p>
      )}
      {editing && policy.data ? (
        <PolicyEditor
          initial={policy.data.yaml}
          revision={policy.data.revision}
          onClose={() => {
            setEditing(false);
          }}
        />
      ) : null}
    </section>
  );
}

function PolicyEditor({ initial, revision, onClose }: { initial: string; revision: string; onClose: () => void }) {
  const [yaml, setYaml] = useState(initial);
  const [checked, setChecked] = useState<Validation | null>(null);
  const [confirming, setConfirming] = useState(false);
  const validate = useValidatePolicy();
  const save = useSavePolicy();
  const problems = checked && !checked.valid ? checked.problems : problemsOf(save.error);

  return (
    <Modal className="dialog dialog-wide" labelledBy="policy-edit-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="policy-edit-title">Edit policy.yaml</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      {save.isSuccess ? (
        <>
          <div className="ok-box" role="status">
            Saved. Every hub applies the new policy within seconds.
          </div>
          <div className="form-actions">
            <button className="btn btn-primary" type="button" onClick={onClose}>
              Done
            </button>
          </div>
        </>
      ) : (
        <form
          className="form"
          onSubmit={(e) => {
            e.preventDefault();
            validate.mutate(yaml, {
              onSuccess: (v) => {
                setChecked(v);
                setConfirming(v.valid);
              },
            });
          }}
        >
          <label className="field">
            policy.yaml
            <textarea
              className="doc-yaml"
              value={yaml}
              rows={Math.min(24, Math.max(10, yaml.split('\n').length + 2))}
              spellCheck={false}
              autoCapitalize="off"
              autoCorrect="off"
              wrap="off"
              aria-invalid={problems.length > 0}
              onChange={(e) => {
                setYaml(e.target.value);
                setChecked(null);
                setConfirming(false);
                save.reset();
              }}
            />
          </label>
          <p className="muted small">
            Saving is <code>config.import</code>, a dangerous action: it is checked first, as a whole with the rest of
            the configuration, and asks for your password. A policy that would deny it to you here, or to the admin on
            the hub host, is refused.
          </p>
          {problems.length > 0 ? (
            <div className="error-box" role="alert">
              <strong>Not valid</strong>
              <ProblemList problems={problems} />
            </div>
          ) : null}
          {validate.isError ? (
            <p className="error" role="alert">
              {validate.error.message}
            </p>
          ) : null}
          {save.isError && problemsOf(save.error).length === 0 ? (
            <div className="error-box" role="alert">
              Not saved: {save.error.message}
            </div>
          ) : null}
          {confirming ? (
            <div className="notice" role="status">
              <strong>The policy is valid. Save it?</strong>
              <span>It decides every action of every client, on every hub, from the moment it is applied.</span>
              {save.isPending ? (
                <span className="muted small">Saving. If policy holds this for approval, approve it on the Approvals page.</span>
              ) : null}
              <div className="settings-actions">
                <button
                  className="btn btn-danger"
                  type="button"
                  disabled={save.isPending}
                  onClick={() => {
                    save.mutate({ yaml, revision });
                  }}
                >
                  {save.isPending ? 'Saving…' : 'Save policy'}
                </button>
                <button
                  className="btn btn-ghost"
                  type="button"
                  onClick={() => {
                    setConfirming(false);
                  }}
                >
                  Keep editing
                </button>
              </div>
            </div>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-ghost" type="button" onClick={onClose}>
              Cancel
            </button>
            <button className="btn btn-primary" type="submit" disabled={validate.isPending || confirming}>
              {validate.isPending ? 'Checking…' : 'Check and save…'}
            </button>
          </div>
        </form>
      )}
    </Modal>
  );
}

/** Downloads an encrypted backup, as `hearth backup` writes it. */
function BackupCard() {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel-card" aria-labelledby="backup-title">
      <div className="panel-card-head">
        <h2 id="backup-title">Backup</h2>
        <div className="row-actions">
          <button
            className="btn btn-small"
            type="button"
            onClick={() => {
              setOpen(true);
            }}
          >
            Download backup…
          </button>
        </div>
      </div>
      <p className="muted small">
        An encrypted archive of the hub&apos;s CA (its private key included), database and configuration, the file{' '}
        <code>hearth backup</code> writes. Restore it with <code>hearth restore</code> on a hub host.
      </p>
      {open ? (
        <BackupDialog
          onClose={() => {
            setOpen(false);
          }}
        />
      ) : null}
    </section>
  );
}

const minPassphrase = 12;

function BackupDialog({ onClose }: { onClose: () => void }) {
  const [passphrase, setPassphrase] = useState('');
  const [again, setAgain] = useState('');
  const download = useDownloadBackup();
  const mismatch = again !== '' && again !== passphrase;
  const short = passphrase.length > 0 && passphrase.length < minPassphrase;

  return (
    <Modal className="dialog" labelledBy="backup-dialog-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="backup-dialog-title">Download a backup</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      {download.isSuccess ? (
        <>
          <div className="ok-box" role="status">
            {download.data} is downloading. Keep it and its passphrase safe and apart: it holds the hub&apos;s CA key,
            and cannot be restored without the passphrase.
          </div>
          <div className="form-actions">
            <button className="btn btn-primary" type="button" onClick={onClose}>
              Done
            </button>
          </div>
        </>
      ) : (
        <form
          className="form"
          onSubmit={(e) => {
            e.preventDefault();
            download.mutate(passphrase);
          }}
        >
          <section className="plan" aria-label="What this does">
            <div className="plan-head">
              <span className="muted small">What this does</span>
              <span className="pill pill-bad">dangerous</span>
            </div>
            <p>
              The hub writes an encrypted backup, with its CA private key and every credential it holds, and sends it to
              this browser. It is audited as <code>hub.backup</code> and asks for your password.
            </p>
          </section>
          <label className="field">
            Passphrase
            <input
              type="password"
              autoComplete="new-password"
              required
              minLength={minPassphrase}
              value={passphrase}
              aria-invalid={short}
              onChange={(e) => {
                setPassphrase(e.target.value);
              }}
            />
            <span className="muted small">
              At least {minPassphrase} characters. Without it the backup cannot be restored.
            </span>
          </label>
          <label className="field">
            Repeat the passphrase
            <input
              type="password"
              autoComplete="new-password"
              required
              value={again}
              aria-invalid={mismatch}
              onChange={(e) => {
                setAgain(e.target.value);
              }}
            />
          </label>
          {mismatch ? <p className="error">The passphrases do not match.</p> : null}
          {download.isError ? (
            <div className="error-box" role="alert">
              {download.error.message}
            </div>
          ) : null}
          {download.isPending ? (
            <p className="muted small" role="status">
              Writing the backup. If policy holds this action, approve it on the Approvals page.
            </p>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-ghost" type="button" onClick={onClose}>
              Cancel
            </button>
            <button
              className="btn btn-danger"
              type="submit"
              disabled={download.isPending || short || passphrase === '' || again !== passphrase}
            >
              {download.isPending ? 'Writing…' : 'Download'}
            </button>
          </div>
        </form>
      )}
    </Modal>
  );
}

/** Changes the admin password, given the current one. */
function PasswordCard() {
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [again, setAgain] = useState('');
  const change = useChangePassword();
  const mismatch = again !== '' && again !== next;
  const wrong = change.error instanceof ApiError && change.error.code === 'reauth_failed';

  return (
    <section className="panel-card" aria-labelledby="password-title">
      <h2 id="password-title">Admin password</h2>
      <p className="muted small">
        Changing it signs out every session, this one too. A lost password is reset on the hub host with{' '}
        <code>hearth admin set-password</code>.
      </p>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          change.mutate({ current, next });
        }}
      >
        <label className="field">
          Current password
          <input
            type="password"
            autoComplete="current-password"
            required
            value={current}
            aria-invalid={wrong}
            onChange={(e) => {
              setCurrent(e.target.value);
            }}
          />
        </label>
        <label className="field">
          New password
          <input
            type="password"
            autoComplete="new-password"
            required
            minLength={8}
            value={next}
            onChange={(e) => {
              setNext(e.target.value);
            }}
          />
        </label>
        <label className="field">
          Repeat the new password
          <input
            type="password"
            autoComplete="new-password"
            required
            value={again}
            aria-invalid={mismatch}
            onChange={(e) => {
              setAgain(e.target.value);
            }}
          />
        </label>
        {mismatch ? <p className="error">The new passwords do not match.</p> : null}
        {change.isError ? (
          <p className="error" role="alert">
            {wrong ? 'The current password is wrong.' : change.error.message}
          </p>
        ) : null}
        <div className="settings-actions">
          <button
            className="btn btn-primary"
            type="submit"
            disabled={change.isPending || next.length < 8 || next !== again || current === ''}
          >
            {change.isPending ? 'Changing…' : 'Change password'}
          </button>
        </div>
      </form>
    </section>
  );
}
