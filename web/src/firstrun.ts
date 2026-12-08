// The first-run command the sign-in page shows while the hub has no admin password. Kept apart from
// the component so node --test can check it (web/test/firstrun.test.mjs).

/** A path as one shell word: bare when it is plain, else in single quotes (POSIX shells). */
function shellWord(s: string): string {
  return /^[A-Za-z0-9_./:\\-]+$/.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`;
}

/**
 * The command that sets the admin password on the hub host, naming the hub's data dir when the hub
 * said which, as its log does: a hub started with --data-dir needs it.
 */
export function setPasswordCommand(dataDir?: string): string {
  return dataDir ? `hearth admin set-password --data-dir ${shellWord(dataDir)}` : 'hearth admin set-password';
}
