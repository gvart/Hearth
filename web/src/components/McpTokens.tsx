import { useState } from 'react';
import {
  useCreateMcpToken,
  useMcpTokens,
  useRevokeMcpToken,
  type CreatedMcpToken,
  type McpScope,
  type McpToken,
} from '../api/admin.ts';
import { useShareOrigin } from '../api/hooks.ts';
import { formatDateTime } from '../format.ts';
import { Command } from './AddDeviceDialog.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { classHint, classLabel, classTone } from '../actionclass.ts';
import { Modal } from './Modal.tsx';
import { Alert, Button, Form, FormField, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';

const scopes: { value: McpScope; label: string }[] = [
  { value: 'read', label: 'View only: list and read devices, metrics, plugins' },
  { value: 'safe', label: 'Safe: also restart services and run safe plugin commands' },
  { value: 'dangerous', label: 'Risky: also run commands and apply automations' },
];

/** The tokens of MCP clients, as `hearth mcp token` manages them (docs/mcp.md). */
export function McpTokens() {
  const tokens = useMcpTokens();
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<McpToken | null>(null);
  const list = tokens.data ?? [];

  const columns: TableColumn<McpToken>[] = [
    {
      id: 'status',
      header: 'Status',
      sortingField: (t) => (t.revoked_at ? 1 : 0),
      cell: (t) =>
        t.revoked_at ? <StatusIndicator type="stopped">Revoked</StatusIndicator> : <StatusIndicator type="success">Active</StatusIndicator>,
    },
    { id: 'name', header: 'Name', sortingField: 'name', alwaysVisible: true, cell: (t) => <strong className="mono">{t.name}</strong> },
    {
      id: 'scope',
      header: 'Scope',
      sortingField: 'scope',
      cell: (t) => (
        <span className={`pill ${classTone(t.scope)}`} title={classHint(t.scope)}>
          {classLabel(t.scope)}
        </span>
      ),
    },
    { id: 'created', header: 'Created', sortingField: 'created_at', cell: (t) => formatDateTime(t.created_at) },
    { id: 'revoked', header: 'Revoked', sortingField: (t) => t.revoked_at ?? '', defaultVisible: false, cell: (t) => (t.revoked_at ? formatDateTime(t.revoked_at) : '—') },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (t) =>
        t.revoked_at ? null : (
          <Button
            small
            aria-label={`Revoke ${t.name}`}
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
    <section className="settings-table" aria-label="MCP tokens">
      <Table
        label="MCP tokens"
        description={
          <>
            Each AI assistant gets its own token: it is the actor <code>mcp/&lt;name&gt;</code> in policy and the audit
            log, and its scope is the highest class of action it may request. Creating and revoking ask for your
            password.
          </>
        }
        items={list}
        columns={columns}
        rowKey={(t) => t.name}
        defaultSort={{ id: 'created', desc: true }}
        preferencesKey="mcp-tokens"
        loading={tokens.isPending}
        error={
          tokens.isError ? (
            <Alert
              type="error"
              header="Could not load tokens"
              action={
                <Button
                  onClick={() => {
                    void tokens.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {tokens.error.message}
            </Alert>
          ) : undefined
        }
        empty={<p className="muted">No tokens yet. Create one for each AI assistant.</p>}
        actions={
          <Button
            onClick={() => {
              setCreating(true);
            }}
          >
            New token
          </Button>
        }
      />
      {creating ? (
        <CreateDialog
          onClose={() => {
            setCreating(false);
          }}
        />
      ) : null}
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

function RevokeDialog({ token, onClose }: { token: McpToken; onClose: () => void }) {
  const revoke = useRevokeMcpToken();
  return (
    <ConfirmDialog
      title={`Revoke ${token.name}`}
      actionClass="safe"
      confirmLabel="Revoke"
      pendingLabel="Revoking…"
      pending={revoke.isPending}
      error={revoke.isError ? revoke.error.message : undefined}
      done={
        revoke.isSuccess ? (
          revoke.data ? (
            <>Revoked: {revoke.data.message}.</>
          ) : (
            <>Revoked. The hub refuses the token from its next request.</>
          )
        ) : undefined
      }
      asksPassword
      typeToConfirm={token.name}
      onConfirm={() => {
        revoke.mutate(token.name);
      }}
      onClose={onClose}
    >
      <p>
        The client using <strong className="mono">{token.name}</strong> loses access at its next request. Its name is
        never reused.
      </p>
    </ConfirmDialog>
  );
}

function CreateDialog({ onClose }: { onClose: () => void }) {
  const create = useCreateMcpToken();
  const [name, setName] = useState('claude');
  const [scope, setScope] = useState<McpScope>('safe');
  const [created, setCreated] = useState<CreatedMcpToken | null>(null);
  const hub = useShareOrigin();

  return (
    <Modal className="dialog dialog-wide" labelledBy="mcp-token-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="mcp-token-title">New MCP token</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      {created ? (
        <>
          <div className="notice" role="status">
            <strong>Copy the token now: it is shown only this once.</strong>
            <span>
              The hub keeps only its hash. Scope <code>{classLabel(created.scope)}</code>; revoke it here when the client no longer
              needs it.
            </span>
          </div>
          <Command label="Token" value={created.secret} />
          {hub ? (
            <Command
              label="Claude Code, over HTTP"
              value={`claude mcp add --transport http hearth ${hub}${created.path} --header "Authorization: Bearer ${created.secret}"`}
            />
          ) : null}
          <div className="form-actions">
            <button className="btn btn-primary" type="button" onClick={onClose}>
              Done
            </button>
          </div>
        </>
      ) : (
        <Form
          label="New MCP token"
          error={create.isError ? create.error.message : undefined}
          onSubmit={() => {
            create.mutate({ name, scope }, { onSuccess: setCreated });
          }}
          secondaryActions={<Button onClick={onClose}>Cancel</Button>}
          actions={
            <Button variant="danger" type="submit" disabled={create.isPending} disabledReason={name === '' ? 'Give the token a name.' : undefined}>
              {create.isPending ? 'Creating…' : 'Create token'}
            </Button>
          }
        >
          <section className="plan" aria-label="What this does">
            <div className="plan-head">
              <span className="muted small">What this does</span>
              <span className={`pill ${classTone('dangerous')}`}>{classLabel('dangerous')}</span>
            </div>
            <p>
              Creates a credential an MCP client uses to act on the homelab, up to its scope, through policy. Risky
              actions of MCP clients are still held for approval by default.
            </p>
          </section>
          <FormField label="Name" constraintText="Lowercase letters, digits, . - or _, starting with a letter or digit. Up to 64 characters.">
            <input
              value={name}
              maxLength={64}
              required
              pattern="[a-z0-9][a-z0-9_.\-]*"
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => {
                setName(e.target.value);
              }}
            />
          </FormField>
          <FormField label="Scope" hint="The highest class of action this client may request.">
            <select
              value={scope}
              onChange={(e) => {
                setScope(e.target.value as McpScope);
              }}
            >
              {scopes.map((s) => (
                <option key={s.value} value={s.value}>
                  {s.label}
                </option>
              ))}
            </select>
          </FormField>
          <p className="muted small">You will be asked for the admin password, unless you entered it in the last few minutes.</p>
        </Form>
      )}
    </Modal>
  );
}
