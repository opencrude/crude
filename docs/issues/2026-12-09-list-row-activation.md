# Lists open a row on the first click

> Status: Current — open user report (5), 2026-12-09.

## Evidence

The user cannot select a row and inspect it or open its context menu without
the first left click taking them into it. Both shared handlers in
`tui/ui/list.go` and `tui/ui/table.go` set selection and emit activation on the
same left click. Row highlight is presentation, not focus or activation state.

## Acceptance

- In a focusable list or table that opens row details, a left click on an
  unselected row or an unfocused collection selects the row and focuses the
  collection. A later left click on that same row opens it only if the
  collection and row were already focused and selected before the click.
  There is no double-click timing requirement. Hover alone cannot arm it.
- Right click opens actions for the row under the pointer without opening
  detail, even if a different row was selected. Headers, gaps outside a row
  and disabled rows must not accidentally activate a neighbor. Arrow keys
  select; Enter opens the focused selection.
- Verify the shared behavior in Language Tools and another detail list.
  Cover scrolling, sorting, filtering, focus loss and rows removed between
  events. Keep deliberate single-click semantics in action menus and
  immediate-choice controls. Do not infer input state from a theme color or
  patch just one Settings screen.

Related: [interaction matrix](../reference/interaction-matrix.md) and
[control usage](../reference/control-usage.md).
