// What the Home page says: the health line, the "Needs attention" inbox and the first steps of a new
// install. Kept apart from the components so node --test can check it (web/test/home.test.mjs).

import type { AutomationRun } from './api/admin.ts';
import type { AutomationSummary } from './api/automations.ts';
import type { Approval, AuditEntry, DashboardToken, Device, Disk, NotifyChannel, Runbook, RunbookRun } from './api/client.ts';
import type { InstalledPlugin } from './api/pluginregistry.ts';
import { webActorLabel } from './actor.ts';
import { actorNames, actorText, requestLabel, startedByLabel, type ActorNames } from './audit.ts';
import { downWord, membersDown, type ClusterMember } from './cluster.ts';
import { errorSummary } from './components/pluginErrors.ts';
import { mainDisks } from './devicepage.ts';
import { diskUse, type DeviceCounts } from './devices.ts';
import { connectPlatformHash, deviceHash, navPage } from './nav.ts';
import type { PlatformRow } from './platforms.ts';
import { pluginPageHash } from './pluginui.ts';

/** attention: something went wrong or waits for you; update: something newer is ready. */
export type ItemKind = 'attention' | 'update';

/** What an item is about: the health line counts each with its own noun. */
export type AttentionGroup =
  | 'offline'
  | 'hub'
  | 'disk'
  | 'channel'
  | 'failed-automation'
  | 'failed-runbook'
  | 'approval'
  | 'answer'
  | 'file'
  | 'platform'
  | 'plugin'
  | 'token'
  | 'update';

/** A platform as Home counts it: set up, and whether it reports an error (platformHealthOf). */
export interface PlatformHealth {
  /** The plugin that provides it. */
  name: string;
  /** What its pages call it: "Pi-hole". */
  label: string;
  setUp: boolean;
  error: boolean;
  /** The error as the plugin or the hub said it, for "Show details". */
  raw?: string;
  href: string;
  /** Its connections that are Connected, as Platforms counts "N connected"; when not given, 1 if set up and not in error. */
  connected?: number;
  /** Its connections in Error, as Platforms counts them; 1 when in error and not given. */
  errors?: number;
}

/**
 * Home's platforms from the rows of the Platforms list, one per plugin: in error when any of its
 * connections is (Error, or its plugin not running), as Platforms counts "with errors". The figure
 * counts the connections, as Platforms does; Needs attention lists the plugin once.
 */
export function platformHealthOf(rows: readonly PlatformRow[]): PlatformHealth[] {
  const out: PlatformHealth[] = [];
  for (const r of rows) {
    const bad = r.status === 'error' || r.status === 'unreachable';
    const setUp = r.status !== 'unset';
    const p = out.find((x) => x.name === r.plugin);
    if (!p) {
      out.push({
        name: r.plugin,
        label: r.label,
        setUp,
        error: bad,
        raw: (bad && r.error) || undefined,
        href: bad ? r.hash : pluginPageHash(r.plugin),
        connected: r.status === 'connected' ? 1 : 0,
        errors: bad ? 1 : 0,
      });
      continue;
    }
    p.setUp ||= setUp;
    p.connected = (p.connected ?? 0) + (r.status === 'connected' ? 1 : 0);
    if (bad) {
      p.errors = (p.errors ?? 0) + 1;
      if (!p.error) {
        p.error = true;
        p.raw = r.error || undefined;
        p.href = r.hash;
      }
    }
  }
  return out;
}

/** Who asked for an approval, as the audit log names them: "admin (web, 10.0.0.2)", an automation by its name. */
function requestedBy(kind: string, id: string, names: ActorNames): string {
  return kind === 'web' ? webActorLabel(id) : actorText(kind, id, names);
}

/** The platforms in error: the one rule for Home's figure and its Needs attention items. */
export function erringPlatforms(platforms: readonly PlatformHealth[]): PlatformHealth[] {
  return platforms.filter((p) => p.setUp && p.error);
}

