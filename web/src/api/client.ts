// Typed client for the hub's JSON API (/api/v1). Every network call the UI
// makes lives in this directory.

export type DeviceStatus = 'unknown' | 'online' | 'offline' | 'revoked';

export interface Disk {
  device: string;
  mountpoint: string;
  fstype: string;
  total_bytes: number;
  /** Space in use when the agent last sent its facts; absent from an agent that does not report it. */
  used_bytes?: number;
}

export interface NetInterface {
  name: string;
  mac: string;
  ips: string[];
}

// Facts are what the agent reported in its last Hello. A device that never
// connected has none, so every field is optional.
export interface Facts {
  hostname?: string;
  os?: string;
  arch?: string;
  kernel?: string;
  cpu_model?: string;
  cpu_cores?: number;
  mem_total_bytes?: number;
  disks?: Disk[];
  interfaces?: NetInterface[];
  agent_version?: string;
  capabilities?: string[];
  /** What the device's agent lets the hub do; absent for an agent too old to say. */
  ceiling?: Ceiling;
  /** The part of it the agent's --allow-* flags grant, which the hub cannot take away. */
  local_ceiling?: Ceiling;
  /** The agent runs with --local-ceiling: it ignores the capabilities set here. */
  ceiling_locked?: boolean;
  /** The agent's protocol minor version; 10 and later take capabilities from the hub. */
  protocol_minor?: number;
}

export interface Ceiling {
  exec: string[];
  restart: string[];
  probe: boolean;
  /** Log sources the hub may stream, as manager:pattern (systemd:*, docker:web). */
  logs?: string[];
  /** Whether an admin may open a terminal. */
  shell?: boolean;
  /** IPv4 subnets network discovery may sweep from the device. */
  scan?: string[];
  /** Whether the agent reports its neighbours and connections. */
  net_edges?: boolean;
  /** Whether the hub may list and start, stop and restart its containers. */
  docker?: boolean;
  /** Whether the hub may list its containers and read their logs, without acting on them. */
  docker_read?: boolean;
  /** The device plugins the hub may run commands of, each up to a class. */
  plugins?: PluginGrant[];
  /** Virtual IPs automations may claim and release on the device, as IFACE=ADDRESS/PREFIX (Linux). */
  vip?: string[];
}

/** One plugin of a ceiling: the highest class of its commands the hub may run. */
export interface PluginGrant {
  name: string;
  class: 'read' | 'safe' | 'dangerous';
  /** The release (program and manifest) the grant pins; the hub pins the one uploaded now when absent. */
  digest?: string;
}

export interface Device {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  status: DeviceStatus;
  labels: Record<string, string>;
  facts: Facts;
  first_seen: string;
  last_seen: string;
  /** When the host last booted (RFC 3339); null until a heartbeat reports uptime. */
  boot_time: string | null;
  /** The agent's version next to the hub's; absent for a device without an agent that reported one. */
  agent_version?: AgentVersion;
}

/** A device's agent version next to the hub's, and whether the hub can upgrade it (#347). */
export interface AgentVersion {
  agent: string;
  hub: string;
  /** Both are releases and the agent's is older. */
  upgrade_available: boolean;
  /** The agent upgrades itself when asked. */
  remote_upgrade: boolean;
  /** Why an agent that could does not upgrade itself (a Kubernetes pod). */
  no_remote_upgrade?: string;
  /** On the device's own page, for an agent too old to upgrade itself: the installer's one-liner. */
  install_command?: string;
  /** The release an upgrade went to and was rolled back from: the new binary reached no hub (#359). */
  rolled_back_from?: string;
}

export interface Session {
  user: string;
  expires_at: string;
  /** Until when sensitive actions need no password again; absent when they do. */
  reauth_until?: string;
  /** The hub's build version. */
  version?: string;
  /**
   * Set on a master of a cluster that found no other master to compare
   * sign-ins and tokens with since it started: one it cannot reach may have
   * ended some.
   */
  sign_ins_uncompared?: boolean;
}

/**
 * The answer to a sign-out, a revocation or a password change that some
 * master of the cluster has not taken yet; none when every master did.
 */
export interface Reach {
  applied: number;
  of: number;
  /** "applied on 1 of 2 masters; the others get it when they are back" */
  message: string;
}

