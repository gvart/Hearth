import { classHint, classLabel, classTone } from '../actionclass.ts';
import { useEffect, useState, type ReactNode } from 'react';
import { ApiError, type Approval, type ApprovalStatus } from '../api/client.ts';
import { useApprovals, useDecideApproval } from '../api/hooks.ts';
import { actorLabel, entryActionLabel } from '../audit.ts';
import { approvalDetail, detailPairs, planLabel, planValue, splitPending } from '../automations/session.ts';
import { formatDateTime, relativeTime, timeLeft } from '../format.ts';
import { Modal } from './Modal.tsx';
import './ApprovalsPage.css';
import {
  Alert,
  Button,
  Form,
  FormField,
  KeyValuePairs,
  PageHeader,
  StatusIndicator,
  Table,
  type StatusType,
  type TableColumn,
} from './ui/index.tsx';
import { flash } from './ui/flashes.ts';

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

/** What a held action does, in words: "Automation ran a program", "Runbook restarted a service". */
function approvalLabel(a: Approval): string {
  return entryActionLabel(a.action, a.actor_kind, a.actor_id);
}

/** Who asked, in the words of the audit log: "Automation disk-report", "admin". */
const byOf = (a: Approval) => actorLabel(a.actor_kind, a.actor_id);

/** Who decided: "admin", "Approval link from 10.0.0.4", or nobody when it ran out of time. */
function decidedByLabel(by: string | undefined): string {
  if (!by) {
    return '';
  }
  if (by === 'timeout') {
    return 'No one: it expired';
  }
  const cut = by.indexOf('/');
  return cut < 0 ? by : actorLabel(by.slice(0, cut), by.slice(cut + 1));
}

/** When a request was decided, or ran out of time. */
const whenOf = (a: Approval) => a.decided_at ?? (a.status === 'expired' ? a.expires_at : a.created_at);

/** The actions that run on a device name it as their target. */
const onDevice = new Set(['automation.exec', 'automation.restart']);

/** What a held action is: the action, who asked, where it acts, what it runs, and its other details. */
export function ApprovalDetails({ approval }: { approval: Approval }) {
  const { planText, planWithheld, rest } = approvalDetail(approval.detail);
  const items: { label: string; value: ReactNode }[] = [
    {
      label: 'Action',
      value: (
        <span className="name-cell">
          {approvalLabel(approval)}
          <span className={`pill ${classTone(approval.class)}`} title={classHint(approval.class)}>
            {classLabel(approval.class)}
          </span>
        </span>
      ),
    },
    { label: 'Requested by', value: byOf(approval) },
  ];
  if (approval.target) {
    items.push({ label: onDevice.has(approval.action) ? 'Device' : 'Target', value: approval.target });
  }
  if (planText) {
    items.push({
      label: planLabel(approval.action),
      value: <pre className="approval-detail approval-plan">{planValue(approval.action, planText)}</pre>,
    });
  }
  if (planWithheld) {
    items.push({
      label: planLabel(approval.action),
      value: 'Sign in to Hearth and open Approvals to read what this would do before you decide.',
    });
  }
  for (const p of detailPairs(rest)) {
    items.push({ label: p.label, value: <span className="mono">{p.value}</span> });
  }
  items.push({ label: 'Policy action', value: <span className="mono muted">{approval.action}</span> });
  return <KeyValuePairs columns={1} label="What is waiting" items={items} />;
}

/** The hub's answer to a decision on an approval that is no longer waiting. */
function isClosed(err: Error): boolean {
  return err instanceof ApiError && (err.status === 409 || err.code === 'closed');
}

