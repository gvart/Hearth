import { useState } from 'react';
import { useClusterCA, useClusterChange, useClusterMembers, type Removal, type RoleChange } from '../api/cluster.ts';
import { ApiError } from '../api/client.ts';
import {
  actionEffect,
  autoRemoval,
  masterCount,
  memberActions,
  memberState,
  refusalMessage,
  roleSlots,
  runsAlone,
  safeToStopLine,
  type ClusterAction,
  type ClusterMember,
  type ClusterStatus,
} from '../cluster.ts';
import { AddHubDialog } from './AddHubDialog.tsx';
import { ClusterCASection } from './ClusterCA.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Meter } from './Meter.tsx';
import './ClusterPage.css';
import { Tip } from './Tip.tsx';
import { Alert, Badge, Button, Card, PageHeader, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';

/** The members of the AP cluster, with their roles, and the role changes; the hub CA and new hubs. */
export function ClusterPage() {
  const status = useClusterMembers();
  const ca = useClusterCA();
  const [pending, setPending] = useState<{ member: ClusterMember; action: ClusterAction }>();
  const [adding, setAdding] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const data = status.data;
  const members = [...(data?.members ?? [])].sort((a, b) => a.id.localeCompare(b.id));
  // No hub joins during a rotation: every member takes part from its start.
  const rotating = ca.data?.rotation?.active === true;
  const alone = data !== undefined && runsAlone(members, rotating);
  const replicas = data?.replicas ?? 0;

  const addHub = (
    <Button
      variant="primary"
      disabled={rotating}
      title={rotating ? 'No hub can join while the hub certificates are being replaced: finish or abort that first.' : undefined}
      onClick={() => {
        setAdding(true);
      }}
    >
      Add hub
    </Button>
  );

  const details = (
    <>
      <dl className="cluster-facts">
        <div className="cluster-fact">
          <dt>Hubs serving this page</dt>
          <dd className="cluster-fact-n">{masterCount(members)}</dd>
          <dd className="muted small">Masters: each serves the UI, the API and the agents. Open any of them.</dd>
        </div>
        <div className="cluster-fact">
          <dt>Hubs storing data</dt>
          <dd className="cluster-fact-n">{data?.storage_members ?? 0}</dd>
          <dd className="muted small">Each keeps a share of the records.</dd>
        </div>
        <div className="cluster-fact">
          <dt>Copies of each record</dt>
          <dd className="cluster-fact-n">{replicas}</dd>
          <dd className="muted small">
            Each record is stored on {replicas} hub{replicas === 1 ? '' : 's'}.
          </dd>
        </div>
        <div className="cluster-fact">
          <dt>Keeps working if a hub stops</dt>
          <dd>
            <span className={`pill ${data?.highly_available ? 'pill-ok' : 'pill-warn'}`}>
              {data?.highly_available ? 'Yes' : 'Not yet'}
            </span>
          </dd>
          <dd className="muted small">
            {data?.highly_available
              ? 'Any one hub can stop and nothing is lost.'
              : 'It needs 2 hubs that store data, and 2 copies of each record.'}
          </dd>
        </div>
      </dl>
      {data ? <SafeToStopLine status={data} /> : null}
      <MembersTable
        members={members}
        self={data?.node_id ?? ''}
        now={status.dataUpdatedAt}
        onAction={(member, action) => {
          setPending({ member, action });
        }}
      />
    </>
  );

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Cluster <Tip id="cluster" />
          </>
        }
        description={
          data && !alone
            ? `${String(members.length)} hubs · each record is stored on ${String(replicas)} · ${
                data.highly_available ? 'keeps working if a hub stops' : 'not yet protected against a hub stopping'
              }`
            : undefined
        }
        actions={alone ? undefined : addHub}
      />

      {status.isError ? (
        <Alert type="error" header="Could not load the cluster">
          {status.error.message}
        </Alert>
      ) : status.isPending ? (
        <p className="muted">Loading the cluster…</p>
      ) : alone ? (
        <Card className="cluster-alone">
          <h2>This hub runs on its own</h2>
          <p className="muted">
            Everything works. If this computer stops, Hearth stops with it until it is back. Add another hub for high
            availability: each record is then kept on two hubs, and either one serves this page.
          </p>
          <div>{addHub}</div>
        </Card>
      ) : (
        details
      )}

      {/* One place for the hub certificates, so a dialog open in it survives the page changing shape
          when a rotation starts or ends; held open while one is under way. */}
      <details
        className="cluster-advanced"
        open={advanced || rotating}
        onToggle={(e) => {
          setAdvanced(e.currentTarget.open);
        }}
      >
        <summary>Advanced</summary>
        {alone ? details : null}
        <ClusterCASection />
      </details>

      {adding ? (
        <AddHubDialog
          onClose={() => {
            setAdding(false);
          }}
        />
      ) : null}

      {pending ? (
        <ClusterActionDialog
          member={pending.member}
          action={pending.action}
          onClose={() => {
            setPending(undefined);
          }}
        />
      ) : null}
    </main>
  );
}