export interface AttentionItem {
  key: string;
  kind: ItemKind;
  group: AttentionGroup;
  /** danger: it went wrong; warn: it might; accent: it waits for you; offline: a device is off, as Devices draws it. */
  tone: 'danger' | 'warn' | 'accent' | 'offline';
  title: string;
  detail?: string;
  /** The raw error behind the detail, for "Show details": never the detail itself. */
  raw?: string;
  href: string;
  /** The link's words: what clicking does. */
  action: string;
  /** The device a disk item is about: it does not count as healthy. */
  device?: string;
}

/** How full a device's fullest disk is now, in whole percent; absent when it reports none. */
export interface DeviceUsage {
  disk?: number;
  /** The volume of disk when it is not the root: "/data". */
  diskMount?: string;
}

/** From this share on, a disk needs a look: a warning to 95%, a problem from there. */
export const usageLimit = 90;
const usageDanger = 95;

/** Read-only image file systems (an ISO, a squashfs root): full by design, never running out. */
const imageFS = new Set(['iso9660', 'udf', 'erofs', 'cramfs', 'squashfs']);

/**
 * Whether a volume's fill says something: not a read-only image, and not a macOS disk image or
 * installer mounted under /Volumes at 100% (facts carry no read-only flag; a mounted .dmg is full).
 */
function counts(d: Pick<Disk, 'fstype' | 'mountpoint'>, pct: number): boolean {
  return !imageFS.has(d.fstype) && !(d.mountpoint.startsWith('/Volumes/') && pct >= 100);
}

/**
 * How full each online device's disks are now, from the facts the device list carries: the fullest
 * volume that matters (mainDisks, so snap loops and system volumes never count; read-only images
 * neither). An offline device's figures are old: it is left out. The device list carries no memory
 * use, so Home does not judge memory.
 */
export function deviceUsage(devices: Device[]): Record<string, DeviceUsage> {
  const out: Record<string, DeviceUsage> = {};
  for (const d of devices) {
    if (d.status !== 'online') {
      continue;
    }
    let disk: { pct: number; mount: string } | undefined;
    for (const v of mainDisks(d.facts.disks ?? []).shown) {
      const pct = diskUse(v);
      if (pct !== undefined && counts(v, pct) && (disk === undefined || pct > disk.pct)) {
        disk = { pct, mount: v.mountpoint };
      }
    }
    out[d.id] = disk === undefined ? {} : disk.mount === '/' ? { disk: disk.pct } : { disk: disk.pct, diskMount: disk.mount };
  }
  return out;
}

/** A channel whose last send failed: a test from the UI, or an automation's message. */
export interface FailingChannel {
  channel: string;
  at: string;
  test: boolean;
  /** The automation that sent it, when one did. */
  automation?: string;
  error: string;
}

/**
 * The channels whose last send failed, newest first: the last test, or the last message an
 * automation sent through them, as the audit log recorded it ("error: …"). A later success clears
 * one; a channel no longer set up is left out.
 */
export function failingChannels(entries: AuditEntry[], channels: NotifyChannel[], now: number): FailingChannel[] {
  const names = new Set(channels.map((c) => c.name));
  const last = newestBy(
    entries.filter((e) => names.has(e.target) && (e.result === 'ok' || e.result.startsWith('error'))),
    (e) => e.target,
    (e) => e.ts,
  );
  return last
    .filter((e) => e.result.startsWith('error') && now - Date.parse(e.ts) < failureWindow)
    .sort((a, b) => Date.parse(b.ts) - Date.parse(a.ts))
    .map((e) => ({
      channel: e.target,
      at: e.ts,
      test: e.action === 'notify.test',
      ...(e.action === 'automation.notify' && e.actor_kind === 'automation' && e.actor_id ? { automation: e.actor_id } : {}),
      error: e.result.replace(/^error:\s*/, ''),
    }));
}

/** The audit actions that send through a channel: a test from the UI and an automation's message. */
const channelSendActions = ['notify.test', 'automation.notify'];

/** The query key of Home's reads of the channel sends, to read them again. */
export const channelSendsKey = ['home', 'channel-sends'] as const;

