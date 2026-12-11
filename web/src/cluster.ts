// The members of an AP cluster and what an admin can do with each: kept
// apart from the components so node --test can check it
// (web/test/cluster.test.mjs). See docs/cluster.md.

export type ClusterRole = 'storage' | 'master';

export interface ClusterMember {
  id: string;
  address: string;
  /** Its roles now: storage, master (and node, for an agent host). */
  roles: string[];
  /** Its --allow-roles, the ceiling of its roles. */
  allowed_roles: string[];
  /** alive, suspect, dead or left. */
  state: string;
  /** Promoted to storage, still copying its rows. */
  syncing?: boolean;
  /** Being demoted from storage, handing its rows off; progress in percent. */
  draining?: boolean;
  progress?: number;
  /** When a member down is removed automatically (--member-dead-after), if it stays down. */
  auto_remove_at?: string;
}

/** GET /api/v1/cluster/members: this hub's view of its AP cluster. */
export interface ClusterStatus {
  node_id: string;
  members?: ClusterMember[];
  storage_members?: number;
  replicas?: number;
  highly_available?: boolean;
  /** Whether this hub can stop now without the cluster losing a row or its last master. */
  safe_to_stop?: SafeToStop;
}

/** One thing missing before this hub can stop. */
export interface SafeToStopReason {
  /** no_other_master, only_copy, replica_behind, hand_off or writes_in_flight. */
  kind: string;
  member?: string;
  buckets?: number;
  message: string;
}

export interface SafeToStop {
  safe: boolean;
  reasons?: SafeToStopReason[];
  /** Once this hub stops, one hub is left with no other to reach: it runs alone, with limits (#587). */
  alone?: boolean;
}

/** What the one hub left of two keeps doing, and what it refuses after 60 s alone (#587). */
export const ALONE_TEXT =
  'it keeps sign-in, re-auth, the audit log, plugin pages and safe actions. After 60 s alone it refuses risky actions ' +
  '(terminal, exec, starting plugins, configuration changes, adding devices or hubs) until the other hub is back.';

/**
 * Whether the Cluster page shows the calm "runs on its own" card: one hub, nothing under way.
 * A hub CA rotation or a member syncing or draining is never tucked away behind Advanced.
 */
export function runsAlone(members: ClusterMember[], rotating: boolean): boolean {
  const only = members.length === 1 ? members[0] : undefined;
  return only !== undefined && !rotating && !only.syncing && !only.draining;
}

/** A reason this hub cannot stop yet, in plain words; the hub's own text when the kind is new. */
export function safeToStopReason(r: SafeToStopReason, members: ClusterMember[] = []): string {
  const n = r.buckets ?? 0;
  switch (r.kind) {
    case 'no_other_master':
      return 'No other hub serves this page and the agents. Add a hub, or promote one to master.';
    case 'only_copy':
      return `Some records are stored only on this hub${n ? ` (${String(n)} group${n === 1 ? '' : 's'})` : ''}. Add a hub that stores data.`;
    case 'replica_behind': {
      // A member that is up is catching up (just joined, or back): syncing, not down.
      const m = members.find((x) => x.id === r.member);
      if (m && m.state === 'alive') {
        return `Hub ${m.id} is still syncing: until it has copied every record, this hub holds the only up-to-date copy of some.`;
      }
      if (m && m.state !== 'left') {
        return `Hub ${m.id} is ${downWord(m)}, so this hub holds the only up-to-date copy of some records.`;
      }
      return r.member
        ? `Hub ${r.member} is down or behind, so this hub holds the only up-to-date copy of some records.`
        : 'Another hub is down or behind, so this hub holds the only up-to-date copy of some records.';
    }
    case 'hand_off':
      return 'This hub is still handing records over to the hubs that now keep them.';
    case 'writes_in_flight':
      return 'Changes are still being sent to the other hubs.';
  }
  return r.message;
}

/**
 * The "this hub" line of the Cluster page: green when it is safe to stop,
 * else what is missing. Nothing from a hub too old to say.
 */
export function safeToStopLine(s: ClusterStatus): { ok: boolean; title: string; reasons: string[] } | undefined {
  const ss = s.safe_to_stop;
  if (!ss) {
    return undefined;
  }
  if (ss.safe) {
    const reasons = ['Every record it keeps is also on another running hub, and another hub serves this page.'];
    if (ss.alone) {
      reasons.push(`Once it stops, the other hub runs alone: ${ALONE_TEXT}`);
    }
    return { ok: true, title: 'Safe to stop this hub', reasons };
  }
  return { ok: false, title: 'Not safe to stop this hub yet', reasons: (ss.reasons ?? []).map((r) => safeToStopReason(r, s.members)) };
}

