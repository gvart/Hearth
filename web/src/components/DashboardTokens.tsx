import { useState } from 'react';
import type { CreatedDashboardToken, DashboardToken } from '../api/client.ts';
import { useCreateDashboardToken, useDashboardTokens, useRevokeDashboardToken, useShareOrigin } from '../api/hooks.ts';
import { homepageSnippet } from '../dashboard.ts';
import { formatDateTime } from '../format.ts';
import { linkExpiries } from '../panels.ts';
import { Command } from './AddDeviceDialog.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Modal } from './Modal.tsx';
import { Alert, Button, EmptyState, StatusIndicator, Table } from './ui/index.tsx';

const statusWords: Record<DashboardToken['status'], string> = { active: 'Active', expired: 'Expired', revoked: 'Revoked' };

/**
 * Read-only tokens for dashboards such as Homepage: each reads device counts
 * and states, and nothing else (docs/homepage.md). Listed on Settings, Access & tokens, beside the
 * MCP tokens.
 */
export function DashboardTokens() {
  const tokens = useDashboardTokens();
  const revoke = useRevokeDashboardToken();
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<DashboardToken | null>(null);
  const list = tokens.data ?? [];

  return (
    <section className="settings-table" aria-label="Dashboard tokens">
      <Table<DashboardToken>
        label="Dashboard tokens"
        description={
          <>
            For Homepage and other dashboards: a token reads device counts and states, and nothing else. Each read is
            decided by the hub&apos;s policy (the <code>dashboard</code> actor) and audited.
          </>
        }
        items={list}
        rowKey={(t) => t.id}
        loading={tokens.isPending}
        error={
          tokens.isError ? (
            <Alert
              type="error"
              header="Could not load tokens"
              action={<Button onClick={() => void tokens.refetch()}>Retry</Button>}
            >
              {tokens.error.message}
            </Alert>
          ) : undefined
        }
        filterText={(t) => t.name}
        filterPlaceholder="Find a token"
        preferencesKey="dashboard-tokens"
        defaultSort={{ id: 'created', desc: true }}
        actions={
          <Button
            onClick={() => {
              setCreating(true);
            }}
          >
            New token
          </Button>
        }
        empty={
          <EmptyState title="No tokens yet" action={
              <Button
                onClick={() => {
                  setCreating(true);
                }}
              >
                New token
              </Button>
            }>
            Create one when a dashboard such as Homepage should read the state of your devices.
          </EmptyState>
        }
        columns={[
          { id: 'name', header: 'Name', alwaysVisible: true, sortingField: 'name', cell: (t) => <strong>{t.name}</strong> },
          {
            id: 'status',
            header: 'Status',
            sortingField: 'status',
            cell: (t) => (
              <StatusIndicator type={t.status === 'active' ? 'success' : 'stopped'}>
                {statusWords[t.status]}
              </StatusIndicator>
            ),
          },
          {
            id: 'created',
            header: 'Created',
            sortingField: (t) => Date.parse(t.created_at),
            cell: (t) => <span className="small">{formatDateTime(t.created_at)}</span>,
          },
          {
            id: 'expires',
            header: 'Expires',
            sortingField: (t) => (t.expires_at ? Date.parse(t.expires_at) : Infinity),
            cell: (t) => <span className="small">{t.expires_at ? formatDateTime(t.expires_at) : 'Never'}</span>,
          },
          {
            id: 'actions',
            header: <span className="sr-only">Actions</span>,
            label: 'Actions',
            alwaysVisible: true,
            align: 'end',
            cell: (t) =>
              t.status === 'active' ? (
                <Button
                  small
                  aria-label={`Revoke ${t.name}`}
                  onClick={() => {
                    revoke.reset();
                    setRevoking(t);
                  }}
                >
                  Revoke
                </Button>
              ) : null,
          },
        ]}
      />
      {revoke.data && !revoking ? (
        <p className="notice small" role="status">
          Revoked: {revoke.data.message}.
        </p>
      ) : null}
      {creating ? (
        <CreateDialog
          onClose={() => {
            setCreating(false);
          }}
        />
      ) : null}
      {revoking ? (
        <ConfirmDialog
          title={`Revoke ${revoking.name}`}
          actionClass="safe"
          confirmLabel="Revoke token"
          pendingLabel="Revoking…"
          pending={revoke.isPending}
          error={revoke.isError ? revoke.error.message : undefined}
          typeToConfirm={revoking.name}
          onConfirm={() => {
            revoke.mutate(revoking.id, {
              onSuccess: () => {
                setRevoking(null);
              },
            });
          }}
          onClose={() => {
            setRevoking(null);
          }}
        >
          <p>
            The dashboard that uses this token stops reading your devices at once. A revoked token cannot be
            brought back: create a new one and give it to the dashboard.
          </p>
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function CreateDialog({ onClose }: { onClose: () => void }) {
  const create = useCreateDashboardToken();
  const [name, setName] = useState('homepage');
  const [expiresIn, setExpiresIn] = useState('');
  const [created, setCreated] = useState<CreatedDashboardToken | null>(null);
  const origin = useShareOrigin();

  return (
    <Modal className="dialog dialog-wide" labelledBy="dashboard-token-title" onClose={onClose}>
      <h2 id="dashboard-token-title">New dashboard token</h2>
      {created ? (
        <>
          <div className="notice" role="status">
            <strong>Copy the token now: it is shown only this once.</strong>
            <span>It reads device counts and states. Revoke it when the dashboard no longer needs it.</span>
          </div>
          <Command label="Token" value={created.secret} />
          {origin ? <Command label="Homepage services.yaml" value={homepageSnippet(origin, created.secret)} /> : null}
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
            create.mutate({ name, expiresIn }, { onSuccess: setCreated });
          }}
        >
          <label className="field">
            Name
            <input
              value={name}
              maxLength={100}
              required
              onChange={(e) => {
                setName(e.target.value);
              }}
            />
          </label>
          <label className="field">
            Token lasts
            <select
              value={expiresIn}
              onChange={(e) => {
                setExpiresIn(e.target.value);
              }}
            >
              {linkExpiries.map((x) => (
                <option key={x.value} value={x.value}>
                  {x.label}
                </option>
              ))}
            </select>
          </label>
          {create.isError ? (
            <p className="error" role="alert">
              {create.error.message}
            </p>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-ghost" type="button" onClick={onClose}>
              Cancel
            </button>
            <button className="btn btn-primary" type="submit" disabled={create.isPending}>
              Create token
            </button>
          </div>
        </form>
      )}
    </Modal>
  );
}
