import { useEffect, useRef, useState } from 'react';
import type { CreateTokenOptions, Device, NetworkHost } from '../api/client.ts';
import { useCreateToken, useDevices } from '../api/hooks.ts';
import { suggestedName } from '../devices.ts';
import { displayName } from '../format.ts';
import { deviceHash } from '../nav.ts';
import { Modal } from './Modal.tsx';
import { QrCode } from './QrCode.tsx';
import { Button } from './ui/index.tsx';
import './AddDeviceDialog.css';
import './SettingsPage.css';

const ttls = [
  { value: '15m', label: '15 minutes' },
  { value: '1h', label: '1 hour' },
  { value: '6h', label: '6 hours' },
  { value: '24h', label: '24 hours' },
];

/** How the device gets Hearth: a command in its terminal, or the app on a phone. */
const methods = [
  { id: 'unix', label: 'Linux or macOS', hint: 'One command in a terminal' },
  { id: 'windows', label: 'Windows', hint: 'One command in PowerShell' },
  { id: 'phone', label: 'Phone', hint: 'Scan a QR code with the Hearth app' },
] as const;

type Method = (typeof methods)[number]['id'];

/** Where the unused tokens are listed and revoked. */
export const tokensHash = '#/settings/access';

interface Label {
  key: string;
  value: string;
}

