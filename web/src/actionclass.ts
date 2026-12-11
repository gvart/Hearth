// How the UI names an action's policy class. Policy files and the CLI keep the words read, safe
// and dangerous; the UI says what each means, and shows the policy word in a tooltip.

export type PolicyClass = 'read' | 'safe' | 'dangerous';

const labels: Record<PolicyClass, string> = { read: 'View only', safe: 'Safe', dangerous: 'Risky' };

const tones: Record<PolicyClass, string> = { read: 'pill-muted', safe: 'pill-ok', dangerous: 'pill-bad' };

const hints: Record<PolicyClass, string> = {
  read: 'View only: only looks. In policy files: "read".',
  safe: 'Safe: changes something that is easy to undo. In policy files: "safe".',
  dangerous: 'Risky: can break or expose something. Policy may hold it for approval. In policy files: "dangerous".',
};

/** The class in plain words: View only, Safe, Risky. */
export function classLabel(c: PolicyClass | (string & {})): string {
  return (labels as Record<string, string | undefined>)[c] ?? c;
}

/** The pill class of a policy class. */
export function classTone(c: PolicyClass | (string & {})): string {
  return (tones as Record<string, string | undefined>)[c] ?? 'pill-muted';
}

/** What the class means, with the word policy files use, for a tooltip. */
export function classHint(c: PolicyClass | (string & {})): string {
  return (hints as Record<string, string | undefined>)[c] ?? `Policy class "${c}".`;
}
