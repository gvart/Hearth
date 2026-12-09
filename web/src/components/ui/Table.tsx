// The collection table, after Cloudscape's: a title with a counter, a description and actions, a
// text filter, sortable columns, selection whose actions stay in the header, pagination, preferences
// (visible columns, page size, density) that a browser remembers, and a state for loading, error,
// empty and no match. While it is empty it shows the empty state only. The same rows can be drawn as
// cards (view="cards"), and on a phone each row is a card of its own, its property filters behind one
// Filters button. Filtering, sorting and paging run in the browser over the rows it is given. Its
// pure parts are in logic.ts.

import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { Modal } from '../Modal.tsx';
import { Icon } from './Icon.tsx';
import { Sheet } from './Sheet.tsx';
import {
  counterText,
  defaultPageSizes,
  filterClearsSelection,
  filterRows,
  nextSort,
  pageCount,
  paginate,
  parsePrefs,
  showsTools,
  sortRows,
  type Density,
  type SortState,
  type TablePrefs,
} from './logic.ts';
import { collapsesFilters, sortsColumn } from './tablefold.ts';
import { isActionColumn, pagerText, showsCounts } from './tablelogic.ts';
import './table.css';

export interface TableColumn<T> {
  /** Stable id: sorting and the stored preferences name the column by it. */
  id: string;
  /** The header. A string also names the column in preferences. */
  header: ReactNode;
  /** The name in the preferences panel, when the header is not a string. */
  label?: string;
  cell: (row: T) => ReactNode;
  /**
   * What the column sorts by: a field of the row, or a function of it. Without it the column is not
   * sortable.
   */
  sortingField?: keyof T | ((row: T) => unknown);
  /** Shown unless the viewer hid it in preferences. Default true. */
  defaultVisible?: boolean;
  /** Cannot be hidden in preferences. */
  alwaysVisible?: boolean;
  align?: 'start' | 'end';
  /**
   * The column holds the row's actions: on a phone's card they go to its foot, unlabelled. Default:
   * a column whose header is only for a screen reader (sr-only) is one.
   */
  actions?: boolean;
}

export interface TableProps<T> {
  /** The table's name for a screen reader, and the title if title is not given. */
  label: string;
  /** The title above the table; the counter follows it. Defaults to label. */
  title?: ReactNode;
  /** A line under the title: what the collection holds. */
  description?: ReactNode;
  items: readonly T[];
  columns: readonly TableColumn<T>[];
  rowKey: (row: T) => string;
  /** The text the filter searches in a row. Without it there is no text filter. */
  filterText?: (row: T) => string;
  filterPlaceholder?: string;
  /**
   * Property filters, in place of building them in: the controls to show beside the text filter, the
   * test a row must pass, whether one is set, and how to clear it. "Clear filter" clears this too.
   */
  propertyFilter?: {
    controls: ReactNode;
    match: (row: T) => boolean;
    active: boolean;
    clear: () => void;
    /**
     * The filters set, as one key: a change clears the rows chosen. Without it, a change event of a
     * control inside controls does.
     */
    value?: string;
    /**
     * The filters run on the hub: the rows given are already narrowed, so the filters stay on screen
     * when none come back, even with none set (the audit log hides views by default).
     */
    remote?: boolean;
  };
  /**
   * Actions at the end of the title: one primary at most, last. While a table with selection is
   * empty they are hidden, as they act on its rows; without selection they stay (New token).
   */
  actions?: ReactNode;
  /**
   * Actions on the rows chosen, in the header before actions. Called with no rows too: draw them
   * disabled (Button disabledReason), or return null to show them only once rows are chosen.
   */
  selectionActions?: (rows: T[]) => ReactNode;
  selection?: 'single' | 'multi';
  /** The chosen rows' keys; without it the table keeps the choice itself. */
  selected?: readonly string[];
  onSelectionChange?: (keys: string[]) => void;
  /** Whether a row can be chosen; a row that cannot has no box. */
  isRowSelectable?: (row: T) => boolean;
  defaultSort?: SortState;
  /** Where the preferences are remembered (localStorage); without it they last for the page's life. */
  preferencesKey?: string;
  pageSizes?: readonly number[];
  defaultPageSize?: number;
  loading?: boolean;
  /** Shown in place of the rows when loading failed: an Alert with Retry. */
  error?: ReactNode;
  /** Shown when there are no rows at all: an EmptyState, its action secondary. */
  empty?: ReactNode;
  /** Called when a row is opened (Enter or a press on it), besides the links in its cells. */
  onRowOpen?: (row: T) => void;
  /** A row drawn as a card, for view="cards". */
  card?: (row: T) => ReactNode;
  /** The rows as a table (default) or as cards (needs card); cards have no selection. */
  view?: 'table' | 'cards';
}