/** Whether the hub showing the page can stop now: green, or what is missing. */
function SafeToStopLine({ status }: { status: ClusterStatus }) {
  const line = safeToStopLine(status);
  if (!line) {
    return null;
  }
  return (
    <section className={`safe-stop ${line.ok ? 'safe-stop-ok' : 'safe-stop-warn'}`} aria-label="Safe to stop this hub">
      <p className="safe-stop-title">
        <span className={`pill ${line.ok ? 'pill-ok' : 'pill-warn'}`}>{line.ok ? 'Safe' : 'Not yet'}</span>
        <strong>{line.title}</strong> <span className="muted">({status.node_id})</span>
      </p>
      {line.ok ? (
        <p className="muted small">{line.reasons[0]}</p>
      ) : (
        <ul className="safe-stop-reasons">
          {line.reasons.map((r) => (
            <li key={r}>{r}</li>
          ))}
        </ul>
      )}
    </section>
  );
}

const titles = { promote: 'Promote', demote: 'Demote', remove: 'Remove' };

const stateType = { ok: 'success', warn: 'warning', bad: 'error', muted: 'stopped' } as const;

/** The members as a table: who each is, its state, its roles, and the role changes. */
function MembersTable({
  members,
  self,
  now,
  onAction,
}: {
  members: ClusterMember[];
  self: string;
  /** When the members were read: the time auto_remove_at is counted from. */
  now: number;
  onAction: (m: ClusterMember, a: ClusterAction) => void;
}) {
  const columns: TableColumn<ClusterMember>[] = [
    {
      id: 'hub',
      header: 'Hub',
      alwaysVisible: true,
      sortingField: 'id',
      cell: (m) => (
        <>
          <span className="mono">{m.id}</span> {m.id === self ? <Badge>this hub</Badge> : null}
          <div className="cluster-meta mono">{m.address}</div>
        </>
      ),
    },
    {
      id: 'state',
      header: 'State',
      sortingField: (m) => memberState(m).label,
      cell: (m) => {
        const state = memberState(m);
        const removal = autoRemoval(m, now);
        return (
          <>
            <StatusIndicator type={stateType[state.tone]}>{state.label}</StatusIndicator>
            {m.draining ? <Meter label="Drain" percent={m.progress ?? 0} plain /> : null}
            {removal ? <div className="muted small">{removal}</div> : null}
          </>
        );
      },
    },
    {
      id: 'roles',
      header: 'Roles',
      cell: (m) => (
        <ul className="role-list">
          {roleSlots(m).map((slot) => (
            <li key={slot.role}>
              <span className="role-name">{slot.role}</span> <span className="muted small">{slot.text}</span>
            </li>
          ))}
        </ul>
      ),
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (m) => {
        const remove = memberActions(m, self).find((a) => a.op === 'remove');
        return (
          <span className="member-actions">
            {roleSlots(m).map((slot) => {
              const action = slot.action;
              return action ? (
                <Button
                  key={slot.role}
                  small
                  aria-label={`${action.label}: ${m.id}`}
                  onClick={() => {
                    onAction(m, action);
                  }}
                >
                  {action.op === 'promote' ? `Promote ${slot.role}` : `Demote ${slot.role}`}
                </Button>
              ) : null;
            })}
            {remove ? (
              <Button
                small
                variant="ghost"
                aria-label={`Remove: ${m.id}`}
                onClick={() => {
                  onAction(m, remove);
                }}
              >
                Remove
              </Button>
            ) : null}
          </span>
        );
      },
    },
  ];
  return (
    <Table<ClusterMember>
      label="Hubs"
      items={members}
      columns={columns}
      rowKey={(m) => m.id}
      filterText={(m) => `${m.id} ${m.address} ${m.state}`}
      filterPlaceholder="Find a hub"
      preferencesKey="cluster-members"
    />
  );
}

/**
 * Confirms a promotion, demotion or removal, then asks the hub. A demotion or removal takes the
 * hub's name typed, on top of the password the hub asks for.
 */
function ClusterActionDialog({
  member,
  action,
  onClose,
}: {
  member: ClusterMember;
  action: ClusterAction;
  onClose: () => void;
}) {
  const change = useClusterChange();
  const title =
    action.op === 'remove'
      ? `Remove ${member.id}`
      : `${titles[action.op]} ${member.id} ${action.op === 'promote' ? 'to' : 'from'} ${action.role ?? ''}`;
  const err = change.error;

  return (
    <ConfirmDialog
      title={title}
      actionClass="dangerous"
      confirmLabel={titles[action.op]}
      pendingLabel={`${titles[action.op]}…`}
      pending={change.isPending}
      asksPassword
      typeToConfirm={action.op === 'promote' ? undefined : member.id}
      error={err ? (err instanceof ApiError ? refusalMessage(err.code, err.message) : err.message) : undefined}
      done={change.isSuccess ? doneMessage(change.data) : undefined}
      onConfirm={() => {
        change.mutate({ member: member.id, action });
      }}
      onClose={onClose}
    >
      <p className="muted small">
        {member.id} · {member.roles.filter((r) => r !== 'node').join(', ') || 'no role'} · {member.state}
      </p>
      <p>{actionEffect(action, member.id)}</p>
    </ConfirmDialog>
  );
}

function doneMessage(r: RoleChange | Removal): string {
  if ('revoked' in r) {
    return `Removed. ${String(r.revoked)} hub certificate${r.revoked === 1 ? '' : 's'} revoked.`;
  }
  switch (r.state) {
    case 'syncing':
      return 'Promoted. It is copying its rows: its state shows "syncing" until it holds them all.';
    case 'draining':
      return 'Demotion under way. It hands its rows off: its state shows the progress, and it leaves storage once every row has its copies.';
  }
  return 'Done.';
}
