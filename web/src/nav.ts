// The app's map: a flat list of sections down the left, some holding a few pages, and the command
// bar's search over them. Kept apart from the components so node --test can check it
// (web/test/nav.test.mjs).

export type Page =
  | 'home'
  | 'devices'
  | 'network'
  | 'platforms'
  | 'integrations'
  | 'automations'
  | 'runbooks'
  | 'panels'
  | 'approvals'
  | 'audit'
  | 'settings'
  | 'access'
  | 'policy'
  | 'notifications'
  | 'ai'
  | 'backup'
  | 'plugins'
  | 'deviceplugins'
  | 'cluster';

export type SectionId = 'home' | 'devices' | 'network' | 'integrations' | 'automations' | 'activity' | 'settings';

export interface NavPage {
  id: Page;
  label: string;
  hash: string;
  /** A page the navigation lists under another one: that one shows as open while it is. */
  under?: Page;
}

/** A section of the app: one entry of the navigation, with its pages. */
export interface Section {
  id: SectionId;
  label: string;
  pages: NavPage[];
}

const homePage: NavPage = { id: 'home', label: 'Home', hash: '#/' };
const home: Section = { id: 'home', label: 'Home', pages: [homePage] };

/** The Devices list. The bare #/ is Home. */
export const devicesHash = '#/devices';

export const sections: Section[] = [
  home,
  { id: 'devices', label: 'Devices', pages: [{ id: 'devices', label: 'Devices', hash: devicesHash }] },
  { id: 'network', label: 'Network', pages: [{ id: 'network', label: 'Network', hash: '#/network' }] },
  {
    id: 'integrations',
    label: 'Platforms',
    // One link, as the side navigation has no section of two: the overview of integrations is a page
    // of Platforms, reached from there and from the command bar.
    pages: [
      { id: 'platforms', label: 'Platforms', hash: '#/integrations' },
      { id: 'integrations', label: 'All integrations', hash: '#/integrations/all', under: 'platforms' },
    ],
  },
  {
    id: 'automations',
    label: 'Automations',
    pages: [
      { id: 'automations', label: 'Automations', hash: '#/automations' },
      { id: 'runbooks', label: 'Runbooks', hash: '#/runbooks' },
      { id: 'panels', label: 'Panels', hash: '#/panels' },
    ],
  },
  {
    id: 'activity',
    label: 'Activity',
    // The audit log first: Activity opens on what happened; the waiting approvals are counted on
    // the section and on their page's entry. Notifications are configuration: under Settings.
    pages: [
      { id: 'audit', label: 'Audit log', hash: '#/audit' },
      { id: 'approvals', label: 'Approvals', hash: '#/approvals' },
    ],
  },
  {
    id: 'settings',
    label: 'Settings',
    pages: [
      { id: 'settings', label: 'General', hash: '#/settings' },
      { id: 'access', label: 'Access & tokens', hash: '#/settings/access' },
      // Its link is older than the section it is in, and kept: docs and other pages use it.
      { id: 'notifications', label: 'Notifications', hash: '#/notifications' },
      { id: 'policy', label: 'Policy', hash: '#/settings/policy' },
      { id: 'ai', label: 'AI', hash: '#/settings/ai' },
      { id: 'backup', label: 'Backup', hash: '#/settings/backup' },
      { id: 'plugins', label: 'Plugins', hash: '#/settings/plugins' },
      { id: 'deviceplugins', label: 'Device plugins', hash: '#/settings/device-plugins', under: 'plugins' },
      { id: 'cluster', label: 'Cluster', hash: '#/cluster' },
    ],
  },
];

const allPages = sections.flatMap((s) => s.pages);
const byLength = [...allPages].sort((a, b) => b.hash.length - a.hash.length);

/** A page's entry. */
export function navPage(id: Page): NavPage {
  return allPages.find((p) => p.id === id) ?? homePage;
}

/** Links that open a page with something already under way. */
export const addDeviceHash = '#/add-device';
export const connectPlatformHash = '#/integrations/connect';
/** The New panel wizard: a page of its own, so a reload keeps it. */
export const newPanelHash = '#/panels/new';

