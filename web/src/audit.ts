// How the audit log reads: who did it, what they did and to what, in plain words. The raw actor,
// action and target stay in a tooltip, since the CLI and policy files use them. Kept apart from
// the components so node --test can check it (web/test/audit.test.mjs).

/** What an action did, in a few words. An action not named here is spelled out from its name. */
const actionNames: Record<string, string> = {
  'admin.login': 'Signed in',
  'admin.reauth': 'Confirmed the password',
  'admin.set_password': 'Set the admin password',
  'token.create': 'Created an enrollment token',
  'token.revoke': 'Revoked an enrollment token',
  'device.enroll': 'Enrolled a device',
  'device.revoke': 'Revoked a device',
  'device.remove': 'Removed a device',
  'device.read': 'Viewed a device',
  'device.metrics': 'Viewed metrics',
  'device.logs': 'Read logs',
  'device.net_edges': 'Viewed neighbors and connections',
  'device.restart': 'Restarted a service',
  'device.exec': 'Ran a program',
  'device.shell': 'Opened a terminal',
  'device.shell.record': 'Opened a recorded terminal',
  'device.upgrade': 'Upgraded the agent',
  'device.capabilities.set': 'Changed what the hub may do',
  'device.capabilities.raise': 'Allowed the hub to do more',
  'device.docker.list': 'Listed containers',
  'device.docker.logs': 'Read container logs',
  'device.docker.start': 'Started a container',
  'device.docker.stop': 'Stopped a container',
  'device.docker.restart': 'Restarted a container',
  'network.topology': 'Viewed the network map',
  'network.scan': 'Scanned the network',
  'cluster.token.create': 'Created a hub join token',
  'cluster.join': 'A hub joined',
  'cluster.promote': 'Promoted a hub',
  'cluster.demote': 'Demoted a hub',
  'cluster.remove': 'Removed a hub',
  'cluster.ca.rotate': 'Started rotating the hub certificates',
  'cluster.ca.finish': 'Finished rotating the hub certificates',
  'cluster.ca.abort': 'Aborted rotating the hub certificates',
  'cluster.ca.fetch_key': 'Fetched the hub signing key',
  'cluster.node_cert.renew': 'Renewed a hub certificate',
  'automation.apply': 'Saved an automation',
  'automation.plan': 'Previewed an automation',
  'automation.webhook': 'Called a webhook',
  'automation.notify': 'Sent a notification',
  'automation.restart': 'Automation restarted a service',
  'automation.exec': 'Automation ran a program',
  'notify.test': 'Sent a test notification',
  'runbook.start': 'Started a runbook',
  'approval.approve': 'Approved an action',
  'approval.deny': 'Denied an action',
  'hub.backup': 'Downloaded a backup',
  'hub.restore': 'Restored a backup',
  'hub.scheduled_backup': 'Made a scheduled backup',
  'config.import': 'Changed the configuration',
  'config.import.first': 'Loaded the first configuration',
  'config.export': 'Exported the configuration',
  'telemetry.set': 'Changed usage stats sharing',
  'ai.explain': 'Asked AI to explain a device',
  'ai.automation.draft': 'Asked AI to draft an automation',
  'ai.runbook.draft': 'Asked AI to draft a runbook',
};

/** Words of action names that read better spelled out. */
const words: Record<string, string> = {
  kube: 'Kubernetes',
  ca: 'CA',
  mcp: 'MCP',
  ai: 'AI',
  vip: 'virtual IP',
  esphome: 'ESPHome',
  openwrt: 'OpenWrt',
  opnsense: 'OPNsense',
  unifi: 'UniFi',
  ap: 'access point',
  dnsmasq: 'dnsmasq',
  net_edges: 'neighbors',
  docker: 'container',
};

/** An action's name in plain words: "network.topology" reads "Viewed the network map". */
export function actionLabel(action: string): string {
  const named = actionNames[action];
  if (named) {
    return named;
  }
  const text = action
    .split('.')
    .map((w) => words[w] ?? w.replaceAll('_', ' '))
    .join(' ');
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Who acted, in plain words: "admin/env:HEARTH_ADMIN_PASSWORD" reads "admin (password from environment)". */
export function actorLabel(kind: string, id: string): string {
  switch (kind) {
    case 'admin':
      if (id === 'env:HEARTH_ADMIN_PASSWORD') {
        return 'admin (password from environment)';
      }
      if (id === 'operator') {
        return 'admin (configuration files)';
      }
      return id ? `admin on the hub (${id})` : 'admin on the hub';
    case 'web':
      return id ? `Web UI from ${id}` : 'Web UI';
    case 'automation':
      return id.startsWith('runbook/') ? `Runbook ${id.slice('runbook/'.length)}` : `Automation ${id}`;
    case 'hub':
      return id ? `Hub ${id}` : 'Hub';
    case 'token':
      return 'A device enrolling';
    case 'join_token':
      return 'A hub joining';
    case 'approval_link':
      return id ? `Approval link from ${id}` : 'Approval link';
    case 'mcp':
      return `AI assistant ${id}`;
    case 'guest':
      return id.startsWith('panel/') ? `Guest of panel ${id.slice('panel/'.length)}` : 'Panel guest';
    case 'dashboard':
      return 'Dashboard';
  }
  return id ? `${kind}/${id}` : kind;
}

/** The kinds of actor the "Who" filter offers. */
export const actorKinds: { id: string; label: string }[] = [
  { id: 'web', label: 'Web UI' },
  { id: 'admin', label: 'Admin on the hub' },
  { id: 'automation', label: 'Automations and runbooks' },
  { id: 'mcp', label: 'AI assistants' },
  { id: 'hub', label: 'Hubs' },
  { id: 'token', label: 'Devices enrolling' },
  { id: 'join_token', label: 'Hubs joining' },
  { id: 'approval_link', label: 'Approval links' },
  { id: 'guest', label: 'Panel guests' },
  { id: 'dashboard', label: 'Dashboards' },
];

/** A target as people know it: a device's name for its id, else the target itself. */
export function targetLabel(target: string, names: Map<string, string>): string {
  return names.get(target) ?? target;
}
