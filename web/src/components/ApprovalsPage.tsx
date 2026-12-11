import { classHint, classLabel, classTone } from '../actionclass.ts';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useState, type ReactNode } from 'react';
import { ApiError, type Approval, type ApprovalStatus } from '../api/client.ts';
import { useApprovals, useDecideApproval, useRunbooks } from '../api/hooks.ts';
import { approvalFacts, approvalState, approvalTarget, approvalTargetParts, approvalTitle, closedByText, type Fact } from '../approvals.ts';
import { useAutomations } from '../api/automations.ts';
import { actorNames, actorParts, actorText, requestLabel, type ActorNames } from '../audit.ts';
import { approvalDetail, planLabel, planValue, splitPending } from '../automations/session.ts';
import { formatDateTime, relativeTime, timeLeft } from '../format.ts';
import { followRun } from './AutomationRuns.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Modal } from './Modal.tsx';
import './ApprovalsPage.css';
import {
  Alert,
  Button,
  ExpandableSection,
  Form,
  FormField,
  KeyValuePairs,
  PageHeader,
  StatusIndicator,
  Table,
  type StatusType,
  type TableColumn,
} from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import { dismissFlash, flash } from './ui/flashes.ts';
import { toast } from './ui/toasts.ts';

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
  withdrawn: 'stopped',
};

const statusWord: Record<ApprovalStatus, string> = {
  pending: 'Waiting',
  approved: 'Approved',
  denied: 'Denied',
  expired: 'Expired',
  withdrawn: 'Withdrawn',
};

/** An approval's state, as an icon and a word. */
export function StatusPill({ status }: { status: ApprovalStatus }) {
  return <StatusIndicator type={statusType[status]}>{statusWord[status]}</StatusIndicator>;
}

/** What a held action asks to do, in words: "Run a program", "Restart a service". */
function approvalLabel(a: Approval): string {
  return requestLabel(a.action);
}

/** Who asked: "Disk report (automation disk-report)", "admin from 192.168.1.5". */
const byOf = (a: Approval, names?: ActorNames) => actorText(a.actor_kind, a.actor_id, names);

/** Who asked, for a cell: an automation's or a runbook's name, its id under it in muted text. */
function RequestedBy({ approval: a, names }: { approval: Approval; names?: ActorNames }) {
  const p = actorParts(a.actor_kind, a.actor_id, names);
  if (!p?.id) {
    return <span className="muted">{byOf(a, names)}</span>;
  }
  return (
    <span>
      {p.name} <span className="muted small">({p.id})</span>
    </span>
  );
}

/** A decided request in the history: its state as the approver reads it (approvalState). */
type Closed = Approval & { state: ApprovalStatus };

/** When a request was decided, ran out of time or was withdrawn. */
const whenOf = (a: Closed) => a.decided_at ?? (a.state === 'expired' ? a.expires_at : a.created_at);

/** Who closed it: "admin from 192.168.1.5", "No one: it expired", "The requester withdrew it". */
const closedBy = (a: Closed) => closedByText(a.state, a.decided_by);

/** The actions that run on a device name it as their target. */
const onDevice = new Set(['automation.exec', 'automation.restart']);

