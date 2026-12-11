import { useState } from 'react';
import { useClusterCA, useClusterChange, useClusterMembers, type Removal, type RoleChange } from '../api/cluster.ts';
import { ApiError } from '../api/client.ts';
import {
  actionEffect,
  autoRemoval,
  memberState,
  offeredActions,
  refusalMessage,
  roleCount,
  roleSlots,
  runsAlone,
  safeToStopLine,
  survivesAStop,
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
  const survives = data ? survivesAStop(data) : undefined;
  // Counted from the members up now: a hub that is down serves nothing and stores nothing.
  const masters = roleCount(members, 'master');
  const storage = roleCount(members, 'storage');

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
          <dd className="cluster-fact-n">{masters.up}</dd>
          <dd className="muted small">
            Masters: each serves the UI, the API and the agents. Open any of them.{downLine(masters.down)}
          </dd>
        </div>
        <div className="cluster-fact">
          <dt>Hubs storing data</dt>
          <dd className="cluster-fact-n">{storage.up}</dd>
          <dd className="muted small">Each keeps a share of the records.{downLine(storage.down)}</dd>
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
            <StatusIndicator type={survives?.limited ? 'info' : survives?.ok ? 'success' : survives?.syncing ? 'in-progress' : 'warning'}>
              {survives?.title ?? 'Not yet'}
            </StatusIndicator>
          </dd>
          <dd className="muted small">{survives?.text}</dd>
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
            ? `${String(members.length)} hubs · each record is stored on ${String(replicas)} · ${survives?.summary ?? ''}`
            : 'The hubs that run Hearth together: each master serves this page and the agents, and each storage hub keeps a share of the records.'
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

/** The hubs of a role that are down, after the fact that counts the others. */
function downLine(down: string[]): string {
  return down.length === 0 ? '' : ` Not counted: ${down.join(', ')}.`;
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
        line.reasons.map((r) => (
          <p key={r} className="muted small">
            {r}
          </p>
        ))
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

const roleName = { master: 'Master', storage: 'Storage' };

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
            <StatusIndicator type={state.type}>{state.label}</StatusIndicator>
            {m.draining ? <Meter label="Drain" percent={m.progress ?? 0} plain /> : null}
            {removal ? <div className="muted small">{removal}</div> : null}
          </>
        );
      },
    },
    {
      id: 'roles',
      header: 'Roles',
      cell: (m) => {
        const slots = roleSlots(m);
        const held = slots.filter((s) => s.state === 'held');
        const open = slots.filter((s) => s.state === 'open');
        return (
          <span className="member-roles">
            {held.length > 0 ? (
              held.map((s) => <Badge key={s.role}>{roleName[s.role]}</Badge>)
            ) : (
              <span className="muted small">No role</span>
            )}
            {open.length > 0 ? (
              <span className="muted small">Can also be {open.map((s) => s.role).join(' or ')}</span>
            ) : null}
          </span>
        );
      },
    },
  ];
  return (
    <Table<ClusterMember>
      label="Hubs"
      description="Choose a hub to change its roles or remove it."
      items={members}
      columns={columns}
      rowKey={(m) => m.id}
      filterText={(m) => `${m.id} ${m.address} ${memberState(m).label} ${m.roles.join(' ')}`}
      filterPlaceholder="Find a hub"
      preferencesKey="cluster-members"
      selection="single"
      selectionActions={(rows) => {
        const m = rows[0];
        if (!m) {
          return null;
        }
        return offeredActions(m, self).map(({ action, disabledReason }) => (
          <Button
            key={`${action.op}-${action.role ?? ''}`}
            disabledReason={disabledReason}
            onClick={() => {
              onAction(m, action);
            }}
          >
            {action.label}
          </Button>
        ));
      }}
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
        {member.id} · {member.roles.filter((r) => r !== 'node').join(', ') || 'no role'} · {memberState(member).label}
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
      return 'Promoted. It is copying its rows: its state shows "Syncing" until it holds them all.';
    case 'draining':
      return 'Demotion under way. It hands its rows off: its state shows the progress, and it leaves storage once every row has its copies.';
  }
  return 'Done.';
}