export interface CreateTokenOptions {
  ttl?: string;
  labels?: Record<string, string>;
  name?: string;
  hub?: boolean;
}

export interface CreatedToken {
  token: string;
  expires_at: string;
  install_command: string;
  /** The same for an elevated PowerShell on Windows (install.ps1). */
  install_command_windows: string;
  join_command: string;
  /** The hearth://enroll link a phone app scans (docs/spec/enroll-uri-v1.md). It holds the token. */
  enroll_uri: string;
}

/** An enrollment token not used yet nor expired, without its secret. */
export interface PendingToken {
  /** The handle the audit log names it by (actor token/<id>), and what `hearth token revoke` takes. */
  id: string;
  /** The device name it gives; absent, the device takes its hostname. */
  name?: string;
  labels: Record<string, string>;
  /** It lets a capable device become a hub: revoking it asks for the password again. */
  hub: boolean;
  expires_at: string;
}

/** One per-hub configuration item compared across the cluster's hubs: host_flags. */
export interface ConfigDriftItem {
  item: string;
  status: 'in_sync' | 'differs' | 'unknown';
  /** Hubs with the same content, one group per distinct content. */
  groups: string[][];
  /** Hubs that did not report this item. */
  unknown: string[];
}

/** See GET /api/v1/cluster/config-drift. Empty on a standalone hub. */
export interface ConfigDrift {
  hubs: { id: string; reported: boolean; reason?: string }[];
  items: ConfigDriftItem[];
}

/** How to reach the hub over HTTPS; see GET /api/v1/tls. */
/** The hub's node on a tailnet (`hearth hub --tailscale`): set by flags, read-only here. */
export interface TailscaleInfo {
  /** Whether the hub runs with --tailscale. */
  enabled: boolean;
  /** starting, running or error; absent when off. */
  state?: 'starting' | 'running' | 'error';
  /** The name the hub asks the tailnet for (--tailscale-hostname). */
  hostname?: string;
  /** Its MagicDNS name, once it runs. */
  dns_name?: string;
  /** Its tailnet addresses, once it runs. */
  ips?: string[];
  /** Where to open the UI from the tailnet. */
  url?: string;
  /** Where agents on the tailnet enroll and connect. */
  agent_url?: string;
  /** Why it is not running. */
  error?: string;
  /** Why the UI is not on 443 with a tailnet certificate. */
  https_note?: string;
  /** The cluster port's address on the tailnet, advertised to the other hubs (--cluster-tailscale). */
  cluster_address?: string;
}

export interface TlsInfo {
  /** The HTTPS port. */
  port: string;
  /** Names the hub certificate is valid for. */
  hosts: string[];
  /** SHA-256 of the hub CA certificate, as colon-separated hex pairs. */
  ca_fingerprint: string;
  /** Set when this page's host resolves only here: the origin other devices use instead. */
  lan_origin?: string;
}

/** One LAN address of the hub machine. */
export interface HubAddress {
  address: string;
  /** The hub certificate names it: agents check the name, so only such an address works in an install command. */
  in_certificate: boolean;
}

/** Why device metrics have no charts; `ok` means they do. */
export type MetricsStatus = 'ok' | 'not_configured' | 'unreachable' | 'no_data';

export interface MetricChart {
  key: string;
  name: string;
  unit: string;
  /** [unix milliseconds, value] pairs. */
  points: [number, number][];
}

/**
 * A device's chart series, from the hub's own metrics or the metrics-source plugin (such as Prometheus) whose
 * device links to it; see GET /api/v1/devices/{id}/metrics.
 */
export interface DeviceMetrics {
  source: 'builtin' | 'plugin';
  status: MetricsStatus;
  message?: string;
  /** The plugin, and its device, the series are of; set when source is plugin. */
  plugin?: string;
  plugin_instance?: string;
  plugin_device?: string;
  /** What the plugin read them of, in its own words: a Prometheus `instance` label. */
  target?: string;
  /** The charted range in unix milliseconds; set when status is ok. */
  start?: number;
  end?: number;
  charts: MetricChart[];
}

/** A range the device charts offer, as the hub parses it. */
export type MetricsRange = '1h' | '24h' | '168h';