export type ClusterOp = 'promote' | 'demote' | 'remove';

export interface ClusterAction {
  op: ClusterOp;
  role?: ClusterRole;
  label: string;
}

/** One of the two roles on a member's card: held, allowed and not taken (open), or not allowed (off). */
export interface RoleSlot {
  role: ClusterRole;
  state: 'held' | 'open' | 'off';
  /** What holding it means here, or why it is not held. */
  text: string;
  /** Demote from a role it holds, promote to one it allows. The hub refuses what it must. */
  action?: ClusterAction;
}

/** A member's two role slots, master first. */
export function roleSlots(m: ClusterMember): RoleSlot[] {
  return (['master', 'storage'] as const).map((role) => {
    if (m.roles.includes(role)) {
      const text =
        role === 'master'
          ? 'Serves this page, the API and the agents.'
          : m.syncing
            ? 'Copying its share of the records.'
            : m.draining
              ? 'Handing its records to the other hubs.'
              : 'Keeps a share of the records.';
      return { role, state: 'held', text, action: { op: 'demote', role, label: `Demote from ${role}` } };
    }
    if (m.allowed_roles.includes(role)) {
      return {
        role,
        state: 'open',
        text: 'Allowed on this hub, not taken.',
        action: { op: 'promote', role, label: `Promote to ${role}` },
      };
    }
    return { role, state: 'off', text: 'Not allowed on this hub (--allow-roles).' };
  });
}

/**
 * How many members holding role are up now (masters serve the UI, the API and agents), and those
 * that are not, each as "id (down)" or "id (not answering)"; a member that left is neither.
 */
export function roleCount(members: ClusterMember[], role: ClusterRole): { up: number; down: string[] } {
  const holding = members.filter((m) => m.roles.includes(role) && m.state !== 'left');
  const down = membersDown(holding).map((m) => `${m.id} (${downWord(m)})`);
  return { up: holding.length - down.length, down };
}

/** How a member that is not up is said: "not answering" (suspect, it may come back by itself) or "down". */
export function downWord(m: ClusterMember): string {
  return m.state === 'suspect' ? 'not answering' : 'down';
}

/** What an action does, for its confirm dialog. */
export function actionEffect(a: ClusterAction, member: string): string {
  switch (a.op) {
    case 'promote':
      return a.role === 'storage'
        ? `${member} joins the storage ring and copies its share of the rows from the other members. It shows "Syncing" and serves no reads until it holds them all.`
        : `${member} fetches the CA key from this hub over the pinned TLS channel and starts serving the API, the UI and agents.`;
    case 'demote':
      return a.role === 'storage'
        ? `${member} hands its rows off to the other storage members and keeps the role ("Draining") until every row has its copies there. Then it leaves the ring.`
        : `${member} spends its unused enrollment and join tokens, expires its pending approvals and deletes its CA key. Its agents move to the other masters.`;
    case 'remove':
      return `${member}'s hub certificates are revoked and every member forgets it; the others re-replicate the rows it held. To come back, it joins again with a new join token.`;
  }
}

/** The member's state as one line (Running, Syncing, Draining 40%, Unreachable), its tone and its StatusIndicator type. */
export function memberState(m: ClusterMember): {
  label: string;
  tone: 'ok' | 'warn' | 'bad' | 'muted';
  type: 'success' | 'warning' | 'error' | 'stopped' | 'in-progress';
} {
  if (m.state === 'alive' || m.state === 'suspect') {
    if (m.draining) {
      return { label: `Draining ${String(m.progress ?? 0)}%`, tone: 'warn', type: 'in-progress' };
    }
    if (m.syncing) {
      return { label: 'Syncing', tone: 'warn', type: 'in-progress' };
    }
    return m.state === 'alive'
      ? { label: 'Running', tone: 'ok', type: 'success' }
      : { label: 'Not answering', tone: 'warn', type: 'warning' };
  }
  if (m.state === 'left') {
    return { label: 'Left', tone: 'muted', type: 'stopped' };
  }
  return m.state === 'dead'
    ? { label: 'Unreachable', tone: 'bad', type: 'error' }
    : { label: m.state.charAt(0).toUpperCase() + m.state.slice(1), tone: 'bad', type: 'error' };
}

