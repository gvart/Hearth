// The pure parts of the shared primitives: what a table shows for its filter, sort and page, the
// preferences it remembers, and the checks of a typed confirmation and a wizard step. Kept apart
// from the components so node --test can check them (web/test/ui.test.mjs).

export interface SortState {
  /** The column's id. */
  id: string;
  desc: boolean;
}

export type Density = 'comfortable' | 'compact';

export interface TablePrefs {
  pageSize: number;
  density: Density;
  /** Ids of the columns shown; undefined shows each column's default. */
  visible?: string[];
}

export const defaultPageSizes = [10, 25, 50, 100];

/** The rows whose text holds every word of the filter, case ignored. An empty filter keeps all. */
export function filterRows<T>(rows: readonly T[], text: string, textOf: (row: T) => string): T[] {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) {
    return [...rows];
  }
  return rows.filter((r) => {
    const t = textOf(r).toLowerCase();
    return words.every((w) => t.includes(w));
  });
}

function missing(v: unknown): boolean {
  return v === undefined || v === null || v === '';
}

/** Compares two cell values: numbers by value, anything else as text with digits read as numbers. */
export function compareValues(a: unknown, b: unknown): number {
  if (missing(a) || missing(b)) {
    return missing(a) === missing(b) ? 0 : missing(a) ? 1 : -1;
  }
  if (typeof a === 'number' && typeof b === 'number') {
    return a - b;
  }
  if (typeof a === 'boolean' && typeof b === 'boolean') {
    return Number(a) - Number(b);
  }
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' });
}

/**
 * The rows in order of a column. The sort is stable, and a row with no value goes last whichever way
 * it runs.
 */
export function sortRows<T>(rows: readonly T[], sort: SortState | undefined, valueOf: (row: T, id: string) => unknown): T[] {
  if (!sort) {
    return [...rows];
  }
  const withValue = rows.filter((r) => !missing(valueOf(r, sort.id)));
  const without = rows.filter((r) => missing(valueOf(r, sort.id)));
  const sorted = withValue
    .map((r, i) => ({ r, i }))
    .sort((x, y) => {
      const c = compareValues(valueOf(x.r, sort.id), valueOf(y.r, sort.id));
      return (sort.desc ? -c : c) || x.i - y.i;
    })
    .map((x) => x.r);
  return [...sorted, ...without];
}

/** What a press on a column's header does: first ascending, then descending, then ascending again. */
export function nextSort(current: SortState | undefined, id: string): SortState {
  return current?.id === id && !current.desc ? { id, desc: true } : { id, desc: false };
}

/** The number of pages for a count of rows: always at least one, so the pagination always shows. */
export function pageCount(total: number, pageSize: number): number {
  return Math.max(1, Math.ceil(total / Math.max(1, pageSize)));
}

/** One page of rows (1-based); a page past the end is the last. */
export function paginate<T>(rows: readonly T[], page: number, pageSize: number): T[] {
  const p = Math.min(Math.max(1, page), pageCount(rows.length, pageSize));
  return rows.slice((p - 1) * pageSize, p * pageSize);
}

/** The counter beside a table's title: "(12)", or "(3/12)" while a filter hides some. */
export function counterText(shown: number, total: number): string {
  return shown === total ? `(${String(total)})` : `(${String(shown)}/${String(total)})`;
}

/** The rows' range on a page, for the footer and a screen reader: "1 to 10 of 42". */
export function rangeText(page: number, pageSize: number, total: number): string {
  if (total === 0) {
    return '0 of 0';
  }
  const p = Math.min(Math.max(1, page), pageCount(total, pageSize));
  return `${String((p - 1) * pageSize + 1)} to ${String(Math.min(total, p * pageSize))} of ${String(total)}`;
}

/** The preferences a browser stored; anything malformed, or not one of the offered sizes, is dropped. */
export function parsePrefs(stored: string | null, sizes: readonly number[], fallback: TablePrefs): TablePrefs {
  if (!stored) {
    return fallback;
  }
  try {
    const v: unknown = JSON.parse(stored);
    if (typeof v !== 'object' || v === null) {
      return fallback;
    }
    const o = v as Record<string, unknown>;
    return {
      pageSize: typeof o.pageSize === 'number' && sizes.includes(o.pageSize) ? o.pageSize : fallback.pageSize,
      density: o.density === 'compact' || o.density === 'comfortable' ? o.density : fallback.density,
      visible: Array.isArray(o.visible) && o.visible.every((x) => typeof x === 'string') ? o.visible : fallback.visible,
    };
  } catch {
    return fallback;
  }
}

/** The word a high-severity delete asks to be typed, as Cloudscape's pattern does. */
export const confirmWord = 'confirm';

/** Whether what was typed confirms a destructive action: the word asked for, in any case, trimmed. */
export function confirmMatches(typed: string, word: string = confirmWord): boolean {
  return typed.trim().toLowerCase() === word.trim().toLowerCase();
}

/**
 * Whether a change of a table's filters clears the rows chosen, as a Cloudscape collection does: a
 * change of the text or of a property filter does, since the choice would act on rows the filter now
 * hides. before and after are the filters as one key each.
 */
export function filterClearsSelection(before: string, after: string, chosen: number): boolean {
  return chosen > 0 && before !== after;
}

/**
 * Whether a table shows its tools (filters, preferences, pagination and actions on rows): not while it
 * is empty, as a Cloudscape collection's empty state, unless a filter is what emptied it. remote says
 * the filters run on the hub, so the rows given may be empty because of filters that read as unset.
 */
export function showsTools(count: number, opts: { loading: boolean; filtering: boolean; remote?: boolean }): boolean {
  return count > 0 || opts.loading || opts.filtering || opts.remote === true;
}

/** A wizard step moved by one, kept inside the steps. */
export function stepAfter(current: number, count: number, delta: 1 | -1): number {
  return Math.min(Math.max(0, current + delta), Math.max(0, count - 1));
}