/** Whether a hash opens the New panel wizard. */
export function isNewPanelHash(hash: string): boolean {
  const path = hash.split('?')[0] ?? hash;
  return path === newPanelHash || path === `${newPanelHash}/`;
}

/**
 * Whether a hub plugin is listed under Platforms in the navigation: an integration, or a plugin with
 * pages of its own, as the Platforms page counts them. A notifier or an AI model is set up from
 * Notifications or AI instead; its page stays listed while it is open, so the open page is marked.
 */
export function listedUnderPlatforms(plugin: { kinds: string[]; pages: number; open: boolean }): boolean {
  return plugin.open || plugin.kinds.includes('integration') || plugin.pages > 0;
}

/** The audit log filtered to one device: the Device filter set to it. */
export const auditDeviceHash = (id: string): string => `#/audit?device=${encodeURIComponent(id)}`;

/** The device an audit log link filters to (its ?device=), or ''. */
export function auditDeviceOfHash(hash: string): string {
  const q = hash.indexOf('?');
  if (q < 0 || pageOf(hash) !== 'audit') {
    return '';
  }
  return new URLSearchParams(hash.slice(q + 1)).get('device') ?? '';
}

/**
 * Where an old link leads now. Docs, tips and bookmarks still name the places pages had before the
 * navigation was redrawn: Kubernetes and Proxmox had pages of their own, then lived under Platforms,
 * and the overview of integrations was a Settings page. Proxmox VE is the Proxmox plugin's now: a
 * link to a built-in server leads to the plugin's page, and so does a link to a built-in ESPHome
 * device or Kubernetes cluster: those are the ESPHome and Kubernetes plugins' now. Undefined when
 * the hash is current.
 */
export function canonicalHash(hash: string): string | undefined {
  for (const old of ['#/proxmox', '#/platforms/proxmox', '#/integrations/proxmox']) {
    if (hash === old || hash.startsWith(`${old}/`)) {
      return '#/integrations/plugins/proxmox';
    }
  }
  if (hash === '#/integrations/esphome' || hash.startsWith('#/integrations/esphome/')) {
    return '#/integrations/plugins/esphome';
  }
  for (const old of ['#/kubernetes', '#/platforms/kubernetes', '#/integrations/kubernetes']) {
    if (hash === old || hash.startsWith(`${old}/`)) {
      return '#/integrations/plugins/kubernetes';
    }
  }
  if (hash === '#/platforms' || hash === '#/platforms/') {
    return '#/integrations';
  }
  if (hash.startsWith('#/platforms/')) {
    const moved = `#/integrations/${hash.slice('#/platforms/'.length)}`;
    return canonicalHash(moved) ?? moved;
  }
  // A plugin's pages were at #/integrations/<plugin>/<instance>/<page> before they moved under plugins/.
  if (hash.startsWith('#/integrations/')) {
    const rest = hash.slice('#/integrations/'.length);
    const first = rest.split(/[/?]/)[0] ?? '';
    if (first !== '' && !['all', 'connect', 'plugins'].includes(first)) {
      return `#/integrations/plugins/${rest}`;
    }
  }
  if (hash === '#/settings/integrations') {
    return '#/integrations/all';
  }
  // A device's Configuration tab was at #/devices/<id>/settings (or settings/), named after no tab it has now.
  const device = /^#\/devices\/([^/?]+)\/settings\/?(\?.*)?$/.exec(hash);
  if (device?.[1] && device[1] !== 'plugin') {
    return `#/devices/${device[1]}/${configurationSegment}${device[2] ?? ''}`;
  }
  // The runbook editor was at #/runbooks/edit/<id>.yaml: the extension says nothing a name does not.
  const editor = /^#\/runbooks\/edit\/([^/?]+)\.yaml(\?.*)?$/.exec(hash);
  if (editor?.[1] && !/\.(yml|yaml)$/.test(decode(editor[1]))) {
    return `${runbookEditPrefix}${editor[1]}${editor[2] ?? ''}`;
  }
  // The Activity section has no page of its own: it opens on the audit log, as its entry does.
  if (hash === '#/activity' || hash === '#/activity/') {
    return '#/audit';
  }
  return undefined;
}