/**
 * Home's reads of the channels' last sends, one per action, only when a channel is set up. Never
 * polled: read on mount and on focus, and again when Home invalidates channelSendsKey.
 */
export function channelSendQueries<T>(read: (action: string) => Promise<T>, enabled: boolean) {
  return channelSendActions.map((action) => ({
    queryKey: [...channelSendsKey, action],
    queryFn: () => read(action),
    enabled,
  }));
}

/** What the inbox is built from. A source not loaded (or not on this hub) is undefined. */
export interface HomeSources {
  devices?: Device[];
  approvals?: Approval[];
  runbookRuns?: RunbookRun[];
  automationRuns?: AutomationRun[];
  automations?: AutomationSummary[];
  runbooks?: Runbook[];
  plugins?: InstalledPlugin[];
  platforms?: PlatformHealth[];
  /** The devices plugins report, as the Devices list shows them. */
  pluginDevices?: PluginDeviceItem[];
  dashboardTokens?: DashboardToken[];
  /** The members of this hub's AP cluster; undefined on a hub outside one. */
  cluster?: ClusterMember[];
  /** How full each online device is (deviceUsage). */
  usage?: Record<string, DeviceUsage>;
  /** The channels whose last send failed (failingChannels). */
  channels?: FailingChannel[];
}

/** A plugin's device, for Home: its name, where it opens, its plugin, and the status the Devices filter reads. */
export interface PluginDeviceItem {
  key: string;
  name: string;
  /** What the Devices list calls its state: "Unreachable", "Offline". */
  word: string;
  /** The plugin's name for itself: "Pi-hole". */
  label: string;
  href: string;
  as?: 'online' | 'offline';
}

/**
 * An automation or a runbook as the inbox names it: its description as the title, its id in the
 * detail ("Automation check-fail"); with no description, the id is the title.
 */
function runName(kind: 'Automation' | 'Runbook', id: string, names: ActorNames): { title: string; id?: string } {
  const name = kind === 'Automation' ? names.automation(id) : names.runbook(id);
  return name ? { title: name, id: `${kind} ${id}` } : { title: `${kind} ${id}` };
}

/** "Automation check-fail · 5 min ago", or the time alone when the title is the id. */
function withId(n: { id?: string }, rest: string): string {
  return n.id ? `${n.id} · ${rest}` : rest;
}

const day = 24 * 60 * 60 * 1000;
/** A failure older than this is history, not news. */
const failureWindow = 7 * day;
/** A token that expires within this is worth a word. */
const expiryWindow = 7 * day;

const failedRunbook = new Set<string>(['failed', 'rollback_failed', 'unknown']);
const failedAutomation = new Set(['failed', 'denied']);

/** The newest of each group, by a time field. */
function newestBy<T>(list: T[], group: (x: T) => string, at: (x: T) => string): T[] {
  const out = new Map<string, T>();
  for (const x of list) {
    const prev = out.get(group(x));
    if (!prev || Date.parse(at(x)) > Date.parse(at(prev))) {
      out.set(group(x), x);
    }
  }
  return [...out.values()];
}

function name(d: Device): string {
  return d.name || d.hostname || d.id;
}

function ago(iso: string, now: number): string {
  const s = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (s < 90) {
    return 'just now';
  }
  const m = Math.round(s / 60);
  if (m < 90) {
    return `${String(m)} min ago`;
  }
  const h = Math.round(m / 60);
  if (h < 36) {
    return `${String(h)} h ago`;
  }
  return `${String(Math.round(h / 24))} days ago`;
}

/**
 * A failed run's error in plain words, for the inbox; the raw error goes behind "Show details".
 * The hub's errors name policy ids and Go wrapping ("run: automation.exec by automation/x: …").
 */
