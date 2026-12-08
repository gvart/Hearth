import { useEffect, useState, type SubmitEvent } from 'react';
import { ApiError } from '../api/client.ts';
import { useLogin, useSignOutNotice } from '../api/hooks.ts';
import { useSetup } from '../api/setup.ts';
import { setPasswordCommand } from '../firstrun.ts';
import { Command } from './AddDeviceDialog.tsx';
import { Logo } from './Logo.tsx';
import { Alert, Button } from './ui/index.tsx';
import './Login.css';

export function Login() {
  const [password, setPassword] = useState('');
  const login = useLogin();
  const signedOut = useSignOutNotice().data;
  const setup = useSetup();
  useEffect(() => {
    document.title = 'Sign in · Hearth';
  }, []);

  const submit = (e: SubmitEvent) => {
    e.preventDefault();
    login.mutate(password);
  };

  const err = login.error;
  // Known before any attempt when the hub says so; a refused attempt says it too, unless the hub has
  // answered since that a password is set.
  const notSet =
    setup.data !== undefined
      ? !setup.data.password_set
      : err instanceof ApiError && err.code === 'password_not_set';

  return (
    <main className="login">
      <form className="login-card" onSubmit={submit}>
        <div className="login-brand">
          <Logo size={36} />
          <h1>Hearth</h1>
        </div>
        <p className="muted">{notSet ? 'Set an admin password to start.' : 'Sign in to your homelab.'}</p>
        {signedOut ? (
          <p className="notice small" role="status">
            Signed out: {signedOut}.
          </p>
        ) : null}
        {notSet ? (
          <>
            <Alert type="warning" header="No admin password yet">
              <p>Run this on the hub host, then come back here to sign in.</p>
              <Command label="On the hub host" value={setPasswordCommand(setup.data?.data_dir)} />
              <p className="muted small">
                Or restart the hub with <code>HEARTH_ADMIN_PASSWORD</code> set.
              </p>
            </Alert>
            <Button
              variant="primary"
              disabled={setup.isFetching}
              onClick={() => {
                login.reset();
                void setup.refetch();
              }}
            >
              {setup.isFetching ? 'Checking…' : 'I set it: check again'}
            </Button>
          </>
        ) : (
          <>
            <label className="field">
              <span>Admin password</span>
              <input
                type="password"
                autoComplete="current-password"
                autoFocus
                required
                value={password}
                onChange={(e) => {
                  setPassword(e.target.value);
                }}
                aria-invalid={err instanceof ApiError && err.code === 'bad_credentials'}
              />
            </label>
            {err ? (
              <p className="error" role="alert">
                {err instanceof ApiError
                  ? err.code === 'bad_credentials'
                    ? 'Wrong password.'
                    : err.message
                  : 'Cannot reach the hub. Try again in a moment.'}
              </p>
            ) : null}
            <Button
              variant="primary"
              type="submit"
              disabled={login.isPending}
              disabledReason={password === '' ? 'Enter the admin password' : undefined}
            >
              {login.isPending ? 'Signing in…' : 'Sign in'}
            </Button>
          </>
        )}
      </form>
    </main>
  );
}