/** The members down now: not answering or unreachable. A member that left is gone, not down. */
export function membersDown(members: ClusterMember[]): ClusterMember[] {
  return members.filter((m) => m.state !== 'alive' && m.state !== 'left');
}

/** The reasons a hub cannot stop that pass by themselves: records still on their way to the others. */
const catchingUp = new Set(['replica_behind', 'only_copy', 'hand_off', 'writes_in_flight']);

/**
 * Whether the cluster keeps working if a hub stops, from the members' live state. The hub's own
 * answer (2 hubs storing data, 2 copies of each record) counts a member that is down; it holds only
 * while every member is up. With one down, some records already have a copy fewer, so another hub
 * stopping could lose them.
 */
export function survivesAStop(s: ClusterStatus): {
  ok: boolean;
  title: string;
  text: string;
  summary: string;
  syncing?: boolean;
  /** Keeps working, but the hub left alone refuses risky actions after 60 s (2 hubs). */
  limited?: boolean;
} {
  if (!s.highly_available) {
    return { ok: false, title: 'Not yet', text: 'It needs 2 hubs that store data, and 2 copies of each record.', summary: 'not yet protected against a hub stopping' };
  }
  const down = membersDown(s.members ?? []);
  if (down.length > 0) {
    const one = down.length === 1;
    const words = [...new Set(down.map(downWord))];
    return {
      ok: false,
      title: 'Not now',
      summary: `${String(down.length)} ${one ? 'hub' : 'hubs'} ${words.length === 1 ? (words[0] ?? '') : 'down or not answering'}`,
      text: `Hub ${down.map((m) => `${m.id} is ${downWord(m)}`).join(' and hub ')}: until ${one ? 'it is' : 'they are'} back or removed, another hub stopping could lose records.`,
    };
  }
  // Every hub is up, yet the hub says this one cannot stop: never "Yes" beside "Not safe to stop".
  const reasons = s.safe_to_stop && !s.safe_to_stop.safe ? (s.safe_to_stop.reasons ?? []) : [];
  if (reasons.some((r) => catchingUp.has(r.kind))) {
    return {
      ok: false,
      syncing: true,
      title: 'Syncing',
      text: 'The hubs are still copying records to each other. Once they are done, any one hub can stop and nothing is lost.',
      summary: 'hubs syncing records',
    };
  }
  if (reasons.some((r) => r.kind === 'no_other_master')) {
    return {
      ok: false,
      title: 'Not yet',
      text: 'Only this hub serves this page and the agents: promote another hub to master.',
      summary: 'not yet protected against a hub stopping',
    };
  }
  // With 2 hubs, the one left cannot tell a stop from a split: it runs alone, with the isolated floor.
  const hubs = (s.members ?? []).filter((m) => m.state !== 'left' && (m.roles.includes('storage') || m.roles.includes('master')));
  if (hubs.length === 2) {
    return {
      ok: true,
      limited: true,
      title: 'Yes, with limits',
      text: `Either hub can stop and nothing is lost. The one left runs alone: ${ALONE_TEXT} If a hub crashes rather than stops, runbook runs also wait for it. Run 3 hubs to keep all of it.`,
      summary: 'keeps working, with limits, if a hub stops',
    };
  }
  return { ok: true, title: 'Yes', text: 'Any one hub can stop and nothing is lost.', summary: 'keeps working if a hub stops' };
}

/** An action offered for the chosen member, and why it cannot be taken now, if it cannot. */
export interface OfferedAction {
  action: ClusterAction;
  disabledReason?: string;
}

/**
 * The actions in the members table's header for the chosen member, always the same three in the
 * same order: its master role (promote or demote), its storage role, and remove. One it cannot take
 * says why: a role its --allow-roles forbids, a role change on a member that is down or not
 * answering (it could not carry it out: bring it back, or remove it), removing the hub showing the page. The hub still
 * decides each one (policy, the last master, the last storage member).
 */