export function runErrorText(error: string): string {
  const e = error.toLowerCase();
  if (e.includes('not granted to this automation')) {
    return 'Policy denied a risky step: trust this automation on the Policy page, or have it ask for approval.';
  }
  if (e.includes('denied')) {
    return 'Policy denied a step.';
  }
  if (e.includes('not connected') || e.includes('offline')) {
    return 'The device was not connected.';
  }
  if (e.includes('deadline exceeded') || e.includes('timed out') || e.includes('timeout')) {
    return 'A step took too long.';
  }
  return 'A step failed.';
}

function inDays(iso: string, now: number): string {
  const d = Math.ceil((Date.parse(iso) - now) / day);
  return d <= 1 ? 'within a day' : `in ${String(d)} days`;
}

/**
 * Everything that needs a look, most urgent first: approvals, offline devices, hubs of the cluster
 * that are down, disks and memory nearly full, channels that could not send, failed runs (one per
 * automation or runbook whose last run failed), files the hub cannot load, platforms and plugins in
 * trouble and tokens about to expire, then updates.
 */
export function attentionItems(src: HomeSources, now: number): AttentionItem[] {
  const out: AttentionItem[] = [];
  const names = new Map((src.devices ?? []).map((d) => [d.id, name(d)]));
  const actors = actorNames(src.automations, src.runbooks);
  for (const a of src.approvals ?? []) {
    const on = a.target ? ` on ${a.target_name || names.get(a.target) || a.target}` : '';
    out.push({
      key: `approval/${a.id}`,
      kind: 'attention',
      group: 'approval',
      tone: 'accent',
      title: `${requestLabel(a.action)}${on}: waiting for approval`,
      detail: `Requested by ${requestedBy(a.actor_kind, a.actor_id, actors)} ${ago(a.created_at, now)}`,
      href: '#/approvals',
      action: 'Review',
    });
  }
  const devices = (src.devices ?? []).slice().sort((a, b) => name(a).localeCompare(name(b)));
  for (const d of devices) {
    if (d.status === 'offline') {
      out.push({
        key: `offline/${d.id}`,
        kind: 'attention',
        group: 'offline',
        tone: 'offline',
        title: `${name(d)} is offline`,
        detail: `Last seen ${ago(d.last_seen, now)}`,
        href: deviceHash(d.id),
        action: 'Open',
      });
    }
  }
  // Every row Devices lists as offline is here, plugins' devices too, so the counts agree.
  for (const p of src.pluginDevices ?? []) {
    if (p.as === 'offline') {
      out.push({
        key: `offline/plugin/${p.key}`,
        kind: 'attention',
        group: 'offline',
        tone: 'offline',
        title: `${p.name} is ${p.word.toLowerCase()}`,
        detail: `From ${p.label}`,
        href: p.href,
        action: 'Open',
      });
    }
  }
  for (const m of membersDown(src.cluster ?? [])) {
    const down = downWord(m);
    out.push({
      key: `hub/${m.id}`,
      kind: 'attention',
      group: 'hub',
      tone: down === 'down' ? 'danger' : 'warn',
      title: `Hub ${m.id} is ${down === 'down' ? 'unreachable' : down}`,
      detail: m.roles.includes('storage')
        ? 'Until it is back or removed, the records it stores have a copy fewer.'
        : 'The other hubs go on serving the UI and the devices.',
      href: navPage('cluster').hash,
      action: 'Open Cluster',
    });
  }
  for (const d of devices) {
    const u = src.usage?.[d.id];
    const pct = u?.disk;
    if (pct !== undefined && pct >= usageLimit) {
      out.push({
        key: `disk/${d.id}`,
        kind: 'attention',
        group: 'disk',
        tone: pct >= usageDanger ? 'danger' : 'warn',
        title: `${name(d)} is running out of disk space`,
        detail: u?.diskMount ? `${u.diskMount} ${String(pct)}% full` : `Disk ${String(pct)}% full`,
        href: deviceHash(d.id),
        action: 'Open',
        device: d.id,
      });
    }
  }
  for (const c of src.channels ?? []) {
    if (c.automation) {
      // An automation's message can fail before it reaches the channel (its template, a cancelled
      // run): the title says only that it failed, the error is behind Show details.
      const n = runName('Automation', c.automation, actors);
      out.push({
        key: `channel/${c.channel}`,
        kind: 'attention',
        group: 'channel',
        tone: 'danger',
        title: `Last message to ${c.channel} failed`,
        detail: `Sent by ${n.title} ${ago(c.at, now)}`,
        raw: c.error,
        href: `#/automations/edit/${encodeURIComponent(c.automation)}`,
        action: 'Open automation',
      });
      continue;
    }
    out.push({
      key: `channel/${c.channel}`,
      kind: 'attention',
      group: 'channel',
      tone: 'danger',
      title: `Channel ${c.channel} could not send`,
      detail: `${c.test ? 'The test message' : 'The last message'} failed ${ago(c.at, now)}: ${errorSummary(c.error)}`,
      raw: c.error,
      href: navPage('notifications').hash,
      action: 'Open',
    });
  }
  for (const r of src.runbookRuns ?? []) {
    if (r.status === 'waiting' && r.awaiting) {
      const n = runName('Runbook', r.runbook_id, actors);
      out.push({
        key: `runbook-wait/${r.id}`,
        kind: 'attention',
        group: 'answer',
        tone: 'accent',
        title: `${n.title} is waiting for you`,
        detail: withId(n, `Started ${ago(r.started_at, now)} by ${startedByLabel(r.started_by)}`),
        href: `#/runbooks/run/${encodeURIComponent(r.id)}`,
        action: 'Answer',
      });
    }
  }
  for (const r of newestBy(
    src.runbookRuns ?? [],
    (r) => r.runbook_id,
    (r) => r.started_at,
  )) {
    const at = r.finished_at ?? r.updated_at;
    if (failedRunbook.has(r.status) && now - Date.parse(at) < failureWindow) {
      const n = runName('Runbook', r.runbook_id, actors);
      out.push({
        key: `runbook/${r.id}`,
        kind: 'attention',
        group: 'failed-runbook',
        tone: 'danger',
        title: `${r.status === 'rollback_failed' ? 'Rollback failed' : r.status === 'unknown' ? 'Run stopped, a step did not answer' : 'Run failed'}: ${n.title}`,
        detail: withId(n, r.error ? `${ago(at, now)}: ${runErrorText(r.error)}` : ago(at, now)),
        raw: r.error || undefined,
        href: `#/runbooks/run/${encodeURIComponent(r.id)}`,
        action: 'Open run',
      });
    }
  }
  const runs = (src.automationRuns ?? []).filter((r) => r.automation_id);
  for (const r of newestBy(
    runs,
    (r) => r.automation_id ?? '',
    (r) => r.started_at,
  )) {
    if (failedAutomation.has(r.status) && now - Date.parse(r.finished_at) < failureWindow) {
      const id = r.automation_id ?? '';
      const n = runName('Automation', id, actors);
      out.push({
        key: `automation/${r.id}`,
        kind: 'attention',
        group: 'failed-automation',
        tone: 'danger',
        title: `${r.status === 'denied' ? 'Run denied' : 'Run failed'}: ${n.title}`,
        detail: withId(n, r.error ? `${ago(r.finished_at, now)}: ${runErrorText(r.error)}` : ago(r.finished_at, now)),
        raw: r.error || undefined,
        href: `#/automations/edit/${encodeURIComponent(id)}`,
        action: 'Open',
      });
    }
  }
  for (const a of src.automations ?? []) {
    if (a.problems.length > 0) {
      out.push({
        key: `automation-file/${a.file}`,
        kind: 'attention',
        group: 'file',
        tone: 'warn',
        title: `Automation file ${a.file} cannot load`,
        detail: a.problems[0]?.message,
        href: a.id ? `#/automations/edit/${encodeURIComponent(a.id)}` : '#/automations',
        action: 'Fix',
      });
    }
  }
  const platforms = erringPlatforms(src.platforms ?? []);
  for (const p of platforms) {
    out.push({
      key: `platform/${p.name}`,
      kind: 'attention',
      group: 'platform',
      tone: 'danger',
      title: `${p.label} cannot be read`,
      detail: p.raw ? errorSummary(p.raw, p.label) : 'A read of its connection failed.',
      raw: p.raw || undefined,
      href: p.href,
      action: 'Open',
    });
  }
  for (const p of src.plugins ?? []) {
    // A platform's plugin that stopped is listed once, as the platform.
    if (p.error && !platforms.some((x) => x.name === p.name)) {
      out.push({
        key: `plugin-error/${p.name}`,
        kind: 'attention',
        group: 'plugin',
        tone: 'danger',
        title: `Plugin ${p.name} is not running`,
        detail: 'It stopped with an error.',
        raw: p.error,
        href: '#/settings/plugins',
        action: 'Open',
      });
    }
  }
  for (const t of src.dashboardTokens ?? []) {
    if (t.status === 'active' && t.expires_at && Date.parse(t.expires_at) - now < expiryWindow) {
      out.push({
        key: `dashboard-token/${t.id}`,
        kind: 'attention',
        group: 'token',
        tone: 'warn',
        title: `Dashboard token ${t.name} expires ${inDays(t.expires_at, now)}`,
        detail: 'The dashboard that reads with it stops updating then.',
        href: '#/panels',
        action: 'Renew',
      });
    }
  }
  for (const d of devices) {
    if (d.agent_version?.upgrade_available) {
      out.push({
        key: `upgrade/${d.id}`,
        kind: 'update',
        group: 'update',
        tone: 'warn',
        title: `${name(d)} runs an older agent`,
        detail: `${d.agent_version.agent}; the hub runs ${d.agent_version.hub}`,
        href: deviceHash(d.id),
        action: 'Upgrade',
      });
    }
  }
  for (const p of src.plugins ?? []) {
    if (p.update) {
      out.push({
        key: `plugin-update/${p.name}`,
        kind: 'update',
        group: 'update',
        tone: 'warn',
        title: `Plugin ${p.name} ${p.update.version} is out`,
        detail: `This hub runs ${p.version}`,
        href: '#/settings/plugins',
        action: 'Review',
      });
    }
  }
  return out;
}