const storagePrefix = 'hearth.table.';

function usePrefs(key: string | undefined, sizes: readonly number[], fallback: TablePrefs) {
  const [prefs, setPrefs] = useState<TablePrefs>(() => {
    if (!key) {
      return fallback;
    }
    try {
      return parsePrefs(window.localStorage.getItem(storagePrefix + key), sizes, fallback);
    } catch {
      // Storage blocked: the defaults hold for this page.
      return fallback;
    }
  });
  const set = (p: TablePrefs) => {
    setPrefs(p);
    if (key) {
      try {
        window.localStorage.setItem(storagePrefix + key, JSON.stringify(p));
      } catch {
        // A browser that will not store it keeps it for this page.
      }
    }
  };
  return [prefs, set] as const;
}

/** A column's name in preferences and on a phone's card. */
function nameOf<T>(c: TableColumn<T>): string {
  return c.label ?? (typeof c.header === 'string' ? c.header : c.id);
}

function valueOf<T>(col: TableColumn<T> | undefined, row: T): unknown {
  const f = col?.sortingField;
  return typeof f === 'function' ? f(row) : f === undefined ? undefined : row[f];
}

export function Table<T>({
  label,
  title,
  description,
  items,
  columns,
  rowKey,
  filterText,
  filterPlaceholder = 'Find',
  propertyFilter,
  actions,
  selectionActions,
  selection: selectionProp,
  selected,
  onSelectionChange,
  isRowSelectable,
  defaultSort,
  preferencesKey,
  pageSizes = defaultPageSizes,
  defaultPageSize,
  loading = false,
  error,
  empty,
  onRowOpen,
  card,
  view = 'table',
}: TableProps<T>) {
  const id = useId();
  const cards = view === 'cards' && card !== undefined;
  // Cards are links to what they show: nothing to choose.
  const selection = cards ? undefined : selectionProp;
  const [prefs, setPrefs] = usePrefs(preferencesKey, pageSizes, {
    pageSize: defaultPageSize ?? pageSizes[0] ?? 10,
    density: 'comfortable',
  });
  const [text, setText] = useState('');
  const [sort, setSort] = useState<SortState | undefined>(defaultSort);
  const [page, setPage] = useState(1);
  const [prefsOpen, setPrefsOpen] = useState(false);
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [own, setOwn] = useState<string[]>([]);
  const chosen = selected ?? own;
  const choose = (keys: string[]) => {
    setOwn(keys);
    onSelectionChange?.(keys);
  };
  // A change of a property filter control that does not say its value (propertyFilter.value).
  const [filterChanges, setFilterChanges] = useState(0);
  const filterKey = JSON.stringify([text, propertyFilter?.value ?? null, filterChanges]);
  const lastFilterKey = useRef(filterKey);
  useEffect(() => {
    if (filterClearsSelection(lastFilterKey.current, filterKey, chosen.length)) {
      choose([]);
    }
    if (lastFilterKey.current !== filterKey) {
      setPage(1);
    }
    lastFilterKey.current = filterKey;
    // choose and chosen change with every render: the filter's key alone says when to act.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filterKey]);

  const shownColumns = columns.filter((c) => c.alwaysVisible || (prefs.visible ? prefs.visible.includes(c.id) : (c.defaultVisible ?? true)));
  const sortColumn = columns.find((c) => c.id === sort?.id);

  const matching = useMemo(() => {
    let rows = filterText ? filterRows(items, text, filterText) : [...items];
    if (propertyFilter) {
      rows = rows.filter(propertyFilter.match);
    }
    return sortRows(rows, sort, (r) => valueOf(sortColumn, r));
  }, [items, text, filterText, propertyFilter, sort, sortColumn]);
  const pages = pageCount(matching.length, prefs.pageSize);
  const current = Math.min(page, pages);
  const visible = paginate(matching, current, prefs.pageSize);
  const filtering = text.trim() !== '' || (propertyFilter?.active ?? false);
  const noMatch = !loading && !error && items.length > 0 && matching.length === 0;
  const none = !loading && !error && items.length === 0;
  const clearFilter = () => {
    if (chosen.length > 0) {
      choose([]);
    }
    setText('');
    propertyFilter?.clear();
    setPage(1);
  };

  const selectable = selection ? visible.filter((r) => isRowSelectable?.(r) ?? true) : [];
  const chosenRows = items.filter((r) => chosen.includes(rowKey(r)));
  const allOnPage = selectable.length > 0 && selectable.every((r) => chosen.includes(rowKey(r)));
  const toggle = (row: T) => {
    const k = rowKey(row);
    if (selection === 'single') {
      choose([k]);
    } else {
      choose(chosen.includes(k) ? chosen.filter((x) => x !== k) : [...chosen, k]);
    }
  };

  const colSpan = shownColumns.length + (selection ? 1 : 0);
  const heading = title ?? label;
  // Empty, the collection is its empty state alone: no filter, preferences, pages or row actions.
  const counts = showsCounts(items.length, Boolean(error));
  const tools = showsTools(items.length, { loading, filtering, remote: propertyFilter?.remote });
  const hasFilters = filterText !== undefined || propertyFilter !== undefined;
  const rowActions = tools && selection && selectionActions ? selectionActions(chosenRows) : null;
  const headActions = tools || !selection ? actions : null;
  // On a phone the property filters fold into one Filters button, as the audit log's do (it folds its own).
  const folds = collapsesFilters(propertyFilter);
  const filterBox = (controls: ReactNode, folding = false) => (
    <div
      className={folding ? 'ui-table-filters is-folding' : 'ui-table-filters'}
      onChange={() => {
        setFilterChanges((n) => n + 1);
      }}
    >
      {controls}
    </div>
  );
  // With no filter to sit beside, the preferences end the header.
  const prefsInHead = tools && !hasFilters && !cards;
  const prefsButton = (
    <button
      type="button"
      className="btn btn-ghost icon-btn"
      aria-label="Preferences"
      aria-haspopup="dialog"
      onClick={() => {
        setPrefsOpen(true);
      }}
    >
      <Icon name="settings" />
    </button>
  );
  const stateRows = (cell: (content: ReactNode, status?: boolean) => ReactNode) => (
    <>
      {loading
        ? cell(
            <>
              <Icon name="progress" size={16} /> Loading {label.toLowerCase()}…
            </>,
            true,
          )
        : null}
      {error ? cell(error) : null}
      {none ? cell(empty ?? <p className="muted">No {label.toLowerCase()} yet.</p>) : null}
      {noMatch
        ? cell(
            <>
              <p>
                <strong>No matches</strong>
              </p>
              <p className="muted">Nothing in {label.toLowerCase()} matches the filter.</p>
              <button type="button" className="btn" onClick={clearFilter}>
                Clear filter
              </button>
            </>,
          )
        : null}
    </>
  );

  return (
    <section className="ui-table" aria-labelledby={`${id}-title`} data-density={prefs.density} data-view={cards ? 'cards' : 'table'}>
      <div className="ui-table-head">
        <div className="ui-table-title">
          <h2 id={`${id}-title`}>
            {heading}{' '}
            {counts ? <span className="ui-table-counter">{counterText(matching.length, items.length)}</span> : null}
          </h2>
          {/* Polite, and present while empty, so a screen reader hears each change of the choice. */}
          <span className="ui-table-selected" role="status">
            {selection && chosenRows.length > 0 ? `${String(chosenRows.length)} selected` : ''}
          </span>
          {description ? <div className="ui-table-description">{description}</div> : null}
        </div>
        {rowActions || headActions || prefsInHead ? (
          <div className="ui-table-actions">
            {rowActions}
            {headActions}
            {prefsInHead ? prefsButton : null}
          </div>
        ) : null}
      </div>
      {tools && hasFilters ? (
        <div className="ui-table-tools">
          <div className="ui-table-tools-main">
        {filterText ? (
          <label className="ui-table-find">
            <span className="sr-only">Filter {label}</span>
            <Icon name="search" size={16} />
            <input
              type="search"
              value={text}
              placeholder={filterPlaceholder}
              onChange={(e) => {
                // The choice made before is cleared with the filter's key (above).
                setText(e.target.value);
              }}
            />
          </label>
        ) : null}
        {propertyFilter ? filterBox(propertyFilter.controls, folds) : null}
        {folds ? (
          <button
            type="button"
            className={`ui-table-filter ui-table-filters-open${propertyFilter?.active ? ' is-active' : ''}`}
            aria-haspopup="dialog"
            onClick={() => {
              setFiltersOpen(true);
            }}
          >
            {propertyFilter?.active ? 'Filters · on' : 'Filters'}
          </button>
        ) : null}
        {filtering && !propertyFilter?.remote ? (
          <span className="ui-table-found" role="status">
            {matching.length === 1 ? '1 match' : `${String(matching.length)} matches`}
          </span>
        ) : null}
          </div>
          {/* The preferences end the filter row, on its first line however the filters wrap. */}
          {cards ? null : <div className="ui-table-tools-end">{prefsButton}</div>}
        </div>
      ) : null}
      {folds && filtersOpen && propertyFilter ? (
        <Sheet
          title="Filters"
          description={`Narrow ${label.toLowerCase()}.`}
          onClose={() => {
            setFiltersOpen(false);
          }}
          footer={
            <>
              <button
                type="button"
                className="btn btn-ghost"
                disabled={!propertyFilter.active}
                onClick={() => {
                  propertyFilter.clear();
                  setFilterChanges((n) => n + 1);
                }}
              >
                Clear filters
              </button>
              <span className="sheet-foot-end">
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => {
                    setFiltersOpen(false);
                  }}
                >
                  Done
                </button>
              </span>
            </>
          }
        >
          <div className="ui-table-filters-sheet">{filterBox(propertyFilter.controls)}</div>
        </Sheet>
      ) : null}
      {prefsOpen ? (
        <Preferences
          id={`${id}-prefs`}
          columns={columns}
          shown={shownColumns.map((c) => c.id)}
          prefs={prefs}
          sizes={pageSizes}
          onConfirm={(p) => {
            setPrefs(p);
            setPage(1);
            setPrefsOpen(false);
          }}
          onClose={() => {
            setPrefsOpen(false);
          }}
        />
      ) : null}
      {cards ? (
        <div className="ui-table-cards" aria-busy={loading}>
          {visible.length > 0 ? (
            <ul className="ui-cards" aria-label={label}>
              {visible.map((row) => (
                <li key={rowKey(row)}>{card(row)}</li>
              ))}
            </ul>
          ) : null}
          {stateRows((content, status) => (
            <div className="ui-table-state" role={status ? 'status' : undefined}>
              {content}
            </div>
          ))}
        </div>
      ) : (
      <div className="table-wrap ui-table-wrap">
        {/* Explicit roles: on a phone the rows are cards, and a change of display drops a table's own. */}
        <table role="table" aria-label={label} aria-busy={loading}>
          <thead role="rowgroup">
            <tr role="row">
              {selection ? (
                <th className="ui-table-check" scope="col" role="columnheader">
                  {selection === 'multi' ? (
                    <input
                      type="checkbox"
                      aria-label="Select all rows on this page"
                      checked={allOnPage}
                      disabled={selectable.length === 0}
                      onChange={() => {
                        const pageKeys = selectable.map(rowKey);
                        choose(allOnPage ? chosen.filter((k) => !pageKeys.includes(k)) : [...new Set([...chosen, ...pageKeys])]);
                      }}
                    />
                  ) : (
                    <span className="sr-only">Select</span>
                  )}
                </th>
              ) : null}
              {shownColumns.map((c) => {
                const sorted = sort?.id === c.id ? (sort.desc ? 'descending' : 'ascending') : undefined;
                return (
                  <th
                    key={c.id}
                    scope="col"
                    role="columnheader"
                    className={c.align === 'end' ? 'ui-table-end' : undefined}
                    aria-sort={sortsColumn(c, items.length) ? (sorted ?? 'none') : undefined}
                  >
                    {!sortsColumn(c, items.length) ? (
                      c.header
                    ) : (
                      <button
                        type="button"
                        className="ui-table-sort"
                        onClick={() => {
                          setSort(nextSort(sort, c.id));
                        }}
                      >
                        {c.header}
                        <Icon name={sorted === 'ascending' ? 'chevron-up' : sorted === 'descending' ? 'chevron-down' : 'caret-sort'} size={14} />
                      </button>
                    )}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody role="rowgroup">
            {visible.map((row) => {
              const k = rowKey(row);
              const can = selection !== undefined && (isRowSelectable?.(row) ?? true);
              const on = chosen.includes(k);
              return (
                <tr
                  key={k}
                  role="row"
                  data-selected={on || undefined}
                  className={onRowOpen ? 'ui-table-open' : undefined}
                  onClick={
                    onRowOpen
                      ? (e) => {
                          // A press on a link, button or box in a cell is theirs.
                          if (!(e.target instanceof Element) || !e.target.closest('a, button, input, select, textarea, label')) {
                            onRowOpen(row);
                          }
                        }
                      : undefined
                  }
                >
                  {selection ? (
                    <td className="ui-table-check" role="cell">
                      {can ? (
                        <input
                          type={selection === 'multi' ? 'checkbox' : 'radio'}
                          name={selection === 'single' ? `${id}-sel` : undefined}
                          aria-label={`Select ${k}`}
                          checked={on}
                          onChange={() => {
                            toggle(row);
                          }}
                        />
                      ) : null}
                    </td>
                  ) : null}
                  {shownColumns.map((c, i) => (
                    <td
                      key={c.id}
                      role="cell"
                      className={c.align === 'end' ? 'ui-table-end' : undefined}
                      // A phone's card names each value but the first, its title, and the actions, at its foot.
                      data-label={i === 0 || isActionColumn(c) ? undefined : nameOf(c)}
                      data-actions={i > 0 && isActionColumn(c) ? true : undefined}
                    >
                      {c.cell(row)}
                    </td>
                  ))}
                </tr>
              );
            })}
            {stateRows((content, status) => (
              <tr role="row" className="ui-table-state-row">
                <td colSpan={colSpan} className="ui-table-state" role={status ? 'status' : 'cell'}>
                  {content}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      )}
      {tools && counts ? (
      <nav className="ui-table-pager" aria-label={`${label} pages`}>
        <span className="muted small" aria-live="polite">
          {pagerText(current, prefs.pageSize, matching.length, items.length)}
        </span>
        <button
          type="button"
          className="btn btn-ghost icon-btn"
          aria-label="Previous page"
          disabled={current <= 1}
          onClick={() => {
            setPage(current - 1);
          }}
        >
          <Icon name="chevron-left" size={16} />
        </button>
        <span aria-current="page" className="ui-table-page">
          {current} / {pages}
        </span>
        <button
          type="button"
          className="btn btn-ghost icon-btn"
          aria-label="Next page"
          disabled={current >= pages}
          onClick={() => {
            setPage(current + 1);
          }}
        >
          <Icon name="chevron-right" size={16} />
        </button>
      </nav>
      ) : null}
    </section>
  );
}

/**
 * The preferences of a table in a dialog, as Cloudscape's collection preferences: the choices are
 * staged and take effect on Confirm; Cancel, Escape or the backdrop leave the table as it was.
 */
function Preferences<T>({
  id,
  columns,
  shown,
  prefs,
  sizes,
  onConfirm,
  onClose,
}: {
  id: string;
  columns: readonly TableColumn<T>[];
  shown: string[];
  prefs: TablePrefs;
  sizes: readonly number[];
  onConfirm: (p: TablePrefs) => void;
  onClose: () => void;
}) {
  const [draft, setDraft] = useState<TablePrefs>({ ...prefs, visible: shown });
  const visible = draft.visible ?? shown;
  return (
    <Modal className="dialog ui-table-prefs-dialog" labelledBy={`${id}-title`} onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          onConfirm(draft);
        }}
      >
        <h2 id={`${id}-title`}>Preferences</h2>
        <div className="ui-table-prefs">
          <fieldset>
            <legend>Page size</legend>
            {sizes.map((n, i) => (
              <label key={n} className="ui-table-choice">
                <input
                  type="radio"
                  name={`${id}-size`}
                  checked={draft.pageSize === n}
                  data-autofocus={i === 0 ? true : undefined}
                  onChange={() => {
                    setDraft({ ...draft, pageSize: n });
                  }}
                />
                {n} rows
              </label>
            ))}
          </fieldset>
          <fieldset>
            <legend>Density</legend>
            {(['comfortable', 'compact'] as Density[]).map((d) => (
              <label key={d} className="ui-table-choice">
                <input
                  type="radio"
                  name={`${id}-density`}
                  checked={draft.density === d}
                  onChange={() => {
                    setDraft({ ...draft, density: d });
                  }}
                />
                {d === 'compact' ? 'Compact' : 'Comfortable'}
              </label>
            ))}
          </fieldset>
          <fieldset>
            <legend>Columns</legend>
            {columns.map((c) => (
              <label key={c.id} className="ui-table-choice">
                <input
                  type="checkbox"
                  checked={c.alwaysVisible === true || visible.includes(c.id)}
                  disabled={c.alwaysVisible}
                  onChange={(e) => {
                    setDraft({ ...draft, visible: e.target.checked ? [...visible, c.id] : visible.filter((x) => x !== c.id) });
                  }}
                />
                {nameOf(c)}
              </label>
            ))}
          </fieldset>
        </div>
        <div className="form-actions">
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary">
            Confirm
          </button>
        </div>
      </form>
    </Modal>
  );
}

/**
 * A property filter of a table: its name and its value in one control, a native select underneath,
 * filled while it narrows the rows. The one filter style of every table (Devices, the audit log).
 */
export function TableFilter({
  label,
  value,
  options,
  onChange,
  any = 'Any',
  neutral = '',
}: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (v: string) => void;
  /** The label of the empty value, or null when there is none to choose. */
  any?: string | null;
  /** The value that narrows nothing, when it is not the empty "any". */
  neutral?: string;
}) {
  return (
    <label className={`ui-table-filter${value !== neutral ? ' is-active' : ''}`}>
      <span className="ui-table-filter-name">{label}</span>
      <select
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
        }}
      >
        {any !== null ? <option value="">{any}</option> : null}
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );
}