/** Says, once, that the request had already been answered or had expired: the list then refreshes. */
function flashClosed() {
  flash({
    id: 'approval-closed',
    type: 'info',
    content: 'This request was already answered or expired. The list is up to date now.',
  });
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

/** Pending approvals to decide, and the history of decided ones. */
export function ApprovalsPage() {
  const pending = useApprovals('pending');
  const all = useApprovals('all');
  const deny = useDecideApproval();
  const now = useNow();
  // A request whose time ran out cannot be approved: it is history, though the hub's sweep closes it a few minutes later.
  const { waiting: list } = splitPending(pending.data ?? [], now);
  const history = (all.data ?? []).map((a) => (a.status === 'pending' && Date.parse(a.expires_at) <= now ? { ...a, status: 'expired' as const } : a));
  const decided = history.filter((a) => a.status !== 'pending');
  // Approving asks for the admin password again, below the plan it approves.
  const [approving, setApproving] = useState<Approval | null>(null);

  const pendingColumns: TableColumn<Approval>[] = [
    {
      id: 'action',
      header: 'Action',
      alwaysVisible: true,
      sortingField: approvalLabel,
      cell: (a) => (
        <span className="name-cell">
          {approvalLabel(a)}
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
            aria-label={`Deny: ${approvalLabel(a)}${a.target ? ` on ${a.target}` : ''}`}
            onClick={() => {
              deny.mutate(
                { id: a.id, approve: false },
                {
                  onError: (err) => {
                    if (isClosed(err)) {
                      deny.reset();
                      flashClosed();
                    }
                  },
                },
              );
            }}
          >
            Deny
          </Button>
          <Button
            small
            aria-label={`Review and approve: ${approvalLabel(a)}${a.target ? ` on ${a.target}` : ''}`}
            onClick={() => {
              setApproving(a);
            }}
          >
            Approve…
          </Button>
        </span>
      ),
    },
    { id: 'target', header: 'Target', sortingField: 'target', cell: (a) => a.target || '—' },
    {
      id: 'what',
      header: 'Command or plan',
      cell: (a) => {
        const { planText } = approvalDetail(a.detail);
        return planText ? (
          <span className="approval-what mono" title={planValue(a.action, planText)}>
            {planValue(a.action, planText)}
          </span>
        ) : (
          '—'
        );
      },
    },
    {
      id: 'by',
      header: 'Requested by',
      sortingField: byOf,
      cell: (a) => <span className="muted">{byOf(a)}</span>,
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
    { id: 'action', header: 'Action', sortingField: approvalLabel, cell: (a) => approvalLabel(a) },
    { id: 'target', header: 'Target', sortingField: 'target', cell: (a) => a.target || '—' },
    { id: 'by', header: 'Requested by', sortingField: byOf, cell: (a) => <span className="muted">{byOf(a)}</span> },
    {
      id: 'decided',
      header: 'Decided by',
      sortingField: (a) => decidedByLabel(a.decided_by),
      cell: (a) => <span className="muted">{decidedByLabel(a.decided_by) || (a.status === 'expired' ? 'No one: it expired' : '—')}</span>,
    },
    {
      id: 'when',
      header: 'When',
      sortingField: (a) => whenOf(a),
      cell: (a) => <span title={formatDateTime(whenOf(a))}>{relativeTime(whenOf(a), now)}</span>,
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title="Approvals"
        info="approvals"
        description="Actions that policy holds until someone approves them. Unanswered, they are denied when they expire."
      />

      {deny.isError && !isClosed(deny.error) ? (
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
            <p className="muted">Nothing needs your answer now.</p>
          </>
        }
      />

      <div className="approvals-history">
        <Table
          label="History"
          items={decided}
          columns={historyColumns}
          rowKey={(a) => a.id}
          filterText={(a) => `${statusWord[a.status]} ${approvalLabel(a)} ${a.action} ${a.target} ${byOf(a)} ${decidedByLabel(a.decided_by)}`}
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
        <h2 id="approve-title">Approve: {approvalLabel(approval)}</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <ApprovalDetails approval={approval} />
      <Form
        label="Confirm approval"
        error={decide.isError && !wrongPassword && !isClosed(decide.error) ? decideError(decide.error) : undefined}
        onSubmit={() => {
          if (password === '') {
            return;
          }
          decide.mutate(
            { id: approval.id, approve: true, password },
            {
              onSuccess: onClose,
              onError: (err) => {
                setPassword('');
                if (isClosed(err)) {
                  flashClosed();
                  onClose();
                }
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