export interface Health {
  attention: number;
  updates: number;
  /** Online devices. */
  healthy: number;
  devices: number;
  /** The items of each group, for the health line's nouns. */
  counts: Partial<Record<AttentionGroup, number>>;
}

/**
 * The counts of the health line, from the same items the inbox lists, and the devices online and in
 * all as Devices counts them (devices.ts deviceCounts).
 */
export function health(items: AttentionItem[], devices: Pick<DeviceCounts, 'online' | 'total'>): Health {
  const counts: Partial<Record<AttentionGroup, number>> = {};
  for (const i of items) {
    counts[i.group] = (counts[i.group] ?? 0) + 1;
  }
  return {
    attention: items.filter((i) => i.kind === 'attention').length,
    updates: items.filter((i) => i.kind === 'update').length,
    // A device online with a disk or its memory nearly full is not healthy.
    healthy: devices.online - new Set(items.flatMap((i) => (i.device ? [i.device] : []))).size,
    devices: devices.total,
    counts,
  };
}

/** Each group's count in words, singular and plural, in the order the health line says them. */
const groupWords: [AttentionGroup, string, string][] = [
  ['offline', 'device offline', 'devices offline'],
  ['hub', 'hub down', 'hubs down'],
  ['disk', 'disk nearly full', 'disks nearly full'],
  ['channel', 'channel failing', 'channels failing'],
  ['failed-automation', 'automation failing', 'automations failing'],
  ['failed-runbook', 'runbook failing', 'runbooks failing'],
  ['approval', 'approval waiting', 'approvals waiting'],
  ['answer', 'runbook waiting for you', 'runbooks waiting for you'],
  ['file', 'automation file broken', 'automation files broken'],
  ['platform', 'platform with an error', 'platforms with errors'],
  ['plugin', 'plugin stopped', 'plugins stopped'],
  ['token', 'token expiring', 'tokens expiring'],
  ['update', 'update', 'updates'],
];