/** What a held action is: the action, who asked, where it acts, what it runs, and its other details. */
export function ApprovalDetails({ approval, names }: { approval: Approval; names?: ActorNames }) {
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
    { label: 'Requested by', value: <RequestedBy approval={approval} names={names} /> },
  ];
  if (approval.target) {
    const t = approvalTargetParts(approval);
    items.push({
      label: onDevice.has(approval.action) ? 'Device' : 'Target',
      value: t.id ? (
        <>
          {t.name} <span className="mono muted">({t.id})</span>
        </>
      ) : (
        t.name
      ),
    });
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
  // The run, the step and the trigger are the hub's and the file's ids: they say which run asked,
  // not what it does, so they wait under Details. Every other fact shows, one the UI does not know too.
  const { run, step, trigger, ...shown } = rest;
  const fact = (p: Fact) => ({ label: p.label, value: p.mono ? <span className="mono">{p.value}</span> : p.value });
  items.push(...approvalFacts(shown).map(fact));
  const ids = approvalFacts({ run, step, trigger }).map(fact);
  return (
    <>
      <KeyValuePairs columns={1} label="What is waiting" items={items} />
      {ids.length > 0 ? (
        <div className="approval-ids">
          <ExpandableSection header="Details">
            <KeyValuePairs columns={1} label="Which run asked" items={ids} />
          </ExpandableSection>
        </div>
      ) : null}
    </>
  );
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
  // An automation or a runbook that asked is named by its description, its id beside it.
  const automations = useAutomations();
  const runbooks = useRunbooks();
  const names = actorNames(automations.data, runbooks.data?.runbooks);
  const by = (a: Approval) => byOf(a, names);
  // A request whose time ran out cannot be approved: it is history, though the hub's sweep closes it a few minutes later.
  const { waiting: list } = splitPending(pending.data ?? [], now);
  const decided: Closed[] = (all.data ?? []).map((a) => ({ ...a, state: approvalState(a, now) })).filter((a) => a.state !== 'pending');
  // Approving asks for the admin password again, below the plan it approves.
  const [approving, setApproving] = useState<Approval | null>(null);
  // Denying is final: one light confirmation first.
  const [denying, setDenying] = useState<Approval | null>(null);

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
            aria-label={`Deny: ${approvalTitle(a)}`}
            onClick={() => {
              deny.reset();
              setDenying(a);
            }}
          >
            Deny
          </Button>
          <Button
            small
            aria-label={`Approve: ${approvalTitle(a)}`}
            onClick={() => {
              setApproving(a);
            }}
          >
            Approve…
          </Button>
        </span>
      ),
    },
    { id: 'target', header: 'Target', sortingField: approvalTarget, cell: (a) => approvalTarget(a) || '—' },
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
      sortingField: by,
      cell: (a) => <RequestedBy approval={a} names={names} />,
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

  const historyColumns: TableColumn<Closed>[] = [
    { id: 'status', header: 'Status', sortingField: 'state', alwaysVisible: true, cell: (a) => <StatusPill status={a.state} /> },
    { id: 'action', header: 'Action', sortingField: approvalLabel, cell: (a) => approvalLabel(a) },
    { id: 'target', header: 'Target', sortingField: approvalTarget, cell: (a) => approvalTarget(a) || '—' },
    { id: 'by', header: 'Requested by', sortingField: by, cell: (a) => <RequestedBy approval={a} names={names} /> },
    {
      id: 'decided',
      header: 'Decided by',
      sortingField: closedBy,
      cell: (a) => <span className="muted">{closedBy(a)}</span>,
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
          filterText={(a) => `${statusWord[a.state]} ${approvalLabel(a)} ${a.action} ${a.target} ${a.target_name ?? ''} ${by(a)} ${closedBy(a)}`}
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

      {denying ? (
        <ConfirmDialog
          title="Deny this request?"
          actionClass="safe"
          badge={null}
          confirmLabel="Deny"
          pendingLabel="Denying…"
          pending={deny.isPending}
          error={deny.isError && !isClosed(deny.error) ? decideError(deny.error) : undefined}
          onConfirm={() => {
            const a = denying;
            deny.mutate(
              { id: a.id, approve: false },
              {
                onSuccess: () => {
                  setDenying(null);
                  toast(`Denied: ${approvalTitle(a)}. It will not run.`);
                },
                onError: (err) => {
                  if (isClosed(err)) {
                    deny.reset();
                    setDenying(null);
                    flashClosed();
                  }
                },
              },
            );
          }}
          onClose={() => {
            deny.reset();
            setDenying(null);
          }}
        >
          <p>
            <strong>{approvalTitle(denying)}</strong>, requested by {by(denying)}, will not run. A denial is final: to do it
            later, the requester asks again.
          </p>
        </ConfirmDialog>
      ) : null}

      {approving ? (
        <ApproveDialog
          names={names}
          approval={approving}
          onClose={() => {
            setApproving(null);
          }}
        />
      ) : null}
    </main>
  );
}

/** The automation run an approval holds mid-way (a step of it): its automation and run ids. */
function heldStep(a: Approval): { automation: string; run: string } | undefined {
  const run = a.detail.run;
  return a.actor_kind === 'automation' && a.actor_id && typeof run === 'string' && run !== '' ? { automation: a.actor_id, run } : undefined;
}

/**
 * Approved a step of an automation's run: the run goes on, and how it ends shows here too, as after
 * Run now (followRun: the same outcome message, the same loop for the automation). True when it
 * raised a message of its own; false when this tab follows the run already (its message goes on).
 */
function followApproved(qc: ReturnType<typeof useQueryClient>, a: Approval, names: ActorNames): boolean {
  const held = heldStep(a);
  if (!held) {
    return false;
  }
  const called = names.automation(held.automation) ?? held.automation;
  // Its own message, so it replaces no other run's (an earlier failure of the automation stays).
  const flashId = `run-approved-${held.run}`;
  // This tab's own hold of it is over; a run this tab follows already keeps its message.
  dismissFlash(`run-held-${held.run}`);
  if (followRun(qc, held.automation, held.run, called, flashId, undefined, window.location.hash) !== flashId) {
    return false;
  }
  flash({
    id: flashId,
    type: 'in-progress',
    header: `Running ${called}`,
    content: `Approved: ${approvalTitle(a)}. How the run ends shows here.`,
    action: (
      <a className={buttonClass('secondary')} href={`#/automations/edit/${encodeURIComponent(held.automation)}`}>
        View runs
      </a>
    ),
  });
  return true;
}

/** The plan of a held action and the admin password again: approving runs it at once. */
function ApproveDialog({ approval, names, onClose }: { approval: Approval; names: ActorNames; onClose: () => void }) {
  const decide = useDecideApproval();
  const qc = useQueryClient();
  const [password, setPassword] = useState('');
  const wrongPassword = decide.error instanceof ApiError && decide.error.code === 'reauth_failed';

  return (
    <Modal className="dialog dialog-wide" labelledBy="approve-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="approve-title">Approve: {approvalTitle(approval)}</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <ApprovalDetails approval={approval} names={names} />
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
              onSuccess: () => {
                onClose();
                if (!followApproved(qc, approval, names)) {
                  toast(`Approved: ${approvalTitle(approval)}. It runs now.`);
                }
              },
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
