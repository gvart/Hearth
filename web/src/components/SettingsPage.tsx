import { useState } from 'react';
import type { AutomationProblem } from '../api/automations.ts';
import { useChangePassword, useDownloadBackup } from '../api/admin.ts';
import { ApiError } from '../api/client.ts';
import { useSession, useTailscaleInfo, useTlsInfo } from '../api/hooks.ts';
import { relativeTime } from '../format.ts';
import { fullDate } from '../time.ts';
import { classLabel, classTone } from '../actionclass.ts';
import { chooseTheme, themeChoices, useThemeChoice } from '../theme.ts';
import { AISettingsCard } from './AISettings.tsx';
import { DashboardTokens } from './DashboardTokens.tsx';
import { McpTokens } from './McpTokens.tsx';
import { PendingTokens } from './PendingTokens.tsx';
import { PolicyPage } from './PolicyPage.tsx';
import { TelemetryCard } from './TelemetryPrompt.tsx';
import { Tip } from './Tip.tsx';
import { Modal } from './Modal.tsx';
import './PanelsPage.css';
import './SettingsPage.css';
import { Button, Form, FormField, KeyValuePairs, PageHeader } from './ui/index.tsx';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';

export type SettingsSection = 'settings' | 'access' | 'policy' | 'backup' | 'ai';

const sections: Record<SettingsSection, { title: string; lead: string }> = {
  settings: { title: 'General', lead: 'How this browser shows Hearth, which hub it talks to, and what the hub shares.' },
  access: {
    title: 'Access & tokens',
    lead: 'Who and what may sign in to the hub: the admin password, enrollment tokens not used yet, the tokens of MCP clients and the read-only tokens of dashboards.',
  },
  policy: { title: 'Policy', lead: 'What every action is checked against before it runs.' },
  backup: {
    title: 'Backup',
    lead: 'The hub’s CA, database and configuration as one encrypted archive, to download now or restore on a new hub host with hearth restore.',
  },
  ai: { title: 'AI', lead: 'The language model that explains what is wrong with a device. Off until you set one up.' },
};

