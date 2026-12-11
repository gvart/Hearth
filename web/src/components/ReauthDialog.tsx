import { useMutation } from '@tanstack/react-query';
import { useState } from 'react';
import { reauthenticate, settleReauthPrompt, useReauthPrompt, useRememberReauth } from '../api/reauth.ts';
import { reauthErrorText } from '../pageerror.ts';
import { Modal } from './Modal.tsx';
import { reauthCheck } from './reauthcheck.ts';
import { ExpandableSection } from './ui/index.tsx';

/**
 * Asks for the admin password before a sensitive action, whenever one waits
 * for it (see useWithReauth). Rendered once, by the Shell.
 */
export function ReauthHost() {
  const pending = useReauthPrompt();
  return pending ? <ReauthDialog key="reauth" /> : null;
}

function ReauthDialog() {
  const [password, setPassword] = useState('');
  const remember = useRememberReauth();
  const check = useMutation({
    ...reauthCheck(() => reauthenticate(password)),
    onSuccess: (r) => {
      remember(r);
      settleReauthPrompt(true);
    },
    onError: (err) => {
      // Only a wrong password is typed again: one the cluster could not check is kept for a retry.
      if (reauthErrorText(err).wrong) {
        setPassword('');
      }
    },
  });
  const failure = check.isError ? reauthErrorText(check.error) : undefined;
  const wrong = failure?.wrong === true;

  return (
    <Modal
      className="dialog"
      labelledBy="reauth-title"
      onClose={() => {
        if (!check.isSuccess) {
          settleReauthPrompt(false);
        }
      }}
    >
      <header className="dialog-head">
        <h2 id="reauth-title">Confirm it is you</h2>
      </header>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          check.mutate();
        }}
      >
        <p className="muted small">
          This action is sensitive: enter the admin password again. It covers sensitive actions for the next five
          minutes, in this session only.
        </p>
        <label className="field">
          Admin password
          <input
            type="password"
            autoComplete="current-password"
            autoFocus
            required
            value={password}
            aria-invalid={wrong}
            onChange={(e) => {
              setPassword(e.target.value);
            }}
          />
        </label>
        {failure ? (
          <div role="alert">
            <p className="error">
              {failure.text}
              {failure.raw !== undefined ? (
                <>
                  {' '}
                  See <a href="#/cluster">Cluster</a>.
                </>
              ) : null}
            </p>
            {failure.raw !== undefined ? (
              <ExpandableSection header="Show details">
                <pre className="mono small">{failure.raw}</pre>
              </ExpandableSection>
            ) : null}
          </div>
        ) : null}
        <div className="form-actions">
          <button
            className="btn btn-ghost"
            type="button"
            onClick={() => {
              settleReauthPrompt(false);
            }}
          >
            Cancel
          </button>
          <button className="btn btn-primary" type="submit" disabled={check.isPending || password === ''}>
            {check.isPending ? 'Checking…' : 'Confirm'}
          </button>
        </div>
      </form>
    </Modal>
  );
}
