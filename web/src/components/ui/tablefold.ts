// Pure parts of Table for an empty table and a phone: whether a column offers sorting, and whether
// the property filters fold into one Filters button. Kept apart from the component so node --test
// can check them (web/test/ia-tables.test.mjs).

import type { ReactNode } from 'react';

/**
 * Whether a column's header offers sorting: it has something to sort by, and there are rows. An
 * empty table's headers are plain: there is nothing to put in order.
 */
export function sortsColumn(col: { sortingField?: unknown }, rows: number): boolean {
  return col.sortingField !== undefined && rows > 0;
}

/**
 * Whether a table's property filters fold into one Filters button on a phone: it has some to show,
 * and they are not filters the hub runs, whose page folds its own (the audit log).
 */
export function collapsesFilters(f: { controls: ReactNode; remote?: boolean } | undefined): boolean {
  return f !== undefined && f.remote !== true && f.controls !== null && f.controls !== undefined && f.controls !== false;
}