/**
 * "1 device offline · 1 automation failing · 1 device healthy": each kind of thing counted with its own
 * noun, leaving out what is zero.
 */
export function healthLine(h: Health): string {
  if (h.devices === 0 && h.attention === 0 && h.updates === 0) {
    return 'No devices yet';
  }
  const parts: string[] = [];
  for (const [g, one, many] of groupWords) {
    const n = h.counts[g] ?? 0;
    if (n > 0) {
      parts.push(`${String(n)} ${n === 1 ? one : many}`);
    }
  }
  // "0 devices healthy" says nothing the offline count did not.
  if (h.devices > 0 && (h.healthy > 0 || parts.length === 0)) {
    parts.push(
      parts.length === 0 && h.healthy === h.devices
        ? h.devices === 1
          ? '1 device, healthy'
          : `All ${String(h.devices)} devices healthy`
        : `${String(h.healthy)} ${h.healthy === 1 ? 'device' : 'devices'} healthy`,
    );
  }
  return parts.join(' · ');
}

/** The automation every hub has from the start: it does not count as one you made. */
export const builtInAutomations = new Set(['new-device-alerts']);

/**
 * How many platforms are connected, for the first steps: the hub plugins that provide one and are
 * set up, such as the official Pi-hole plugin once its URL is filled in. No platform is built in.
 * Undefined while they are loading.
 */