export function offeredActions(m: ClusterMember, self: string): OfferedAction[] {
  const up = m.state === 'alive';
  const roleChanges = roleSlots(m).map((slot): OfferedAction => {
    if (!slot.action) {
      return {
        action: { op: 'promote', role: slot.role, label: `Promote to ${slot.role}` },
        disabledReason: `Its --allow-roles does not include ${slot.role}.`,
      };
    }
    if (m.state === 'left') {
      return { action: slot.action, disabledReason: `${m.id} left the cluster.` };
    }
    if (!up) {
      return {
        action: slot.action,
        disabledReason:
          m.state === 'suspect'
            ? `${m.id} is not answering, so it cannot change roles now. Wait for it to answer, or remove it.`
            : `${m.id} is unreachable, so it cannot change roles. Bring it back, or remove it.`,
      };
    }
    return { action: slot.action };
  });
  const remove: OfferedAction = {
    action: { op: 'remove', label: 'Remove' },
    disabledReason: m.id === self ? 'This is the hub showing this page: remove it from another hub.' : undefined,
  };
  return [...roleChanges, remove];
}

/** When a member down is removed automatically, roughly, from now; undefined if it is not. */
export function autoRemoval(m: ClusterMember, now: number): string | undefined {
  if (!m.auto_remove_at) {
    return undefined;
  }
  const ms = Date.parse(m.auto_remove_at) - now;
  const hour = 3_600_000;
  const minute = 60_000;
  if (ms <= 0) {
    return 'Removed automatically soon';
  }
  if (ms >= hour) {
    return `Removed automatically in ~${String(Math.round(ms / hour))}h`;
  }
  if (ms >= minute) {
    return `Removed automatically in ~${String(Math.round(ms / minute))}m`;
  }
  return 'Removed automatically in <1m';
}

/** A member's side of a hub CA rotation (GET /api/v1/cluster/ca). Fingerprints are short. */
export interface HubCA {
  id: string;
  master: boolean;
  serving?: string;
  next?: string;
  has_next_key?: boolean;
  has_next_cert?: boolean;
  cut_over?: boolean;
  /** Why its side is unknown: its state (dead, left, suspect) or that it says nothing yet. */
  error?: string;
}

/** A hub CA rotation. */
export interface CARotation {
  new_ca_fp: string;
  old_ca_fp: string;
  /** started, cutover, finished or aborted. */
  stage: string;
  active: boolean;
  started_at: string;
  updated_at: string;
  /** The master that drives it. */
  owner: string;
  owner_alive: boolean;
  owner_url?: string;
}

/** GET /api/v1/cluster/ca: the latest rotation and every member's side of it. */
export interface ClusterCA {
  node_id: string;
  rotation?: CARotation;
  hubs: HubCA[];
  /** Agents still holding only an old-CA certificate: a finish refuses while there are any. */
  old_devices?: string[];
}

export type CAStep = 'rotate' | 'finish' | 'abort';

/** The gossip's form of a CA fingerprint. */
export function shortFP(fp: string): string {
  return fp.slice(0, 16);
}

/** Where member h is in the rotation's current stage: ready, or what it still lacks. */
export function hubProgress(h: HubCA, rot: CARotation): { ready: boolean; label: string; tone: 'ok' | 'warn' | 'bad' } {
  if (h.error) {
    return { ready: false, label: h.error.startsWith('it says nothing') ? 'no answer yet' : h.error, tone: 'bad' };
  }
  if (rot.stage === 'cutover') {
    return h.cut_over ? { ready: true, label: 'cut over', tone: 'ok' } : { ready: false, label: 'cutting over', tone: 'warn' };
  }
  if (h.next !== shortFP(rot.new_ca_fp)) {
    return { ready: false, label: 'fetching the new CA', tone: 'warn' };
  }
  if (!h.has_next_cert) {
    return { ready: false, label: 'fetching its certificate', tone: 'warn' };
  }
  if (h.master && !h.has_next_key) {
    return { ready: false, label: 'fetching the key', tone: 'warn' };
  }
  return { ready: true, label: 'ready', tone: 'ok' };
}

/** The members a finish still waits for, each with what it lacks. */
export function waitingFor(st: ClusterCA): string[] {
  const rot = st.rotation;
  if (!rot?.active) {
    return [];
  }
  return st.hubs.flatMap((h) => {
    const p = hubProgress(h, rot);
    return p.ready ? [] : [`${h.id} (${p.label})`];
  });
}

/** The steps offered: a start with no rotation under way; with one, a finish, and an abort before the cutover. */
export function caSteps(st: ClusterCA | undefined): CAStep[] {
  const rot = st?.rotation;
  if (!rot?.active) {
    return ['rotate'];
  }
  return rot.stage === 'started' ? ['finish', 'abort'] : ['finish'];
}