/** The page a URL hash names. Anything unknown is Home; a device link is Devices. */
export function pageOf(hash: string): Page {
  // A query (#/audit?device=…) is the page's own: it names no other page.
  const h = (canonicalHash(hash) ?? hash).split('?')[0] ?? '';
  if (h === addDeviceHash) {
    return 'devices';
  }
  // The longest link wins: #/settings/access is Access, not General at #/settings.
  return byLength.find((p) => p.hash !== '#/' && (h === p.hash || h.startsWith(`${p.hash}/`)))?.id ?? 'home';
}

/**
 * Whether a hash names no page: pageOf reads it as Home only because it knows nothing there. The
 * bare #/ (and no hash at all) is Home itself.
 */
export function isUnknownHash(hash: string): boolean {
  const h = canonicalHash(hash) ?? hash;
  const page = pageOf(h);
  if (page === 'home') {
    return !['', '#', '#/'].includes(h);
  }
  // The Settings pages but Plugins (which has tabs) are one link each: #/settings/cluster is no page,
  // not General.
  if (settingsLeaves.includes(page)) {
    const own = navPage(page).hash;
    const path = h.split('?')[0] ?? h;
    return path !== own && path !== `${own}/`;
  }
  // A page that draws only some links under its own: #/automations/offline-alert is no page, not the list.
  const routes = subRoutes[page];
  if (routes) {
    const own = navPage(page).hash;
    const path = h.split('?')[0] ?? h;
    if (!path.startsWith(`${own}/`)) {
      return false;
    }
    const [first, ...rest] = path.slice(own.length + 1).split('/').filter(Boolean);
    if (first === undefined) {
      return false;
    }
    const takes = Object.hasOwn(routes, first) ? routes[first] : undefined;
    return takes === undefined || rest.length < takes[0] || rest.length > takes[1];
  }
  return false;
}

/** The pages of Settings with nothing under their link. */
const settingsLeaves: Page[] = ['settings', 'access', 'policy', 'ai', 'backup', 'deviceplugins'];

/**
 * The links a page draws under its own, by their first segment, with how many segments may follow
 * it (fewest, most): an automation's edit/<id>, a runbook's run/<id>, a new one from a template
 * (new/<template>). A page listed with none draws nothing under its link; a page not listed takes
 * anything there (a device's id and tab).
 */
const subRoutes: Partial<Record<Page, Record<string, readonly [number, number]>>> = {
  automations: { new: [0, 1], edit: [1, 1] },
  runbooks: { new: [0, 1], edit: [1, 1], plan: [1, 1], run: [1, 1] },
  panels: { new: [0, 0] },
  platforms: { connect: [0, 0], plugins: [1, 3] },
  integrations: {},
  approvals: {},
  audit: {},
  network: {},
  notifications: {},
  cluster: {},
};

const runPrefix = '#/runbooks/run/';
const runbookEditPrefix = '#/runbooks/edit/';

/**
 * The link that opens a runbook file in the editor: its name without .yaml (#/runbooks/edit/disk-check).
 * A .yml file keeps its extension, so the link still names that file.
 */
export function runbookEditHash(file: string): string {
  const stem = file.endsWith('.yaml') ? file.slice(0, -'.yaml'.length) : file;
  // foo.yml.yaml keeps its name: without .yaml it would read as foo.yml.
  return runbookEditPrefix + encodeURIComponent(stem.endsWith('.yml') || stem.endsWith('.yaml') ? file : stem);
}

/** The runbook file an editor link opens (disk-check.yaml for #/runbooks/edit/disk-check), or undefined. */
export function runbookFileOfHash(hash: string): string | undefined {
  const h = canonicalHash(hash) ?? hash;
  const path = h.split('?')[0] ?? h;
  if (!path.startsWith(runbookEditPrefix) || path.length === runbookEditPrefix.length) {
    return undefined;
  }
  const seg = decode(path.slice(runbookEditPrefix.length));
  return seg.endsWith('.yml') || seg.endsWith('.yaml') ? seg : `${seg}.yaml`;
}