/** The labels to send: rows with a key, trimmed. */
function labelsOf(rows: Label[]): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const r of rows) {
    if (r.key.trim() !== '') {
      out[r.key.trim()] = r.value.trim();
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

interface Props {
  /** The discovered host the device is added for, if any: the dialog is prefilled for it. */
  host?: NetworkHost;
  onClose: () => void;
}

/**
 * Adds a device in two steps: pick how it gets Hearth, then create the command. Opening the dialog
 * changes nothing: the single-use token is made only when you ask for the command. Then it waits
 * for the device and says when it joined.
 */
export function AddDeviceDialog({ host, onClose }: Props) {
  const create = useCreateToken();
  const devices = useDevices();
  const [method, setMethod] = useState<Method>('unix');
  const [name, setName] = useState(() => (host ? suggestedName(host) : ''));
  const [hub, setHub] = useState(false);
  const [ttl, setTtl] = useState('15m');
  const [labels, setLabels] = useState<Label[]>([]);
  // The devices there when the token was made: one not among them is the one that joined.
  const [baseline, setBaseline] = useState<Set<string>>();

  const tok = create.data;
  const sent = create.variables;
  const joined: Device | undefined = tok && baseline ? devices.data?.find((d) => !baseline.has(d.id)) : undefined;
  const canHub = method === 'unix';

  const make = () => {
    const opts: CreateTokenOptions = {
      ttl,
      labels: labelsOf(labels),
      name: name.trim() === '' ? undefined : name.trim(),
      hub: canHub && hub,
    };
    setBaseline(new Set((devices.data ?? []).map((d) => d.id)));
    create.mutate(opts);
  };
  const startOver = () => {
    create.reset();
    setBaseline(undefined);
  };
  const show = (d: Device) => {
    onClose();
    window.location.hash = deviceHash(d.id);
  };

  return (
    <Modal className="dialog add-device" labelledBy="add-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="add-title">{host ? `Add ${host.hostname || host.ip}` : 'Add a device'}</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>

      {!tok ? (
        <form
          className="add-step"
          onSubmit={(e) => {
            e.preventDefault();
            make();
          }}
        >
          <p className="muted">
            Hearth runs a small agent on {host ? <>the device at {host.ip}</> : 'the device'}. It dials out to this hub,
            so nothing on the device listens.
          </p>
          <fieldset className="methods">
            <legend className="field-label">What is the device?</legend>
            {methods.map((m) => (
              <label key={m.id} className="method">
                <input
                  type="radio"
                  name="method"
                  value={m.id}
                  checked={method === m.id}
                  onChange={() => {
                    setMethod(m.id);
                  }}
                />
                <span>
                  <strong>{m.label}</strong>
                  <span className="muted small">{m.hint}</span>
                </span>
              </label>
            ))}
          </fieldset>

          {canHub ? (
            <label className="hub-opt">
              <input
                type="checkbox"
                checked={hub}
                onChange={(e) => {
                  setHub(e.target.checked);
                }}
              />
              <span>
                <strong>This device may become a hub</strong>
                <span className="muted small">
                  It then keeps a copy of the hub&apos;s data, so the lab survives this hub going away. For an always-on
                  64-bit Linux device; asks for your password.
                </span>
              </span>
            </label>
          ) : null}

          <details className="enroll-options" open={host !== undefined}>
            <summary>Name, expiry and labels</summary>
            <label className="field">
              Device name
              <input
                value={name}
                maxLength={63}
                pattern="\s*[A-Za-z0-9][A-Za-z0-9._\-]*\s*"
                title="Letters, digits, ., - or _, starting with a letter or digit"
                placeholder="its hostname"
                onChange={(e) => {
                  setName(e.target.value);
                }}
              />
            </label>
            <label className="field">
              Command works for
              <select
                value={ttl}
                onChange={(e) => {
                  setTtl(e.target.value);
                }}
              >
                {ttls.map((t) => (
                  <option key={t.value} value={t.value}>
                    {t.label}
                  </option>
                ))}
              </select>
            </label>
            <fieldset className="field label-rows">
              <legend>Labels the device gets on enrollment</legend>
              {labels.map((l, i) => (
                <div key={i} className="label-row">
                  <input
                    aria-label="Label key"
                    placeholder="key, e.g. room"
                    value={l.key}
                    onChange={(e) => {
                      setLabels(labels.map((x, j) => (j === i ? { ...x, key: e.target.value } : x)));
                    }}
                  />
                  <input
                    aria-label="Label value"
                    placeholder="value"
                    value={l.value}
                    onChange={(e) => {
                      setLabels(labels.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)));
                    }}
                  />
                  <button
                    className="btn btn-ghost btn-small"
                    type="button"
                    aria-label="Remove label"
                    onClick={() => {
                      setLabels(labels.filter((_, j) => j !== i));
                    }}
                  >
                    ✕
                  </button>
                </div>
              ))}
              <button
                className="btn btn-small"
                type="button"
                onClick={() => {
                  setLabels([...labels, { key: '', value: '' }]);
                }}
              >
                Add label
              </button>
            </fieldset>
          </details>

          {create.isError ? (
            <div className="error-box" role="alert">
              <p>Could not create the command: {create.error.message}</p>
              {sent?.hub ? (
                <p className="muted small">
                  Untick &ldquo;This device may become a hub&rdquo; to add it as a device only.
                </p>
              ) : null}
            </div>
          ) : null}

          <div className="add-foot">
            <a className="small muted" href={tokensHash} onClick={onClose}>
              Unused commands and tokens
            </a>
            <Button variant="primary" type="submit" disabled={create.isPending} autoFocus>
              {create.isPending ? 'Creating…' : method === 'phone' ? 'Create QR code' : 'Create install command'}
            </Button>
          </div>
        </form>
      ) : (
        <div className="add-step">
          {joined ? null : method === 'phone' ? (
            <EnrollQr key={tok.token} uri={tok.enroll_uri} expiresAt={tok.expires_at} />
          ) : method === 'windows' ? (
            <>
              <p className="muted">Run this in PowerShell, opened with Run as administrator.</p>
              <Command label="Install and join" value={tok.install_command_windows} />
            </>
          ) : (
            <>
              <p className="muted">Run this on the device. It installs the agent, enrolls it and starts it.</p>
              <Command label="Install and join" value={tok.install_command} />
              <details className="alt">
                <summary>Hearth already installed, or no root?</summary>
                <Command label="Join only" value={tok.join_command} />
              </details>
            </>
          )}
          {joined ? null : (
            <p className="muted small">
              Works once ·{' '}
              {sent?.name ? (
                <>
                  joins as <strong>{sent.name}</strong> ·{' '}
                </>
              ) : null}
              {sent?.hub ? <>may become a hub · </> : null}until{' '}
              {new Date(tok.expires_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}
            </p>
          )}

          <div className={`waiting${joined ? ' waiting-done' : ''}`} aria-live="polite">
            {joined ? (
              <>
                <span className="dot dot-online" aria-hidden="true" />
                <span className="waiting-text">
                  <strong>{displayName(joined)}</strong>
                  <span className="muted small">joined and reports to this hub.</span>
                </span>
                <Button
                  variant="primary"
                  onClick={() => {
                    show(joined);
                  }}
                >
                  View device
                </Button>
              </>
            ) : (
              <>
                <span className="pulse" aria-hidden="true" />
                <span className="waiting-text">
                  Waiting for the device…{' '}
                  <span className="muted small">It shows up here seconds after the command finishes.</span>
                </span>
              </>
            )}
          </div>
          <div className="add-foot">
            {joined ? (
              <Button variant="ghost" onClick={startOver}>
                Add another device
              </Button>
            ) : (
              <Button variant="ghost" onClick={startOver}>
                ← Change options
              </Button>
            )}
            <Button onClick={onClose}>{joined ? 'Done' : 'Close'}</Button>
          </div>
        </div>
      )}
    </Modal>
  );
}

/**
 * The token's hearth://enroll link as a QR code, for the Hearth app on a phone (#79). It holds the
 * token, so it goes once the token is used (the dialog then shows the device) or expired. Keyed on the token.
 */
function EnrollQr({ uri, expiresAt }: { uri: string; expiresAt: string }) {
  const [expired, setExpired] = useState(() => Date.parse(expiresAt) <= Date.now());
  useEffect(() => {
    const t = setTimeout(
      () => {
        setExpired(true);
      },
      Math.max(0, Date.parse(expiresAt) - Date.now()),
    );
    return () => {
      clearTimeout(t);
    };
  }, [expiresAt]);

  if (expired) {
    return <p className="qr-wrap muted small">The code expired: change options to create a new one.</p>;
  }
  return (
    <figure className="qr-wrap add-qr">
      <QrCode value={uri} label="QR code of the enrollment link" />
      <figcaption className="muted small">Scan with the Hearth app. The code holds a single-use token.</figcaption>
    </figure>
  );
}

type CopyState = 'idle' | 'copied' | 'selected';

const copyLabels: Record<CopyState, string> = {
  idle: 'Copy',
  copied: 'Copied',
  selected: 'Press Ctrl/⌘+C',
};

export function Command({ label, value }: { label: string; value: string }) {
  const [state, setState] = useState<CopyState>('idle');
  const pre = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (state === 'idle') {
      return;
    }
    const t = setTimeout(() => {
      setState('idle');
    }, 2500);
    return () => {
      clearTimeout(t);
    };
  }, [state]);

  // The clipboard API needs a secure context; the hub UI is often plain HTTP
  // on the LAN, so fall back to selecting the text for a manual copy.
  const selectText = () => {
    if (pre.current) {
      window.getSelection()?.selectAllChildren(pre.current);
      setState('selected');
    }
  };
  const copy = () => {
    if (!window.isSecureContext) {
      selectText();
      return;
    }
    navigator.clipboard.writeText(value).then(() => {
      setState('copied');
    }, selectText);
  };

  return (
    <div className="command">
      <div className="command-head">
        <span className="small muted">{label}</span>
        <button className="btn btn-small" type="button" onClick={copy}>
          {copyLabels[state]}
        </button>
      </div>
      <pre ref={pre} className="mono" tabIndex={0}>
        {value}
      </pre>
    </div>
  );
}
