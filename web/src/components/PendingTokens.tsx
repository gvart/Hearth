import { useState } from 'react';
import type { PendingToken } from '../api/client.ts';
import { usePendingTokens, useRevokeToken } from '../api/hooks.ts';
import { relativeTime } from '../format.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Tip } from './Tip.tsx';
import { buttonClass } from './ui/classes.ts';
import { Alert, Button, Table, type TableColumn } from './ui/index.tsx';
import { addDeviceHash } from '../nav.ts';

/**
 * The enrollment tokens no device has used yet, as `hearth token list` shows
 * them, each with Revoke: the commands Add device made that wait for a device.
 */
export function PendingTokens() {
  const q = usePendingTokens();
  const [revoking, setRevoking] = useState<PendingToken | null>(null);
  // The list is read again every 15 s: its read time is the clock.
  const now = q.dataUpdatedAt;
  const list = q.data ?? [];
  const columns: TableColumn<PendingToken>[] = [
    {
      id: 'token',
      header: 'Token',
      sortingField: 'id',
      alwaysVisible: true,
      cell: (t) => (
        <span className="name-cell">
          <span className="mono">{t.id}</span>
          {t.hub ? (
            <span className="badge" title="A capable device that enrolls with it may become a hub">
              hub-eligible
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'name',
      header: 'Device name',
      sortingField: (t) => t.name ?? '',
      cell: (t) => t.name ?? <span className="muted">its hostname</span>,
    },
    {
      id: 'labels',
      header: 'Labels',
      cell: (t) => (
        <span className="mono small">
          {Object.entries(t.labels)
            .map(([k, v]) => `${k}=${v}`)
            .join(', ') || <span className="muted">—</span>}
        </span>
      ),
    },
    {
      id: 'expires',
      header: 'Expires',
      sortingField: 'expires_at',
      cell: (t) => <span title={t.expires_at}>{relativeTime(t.expires_at, now)}</span>,
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (t) => (
        <Button
          small
          aria-label={`Revoke token ${t.id}`}
          onClick={() => {
            setRevoking(t);
          }}
        >
          Revoke
        </Button>
      ),
    },
  ];
  return (
    <section className="settings-table" aria-label="Enrollment tokens">
      <p className="muted small">
        Each install command Add device makes holds a single-use token. Until a device uses it, it is listed here.
      </p>
      <Table
        label="Enrollment tokens"
        title={
          <>
            Enrollment tokens <Tip id="tokens" />
          </>
        }
        items={list}
        columns={columns}
        rowKey={(t) => t.id}
        defaultSort={{ id: 'expires', desc: false }}
        preferencesKey="pending-tokens"
        loading={q.isPending}
        error={
          q.isError ? (
            <Alert
              type="error"
              header="Could not load enrollment tokens"
              action={
                <Button
                  onClick={() => {
                    void q.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {q.error.message}
            </Alert>
          ) : undefined
        }
        empty={<p className="muted">None waiting for a device.</p>}
        actions={
          <a className={buttonClass('secondary', true)} href={addDeviceHash}>
            Add device
          </a>
        }
      />
      {revoking ? (
        <RevokeDialog
          token={revoking}
          onClose={() => {
            setRevoking(null);
          }}
        />
      ) : null}
    </section>
  );
}

function RevokeDialog({ token, onClose }: { token: PendingToken; onClose: () => void }) {
  const revoke = useRevokeToken();
  return (
    <ConfirmDialog
      title={`Revoke token ${token.id}`}
      actionClass="safe"
      confirmLabel="Revoke"
      pendingLabel="Revoking…"
      pending={revoke.isPending}
      error={revoke.isError ? revoke.error.message : undefined}
      done={revoke.isSuccess ? <>Revoked. No device can enroll with this token.</> : undefined}
      asksPassword={token.hub}
      typeToConfirm={token.id}
      onConfirm={() => {
        revoke.mutate(token);
      }}
      onClose={onClose}
    >
      <p>
        No device can enroll with <strong className="mono">{token.id}</strong> any more
        {token.hub ? ', so none can become a hub with it' : ''}. An install command that names it fails.
      </p>
    </ConfirmDialog>
  );
}