/** The key of an automation in breadcrumbs' names: the crumb is called by its description once known. */
export function automationNameKey(id: string): string {
  return `automation/${id}`;
}

/** The key of a runbook, by id, in breadcrumbs' names: its plan's crumb and its runs' parent crumb. */
export function runbookNameKey(id: string): string {
  return `runbook/${id}`;
}

/** The key of a runbook file in breadcrumbs' names: the editor's crumb (the file as runbookFileOfHash reads it). */
export function runbookFileNameKey(file: string): string {
  return `runbook-file/${file}`;
}

/** The key of the runbook a run is of, in breadcrumbs' names: the value is the runbook's id. */
export function runRunbookKey(runId: string): string {
  return `run-runbook/${runId}`;
}

/** The runbook run a hash opens (#/runbooks/run/<id>), or ''. */
export function runOfHash(hash: string): string {
  const path = hash.split('?')[0] ?? hash;
  return path.startsWith(runPrefix) && !isUnknownHash(path) ? decode(path.slice(runPrefix.length)) : '';
}

/** The key of a run in breadcrumbs' names: the crumb is called by it ("Run of 9 Dec, 14:32") once known. */
export function runNameKey(id: string): string {
  return `run/${id}`;
}

/** The section a page belongs to. */
export function sectionOf(page: Page): Section {
  return sections.find((s) => s.pages.some((p) => p.id === page)) ?? home;
}

/** Where a section's entry leads: its first page. */
export function sectionHash(section: Section): string {
  return section.pages[0]?.hash ?? '#/';
}

/**
 * The pages the side navigation lists under a section's own entry. The entry leads to the first page,
 * so a first page named as its section (Automations under Automations) is the entry itself, not
 * listed again.
 */
export function railPages(section: Section, shown: NavPage[]): NavPage[] {
  return shown.filter((p, i) => !(i === 0 && p.label === section.label && p.hash === sectionHash(section)));
}

/** The page the navigation marks as open for a page: itself, or the page it is listed under. */
export function shownPage(page: Page): Page {
  return navPage(page).under ?? page;
}

/**
 * Whether a hash opens the Connect wizard for a notifier (?category=notify): Add channel opens it
 * from Settings, Notifications, so it is shown there, though Platforms draws it.
 */
export function isNotifierWizardHash(hash: string): boolean {
  const h = canonicalHash(hash) ?? hash;
  const q = h.indexOf('?');
  const path = q < 0 ? h : h.slice(0, q);
  return (
    (path === connectPlatformHash || path === `${connectPlatformHash}/`) &&
    q >= 0 &&
    new URLSearchParams(h.slice(q + 1)).get('category') === 'notify'
  );
}

/** The page the navigation marks as open for a hash: shownPage, but the notifier wizard is Notifications'. */
export function markedPageOfHash(hash: string): Page | undefined {
  if (isUnknownHash(hash)) {
    return undefined;
  }
  return isNotifierWizardHash(hash) ? 'notifications' : shownPage(pageOf(hash));
}

/** The section the navigation opens for a hash: the section of the page it marks. */
export function sectionOfHash(hash: string): Section {
  return sectionOf(markedPageOfHash(hash) ?? pageOf(hash));
}

/**
 * A section's pages as the navigation lists them. A page listed under another one is left out; the
 * Cluster page is offered on a cluster member only, and stays listed while it is open.
 */
export function pagesOf(section: Section, opts: { cluster: boolean; current: Page }): NavPage[] {
  return section.pages.filter((p) => !p.under && (p.id !== 'cluster' || opts.cluster || opts.current === 'cluster'));
}

const devicePrefix = '#/devices/';

/** The tabs of a device's page; Overview is the bare device link. settings is the Configuration tab. */
export const deviceTabs = ['overview', 'metrics', 'containers', 'logs', 'plugins', 'settings'] as const;
export type DeviceTab = (typeof deviceTabs)[number];

/** The Configuration tab's link segment: named as the tab is. It was /settings before. */
const configurationSegment = 'configuration';

/** A tab's segment in a device link. */
const tabSegment = (tab: DeviceTab): string => (tab === 'settings' ? configurationSegment : tab);

