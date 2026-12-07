import { classHint, classLabel, classTone } from '../actionclass.ts';
import { useEffect, useState } from 'react';
import { ApiError, type Approval, type ApprovalStatus } from '../api/client.ts';
import { useApprovals, useDecideApproval } from '../api/hooks.ts';
import { approvalDetail } from '../automations/session.ts';
import { formatDateTime, relativeTime, timeLeft } from '../format.ts';
import { Modal } from './Modal.tsx';
import './ApprovalsPage.css';
import {
  Alert,
  Button,
  Form,
  FormField,
  PageHeader,
  StatusIndicator,
  Table,
  type StatusType,
  type TableColumn,
} from './ui/index.tsx';

/** The current time, ticking every second while mounted. */
function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => {
      setNow(Date.now());
    }, 1000);
    return () => {
      clearInterval(t);
    };
  }, []);
  return now;
}

const statusType: Record<ApprovalStatus, StatusType> = {
  pending: 'pending',
  approved: 'success',
  denied: 'error',
  expired: 'stopped',
};

const statusWord: Record<ApprovalStatus, string> = {
  pending: 'Waiting',
  approved: 'Approved',
  denied: 'Denied',
  expired: 'Expired',
};

/** An approval's state, as an icon and a word. */
export function StatusPill({ status }: { status: ApprovalStatus }) {
  return <StatusIndicator type={statusType[status]}>{statusWord[status]}</StatusIndicator>;
}

/** What a held action is: the action, who asked, its target and detail. */
export function ApprovalDetails({ approval }: { approval: Approval }) {
  const { planText, planWithheld, rest } = approvalDetail(approval.detail);
  const detail = Object.keys(rest).length > 0 ? JSON.stringify(rest, null, 2) : '';
  return (
    <dl className="approval-details">
      <dt>Action</dt>
      <dd>
        <span className="mono">{approval.action}</span>{' '}
        <span className={`pill ${classTone(approval.class)}`} title={classHint(approval.class)}>
          {classLabel(approval.class)}
        </span>
      </dd>
      <dt>Requested by</dt>
      <dd className="mono">
        {approval.actor_kind}/{approval.actor_id}
      </dd>
      {approval.target ? (
        <>
          <dt>Target</dt>
          <dd className="mono">{approval.target}</dd>
        </>
      ) : null}
      {planText ? (
        <>
          <dt>Plan</dt>
          <dd>
            <pre className="approval-detail approval-plan">{planText}</pre>
          </dd>
        </>
      ) : null}
      {planWithheld ? (
        <>
          <dt>Plan</dt>
          <dd>Sign in to Hearth and open Approvals to read what this would do before you decide.</dd>
        </>
      ) : null}
      {detail ? (
        <>
          <dt>Detail</dt>
          <dd>
            <pre className="approval-detail">{detail}</pre>
          </dd>
        </>
      ) : null}
    </dl>
  );
}

/** What went wrong deciding, in words for the approver. */
function decideError(err: Error): string {
  if (err instanceof ApiError && err.code === 'reauth_failed') {
    return 'Wrong password. Nothing was approved: the action is still waiting.';
  }
  if (err instanceof ApiError && err.code === 'rate_limited') {
    return 'Too many password attempts. Wait a few seconds, then try again.';
  }
  return err.message;
}

const byOf = (a: Approval) => `${a.actor_kind}/${a.actor_id}`;

