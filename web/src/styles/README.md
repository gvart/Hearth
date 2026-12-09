# Styles

The web UI is calm and quiet: system fonts, normal-case labels, one accent colour, quiet borders.
Its structure, patterns and density follow AWS Cloudscape (side navigation, breadcrumbs, collection
tables, wizards, a help panel), on Hearth's own tokens: it is not an AWS reskin. Pages read
comfortably, collections are compact. Light and dark themes, following the system unless the viewer
picks one.

| File                    | Holds                                                                             |
| ----------------------- | --------------------------------------------------------------------------------- |
| `tokens.css`            | Every colour, size, line width, duration and font, for both themes. Nothing else. |
| `../index.css`          | Base rules and the look shared by the whole app.                                  |
| `../components/ui/*.css` | The shared UI primitives (`components/ui/index.tsx`, see below).                 |
| `../components/*.css`   | Layout rules of one page or component.                                            |

`main.tsx` imports the first three, in that order, before any component, so a component's own rules
come after them and may refine them.

## Rules

- **Tokens only.** A stylesheet never holds a colour, and takes spacing, type size and weight,
  corners, line widths and timing from `var(--token)`. `npm test` (`test/tokens.test.mjs`) fails
  otherwise. One-off layout dimensions (a grid track, a max-width) may stay literal.
- **Need a new value?** Reuse the nearest token. Add one to `tokens.css`, for both themes, only when
  nothing fits and more than one rule will use it.
- **Colour has a job.** `accent` (ember): it acts, or it needs you. `focus`: the focus ring, blue so it is never read as an action or an error. `info`: a fact to know (the Official badge). `warn`: it might go wrong.
  `danger`: it went wrong, or it removes something. `online` and `ok`: it is live, it went well.
  `violet`: automation. Never colour for decoration, and never colour alone: a status is a shape and
  a word too.
- **Selected is a quiet fill** (`selected`), not the accent.
- **Elevation is a soft shadow** (`shadow`), for dialogs, menus and sheets. Cards are flat, with a
  border.
- **Monospace only for what is typed or copied**: addresses, ids, hashes, commands, code (`.mono`,
  `code`, `pre`). Labels and titles are sans.
- **One primary action per page**, top right in the page header (`PageHeader` warns in development
  when `actions` holds two). An empty state's action is a *secondary* button, labelled as the header's
  primary. Actions that remove or reset go in a `DangerZone` at the end of the page, never beside
  routine ones.
- **Density.** Reading pages (forms, details) stay comfortable. Collections are compact: `Table` has
  a Comfortable/Compact preference, and the side navigation is compact. The smallest text is 12px
  (`--type-12`; `--type-11` is kept for old rules and is 12px too).
- **Page chrome comes from the shell.** Breadcrumbs (`Hearth > Section > Page > what is open`) are
  drawn above every page below Home, derived from the URL by `breadcrumbs()` in `src/nav.ts`: a page
  draws none and keeps no "back" link. The side navigation lists a section as one link, or as an entry
  with its pages under it. The entry leads to the section's first page, and a first page named as its
  section (Automations) is the entry itself, not listed again (`railPages()` in `nav.ts`). A page
  reached only from another one is `under` it in `nav.ts`. Every page has
  the same title row: `PageHeader` with an `info` link, a description and actions. A collection page
  counts its rows in the table header only: its `PageHeader` has no `counter`.
- **Help is a panel, not a popover.** An `info` link (or `<Tip id>`) opens the right-hand help
  panel with the text of `src/tips.ts`: focus moves in, Escape closes it and returns the focus. Page
  copy stays free of standing help text.
- **A disabled button says why.** `Button disabledReason="..."` (hover, focus and `aria-describedby`).
  Never a bare disabled primary.
- **An irreversible action asks the word.** `ConfirmDialog typeToConfirm` keeps the primary
  disabled until the viewer types the name of what it removes (`typeToConfirm={name}`: a device, a token,
  a channel, a file), or "confirm" (`typeToConfirm`) when it has no name; any case. This is on top of
  the admin password, never instead of it.