/**
 * The link that opens a device on the Devices page, at one of its tabs. focus names a row of that
 * tab to bring into view (on Settings, a capability: "shell" is the Terminal row).
 */
export function deviceHash(id: string, tab: DeviceTab = 'overview', focus?: string): string {
  return (
    devicePrefix +
    encodeURIComponent(id) +
    (tab === 'overview' ? '' : `/${tabSegment(tab)}`) +
    (focus ? `?focus=${encodeURIComponent(focus)}` : '')
  );
}

/** The path of a device link, without its ?focus=. */
function devicePath(hash: string): string {
  const q = hash.indexOf('?');
  return (q < 0 ? hash : hash.slice(0, q)).slice(devicePrefix.length);
}

/** The row a device link brings into view (its ?focus=), if any. */
export function deviceFocusOfHash(hash: string): string | undefined {
  if (!hash.startsWith(devicePrefix)) {
    return undefined;
  }
  const q = hash.indexOf('?');
  return q < 0 ? undefined : (new URLSearchParams(hash.slice(q + 1)).get('focus') ?? undefined) || undefined;
}

/** The device a hash opens, if it is a device link: #/devices/<id> or #/devices/<id>/<tab>. */
export function deviceOfHash(hash: string): string | undefined {
  if (!hash.startsWith(devicePrefix)) {
    return undefined;
  }
  // An id is encoded, so its own slashes are %2F: the first raw slash ends it.
  const raw = devicePath(hash).split('/')[0] ?? '';
  if (raw === '') {
    return undefined;
  }
  try {
    return decodeURIComponent(raw);
  } catch {
    return undefined;
  }
}

/** The tab of a device link; Overview when it names none, or one there is not. */
export function deviceTabOfHash(hash: string): DeviceTab {
  if (deviceOfHash(hash) === undefined) {
    return 'overview';
  }
  const tab = devicePath(hash).split('/')[1] ?? '';
  if (tab === configurationSegment) {
    return 'settings';
  }
  return (deviceTabs as readonly string[]).includes(tab) ? (tab as DeviceTab) : 'overview';
}

const pluginsPrefix = '#/settings/plugins';

/** The tabs of Settings, Plugins; Installed is the bare link. Device plugins is a page of its own. */
export const pluginTabs = ['installed', 'browse', 'sources', 'dropins'] as const;
export type PluginTab = (typeof pluginTabs)[number];

/** The link that opens Settings, Plugins at one of its tabs. */
export function pluginsHash(tab: PluginTab = 'installed'): string {
  return tab === 'installed' ? pluginsPrefix : `${pluginsPrefix}/${tab}`;
}

/** The tab of a plugins link; Installed when it names none, or one there is not. */
export function pluginTabOfHash(hash: string): PluginTab {
  const tab = hash.startsWith(`${pluginsPrefix}/`) ? (hash.slice(pluginsPrefix.length + 1).split('/')[0] ?? '') : '';
  return (pluginTabs as readonly string[]).includes(tab) ? (tab as PluginTab) : 'installed';
}

const planPrefix = '#/runbooks/plan/';

/** The link that opens the Runbooks page at one runbook, its plan shown and Start run a press away. */
export function planHash(id: string): string {
  return planPrefix + encodeURIComponent(id);
}

/** The runbook a hash asks the plan of, if it is such a link. */
export function planOfHash(hash: string): string | undefined {
  if (!hash.startsWith(planPrefix) || hash.length === planPrefix.length) {
    return undefined;
  }
  try {
    return decodeURIComponent(hash.slice(planPrefix.length));
  } catch {
    return undefined;
  }
}

/** One step of the path to the open page, the app's name first. The last has no link. */
export interface Crumb {
  label: string;
  hash?: string;
}

/** The root of every breadcrumb trail: the service's name, as Cloudscape names it. */
export const rootLabel = 'Hearth';

function decode(seg: string): string {
  try {
    return decodeURIComponent(seg);
  } catch {
    return seg;
  }
}

