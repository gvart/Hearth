// What to call automations and runbooks where the UI names one (breadcrumbs, pickers): their
// description, but only where it is known and names no other one; else the description with the id,
// or the id alone. Kept apart from the components so node --test can check it (web/test/displaynames.test.mjs).

/**
 * Each item's label by id: "Disk report"; "Disk report (disk-report)" when that description is
 * another item's too, or another item's id, or one of others (ids shown as they are elsewhere, such
 * as a grant whose automation is gone); "disk-report" with no description.
 */
export function displayNames(items: readonly { id: string; description?: string }[], others: readonly string[] = []): Map<string, string> {
  const desc = (i: { description?: string }) => i.description?.trim() ?? '';
  const uses = new Map<string, number>();
  for (const i of items) {
    const label = desc(i) || i.id;
    uses.set(label, (uses.get(label) ?? 0) + 1);
  }
  const ids = new Set([...items.map((i) => i.id), ...others]);
  const out = new Map<string, string>();
  for (const i of items) {
    const d = desc(i);
    const taken = d !== '' && ((uses.get(d) ?? 0) > 1 || (d !== i.id && ids.has(d)));
    out.set(i.id, d === '' ? i.id : taken ? `${d} (${i.id})` : d);
  }
  return out;
}