/** The last hour of every device's built-in metrics; see GET /api/v1/metrics/sparklines. */
export interface MetricsSparklines {
  /** The range in unix milliseconds. */
  start: number;
  end: number;
  /** Charts by device ID; devices without recent metrics are absent. */
  devices: Record<string, MetricChart[] | undefined>;
}

export type DeviceEventType = 'device.online' | 'device.offline' | 'device.updated';

export interface DeviceEvent {
  type: DeviceEventType;
  device: Device;
}

export type NetworkHostSource = 'scan' | 'pihole' | 'dhcp' | 'netalertx' | 'openwrt' | 'opnsense' | 'unifi';

/** How a network scan asked for with POST /api/v1/network/scan ended (event network.scan.done). */
export interface NetworkScanDone {
  /** The scan's id, as POST /api/v1/network/scan answered it. */
  id: string;
  hosts: number;
  new: number;
  returned: number;
  duration_ms: number;
  /** Why the scan failed; absent when it did not. */
  error?: string;
}

/** A host network discovery found on the LAN; see /api/v1/network/hosts. */
export interface NetworkHost {
  /** Lower-case, colon-separated; the host's identity across IP changes. */
  mac: string;
  ip: string;
  /** From Pi-hole, a DHCP lease, NetAlertX, mDNS or LAN reverse DNS; empty when unknown. */
  hostname: string;
  /** Where the host was learned: the network scan, Pi-hole, DHCP lease files, NetAlertX. */
  sources: NetworkHostSource[];
  /** The source that gave `hostname`; empty when none did. */
  hostname_source: NetworkHostSource | '';
  /** From the MAC's OUI; empty when unknown or the MAC is randomized. */
  vendor: string;
  /** The enrolled device with this MAC; empty for an unmanaged host. */
  device_id: string;
  first_seen: string;
  last_seen: string;
  /** What the operator marked it: known, ignored and adopted hosts fire no new-device alerts. */
  state: NetworkHostState;
  /** The name it was adopted under; empty unless adopted. */
  name: string;
  /** Whether a scan or an import saw it within twice the discover interval. */
  online: boolean;
  /** The device whose agent last found the host in a scan; empty when the hub did. */
  scanned_by: string;
  /** The mDNS service types it answers for, as `_ipp._tcp`, sorted. */
  services: string[];
  /** What it looks like, from its services, vendor, hostname and being the gateway. */
  kind: NetworkHostKind;
  /** Whether it looks able to run a Hearth agent: a computer, or anything offering SSH. */
  agent_capable: boolean;
}

export type NetworkHostKind = 'router' | 'printer' | 'media' | 'phone' | 'computer' | 'nas' | 'iot' | 'unknown';

export type NetworkHostState = '' | 'known' | 'ignored' | 'adopted';

/** A notification channel configured on the hub; see /api/v1/notify. */
export interface NotifyChannel {
  name: string;
  type: 'plugin';
  /** The notifier plugin and its instance the channel sends through. */
  plugin?: string;
  instance?: string;
}

export type ActionClass = 'read' | 'safe' | 'dangerous';

/** A policy decision: allowed, held for approval, or denied. */
export type Decision = 'allow' | 'confirm' | 'deny';

/** One audit log entry; see GET /api/v1/audit. */
export interface AuditEntry {
  /** 64-bit, so a string: a JSON number past 2^53 would be rounded. */
  id: string;
  ts: string;
  actor_kind: string;
  actor_id: string;
  action: string;
  /** The action's policy class; empty for an action the hub no longer knows. */
  class: ActionClass | '';
  target: string;
  decision: Decision;
  result: string;
  detail: Record<string, unknown>;
  /**
   * Whether the entry's seal checks: verified; unverified (forged, changed, or sealed with a key
   * this hub does not know); legacy (written before sealing started); unchecked (this hub holds
   * no hub CA key to check it).
   */
  verification: AuditVerification;
  /** A sealed entry's place in the chain of the master that sealed it. */
  seal_origin?: string;
  seal_seq?: number;
}

export type AuditVerification = 'verified' | 'unverified' | 'legacy' | 'unchecked';

/** One master's chain of sealed entries; see GET /api/v1/audit/verify. */
export interface AuditChainReport {
  origin: string;
  /** The highest sequence number seen. */
  last: number;
  verified: number;
  /** Sequence numbers whose seal does not check. */
  unverified?: number[];
  /** Sequence numbers no entry has: deleted entries. */
  missing?: { from: number; to: number }[];
  /** Sequence numbers whose entry does not follow the one before it: moved or replaced. */
  broken?: number[];
  /** Sequence numbers two different entries have. */
  duplicates?: number[];
}

