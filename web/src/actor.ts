// Who acted through the web UI, in the one shape the audit log, Approvals and Home share:
// "admin (web, 192.168.1.5)". Imports nothing, so audit.ts can use it too.

/** The web UI's user and where they acted from: "admin (web, <address>)", or "admin (web)" with none. */
export function webActorLabel(id: string, who = 'admin'): string {
  return id ? `${who} (web, ${id})` : `${who} (web)`;
}
