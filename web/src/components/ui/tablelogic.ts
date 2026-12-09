// Pure parts of Table that ui/logic.ts does not hold: the pager's range while a filter matches
// nothing, which column holds a row's actions (a phone's card puts it at its foot), whether a column
// offers sorting and whether the filters fold on a phone. Kept apart from the component so node
// --test can check them (web/test/tables.test.mjs).

import { isValidElement, type ReactNode } from 'react';
import { rangeText } from './logic.ts';

/**
 * Whether the title's counter and the pager show: not while the read failed with no rows, where
 * "(0)" and "0 of 0" would say the collection is empty when nothing could be read. Rows read before
 * the failure keep their counter and pages.
 */
export function showsCounts(count: number, failed: boolean): boolean {
  return !failed || count > 0;
}

/**
 * The rows' range under a table: "1 to 10 of 42", and "0 of 4" while a filter matches none of 4
 * rows, so the pager still says how many there are.
 */
export function pagerText(page: number, pageSize: number, matching: number, total: number): string {
  if (matching === 0) {
    return `0 of ${String(total)}`;
  }
  return rangeText(page, pageSize, matching);
}

/**
 * Whether a column holds a row's actions: it says so, or its header is only for a screen reader
 * (an sr-only "Actions" or "Decide"), as every action column of the app has.
 */
export function isActionColumn(col: { actions?: boolean; header: ReactNode }): boolean {
  if (col.actions !== undefined) {
    return col.actions;
  }
  const h = col.header;
  return isValidElement<{ className?: string }>(h) && (h.props.className ?? '').split(' ').includes('sr-only');
}

/** Whether a row of tabs scrolled to left, in a box clientWidth wide, has more beyond each edge. */
export function tabsOverflow(left: number, clientWidth: number, scrollWidth: number): { start: boolean; end: boolean } {
  return { start: left > 1, end: left + clientWidth < scrollWidth - 1 };
}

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