/** Pending approvals to decide, and the history of decided ones. */
export function ApprovalsPage() {
  const pending = useApprovals('pending');
  const all = useApprovals('all');
  const deny = useDecideApproval();
  const now = useNow();
  const list = pending.data ?? [];
  const history = (all.data ?? []).filter((a) => a.status !== 'pending');
  // Approving asks for the admin password again, below the plan it approves.
  const [approving, setApproving] = useState<Approval | null>(null);

  const pendingColumns: TableColumn<Approval>[] = [
    {
      id: 'action',
      header: 'Action',
      sortingField: 'action',
      alwaysVisible: true,
      cell: (a) => (
        <span className="name-cell">
          <span className="mono">{a.action}</span>
          <span className={`pill ${classTone(a.class)}`} title={classHint(a.class)}>
            {classLabel(a.class)}
          </span>
        </span>
      ),
    },
    {
      id: 'decide',
      header: <span className="sr-only">Decide</span>,
      label: 'Decide',
      alwaysVisible: true,
      cell: (a) => (
        <span className="row-actions">
          <Button
            small
            disabled={deny.isPending}
            aria-label={`Deny ${a.action}`}
            onClick={() => {
              deny.mutate({ id: a.id, approve: false });
            }}
          >
            Deny
          </Button>
          <Button
            small
            aria-label={`Review and approve ${a.action}`}
            onClick={() => {
              setApproving(a);
            }}
          >
            Approve…
          </Button>
        </span>
      ),
    },
    { id: 'target', header: 'Target', sortingField: 'target', cell: (a) => <span className="mono">{a.target || '—'}</span> },
    {
      id: 'by',
      header: 'Requested by',
      sortingField: byOf,
      cell: (a) => <span className="mono muted">{byOf(a)}</span>,
    },
    {
      id: 'requested',
      header: 'Requested',
      sortingField: 'created_at',
      cell: (a) => <span title={formatDateTime(a.created_at)}>{relativeTime(a.created_at, now)}</span>,
    },
    {
      id: 'expires',
      header: 'Expires',
      sortingField: 'expires_at',
      cell: (a) => (
        <span title={formatDateTime(a.expires_at)}>
          <StatusIndicator type="pending">in {timeLeft(a.expires_at, now)}</StatusIndicator>
        </span>
      ),
    },
  ];

  const historyColumns: TableColumn<Approval>[] = [
    { id: 'status', header: 'Status', sortingField: 'status', alwaysVisible: true, cell: (a) => <StatusPill status={a.status} /> },
    { id: 'action', header: 'Action', sortingField: 'action', cell: (a) => <span className="mono">{a.action}</span> },
    { id: 'target', header: 'Target', sortingField: 'target', cell: (a) => <span className="mono">{a.target || '—'}</span> },
    { id: 'by', header: 'Requested by', sortingField: byOf, cell: (a) => <span className="mono muted">{byOf(a)}</span> },
    {
      id: 'decided',
      header: 'Decided by',
      sortingField: (a) => a.decided_by ?? '',
      cell: (a) => <span className="mono muted">{a.decided_by ?? '—'}</span>,
    },
    {
      id: 'when',
      header: 'When',
      sortingField: (a) => a.decided_at ?? a.created_at,
      cell: (a) => (
        <span title={formatDateTime(a.decided_at ?? a.created_at)}>{relativeTime(a.decided_at ?? a.created_at, now)}</span>
      ),
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title="Approvals"
        info="approvals"
        counter={pending.data ? `(${String(list.length)} waiting)` : undefined}
        description="Actions that policy holds until someone approves them. Unanswered, they are denied when they expire."
      />

      {deny.isError ? (
        <Alert type="error" header="Could not record the denial" onDismiss={deny.reset}>
          {decideError(deny.error)}
        </Alert>
      ) : null}

      <Table
        label="Waiting for approval"
        items={list}
        columns={pendingColumns}
        rowKey={(a) => a.id}
        defaultSort={{ id: 'requested', desc: false }}
        loading={pending.isPending}
        error={
          pending.isError ? (
            <Alert
              type="error"
              header="Could not load approvals"
              action={
                <Button
                  onClick={() => {
                    void pending.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {pending.error.message}
            </Alert>
          ) : undefined
        }
        empty={
          <>
            <p>
              <strong>No action is waiting</strong>
            </p>
            <p className="muted">
              Actions that policy holds for approval wait here until someone approves them. Unanswered, they are denied
              when they expire.
            </p>
          </>
        }
      />

      <div className="approvals-history">
        <Table
          label="History"
          items={history}
          columns={historyColumns}
          rowKey={(a) => a.id}
          filterText={(a) => `${statusWord[a.status]} ${a.action} ${a.target} ${byOf(a)} ${a.decided_by ?? ''}`}
          filterPlaceholder="Find a decision"
          defaultSort={{ id: 'when', desc: true }}
          preferencesKey="approvals-history"
          loading={all.isPending}
          error={
            all.isError ? (
              <Alert type="error" header="Could not load the history">
                {all.error.message}
              </Alert>
            ) : undefined
          }
          empty={<p className="muted">No decided approvals yet.</p>}
        />
      </div>

      {approving ? (
        <ApproveDialog
          approval={approving}
          onClose={() => {
            setApproving(null);
          }}
        />
      ) : null}
    </main>
  );
}

/** The plan of a held action and the admin password again: approving runs it at once. */
function ApproveDialog({ approval, onClose }: { approval: Approval; onClose: () => void }) {
  const decide = useDecideApproval();
  const [password, setPassword] = useState('');
  const wrongPassword = decide.error instanceof ApiError && decide.error.code === 'reauth_failed';

  return (
    <Modal className="dialog dialog-wide" labelledBy="approve-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="approve-title">Approve {approval.action}</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <ApprovalDetails approval={approval} />
      <Form
        label="Confirm approval"
        error={decide.isError && !wrongPassword ? decideError(decide.error) : undefined}
        onSubmit={() => {
          if (password === '') {
            return;
          }
          decide.mutate(
            { id: approval.id, approve: true, password },
            {
              onSuccess: onClose,
              onError: () => {
                setPassword('');
              },
            },
          );
        }}
        secondaryActions={
          <Button disabled={decide.isPending} onClick={onClose}>
            Cancel
          </Button>
        }
        actions={
          <Button
            variant="primary"
            type="submit"
            disabled={decide.isPending}
            disabledReason={password === '' ? 'Enter your admin password to approve.' : undefined}
          >
            {decide.isPending ? 'Approving…' : 'Approve'}
          </Button>
        }
      >
        <FormField
          label="Admin password"
          hint="Approving runs the action at once. Enter your password to confirm it is you."
          error={wrongPassword ? 'Wrong password. Nothing was approved: the action is still waiting.' : undefined}
        >
          <input
            type="password"
            autoComplete="current-password"
            autoFocus
            required
            value={password}
            aria-invalid={wrongPassword}
            onChange={(e) => {
              setPassword(e.target.value);
            }}
          />
        </FormField>
      </Form>
    </Modal>
  );
}