/** What a hash says beyond its page's own link: a device, a plugin, "new", "edit/<id>", as one crumb. */
function tailLabel(h: string, page: Page, names: Record<string, string>): string | undefined {
  if (page === 'plugins' || page === 'deviceplugins') {
    return undefined;
  }
  const own = navPage(page).hash;
  const path = h.split('?')[0] ?? h;
  if (!path.startsWith(`${own}/`)) {
    return undefined;
  }
  const segs = path
    .slice(own.length + 1)
    .split('/')
    .filter(Boolean)
    .map(decode);
  const named = (s: string | undefined) => (s === undefined ? undefined : (names[s] ?? s));
  switch (segs[0]) {
    case undefined:
      return undefined;
    case 'new':
      return 'New';
    case 'connect':
      return 'Connect';
    case 'run':
      // #/runbooks/run/<id>: a run of a runbook, by when it started once known, never by its id.
      return (segs[1] !== undefined ? names[runNameKey(segs[1])] : undefined) ?? 'Run';
    case 'plugin':
      // #/devices/plugin/<name>/<device>: the device.
      return named(segs.at(-1));
    case 'edit':
      if (page === 'automations' && segs[1] !== undefined) {
        return names[automationNameKey(segs[1])] ?? segs[1];
      }
      if (page === 'runbooks' && segs[1] !== undefined) {
        const file = runbookFileOfHash(path);
        return (file !== undefined ? names[runbookFileNameKey(file)] : undefined) ?? segs[1];
      }
      return named(segs[1]);
    case 'plan':
      if (page === 'runbooks' && segs[1] !== undefined) {
        return names[runbookNameKey(segs[1])] ?? segs[1];
      }
      return named(segs[1]);
    case 'plugins':
      return named(segs[1]);
    default:
      return named(segs[0]);
  }
}

/**
 * The trail to the page a hash opens, mirroring the side navigation: Hearth, then the section when it
 * lists several pages, then the page, then what is open inside it (a device, a plugin, a new
 * automation). names says what to call an id or a plugin (a device's name); an id with no name is
 * shown as it is. Home, the trail's own root, and an unknown link have none.
 */
export function breadcrumbs(hash: string, names: Record<string, string> = {}): Crumb[] {
  const h = canonicalHash(hash) ?? hash;
  if (isUnknownHash(h) || pageOf(h) === 'home') {
    return [];
  }
  if (isNotifierWizardHash(h)) {
    // Opened by Add channel on Settings, Notifications: the trail leads back there.
    const n = navPage('notifications');
    const s = sectionOf('notifications');
    return [
      { label: rootLabel, hash: '#/' },
      { label: s.label, hash: sectionHash(s) },
      { label: n.label, hash: n.hash },
      { label: 'New channel' },
    ];
  }
  const page = pageOf(h);
  const np = navPage(page);
  const section = sectionOf(page);
  const trail: Crumb[] = [{ label: rootLabel, hash: '#/' }];
  const add = (c: Crumb) => {
    // A section of one page is its page: not named twice.
    if (trail[trail.length - 1]?.label !== c.label) {
      trail.push(c);
    }
  };
  if (section.pages.filter((p) => !p.under).length > 1) {
    add({ label: section.label, hash: sectionHash(section) });
  }
  if (np.under) {
    const parent = navPage(np.under);
    add({ label: parent.label, hash: parent.hash });
  }
  add({ label: np.label, hash: np.hash });
  // A run is of a runbook: its plan is the crumb before it, by the runbook's name, once known.
  const run = page === 'runbooks' ? runOfHash(h) : '';
  const runbook = run ? names[runRunbookKey(run)] : undefined;
  if (runbook) {
    trail.push({ label: names[runbookNameKey(runbook)] ?? runbook, hash: planHash(runbook) });
  }
  const tail = tailLabel(h, page, names);
  if (tail !== undefined) {
    trail.push({ label: tail });
  } else {
    delete trail[trail.length - 1]?.hash;
  }
  return trail;
}

/**
 * The browser tab's title for a trail: what is open first, then the page and its section, the app's
 * name last ("nas-sim · Devices · Hearth"). Home is the app's name alone.
 */
export function documentTitle(crumbs: Crumb[], notFound = false): string {
  if (notFound) {
    return `Page not found · ${rootLabel}`;
  }
  const parts = crumbs.slice(1).map((c) => c.label).reverse();
  return [...parts, rootLabel].join(' · ');
}