/** What checking every seal and every master's chain of the whole audit log found. */
export interface AuditReport {
  ok: boolean;
  can_verify: boolean;
  entries: number;
  legacy: number;
  /** Entries without a seal written after sealing started. */
  unsealed: number;
  chains: AuditChainReport[] | null;
}

export interface AuditPage {
  /** Newest first. */
  entries: AuditEntry[];
  /** The before= cursor of the next, older page; absent on the last page. */
  next_before?: string;
  /** The before= cursor of the next page on a hub of an AP cluster, where entry ids are not unique. */
  next_cursor?: string;
  /** Every action policy knows, for the filter. */
  actions: string[];
}

/** Audit log filters; empty fields match everything. */
export interface AuditFilter {
  actor_kind?: string;
  /** Part of the actor id. */
  actor?: string;
  action?: string;
  /** One class, or several separated by commas ("safe,dangerous"). */
  class?: string;
  decision?: Decision;
  /** A device id: entries targeting its id, name or hostname. */
  device?: string;
  /** RFC 3339. */
  since?: string;
  until?: string;
}

/** A runbook file the hub loaded; see /api/v1/runbooks. */
export interface Runbook {
  id: string;
  description?: string;
  steps: number;
}

export interface RunbookList {
  runbooks: Runbook[];
  /** What is wrong with the files that could not be loaded. */
  errors: string[];
}

/** One step of a plan, with what policy would decide on it now. */
export interface RunbookPlanStep {
  id: string;
  type: string;
  what: string;
  /** Its kind within its type: an action's type, a check's type, a prompt's kind. */
  kind?: string;
  description?: string;
  target?: string;
  action?: string;
  class?: string;
  decision?: 'allow' | 'confirm' | 'deny';
  reason?: string;
  rollback?: RunbookPlanStep;
}

export interface RunbookPlan {
  id: string;
  description?: string;
  steps: RunbookPlanStep[];
}

export type RunbookRunStatus =
  | 'running'
  | 'waiting'
  | 'failed'
  | 'unknown'
  | 'rolling_back'
  | 'rollback_failed'
  | 'succeeded'
  | 'rolled_back'
  | 'stopped';

export interface RunbookPrompt {
  kind: 'input' | 'confirm';
  message: string;
  secret: boolean;
  timeout_ms: number;
}

export interface RunbookRollback {
  what: string;
  status: string;
  attempts: number;
  error?: string;
}

export interface RunbookStep {
  id: string;
  type: string;
  what: string;
  /** Its kind within its type: an action's type, a check's type, a prompt's kind. Absent from older runs. */
  kind?: string;
  /** An action step's policy class when the run started. */
  class?: 'read' | 'safe' | 'dangerous';
  description?: string;
  status: string;
  attempts: number;
  error?: string;
  /** The tail of what an exec action's command wrote on its latest attempt, credentials redacted, at most 4 KiB. */
  output?: string;
  prompt?: RunbookPrompt;
  rollback?: RunbookRollback;
}

export interface RunbookLogEntry {
  at: string;
  step?: string;
  actor?: string;
  message: string;
}

export interface RunbookRun {
  id: string;
  runbook_id: string;
  status: RunbookRunStatus;
  /** Named by an operator's decision, so it applies to the run as they saw it. */
  version: number;
  started_by: string;
  started_at: string;
  updated_at: string;
  finished_at?: string;
  can_retry: boolean;
  can_rollback: boolean;
  can_pass_over: boolean;
  /** The step whose rollback a pass-over has to name. */
  pass_over_step?: string;
  /** The step a skip has to name; skip_dangerous: skipping it asks for the password again. */
  can_skip: boolean;
  skip_step?: string;
  skip_dangerous?: boolean;
  /** The run has not finished: it may be stopped for good. */
  can_stop: boolean;
  phase: 'forward' | 'rollback';
  /** The prompt step waiting for an answer. */
  awaiting?: string;
  deadline?: string;
  error?: string;
  steps: RunbookStep[];
  log: RunbookLogEntry[];
}

