// What to call automations and runbooks where the UI names one (breadcrumbs, pickers): their
// description, but only where it is known and no other one has it; else the description with the id,
// or the id alone. Kept apart from the components so node --test can check it (web/test/displaynames.test.mjs).

/** Each item's label by id: "Disk report", "Disk report (disk-report)" when two share it, or "disk-report". */
export function displayNames(items: readonly { id: string; description?: string }[]): Map<string, string> {
  const uses = new Map<string, number>();
  for (const i of items) {
    const d = i.description?.trim();
    if (d) {
      uses.set(d, (uses.get(d) ?? 0) + 1);
    }
  }
  const out = new Map<string, string>();
  for (const i of items) {
    const d = i.description?.trim();
    out.set(i.id, !d ? i.id : uses.get(d) === 1 ? d : `${d} (${i.id})`);
  }
  return out;
}
