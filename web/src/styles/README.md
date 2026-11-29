# Styles

The web UI is calm and quiet: system fonts, normal-case labels, one accent colour, quiet borders,
generous whitespace. Light and dark themes, following the system unless the viewer picks one.

| File                    | Holds                                                                             |
| ----------------------- | --------------------------------------------------------------------------------- |
| `tokens.css`            | Every colour, size, line width, duration and font, for both themes. Nothing else. |
| `../index.css`          | Base rules and the look shared by the whole app.                                  |
| `../components/ui/ui.css` | The shared UI primitives (`components/ui/index.tsx`).                           |
| `../components/*.css`   | Layout rules of one page or component.                                            |

`main.tsx` imports the first three, in that order, before any component, so a component's own rules
come after them and may refine them.

## Rules

- **Tokens only.** A stylesheet never holds a colour, and takes spacing, type size and weight,
  corners, line widths and timing from `var(--token)`. `npm test` (`test/tokens.test.mjs`) fails
  otherwise. One-off layout dimensions (a grid track, a max-width) may stay literal.
- **Need a new value?** Reuse the nearest token. Add one to `tokens.css`, for both themes, only when
  nothing fits and more than one rule will use it.
- **Colour has a job.** `accent` (ember): it acts, or it needs you. `warn`: it might go wrong.
  `danger`: it went wrong, or it removes something. `online` and `ok`: it is live, it went well.
  `violet`: automation. Never colour for decoration, and never colour alone: a status is a shape and
  a word too.
- **Selected is a quiet fill** (`selected`), not the accent.
- **Elevation is a soft shadow** (`shadow`), for dialogs, menus and sheets. Cards are flat, with a
  border.
- **Monospace only for what is typed or copied**: addresses, ids, hashes, commands, code (`.mono`,
  `code`, `pre`). Labels and titles are sans.
- **One primary action per page**, top right in the page header. Actions that remove or reset go in
  a `DangerZone` at the end of the page, never beside routine ones.
- **In TSX**, no colour literals: style with a class, or read a token with `token()` from
  `src/theme.ts` when a library wants a value (the terminal does). The QR code is the exception:
  a scanner needs black on white.

## Themes

`light` and `dark`. With no choice made, `tokens.css` follows `prefers-color-scheme`. A choice made
in Settings, General, the top bar or More is the `data-theme` attribute on `<html>`, set by
`src/theme.ts` and remembered in the browser. The dark colours are written twice (system and
picked); the tokens test keeps them identical.