/** withdrawn: the requester stopped waiting (a cancelled command, a closed terminal) before anyone decided. */
export type ApprovalStatus = 'pending' | 'approved' | 'denied' | 'expired' | 'withdrawn';

/** An action policy holds until someone approves it; see /api/v1/approvals. */
export interface Approval {
  id: string;
  created_at: string;
  expires_at: string;
  actor_kind: string;
  actor_id: string;
  action: string;
  class: ActionClass;
  target: string;
  /** The name of the device or panel target names by id; only a signed-in approver is sent it. */
  target_name?: string;
  /** The request's audit detail. */
  detail: Record<string, unknown>;
  status: ApprovalStatus;
  /** Who decided, as kind/id ("web/192.168.1.5", "approval_link/...", "timeout"); the requester for a withdrawn one. */
  decided_by?: string;
  decided_at?: string;
}

/** The admin's answer to the telemetry prompt; see GET /api/v1/telemetry and docs/telemetry.md. */
export interface TelemetrySetting {
  /** False until the admin answers: the UI then asks. */
  answered: boolean;
  enabled: boolean;
  /** HEARTH_TELEMETRY=off on the hub: nothing is sent and the UI does not ask. */
  disabled_by_env: boolean;
}

/** An action a panel widget allows its guests; see docs/panels.md. */
export interface PanelAction {
  /** Set by the hub: the action's key within its widget. */
  id: string;
  action: string;
  /** For device.restart: the service, as manager:name. */
  service?: string;
  /** Set by the hub: read or safe, never dangerous. */
  class: ActionClass;
}

export interface PanelWidget {
  /** Set by the hub when empty; kept across edits. */
  id: string;
  kind: 'device';
  /** The device ID. */
  entity: string;
  actions: PanelAction[];
}

export interface PanelLink {
  id: string;
  created_at: string;
  expires_at: string | null;
  revoked_at: string | null;
  status: 'active' | 'expired' | 'revoked';
}

export interface Panel {
  id: string;
  name: string;
  widgets: PanelWidget[];
  links: PanelLink[];
  created_at: string;
  updated_at: string;
}

/** What a panel save sends: IDs and classes are filled in by the hub. */
export interface PanelInput {
  name: string;
  widgets: { id?: string; kind: 'device'; entity: string; actions: { action: string; service?: string }[] }[];
}

/** A new share link: the only time its token is shown. */
export interface CreatedPanelLink {
  link: PanelLink;
  token: string;
  /** /p/<token> */
  path: string;
}

/** A read-only token of a dashboard such as Homepage; see docs/homepage.md. */
export interface DashboardToken {
  id: string;
  name: string;
  created_at: string;
  expires_at: string | null;
  revoked_at: string | null;
  status: 'active' | 'expired' | 'revoked';
}

/** A new dashboard token: the only time its secret is shown. */
export interface CreatedDashboardToken {
  token: DashboardToken;
  secret: string;
}

/** A panel as its guests see it: names and states, nothing else. */
export interface GuestPanel {
  name: string;
  widgets: {
    id: string;
    kind: 'device';
    name: string;
    status: DeviceStatus;
    last_seen: string | null;
    actions: { id: string; label: string }[];
  }[];
}

/** ApiError carries the hub's `{"error","code"}` body and the HTTP status. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** The answer's body, for errors that carry more than a message. */
  readonly body: unknown;

  constructor(status: number, code: string, message: string, body?: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.body = body;
  }
}

/** A request that never got an answer: the hub, or the network to it, is down. */
export class NetworkError extends Error {
  constructor(cause: unknown) {
    super(cause instanceof Error ? cause.message : 'network error', { cause });
    this.name = 'NetworkError';
  }
}

/** A success whose body is not the hub's JSON: something in front of the hub answered instead. */
export class NotHubError extends Error {
  constructor() {
    super("The hub answered with a page that isn't Hearth's (a sign-in proxy?): sign in again or reload.");
    this.name = 'NotHubError';
  }
}

const base = '/api/v1';

