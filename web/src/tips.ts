// The short explanations behind the "?" beside a page's title. A tip says what
// the page's nouns mean, once, for whoever asks; the page itself stays free of
// standing help text. Kept apart from the components so node --test can check
// them (web/test/tips.test.mjs).

export type TipId =
  | "devices"
  | "network"
  | "platforms"
  | "automations"
  | "runbooks"
  | "panels"
  | "approvals"
  | "audit"
  | "policy"
  | "cluster"
  | "devicehub"
  | "tokens"
  | "access"
  | "capabilities"
  | "deviceplugins"
  | "plugins"
  | "upgrade"
  | "tailscale"
  | "ai"
  | "aidraft"
  | "airecord"
  | "notifications"
  | "connect"
  | "home"
  | "settings"
  | "backup";

export interface TipText {
  /** What the Info link is about, for a screen reader: "About runbooks". */
  about: string;
  /** Two or three sentences. */
  lines: string[];
  /** The page of the docs that says the rest, under docs/. */
  docs?: string;
}

export const tips: Record<TipId, TipText> = {
  devices: {
    about: "devices",
    lines: [
      "A device is a machine Hearth knows. Most run the Hearth agent, which dials out to the hub; nothing listens on the device.",
      "What the hub may do there (logs, containers, a terminal) is switched on and off in the Capabilities card of its page, and its agent applies it at once.",
      "Hosts without an agent are under Network: Install agent puts Hearth on one, Track lists a printer or TV here, seen but not controlled.",
    ],
    docs: "getting-started.md",
  },
  network: {
    about: "the network page",
    lines: [
      "Scan my network lists every host on the hub's LAN that runs no agent: Install agent puts Hearth on one, Track lists it with your devices.",
      "Add to ESPHome, or another installed plugin, opens its form with the host's address filled in: add the key and save.",
      "The map draws who your devices see (neighbours) and hold TCP connections with, as devices with Neighbors turned on in their Capabilities report it (Linux).",
    ],
    docs: "net-edges.md",
  },
  platforms: {
    about: "platforms",
    lines: [
      "A platform is something Hearth reads through its own API, as a plugin adds it: a Kubernetes or Talos cluster, a Proxmox VE server, an ESPHome device, an OpenWrt router, an OPNsense firewall, a UniFi controller or a Pi-hole.",
      "Nothing is installed there, and Hearth changes something only when you ask it to.",
      "An ESPHome device is read-only unless you allow calls. OpenWrt, OPNsense and UniFi clients name the hosts discovery finds.",
    ],
    docs: "plugins.md",
  },
  automations: {
    about: "automations",
    lines: [
      "An automation is a trigger, conditions and actions in one YAML file: when this happens and that holds, do these.",
      "Every action goes through policy. By default a Risky action of an automation is denied, until Policy trusts the automation with it.",
      "Run on the device: a check from one device and a restart there keep working while the hub is down.",
    ],
    docs: "automations.md",
  },
  runbooks: {
    about: "runbooks",
    lines: [
      "A runbook is a procedure in steps: actions, checks, prompts that wait for you, and waits.",
      "Plan shows each step and what policy would decide on it now, and runs nothing. Start run runs it; a step that fails can be retried, passed over or rolled back.",
    ],
    docs: "runbooks.md",
  },
  panels: {
    about: "panels",
    lines: [
      "A panel is a page for guests and wall screens: a few devices and the restarts a guest may take on them.",
      "It opens by a share link with no login. Deleting the panel or the link closes it at once.",
    ],
    docs: "panels.md",
  },
  approvals: {
    about: "approvals",
    lines: [
      "When policy answers confirm, the action is held here until someone approves or denies it, or it expires.",
      "Who asked does not matter: the web UI, the CLI, an automation or an MCP client all wait the same way.",
    ],
    docs: "guardrails.md",
  },
  audit: {
    about: "the audit log",
    lines: [
      "Everything anyone asks Hearth to do is written here: who asked, what it was, and how it went. Views change nothing, so they are hidden until you turn on Show views; they are recorded all the same.",
      "Each entry is sealed when it is written. Seals verified means no entry was changed or removed since; if one was, a red banner says which and its row says Seal altered. hearth audit verify checks the same.",
    ],
    docs: "security.md",
  },
  policy: {
    about: "policy",
    lines: [
      "Every action is View only, Safe or Risky (in policy files: read, safe, dangerous). Each rule says, for one kind of client, whether that is allowed, needs approval or is denied.",
      "It is checked for every action: the web UI, the CLI, automations and AI assistants alike. Edit as YAML shows the policy.yaml file itself.",
    ],
    docs: "guardrails.md",
  },
  cluster: {
    about: "cluster roles",
    lines: [
      "One hub is enough to run Hearth. Add more and they share the work with no leader: each stores a share of the records, and a master also serves this page and the agents.",
      'A Linux device added with "may become a hub" ticked becomes one: a master up to 3, then storage only up to 5.',
      'Started on a laptop? Add two such devices, then stop it once its "safe to stop" line is green.',
    ],
    docs: "cluster.md",
  },
  devicehub: {
    about: "this device as a hub",
    lines: [
      "A device can run a hub next to its agent: it keeps a copy of the data and, as a master, serves this page, so Hearth carries on when another hub stops.",
      "Make this device a hub gives a command to run on it; a Mac becomes a hub only this way. Make agent-only removes it from the cluster and gives the command that stops its hub service.",
    ],
    docs: "cluster.md",
  },
  tokens: {
    about: "enrollment tokens",
    lines: [
      "Add device makes a single-use enrollment token, inside the install command. It is listed here until a device enrolls with it or it expires.",
      "Revoke one you handed out by mistake: no device can enroll with it. A hub-eligible token may make its device a hub, so revoking it asks for your password again, as creating it did.",
    ],
    docs: "security.md",
  },
  access: {
    about: "access and tokens",
    lines: [
      "Who and what may sign in to the hub: the admin password, enrollment tokens no device has used yet, and the tokens of MCP clients such as AI assistants.",
      "Each MCP token acts as mcp/<name> in policy and the audit log, never above its scope. Changing the password takes the current one; creating or revoking an MCP token asks for your password again.",
      "A dashboard token lets Homepage or another dashboard read device counts and states, and nothing else.",
    ],
    docs: "mcp.md",
  },
  capabilities: {
    about: "capabilities",
    lines: [
      "What the hub may do on this device. View only ones just look; the ones that can change the device ask for your password again when you turn them on.",
      "The agent applies a change at once and checks every request itself. What a flag on the device grants shows as set there; the hub cannot take it away.",
      "A device installed with --local-ceiling ignores what is set here.",
    ],
    docs: "security.md",
  },
  deviceplugins: {
    about: "device plugins",
    lines: [
      "Programs you upload here run on a device, as its agent's user, and speak the same JSON lines as the hub's exec plugins. A device gets one when you grant it under Capabilities.",
      "Uploading asks for your password again. A command's class decides what policy asks before it runs.",
    ],
    docs: "plugins.md",
  },
  plugins: {
    about: "plugins",
    lines: [
      "Plugins teach the hub new kinds of device. Each is Official, Community or Custom, which says who vouches for it; Custom ones (a GitHub release, a drop-in, an index you add) are reviewed by no one.",
      "A plugin runs in the hub's sandbox and reaches only the hosts shown before you install, yours included. Pick any version; an older one is a labelled downgrade.",
      "Installs, changes and Risky commands ask for your password again; no update is automatic.",
    ],
    docs: "plugins.md",
  },
  upgrade: {
    about: "upgrading the agent",
    lines: [
      "Upgrade agent (or hearth device upgrade) brings the agent to the hub's version: it downloads the release (from GitHub, or its --release-mirror), checks its signed checksums, swaps its binary and restarts. It asks for the admin password again.",
      "If the new version reaches no hub, the agent puts the old one back and this page says so.",
      "An agent older than remote upgrades needs the installer run on the device once; one in a Kubernetes pod, a new image",
    ],
    docs: "getting-started.md",
  },
  tailscale: {
    about: "Tailscale",
    lines: [
      "With hearth hub --tailscale the hub joins your tailnet as a node of its own: open the tailnet URL from a phone or laptop on the tailnet, from anywhere, with no port forwarded.",
      "Agents on the tailnet enroll at the agent address, and fail over to it when no hub answers on the LAN. Hub flags set it; this card only shows it.",
      "With --cluster-tailscale, other hubs reach the cluster address over the tailnet.",
    ],
    docs: "tailscale.md",
  },
  ai: {
    about: "Explain with AI",
    lines: [
      "Explain sends what the hub knows about a device (its facts, a metrics summary, recent audit entries and any log tail you add) to the model set up in Settings, AI. Passwords, tokens and keys are redacted first; What was sent shows every byte.",
      "The model never runs anything: a fix it suggests is yours to take, through the usual controls and policy. AI is off until an admin sets it up; a local Ollama keeps it all in the lab.",
    ],
    docs: "ai.md",
  },
  aidraft: {
    about: "drafting automations with AI",
    lines: [
      "Describe what you want and the model set up in Settings, AI writes the file, using the names of your devices, channels, clusters and plugins (redacted). The hub checks it, and asks once more if it is invalid.",
      "Nothing is saved or turned on: the draft opens here, unsaved, and the hub tests it. Review it, then Save, where policy decides as for any edit.",
    ],
    docs: "ai.md",
  },
  airecord: {
    about: "recording a session for a runbook",
    lines: [
      "A terminal opened with Record for a runbook keeps what the screen shows, never what you type at a hidden password prompt, in the hub's memory only, for an hour after it ends.",
      "Make a runbook sends it, redacted, to the model set up in Settings, AI, and deletes it. The draft opens unsaved in the runbook editor; saving is as for any edit.",
    ],
    docs: "ai.md",
  },
  notifications: {
    about: "notifications",
    lines: [
      "A channel is where Hearth tells you something: a phone through ntfy, a chat through Telegram. An automation names the channel it sends to.",
      "Each channel goes through a notifier plugin, so a plugin must be set up before a channel can be added.",
    ],
    docs: "notifications.md",
  },
  connect: {
    about: "connecting a platform",
    lines: [
      "Connecting a platform installs its plugin, after you review what it may do, and then asks for the address and credentials of what it reads.",
      "Hearth reads the platform through its own API and changes something only when you ask it to. Nothing is installed on the platform.",
    ],
    docs: "plugins.md",
  },
  home: {
    about: "Home",
    lines: [
      "Home is the lab at a glance: devices online, automations and runbooks failing (their last run, in the past week, failed), approvals waiting and platforms with errors, each a link to its list.",
      "Needs attention lists each of them, most urgent first, then updates. A new hub shows the first steps here until they are done or hidden.",
    ],
    docs: "getting-started.md",
  },
  settings: {
    about: "general settings",
    lines: [
      "General holds how this browser shows Hearth (the theme), the hub it talks to (version, HTTPS certificate, CA fingerprint), its Tailscale node and the anonymous usage stats choice.",
      "The theme is kept in this browser only. The usage stats choice is the hub's, for every viewer, and changing it is audited.",
    ],
    docs: "telemetry.md",
  },
  backup: {
    about: "backups",
    lines: [
      "A backup is one encrypted file with the hub's CA (its private key included), database and configuration: what hearth backup writes. Enrolled agents keep their identity after a restore.",
      "Downloading one is a risky action: it asks for your password again and is audited. Restore it into an empty data dir with hearth restore.",
    ],
    docs: "backup.md",
  },
};