export function connectedPlatforms(plugins: { setUp: boolean }[] | undefined): number | undefined {
  return plugins?.filter((p) => p.setUp).length;
}

export type StepId = 'device' | 'notify' | 'integration' | 'automation';

export interface FirstStep {
  id: StepId;
  title: string;
  detail: string;
  done: boolean;
  href: string;
  action: string;
}

/** Where a step sends the viewer back to when it is done: Home, as the hash `#/`. */
const backHome = encodeURIComponent('#/');

/** A link that returns to Home once its page has done its work (`return=` is read by slice E's Connect platform wizard, which may not be on main yet; until then it is ignored). */
export function returningHome(href: string): string {
  return `${href}${href.includes('?') ? '&' : '?'}return=${backHome}`;
}

/**
 * The first steps of a new install, in order, or none once all are done. Undefined while any of
 * what decides them is still loading, so an install that is past them never sees them flash.
 */
export function firstSteps(state: {
  devices?: number;
  channels?: number;
  platforms?: number;
  automations?: AutomationSummary[];
}): FirstStep[] | undefined {
  const { devices, channels, platforms, automations } = state;
  if (devices === undefined || channels === undefined || platforms === undefined || automations === undefined) {
    return undefined;
  }
  const own = automations.filter((a) => !builtInAutomations.has(a.id)).length;
  const steps: FirstStep[] = [
    {
      id: 'device',
      title: 'Add your first device',
      detail: 'Run one command on a Pi, a NAS or a laptop. It shows up here within seconds.',
      done: devices > 0,
      href: '#/add-device',
      action: 'Add device',
    },
    {
      id: 'notify',
      title: 'Get notified',
      detail: 'Set up ntfy or Telegram, so an offline device or a failed run reaches your phone.',
      done: channels > 0,
      href: returningHome(`${connectPlatformHash}?category=notify`),
      action: 'Set up a channel',
    },
    {
      id: 'integration',
      title: 'Connect what you already run',
      detail: 'Kubernetes, Talos, Proxmox, Pi-hole, Beszel, ESPHome, OpenWrt, OPNsense or UniFi: Hearth reads it, installs nothing there.',
      done: platforms > 0,
      href: returningHome(connectPlatformHash),
      action: 'Connect',
    },
    {
      id: 'automation',
      title: 'Create your first automation',
      detail: 'Start from a template, such as a message when a device goes offline.',
      done: own > 0,
      href: '#/automations',
      action: 'Pick a template',
    },
  ];
  return steps.every((s) => s.done) ? [] : steps;
}