/** One page of the hub's own settings: what `hearth` does on the hub host, behind your session. */
export function SettingsPage({ section }: { section: SettingsSection }) {
  if (section === 'policy') {
    return <PolicyPage />;
  }
  const { title, lead } = sections[section];
  return (
    <main className="content">
      <PageHeader title={title} info={section} description={lead} />
      <div className="settings">
        {section === 'settings' ? (
          <>
            <AppearanceCard />
            <HubCard />
            <TailscaleCard />
            <TelemetryCard />
          </>
        ) : section === 'access' ? (
          <>
            <PasswordCard />
            <PendingTokens />
            <McpTokens />
            <DashboardTokens />
          </>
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
      <KeyValuePairs
        label="This hub"
        items={[
          { label: 'Version', value: session.data?.version },
          { label: 'Signed in as', value: session.data?.user },
          {
            label: 'Session ends',
            value: session.data ? (
              <span title={fullDate(session.data.expires_at)}>{relativeTime(session.data.expires_at, session.dataUpdatedAt)}</span>
            ) : undefined,
          },
          { label: 'HTTPS port', value: tls.data?.port },
          { label: 'Certificate for', value: tls.data?.hosts.join(', ') },
          { label: 'CA fingerprint', value: tls.data ? <span className="mono">{tls.data.ca_fingerprint}</span> : undefined },
        ]}
      />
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
          <KeyValuePairs
            label="Tailscale"
            items={[
              {
                label: 'Status',
                value: d.state === 'running' ? 'On the tailnet' : d.state === 'starting' ? 'Connecting…' : 'Not connected',
              },
              { label: 'Node name', value: d.hostname },
              {
                label: 'Tailnet URL',
                value: d.url ? (
                  <a className="mono" href={d.url}>
                    {d.url}
                  </a>
                ) : undefined,
              },
              { label: 'Agent address', value: d.agent_url ? <span className="mono">{d.agent_url}</span> : undefined },
              { label: 'Tailnet IPs', value: d.ips?.length ? <span className="mono">{d.ips.join(', ')}</span> : undefined },
              { label: 'Cluster address', value: d.cluster_address ? <span className="mono">{d.cluster_address}</span> : undefined },
            ]}
          />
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

/** Downloads an encrypted backup, as `hearth backup` writes it. */
function BackupCard() {
  const [open, setOpen] = useState(false);
  return (
    <section className="panel-card" aria-labelledby="backup-title">
      <div className="panel-card-head">
        <h2 id="backup-title">Backup</h2>
        <div className="row-actions">
          <Button
            small
            onClick={() => {
              setOpen(true);
            }}
          >
            Download backup…
          </Button>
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
        <Form
          label="Download a backup"
          error={download.isError ? download.error.message : undefined}
          onSubmit={() => {
            download.mutate(passphrase);
          }}
          secondaryActions={<Button onClick={onClose}>Cancel</Button>}
          actions={
            <Button
              variant="danger"
              type="submit"
              disabled={download.isPending}
              disabledReason={
                passphrase === ''
                  ? 'Choose a passphrase.'
                  : short
                    ? `The passphrase needs at least ${String(minPassphrase)} characters.`
                    : again !== passphrase
                      ? 'The two passphrases do not match.'
                      : undefined
              }
            >
              {download.isPending ? 'Writing…' : 'Download'}
            </Button>
          }
        >
          <section className="plan" aria-label="What this does">
            <div className="plan-head">
              <span className="muted small">What this does</span>
              <span className={`pill ${classTone('dangerous')}`}>{classLabel('dangerous')}</span>
            </div>
            <p>
              The hub writes an encrypted backup, with its CA private key and every credential it holds, and sends it to
              this browser. It is audited as <code>hub.backup</code> and asks for your password.
            </p>
          </section>
          <FormField
            label="Passphrase"
            constraintText={`At least ${String(minPassphrase)} characters. Without it the backup cannot be restored.`}
          >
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
          </FormField>
          <FormField label="Repeat the passphrase" error={mismatch ? 'The passphrases do not match.' : undefined}>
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
          </FormField>
          {download.isPending ? (
            <p className="muted small" role="status">
              Writing the backup. If policy holds this action, approve it on the Approvals page.
            </p>
          ) : null}
        </Form>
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
  // A password half typed is not kept as a draft: leaving asks, then forgets it.
  const typed = current !== '' || next !== '' || again !== '';
  const leaveGuard = useLeaveGuard(typed && !change.isPending && !change.isSuccess, () => undefined, false);

  return (
    <section className="panel-card" aria-labelledby="password-title">
      {leaveGuard}
      <h2 id="password-title">Admin password</h2>
      <p className="muted small">
        Changing it signs out every session, this one too. A lost password is reset on the hub host with{' '}
        <code>hearth admin set-password</code>.
      </p>
      <Form
        label="Change the admin password"
        error={change.isError ? (wrong ? 'The current password is wrong.' : change.error.message) : undefined}
        onSubmit={() => {
          change.mutate({ current, next });
        }}
        actions={
          <Button
            type="submit"
            disabled={change.isPending}
            disabledReason={
              current === ''
                ? 'Enter the current password.'
                : next.length < 8
                  ? 'The new password needs at least 8 characters.'
                  : next !== again
                    ? 'The two new passwords do not match.'
                    : undefined
            }
          >
            {change.isPending ? 'Changing…' : 'Change password'}
          </Button>
        }
      >
        <FormField label="Current password">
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
        </FormField>
        <FormField label="New password" constraintText="At least 8 characters.">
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
        </FormField>
        <FormField
          label="Repeat the new password"
          error={mismatch ? 'The new passwords do not match.' : undefined}
        >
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
        </FormField>
      </Form>
    </section>
  );
}