- **Width.** One content width, `--content-max`, for every page; a table fills it. No page sets its
  own narrower cap.
- **Placeholders are not examples.** A placeholder is the muted-text colour and reads like a value:
  put the example and the rule in `constraintText` under the field.
- **In TSX**, no colour literals: style with a class, or read a token with `token()` from
  `src/theme.ts` when a library wants a value (the terminal does). The QR code is the exception:
  a scanner needs black on white.

## Themes

`light` and `dark`. With no choice made, `tokens.css` follows `prefers-color-scheme`. A choice made
in Settings, General, the top bar or More is the `data-theme` attribute on `<html>`, set by
`src/theme.ts` and remembered in the browser. The dark colours are written twice (system and
picked); the tokens test keeps them identical.

## Primitives

Import them from `components/ui/index.tsx` (a page needs no other path). Everything is additive: a
page that does not use them renders as before.

| Primitive | Use it for |
| --- | --- |
| `PageHeader({title, counter?, info?, description?, actions?})` | The title row of every page. |
| `Table<T>({label, items, columns, rowKey, ...})` | Every collection. Columns `{id, header, cell, sortingField?, defaultVisible?, alwaysVisible?, align?}`; `filterText(row)` turns on the text filter; `propertyFilter` adds your own filter controls (`TableFilter`, the one filter style; a change clears the selection); `selection: 'single' or 'multi'` with `selectionActions(rows)`; `preferencesKey` remembers page size, columns and density (set in a dialog) in the browser; `loading`, `error`, `empty` fill the body. It always shows a counter ("Devices (3/34)"), pagination (even for one page), and a "No matches" state with Clear filter. Sorting, filtering and paging are in the browser (`ui/logic.ts`). |
| `StatusIndicator({type, children})` | A state: icon and word, always. `type` is success, error, warning, info, stopped, pending or in-progress. |
| `KeyValuePairs({items, columns?})` | The read-only facts of a detail page. |
| `Alert({type, header, action, onDismiss})` | A message inside the page, where it applies. An error is announced at once. |
| `Flashbar` and `flash({type, header, content, action, scope})` | Page-level messages at the top of the content, kept across pages unless `scope` names the route they are about (`scope: window.location.hash`): a scoped flash goes once another page opens, so a success about one resource does not linger on another. A failure or warning stays until dismissed. `type: 'in-progress'` is something under way ("Starting …"): an info message whose icon turns; replace it, by the same `id`, with the outcome. `toast(text)` (`ui/toasts.ts`) raises a success flash ("Saved") that goes after about 8 s (never while hovered or focused) or with its ×; the next toast replaces it. A waiting notice (info or in-progress, not a toast) whose one action is a link to the page already open is hidden there, not dismissed, and shows again elsewhere (a held run's "Review" on Approvals). From 3 messages on, two or more waiting notices stack into the newest one with a "Show all (N notices)" toggle; failures, warnings and successes always show (`ui/flashstack.ts`). Past 3 messages only the oldest successes and toasts make room: a failure, a warning or a waiting notice is never dropped, so its owner must dismiss it. |
| `Form({onSubmit, actions, secondaryActions, error})` | Where a form's actions go: bottom right, Cancel before the primary. |
| `FormField({label, hint?, constraintText?, error?})` | A labelled control; the constraint text is always shown, beside any error. |
| `Wizard({label, steps, review, onSubmit, onCancel})` | A multi-step create. Steps `{title, content, invalidReason?, optional?}`; the last step is the review. It holds no data: the caller does, and submits through the same calls as before. |
| `Button({disabledReason})` | See above. |
| `ConfirmDialog({typeToConfirm})` | See above. |
| `SegmentedControl`, `ExpandableSection` | A view switch, and a part of a page that opens. |
| `Tabs`, `Card`, `Section`, `EmptyState`, `Badge`, `DangerZone`, `Banner` | As before. |

Tests of the pure parts (filter, sort, paging, breadcrumbs, typed confirmation) are
`test/ui.test.mjs` and `test/nav.test.mjs`.