export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  const init: RequestInit = { method, credentials: 'same-origin', headers };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res: Response;
  try {
    res = await fetch(base + path, init);
  } catch (err) {
    throw new NetworkError(err);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  const text = await res.text().catch(() => '');
  let data: unknown = null;
  if (text.trim() !== '') {
    try {
      data = JSON.parse(text);
    } catch {
      // A success that is not JSON never comes from the hub's API: a proxy or a sign-in page answered.
      if (res.ok) {
        throw new NotHubError();
      }
    }
  }
  if (!res.ok) {
    const err = (data ?? {}) as Partial<{ error: string; code: string }>;
    throw new ApiError(res.status, err.code ?? 'unknown', err.error ?? `request failed with status ${String(res.status)}`, data);
  }
  return data as T;
}

export const api = {
  login: (password: string) => request<Session>('POST', '/login', { password }),
  logout: () => request<Reach | undefined>('POST', '/logout'),
  /** The current session, or null when not logged in. */
  session: async (): Promise<Session | null> => {
    try {
      return await request<Session>('GET', '/session');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        return null;
      }
      throw err;
    }
  },
  devices: async () => (await request<{ devices: Device[] }>('GET', '/devices')).devices,
  networkHosts: async () => (await request<{ hosts: NetworkHost[] }>('GET', '/network/hosts')).hosts,
  deviceMetrics: (id: string, range: MetricsRange = '1h') =>
    request<DeviceMetrics>('GET', `/devices/${encodeURIComponent(id)}/metrics?range=${encodeURIComponent(range)}`),
  metricsSparklines: () => request<MetricsSparklines>('GET', '/metrics/sparklines'),
  tlsInfo: () => request<TlsInfo>('GET', '/tls'),
  /** The hub machine's LAN addresses; see GET /api/v1/hub/addresses. */
  hubAddresses: async () => (await request<{ addresses: HubAddress[] }>('GET', '/hub/addresses')).addresses,
  tailscaleInfo: () => request<TailscaleInfo>('GET', '/tailscale'),
  configDrift: () => request<ConfigDrift>('GET', '/cluster/config-drift'),
  /**
   * `name` names the device that enrolls with the token; without it, the device takes its hostname.
   * `hub` lets a capable Linux device installed with it become a hub (it may receive the CA key): the hub
   * asks for the admin password again.
   */
  createToken: (opts: CreateTokenOptions = {}) => request<CreatedToken>('POST', '/tokens', opts),
  pendingTokens: async () => (await request<{ tokens: PendingToken[] }>('GET', '/tokens')).tokens,
  revokeToken: (id: string) => request<undefined>('DELETE', `/tokens/${encodeURIComponent(id)}`),
  audit: (filter: AuditFilter, before?: string) => {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(filter)) {
      if (typeof v === 'string' && v !== '') {
        q.set(k, v);
      }
    }
    if (before !== undefined) {
      q.set('before', before);
    }
    return request<AuditPage>('GET', `/audit?${q.toString()}`);
  },
  auditVerify: () => request<AuditReport>('GET', '/audit/verify'),
  /** Starts a scan of the hub's network; it ends with a network.scan.done event with its id. 409 while one runs. */
  scanNetwork: () => request<{ id: string }>('POST', '/network/scan'),
  /** Marks a host known or ignored, or neither again (''). */
  markNetworkHost: (mac: string, state: Exclude<NetworkHostState, 'adopted'>) =>
    request<undefined>(
      'POST',
      `/network/hosts/${encodeURIComponent(mac)}/${state === 'known' ? 'known' : state === 'ignored' ? 'ignore' : 'unmark'}`,
    ),
  /** Adopts a host as a device without an agent under a name, or renames it. */
  adoptNetworkHost: (mac: string, name: string) =>
    request<undefined>('POST', `/network/hosts/${encodeURIComponent(mac)}/adopt`, { name }),
  /** Stops listing an adopted host as a device. */
  unadoptNetworkHost: (mac: string) => request<undefined>('POST', `/network/hosts/${encodeURIComponent(mac)}/unadopt`),
  notifyChannels: async () => (await request<{ channels: NotifyChannel[] }>('GET', '/notify/channels')).channels,
  testNotifyChannel: (name: string) =>
    request<undefined>('POST', `/notify/channels/${encodeURIComponent(name)}/test`),
  /** The newest approvals: pending ones, or all of them. */
  approvals: (status: 'pending' | 'all') => request<Approval[]>('GET', `/approvals?status=${status}`),
  /** Approving takes the admin password again; a wrong or missing one is a 403 reauth_failed. */
  approveApproval: (id: string, password: string) =>
    request<undefined>('POST', `/approvals/${encodeURIComponent(id)}/approve`, { password }),
  denyApproval: (id: string) => request<undefined>('POST', `/approvals/${encodeURIComponent(id)}/deny`),
  /** The approval an approval link is for; needs no session, and does not use the link. */
  approvalLink: (token: string) => request<Approval>('POST', '/approval-link', { token }),
  /** Denies through an approval link, which this spends. A link cannot approve. */
  denyApprovalLink: (token: string) => request<undefined>('POST', '/approval-link/deny', { token }),
  runbooks: () => request<RunbookList>('GET', '/runbooks'),
  /** What a run would do. Nothing is executed. */
  runbookPlan: (id: string) => request<RunbookPlan>('GET', `/runbooks/${encodeURIComponent(id)}/plan`),
  startRunbook: (id: string) => request<RunbookRun>('POST', `/runbooks/${encodeURIComponent(id)}/runs`),
  runbookRuns: () => request<{ runs: RunbookRun[] }>('GET', '/runbook-runs').then((r) => r.runs),
  runbookRun: (id: string) => request<RunbookRun>('GET', `/runbook-runs/${encodeURIComponent(id)}`),
  answerRunbookPrompt: (id: string, step: string, value: string) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/answer`, { step, value }),
  retryRunbookRun: (id: string, version: number) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/retry`, { version }),
  rollbackRunbookRun: (id: string, version: number) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/rollback`, { version }),
  passOverRunbookStep: (id: string, step: string, version: number) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/pass-over`, { step, version }),
  skipRunbookStep: (id: string, step: string, version: number) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/skip`, { step, version }),
  stopRunbookRun: (id: string, version: number) =>
    request<RunbookRun>('POST', `/runbook-runs/${encodeURIComponent(id)}/stop`, { version }),
  telemetry: () => request<TelemetrySetting>('GET', '/telemetry'),
  /** Stores the admin's answer: yes sends anonymous usage stats weekly, no sends nothing. */
  setTelemetry: (enabled: boolean) => request<TelemetrySetting>('PUT', '/telemetry', { enabled }),
  panels: async () => (await request<{ panels: Panel[] }>('GET', '/panels')).panels,
  createPanel: (p: PanelInput) => request<Panel>('POST', '/panels', p),
  updatePanel: (id: string, p: PanelInput) => request<Panel>('PUT', `/panels/${encodeURIComponent(id)}`, p),
  deletePanel: (id: string) => request<Reach | undefined>('DELETE', `/panels/${encodeURIComponent(id)}`),
  /** expiresIn is a duration such as "24h"; empty for a link that never expires. */
  createPanelLink: (id: string, expiresIn: string) =>
    request<CreatedPanelLink>('POST', `/panels/${encodeURIComponent(id)}/links`, expiresIn ? { expires_in: expiresIn } : {}),
  revokePanelLink: (id: string, link: string) =>
    request<Reach | undefined>('DELETE', `/panels/${encodeURIComponent(id)}/links/${encodeURIComponent(link)}`),
  dashboardTokens: async () => (await request<{ tokens: DashboardToken[] }>('GET', '/dashboard/tokens')).tokens,
  /** expiresIn is a duration such as "720h"; empty for a token that never expires. */
  createDashboardToken: (name: string, expiresIn: string) =>
    request<CreatedDashboardToken>('POST', '/dashboard/tokens', expiresIn ? { name, expires_in: expiresIn } : { name }),
  revokeDashboardToken: (id: string) =>
    request<Reach | undefined>('DELETE', `/dashboard/tokens/${encodeURIComponent(id)}`),
  /** A panel through its share link; needs no session. */
  guestPanel: (token: string) => request<GuestPanel>('GET', `/guest/${encodeURIComponent(token)}`),
  guestAction: (token: string, widget: string, action: string) =>
    request<{ ok: boolean }>('POST', `/guest/${encodeURIComponent(token)}/actions`, { widget, action }),
};

/**
 * Subscribes to a share link's change notices: onChange runs whenever an
 * entity on the panel changes. Returns a closer.
 */
export function subscribeGuestEvents(token: string, h: { onOpen: () => void; onChange: () => void; onError: () => void }): () => void {
  const es = new EventSource(`${base}/guest/${encodeURIComponent(token)}/events`);
  es.onopen = () => {
    h.onOpen();
  };
  es.onerror = () => {
    es.close();
    h.onError();
  };
  es.addEventListener('changed', () => {
    h.onChange();
  });
  return () => {
    es.close();
  };
}

export interface EventHandlers {
  onOpen: () => void;
  onEvent: (ev: DeviceEvent) => void;
  /** Network discovery found a new host, or one came back. */
  onNetworkHost: () => void;
  /** A network scan asked for from the UI or CLI ended. */
  onNetworkScanDone: (done: NetworkScanDone) => void;
  /** The stream broke; the caller decides when to reconnect. */
  onError: () => void;
}

const eventTypes: DeviceEventType[] = ['device.online', 'device.offline', 'device.updated'];

/** Subscribes to the hub's server-sent device events. Returns a closer. */
export function subscribeEvents(h: EventHandlers): () => void {
  const es = new EventSource(`${base}/events`);
  const onMessage = (msg: MessageEvent<string>) => {
    try {
      h.onEvent(JSON.parse(msg.data) as DeviceEvent);
    } catch {
      // A malformed event is skipped; the next refetch repairs the cache.
    }
  };
  es.onopen = () => {
    h.onOpen();
  };
  es.onerror = () => {
    es.close();
    h.onError();
  };
  for (const t of eventTypes) {
    es.addEventListener(t, onMessage);
  }
  for (const t of ['network.device.new', 'network.device.returned']) {
    es.addEventListener(t, () => {
      h.onNetworkHost();
    });
  }
  es.addEventListener('network.scan.done', (msg: MessageEvent<string>) => {
    try {
      h.onNetworkScanDone(JSON.parse(msg.data) as NetworkScanDone);
    } catch {
      // As above.
    }
  });
  return () => {
    es.close();
  };
}

/** One line of a log stream. */
export interface LogLine {
  /** When it was written (RFC 3339), or null if the source does not say. */
  ts: string | null;
  text: string;
}

export interface LogStreamHandlers {
  /** New lines; skipped counts lines dropped before them because the reader was slow. */
  onLines: (lines: LogLine[], skipped: number) => void;
  /** The stream ended: refused, failed, or the source ended (no error). */
  onEnd: (error?: string) => void;
}

/**
 * Streams a device's log source (manager:name, such as systemd:nginx.service):
 * its last tail lines, then new ones. Returns a closer; closing ends the
 * stream on the device too. It does not reconnect: every stream opened is a
 * policy decision and an audit entry.
 */
export function streamDeviceLogs(device: string, source: string, tail: number, h: LogStreamHandlers): () => void {
  const ctl = new AbortController();
  const q = new URLSearchParams({ source, tail: String(tail) });
  const run = async () => {
    const res = await fetch(`${base}/devices/${encodeURIComponent(device)}/logs?${q.toString()}`, {
      credentials: 'same-origin',
      headers: { Accept: 'text/event-stream' },
      signal: ctl.signal,
    });
    if (!res.ok || !res.body) {
      const err = ((await res.json().catch(() => null)) ?? {}) as Partial<{ error: string }>;
      h.onEnd(err.error ?? `request failed with status ${String(res.status)}`);
      return;
    }
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        h.onEnd('the hub closed the stream');
        return;
      }
      buf += value;
      let i;
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const block = buf.slice(0, i);
        buf = buf.slice(i + 2);
        let event = '';
        let data = '';
        for (const line of block.split('\n')) {
          if (line.startsWith('event: ')) {
            event = line.slice(7);
          } else if (line.startsWith('data: ')) {
            data += line.slice(6);
          }
        }
        if (event === 'lines') {
          const m = JSON.parse(data) as { lines: LogLine[]; skipped?: number };
          h.onLines(m.lines, m.skipped ?? 0);
        } else if (event === 'end') {
          const m = JSON.parse(data) as { error?: string };
          ctl.abort();
          h.onEnd(m.error);
          return;
        }
      }
    }
  };
  run().catch((err: unknown) => {
    if (!ctl.signal.aborted) {
      h.onEnd(err instanceof Error ? err.message : String(err));
    }
  });
  return () => {
    ctl.abort();
  };
}
