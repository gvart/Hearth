import { useState, type SubmitEvent } from 'react';
import { ApiError } from '../api/client.ts';
import { useLogin, useSignOutNotice } from '../api/hooks.ts';
import { useSetup } from '../api/setup.ts';
import { Logo } from './Logo.tsx';
import { Alert, Button } from './ui/index.tsx';
import './Login.css';

export function Login() {
  const [password, setPassword] = useState('');
  const login = useLogin();
  const signedOut = useSignOutNotice().data;
  const setup = useSetup();

  const submit = (e: SubmitEvent) => {
    e.preventDefault();
    login.mutate(password);
  };

  const err = login.error;
  // Known before any attempt when the hub says so; a refused attempt says it too.
  const notSet = setup.data?.password_set === false || (err instanceof ApiError && err.code === 'password_not_set');

  return (
    <main className="login">
      <form className="login-card" onSubmit={submit}>
        <div className="login-brand">
          <Logo size={36} />
          <h1>Hearth</h1>
        </div>
        <p className="muted">Sign in to your homelab.</p>
        {signedOut ? (
          <p className="notice small" role="status">
            Signed out: {signedOut}.
          </p>
        ) : null}
        {notSet ? (
          <Alert type="warning" header="No admin password yet">
            <p>Set one on the hub host, then sign in:</p>
            <pre>
              <code>hearth admin set-password</code>
            </pre>
            <p className="muted small">
              Or restart the hub with <code>HEARTH_ADMIN_PASSWORD</code> set.
            </p>
            <Button
              small
              disabled={setup.isFetching}
              onClick={() => {
                void setup.refetch();
              }}
            >
              I set it: check again
            </Button>
          </Alert>
        ) : null}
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
        {err && !notSet ? (
          <p className="error" role="alert">
            {err instanceof ApiError && err.code === 'bad_credentials' ? 'Wrong password.' : err.message}
          </p>
        ) : null}
        <Button
          variant="primary"
          type="submit"
          disabled={login.isPending}
          disabledReason={
            notSet ? 'Set an admin password on the hub host first' : password === '' ? 'Enter the admin password' : undefined
          }
        >
          {login.isPending ? 'Signing in…' : 'Sign in'}
        </Button>
      </form>
    </main>
  );
}