export type CommandKind = 'Go to' | 'Device' | 'Platform' | 'Runbook' | 'Automation' | 'Channel' | 'Run';

/**
 * Something the command bar can do: open a page, a device, a platform or a
 * runbook's plan, or run something of the UI itself. A Run command never acts
 * on a device: what changes the lab still asks on its own page.
 */
export interface Command {
  kind: CommandKind;
  label: string;
  /** A second line: the section of a page, the state of a device. */
  hint: string;
  /** Where the command leads. */
  hash?: string;
  /** The theme the command switches to, instead of leading anywhere. */
  theme?: 'light' | 'dark';
  /** Something the bar starts itself, besides leading to hash: a scan of the hub's network. */
  run?: 'scan';
}

export interface CommandDevice {
  id: string;
  name: string;
  hostname: string;
  status: string;
}

/** What the command bar searches besides the pages. */
export interface CommandSources {
  devices: CommandDevice[];
  /** Hub plugins' pages (Lamps), each with its link. */
  pluginPages?: { label: string; hash: string }[];
  /** Devices hub plugins report, with what their plugin is called and the device's own page. */
  pluginDevices?: { name: string; plugin: string; hash: string }[];
  runbooks?: { id: string; description?: string }[];
  /** Automations, by id. */
  automations?: { id: string; description: string }[];
  /** Notification channels, by name. */
  channels?: { name: string; type: string; plugin?: string; instance?: string }[];
  /** Whether this hub is a cluster member: the Cluster page is offered on one only. */
  cluster: boolean;
  /** The theme in use: the other one is offered. */
  theme?: 'light' | 'dark';
  /** Whether runbooks can be written in the UI (the hub keeps its configuration in the store). */
  editable?: boolean;
}

/** At most this many results of one kind, so a long list of one kind leaves room for the others. */
const maxPerKind = 4;
const maxResults = 10;

/** What the UI itself can run: offered on an empty bar, and found by name. */
function runCommands(src: Pick<CommandSources, 'editable' | 'theme' | 'cluster'>): Command[] {
  const runs: Command[] = [
    { kind: 'Run', label: 'Add a device', hint: 'Install command', hash: addDeviceHash },
    { kind: 'Run', label: 'Scan my network', hint: 'Network', hash: '#/network', run: 'scan' },
    { kind: 'Run', label: 'New automation', hint: 'Editor', hash: '#/automations/new' },
    { kind: 'Run', label: 'Connect a platform', hint: 'Kubernetes, Proxmox and more, as plugins', hash: connectPlatformHash },
  ];
  if (src.editable) {
    runs.push({ kind: 'Run', label: 'New runbook', hint: 'Editor', hash: '#/runbooks/new' });
  }
  runs.push(
    { kind: 'Run', label: 'New channel', hint: 'Notifications', hash: `${connectPlatformHash}?category=notify` },
    { kind: 'Run', label: 'New panel', hint: 'Panels', hash: newPanelHash },
  );
  if (src.cluster) {
    runs.push({ kind: 'Run', label: 'Add a hub', hint: 'Cluster', hash: '#/cluster' });
  }
  if (src.theme) {
    const other = src.theme === 'dark' ? 'light' : 'dark';
    runs.push({
      kind: 'Run',
      label: `Switch to the ${other} theme`,
      hint: 'This browser',
      theme: other,
    });
  }
  return runs;
}

/**
 * What a query finds, in this order: pages, devices, platforms, runbooks, automations,
 * notification channels, then what the UI can run, at most maxPerKind of each. Every word of the
 * query must appear in the name; an empty query finds nothing.
 */
