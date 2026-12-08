// Whether a plugin change confirms with a plain primary instead of the red one. Kept apart from
// PluginChangeDialog so node --test can check it (web/test/connectcheck.test.mjs).

export interface CalmInput {
  mode: 'install' | 'update' | 'settings';
  dropin: boolean;
  downgrade: boolean;
  /** The reviewed entry's tier; undefined until reviewed. */
  tier?: string;
  /** The reviewed entry runs unsandboxed (exec). */
  exec: boolean;
  /** Hosts the admin adds in the dialog, and those the review answers as added. */
  added: readonly string[];
  /** The admin sets start arguments of their own. */
  overrideArgs: boolean;
  /** An update grants more than the release installed. */
  permissionsGrew: boolean;
}

/**
 * Plain only for an official, sandboxed install or update that is exactly what its release asks
 * for: no host added, no start arguments of the admin's, no downgrade, no new permissions. Anything
 * else (custom, community, unsandboxed, a change the admin makes here) keeps the red button. Policy
 * and the admin password decide it the same either way.
 */
export function calmChange(c: CalmInput): boolean {
  return (
    c.mode !== 'settings' &&
    !c.dropin &&
    !c.downgrade &&
    c.tier === 'official' &&
    !c.exec &&
    c.added.length === 0 &&
    !c.overrideArgs &&
    !c.permissionsGrew
  );
}