/** What a step does, in plain words, for its confirm dialog. */
export function caStepEffect(step: CAStep): string[] {
  switch (step) {
    case 'rotate':
      return [
        'This master makes a new hub CA and owns the rotation. Every member gets a node certificate of the new CA, and every master its key, over the masters’ mutual TLS; a storage-only member never gets the key.',
        'Each agent that connects gets a certificate of the new CA and trusts both. An agent offline until the finish is cut off then, and has to enroll again.',
        'Every member must be up. Until the rotation ends, no hub can join and no member is promoted to master or demoted from it.',
      ];
    case 'finish':
      return [
        'Every member switches to the new CA, the sealed secrets are re-sealed with its key, every member drops the old CA and every master deletes its key.',
        'Agents and members still holding only an old-CA certificate are cut off. A member that is down stops the finish: bring it back and finish again, or remove it.',
        'Browsers and phones that trust the old CA must fetch the new one from /ca.crt. Enroll and join tokens made before the finish stop working.',
      ];
    case 'abort':
      return [
        'Every member drops the new CA, its key and its certificates of it, and what the new CA issued is revoked: agents it already renewed have to enroll again.',
        'Hubs can join again, and a new rotation can start.',
      ];
  }
}

/** A refusal of a rotation step from the hub, worded for the dialog. */
export function caRefusalMessage(code: string, message: string, rot: CARotation | undefined): string {
  if (code === 'rotation_owner' && rot?.owner) {
    return `Master ${rot.owner} owns this rotation and is alive: finish or abort it on its Cluster page${rot.owner_url ? ` (${rot.owner_url})` : ''}.`;
  }
  return refusalMessage(code, message);
}

/** A refusal from the hub, worded for the dialog. */
export function refusalMessage(code: string, message: string): string {
  switch (code) {
    case 'forbidden':
      return 'Denied by policy. See the policy configuration, or the Audit page.';
    case 'isolated':
      return 'This hub has reached no other member of the cluster for a while: it refuses dangerous actions until it does.';
    case 'not_allowed':
      return `The member does not allow this role (its --allow-roles): ${message}`;
  }
  return message;
}

/** What a connect flow had done when the cluster refused a write. */
export interface DoneSoFar {
  label: string;
  installed: boolean;
  /** Its connection is saved. */
  setUp: boolean;
}

/**
 * Whether err is the cluster refusing a write because a hub is down: no hub that can take it is
 * reachable (503 cluster_unavailable), or this hub has reached no other member for a while and
 * refuses risky changes (403 forbidden, decided by the isolated floor).
 */
export function clusterRefusal(status: number, code: string, body: unknown): 'unavailable' | 'isolated' | undefined {
  if (code === 'cluster_unavailable') {
    return 'unavailable';
  }
  const by = typeof body === 'object' && body !== null ? (body as { by?: unknown }).by : undefined;
  return status === 403 && code === 'forbidden' && by === 'floor:isolated' ? 'isolated' : undefined;
}

/**
 * The cluster refused a write: which hub is down, from the members (a hub that cannot be named is
 * "another hub"), and what was and was not done, so connecting again is safe to try.
 */
export function clusterUnavailableText(
  members: ClusterMember[] | undefined,
  done: DoneSoFar,
  kind: 'unavailable' | 'isolated' = 'unavailable',
): { header: string; text: string } {
  const down = membersDown(members ?? []);
  const first = down[0];
  // Isolated, the fault may be this hub's own link: it is cut off, whoever else is up.
  const header =
    kind === 'isolated'
      ? 'This hub is cut off from the cluster'
      : down.length === 1 && first
      ? `Hub ${first.id} is ${first.state === 'suspect' ? 'not answering' : 'unreachable'}`
      : down.length > 1
        ? `Hubs ${down.map((m) => m.id).join(' and ')} are unreachable`
        : 'Another hub of the cluster cannot be reached';
  const what = !done.installed
    ? 'The cluster cannot install plugins right now. Nothing was installed.'
    : !done.setUp
      ? `The cluster cannot save settings right now. ${done.label} is installed; its settings were not saved.`
      : `The cluster cannot save the channel right now. ${done.label} is set up; the channel was not created.`;
  // Isolated: this hub has reached no other hub for a while, so it takes no risky change on its own.
  const why = kind === 'isolated' ? 'This hub has reached no other hub of the cluster for a while, so it refuses risky changes until it does. ' : '';
  return {
    header,
    text: `${why}${what} Connect again once the hub is back, or after removing it on the Cluster page: what is done already is not done twice.`,
  };
}