export function findCommands(query: string, src: CommandSources): Command[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) {
    return [];
  }
  const matches = (text: string) => words.every((w) => text.toLowerCase().includes(w));
  const pages: Command[] = [];
  for (const section of sections) {
    for (const p of section.pages) {
      // A section of one page is found once, by its own name.
      const words = section.pages.length > 1 ? `${p.label} ${section.label}` : p.label;
      if ((p.id !== 'cluster' || src.cluster) && matches(words)) {
        // "General" alone says nothing in a list of results: it is the Settings section's own page.
        const label = p.id === 'settings' ? 'Settings' : p.label;
        pages.push({ kind: 'Go to', label, hint: section.label, hash: p.hash });
      }
    }
  }
  const groups: Command[][] = [
    pages,
    [
      ...src.devices
        .filter((d) => matches(`${d.name} ${d.hostname}`))
        .map((d): Command => ({ kind: 'Device', label: d.name || d.hostname || d.id, hint: d.status, hash: deviceHash(d.id) })),
      ...(src.pluginDevices ?? [])
        .filter((d) => matches(`${d.name} ${d.plugin}`))
        .map((d): Command => ({ kind: 'Device', label: d.name, hint: `From ${d.plugin}`, hash: d.hash })),
    ],
    [
      ...(src.pluginPages ?? [])
        .filter((p) => matches(`${p.label} plugin platform`))
        .map((p): Command => ({ kind: 'Platform', label: p.label, hint: 'Plugin', hash: p.hash })),
    ],
    (src.runbooks ?? [])
      .filter((r) => matches(`${r.id} runbook plan`))
      .map((r) => ({ kind: 'Runbook', label: r.id, hint: r.description ?? 'Plan and start', hash: planHash(r.id) })),
    (src.automations ?? [])
      .filter((a) => a.id !== '' && matches(`${a.id} ${a.description} automation`))
      .map((a) => ({
        kind: 'Automation',
        label: a.id,
        hint: a.description || 'Automation',
        hash: `#/automations/edit/${encodeURIComponent(a.id)}`,
      })),
    (src.channels ?? [])
      .filter((c) => matches(`${c.name} ${c.plugin ?? c.type} channel notification`))
      .map((c) => ({ kind: 'Channel', label: c.name, hint: `${channelTarget(c.plugin ?? c.type, c.instance)} channel`, hash: '#/notifications' })),
    runCommands(src).filter((r) => matches(r.label)),
  ];
  return groups.flatMap((g) => g.slice(0, maxPerKind)).slice(0, maxResults);
}

/** What a channel sends through: its notifier plugin (by label or name) and instance, as "ntfy · phone". */
export function channelTarget(plugin: string, instance?: string): string {
  return instance ? `${plugin} · ${instance}` : plugin;
}

/** What the bar offers before anything is typed: the places opened last, else what the UI can run. */
export function emptyCommands(recent: Command[], src: Pick<CommandSources, 'editable' | 'theme'> & { cluster?: boolean }): Command[] {
  return recent.length > 0 ? recent : runCommands({ ...src, cluster: src.cluster ?? false }).filter((r) => r.theme === undefined).slice(0, 4);
}

/** How many places the bar remembers. */
export const maxRecent = 5;

/**
 * The places opened from the bar, newest first, once cmd opened: each once, at most maxRecent.
 * Only what leads somewhere is remembered; a theme switch or a scan is not a place.
 */
export function rememberRecent(recent: Command[], cmd: Command): Command[] {
  if (cmd.hash === undefined || cmd.theme !== undefined || cmd.run !== undefined) {
    return recent;
  }
  const entry: Command = { kind: cmd.kind, label: cmd.label, hint: cmd.hint, hash: cmd.hash };
  return [entry, ...recent.filter((r) => r.hash !== cmd.hash || r.label !== cmd.label)].slice(0, maxRecent);
}

/** The remembered places from what a browser stored; anything malformed is dropped. */
export function parseRecent(stored: string | null): Command[] {
  if (!stored) {
    return [];
  }
  try {
    const v: unknown = JSON.parse(stored);
    if (!Array.isArray(v)) {
      return [];
    }
    return v
      .filter(
        (c): c is Command =>
          typeof c === 'object' &&
          c !== null &&
          typeof (c as Command).kind === 'string' &&
          typeof (c as Command).label === 'string' &&
          typeof (c as Command).hint === 'string' &&
          typeof (c as Command).hash === 'string' &&
          (c as Command).hash?.startsWith('#/') === true,
      )
      .slice(0, maxRecent);
  } catch {
    return [];
  }
}
