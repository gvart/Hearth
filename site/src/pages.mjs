// The pages of the docs site. Every page except the landing page is a
// Markdown file in the repository's docs/ directory, which stays the one
// source of truth: the site renders those files, it does not copy them.
// A page's URL is its file name without .md (docs/cluster.md -> /cluster/).
// To publish a new docs/*.md page, add it here.

/** @type {{ label: string, pages: string[] }[]} */
export const sections = [
	{ label: 'Start here', pages: ['getting-started', 'concepts', 'comparison'] },
	{ label: 'Automations', pages: ['automations', 'runbooks', 'runbook-recipes', 'notifications'] },
	{ label: 'Integrations', pages: ['logs', 'prometheus', 'kubernetes', 'proxmox', 'esphome', 'openwrt', 'opnsense', 'unifi', 'discovery', 'net-edges', 'docker', 'pihole', 'netalertx', 'beszel', 'talos', 'homepage', 'mcp', 'ai', 'plugins', 'plugin-guide', 'mqtt', 'spec/device-protocol-v1', 'spec/enroll-uri-v1'] },
	{ label: 'Operating', pages: ['terminal', 'guardrails', 'panels', 'https', 'tailscale', 'cluster', 'backup', 'security', 'threat-model', 'telemetry', 'contributing'] },
];

export const pages = sections.flatMap((s) => s.pages);

export const repoURL = 'https://github.com/gvart/hearth';
