# Dialog & Prompt Design Language

> Status: **Authoritative**. Every modal dialog, floating prompt, and confirm
> window follows this language. Reviewers reject deviations; do not add
> exceptions without updating this document.

Standardized 2026-08-28 after the confirm-prompt redesign. The reference
implementation is `tui/ui/confirm_frame.go` (confirms) and
`tui/ui/text_prompt_frame.go` (text prompts).

Agent questions and permission requests use their retained question/confirmation
screen inside `WindowFrameWidget` with `FrameDialog`. The same screen can move
into its session deck when the user selects **Inspect agent**. It owns the
reader, answer drafts and responsive action bar in both placements; do not build
a second modal copy of its choices or text. **Inspect agent** appears only in
the floating window (`SetFloating`); in a deck the request already sits with
its agent, so the decision buttons keep the whole row. `SetFloating` also
places the whole screen on the fill of that place (`ui.PlacementSurface`): the
popup fill of the dialog frame when floating, `ColorBg` in a deck. Every part —
body, rail, choices, write-in, scrollbar gutters and the action row, including
parts rebuilt later — paints on that one fill, so the body never shows a
different color from its frame. The window title names the asking agent by its
display name only (`Questions: Aoi`), never by its internal agent ID. A change
made to a request outside its own events (an attachment that finished storing)
lays its deck or window out again and paints at once
(`App.agentPromptChanged`), never at the next pointer move.
An automatically presented docked confirmation leaves keyboard focus where it
was. A floating confirmation, or a deck the user chooses to focus, starts in
the reader, not on a decision button. Tab moves to the choices, where Enter
and the choice shortcuts work. A click on a choice works directly. Typing in
the reader does not choose Allow, Always allow, or Deny. If the prompt has a
**Do not ask again** check box, Tab reaches it before the choice buttons.

## One fill, one thin edge

Every window, dialog, menu, dropdown, hover box and phone sheet has the one fill
`ColorPopupBg`. It is a little lighter than the page, as in the JetBrains IDEs,
and a thin line on its rim (`PaintEdge`) shows
where it ends in every theme. No part of a window paints another fill below its
rows, because a different gray reads as a different program. This is true for all
that a window can hold: a panel, a chat, a terminal, an editor or the preview of a
file. They paint on `ColorBg` wherever they stand, and the window turns that fill
into its own at one place, `standOnWindow` in `tui/ui/component_widget.go`. On a
phone a window is a page and keeps the fill of one.

Small surfaces without a border on top of a page have the same fill: a notice
bar, a drag label, the note about what a guest reads, and a text box or the pen
bar on a PDF page. Fields, hovered rows and the selected row have their own quiet
fills. They mark a control or a state, not a window.

- **Edge.** The line takes the color of a quiet border, or of the focus while the
  window has the keyboard. It stands on the outer cells, so it costs no rows.
- **Title row.** A window with a title has it, its buttons and × in the first row
  below the edge (`WindowFrame.TitleChrome`). They start and end on the columns
  of the content below them, and the row has no fill of its own. A window lower
  than seven rows has the title on its edge. `PopoverHeight` and `HeightFor` give
  the height that shows all rows; never add two to a number of rows.
- **Corners.** `App.roundWindows` takes them off the painted window. A terminal
  with graphics gets a curve once its picture is ready. Otherwise the window
  keeps the straight edge. The icon font alone never enables curves.
- **Rows.** `roundRows` gives the filled rows of a window's list round ends in
  the blank cells of its inset.
- **Lines.** `theme.Theme.Lines` draws a square border instead.
  `App.refreshDisplayTheme` sets it in a terminal with 16 colors or none, where two close
  fills look the same. `App.showSelectionWithoutColor` reverses the selected
  cells of the finished frame there. Never test for a terminal's name.

The shell around the panels follows the same idea; see
[frame and islands](../architecture/shell-host.md#frame-and-islands).

## Questions, forms and menus

- **A menu offers things to do. It never asks.** A decision is a dialog that
  says what happens, to what, and the answers. A menu has no Cancel row: Esc
  and a click outside close it.
- **Ask only when the answer changes something.** An action that Git or Undo
  can take back runs at once and reports in the status row; **Push** to the
  branch's own remote is such a click. Crude asks before it takes something
  away, sends commits to a new place, or cannot do what was asked (a branch
  switch that would overwrite edits).
- **Values that belong together are one form,** not one prompt after another.
- **Never ask a person to type a name to confirm.** The dialog shows the exact
  target, a dangerous answer names its effect, and the focus starts on Cancel.
- **A control that cannot act is not on the screen,** unless its absence would
  move the others. It never waits there in gray for a later step.

Git owns the reference: `askGit`, `openGitForm` and `openGitMenu` in
`tui/viewmodel/git_questions.go`.

## Chrome — WindowFrame only

- Transient editor aids are popovers, not confirmation dialogs. They use
  `FramePopover`, source-relative placement, no title-bar close button, and
  Escape/outside-click dismissal. The click continues to its intended target.
  Rename input shares the native prompt field and validation body; approving
  the resulting edit still uses the modal review described below.
- Every dialog is a `ui.WindowFrame` on the `FrameDialog` role, hosted in a
  `wm.FloatingWindow` via `ui.ComponentWidget`. No hand-drawn borders, no
  bespoke chrome, no popup-chrome escape hatch.
- **At most one icon per dialog**: the sign of the severity stands before the
  question (`dialogBody`), and in the title row on a phone. Content text never repeats it. Use Nerd Font severity glyphs or
  `x` for danger and `!` for warning. Use the severity enum,
  never inline literals in product code.
- Severity (`SetBorderAccent`): danger → `ColorError`, warning → `ColorWarning`,
  otherwise the second accent. It tints the sign, and the border in a theme
  with lines. The accent is a
  role, and dialog text rows set only an ink role over the frame's fill
  (`dialogLabel`), so a theme switch recolors an open dialog
  (`TestConfirmFrameFollowsThemeSwitch`). Never bake a resolved color or a
  background into dialog content.
- Dialogs are **movable by the frame title row** (`wm.WithMovable(true)`).
  `TitleChrome.Row` is that row whether or not WM decoration is on.
- Terminal resize constrains modal windows to the available screen, retires
  their old drag/resize gesture and relayouts the same content. Decisions and
  keyboard focus stay reachable; non-modal floating views keep their geometry.
- Modals keep `WithModal(true)` + outside-click ignore: click outside never
  silently dismisses a destructive dialog; the user must choose. Z-order is
  the standard WM stack — a modal blocks clicks to windows below it, and it
  may itself be stacked above other windows (nested confirm over picker).

## Content

- **The question is the title.** It is the first line, in bold `ColorFg`, and it
  names the thing and the action. The row above it stays blank and moves
  the window. `ConfirmFrameSpec.Title` names the window for accessibility and on
  the sheet of a phone, so a question must be clear without it.
- Detail (path, filename): muted, wrapped to dialog width — word wrap, and
  `/`-boundary breaking for path-like tokens (`splitLongToken`). Optional
  `DetailMaxLines` cap collapses overflow to `…`.
- The sign has a column of its own (`dialogIconColumns`). The question, the
  detail and a text field start beside it on one column. A dialog narrower than
  48 columns and a phone have no such column.
- One blank row parts the text from the answers, and one row stays blank below
  them. A dialog has no hairlines and no line of key hints: Enter runs the strong
  button and Esc cancels in every dialog. Esc never first clears a selection.
- A text prompt (`BuildTextPromptFrame`) is the same dialog with a filled field.
  It always has a button for its action and **Cancel**. The kind of the prompt
  names the action (`TextPromptKind`), and `openActionPrompt` takes other words.
  Typing stays in the field; Tab goes to the buttons. Show the folder of a
  file from the workspace, never as an absolute path.
- A question in a session deck has the same rows: `Form.SetSpaced` and
  `ActionBar.SetSpaced` leave the rows of their lines blank.
- **Every window works with the mouse and with the keyboard.** A window that asks
  something has visible buttons (`WindowFrame.SetActions` puts a row of them
  below the content). Tab visits every control of a window in reading order,
  also when no control handles it (`Host.moveTabFocus`); a window that owns Tab,
  such as a pane or a terminal, sets `WindowFrame.KeepTab`.
  `TestEveryScreenKeepsTheDesign` opens the windows of the palette and fails
  when Tab does not reach a button row.
- Dirty-state markers (`●`) never enter dialog text: use `editor.BaseTitle()`
  when the tab title carries the modified marker.

## Where a window opens

A person looks at the control that they use, so a menu, a prompt or a small
dialog opens there. `tui/viewmodel/window_placement.go` is the one place that
decides it. A caller uses `placeWindow`, `openMenuFor` or `openFormWindow` and
never chooses a position.

- `noteOrigin` remembers the control of the last press or key. A window opens
  below it, or above it when there is no room. When it would pass the right side
  of the frame, the right edges align.
- A window that no control on the screen asked for, such as one from a shortcut
  or the palette, stands in the middle, a little above the center.
- A window larger than 82 by 20 cells takes the middle too.
- An answer to a small dialog or a row of a menu keeps the origin of that dialog
  or menu. So the next question opens where the first one was.
- Hover cards and completion belong to a place in the text
  (`editorPopoverAnchor`). A phone shows every dialog as a sheet.

## Windows that search or choose

Find in Files, Replace in Files, Go to File, the command palette, the file
picker, menus and text prompts share one layout (`tui/ui/window_layout.go`). The
[Find strip](interaction-matrix.md#find-in-a-document) of a document uses the
same rows without a border.

- The window is one surface. A field has no fill of its own (`SetFlat`), and a
  quiet icon stands at its end. × replaces the icon while the field has text.
- Rows of fields follow each other with a hairline between them, never a blank
  row. A hairline goes from edge to edge, and the frame joins it to the border
  (`WindowRuler`). Content with hairlines gets the whole width inside the frame.
- All text starts on the column of the title: `WindowInset` columns after the
  border. Icons take that column, and their labels start three columns later.
- A selected row fills the width between the borders (`List.SetInset`). A
  scrollbar stands in the inset.
- The count of the results stands beside the title (`WindowNoter`), so that no
  control moves when it changes. A narrow window shortens the title first.
- A filter that is on has the selection fill and the accent. Everything that is
  off is muted.
- A phone keeps its sheet: margins, a rounded search bar and touch rows.

## Mode strips

Dialogs that switch modes, such as the Application and Workspace scopes
in Settings, use the shared `ui.Tabs` strip. Do not build a separate switch
or painter. The strip
reserves its own two rows: labels on the first, baseline rule on the second,
active mode in accent + accent underline, heavy accent baseline while the strip
holds focus. In a dialog footer, place the command row directly below the
strip's rule, with no blank row between them. Full contract:
[`docs/reference/control-usage.md`](./control-usage.md) Tab bar contract.

## Buttons

- **A text button is a chip:** a fill with [adaptive ends](design-language.md#shapes-follow-the-renderer), in the four columns that
  brackets take. `TokenSet.Chips` decides it. Without the icon font, with few
  colors and in a theme with lines the same button has brackets, so no layout
  changes.
- **One chip of a row is strong:** the one that Enter runs. The main action has a
  trace of the button color, a destructive one has red ink, and the others are
  one step above their surface.
- Sized to their labels with gap 2, at the end of the row (`SetAlignEnd`) in a
  dialog and at the start in a deck. Confirm frames and action bars use `packActionRows`:
  wrap complete actions in focus order, not one row per button. Confirm
  frames reduce the gap to one cell if this saves a row. A full-width
  accent slab in a dialog is a bug.
- Two rows of buttons have a blank row between them (`actionRowStride`), because
  two fills that touch look like one shape. Only a screen of less than 20 rows
  (`LayoutContext.Short`) keeps them together. `ui.ActionBar` and
  `ui.ButtonGroup` do this; a screen never places rows of buttons itself.
- **Variant by action semantics** (`actionVariant`), not dialog severity alone:
  - Save / Allow / affirmative → `VariantPrimary`
  - Discard / Deny / Delete / destructive → `VariantDanger` (error fill on focus)
  - Cancel / No / neutral → `VariantSecondary`
  - Generic `Yes` follows dialog severity (yes on a danger dialog is danger).
- Order: affirmative, destructive, neutral alternatives (Compare), then Cancel
  last (rightmost). Every dialog with more than two buttons uses this order.

## Reference dialogs for unsaved work

One dialog exists for each decision. Every entry point opens the same frame,
words and button order, built by `ui.BuildDirtyCloseFrame` and
`ui.BuildDiskConflictFrame`:

- **Unsaved changes** (closing the last view of a changed file): **Save**,
  **Discard**, **Cancel**. Discard returns the file to its saved text, then
  closes the view. A workspace switch uses the same frame with **Keep unsaved**
  instead of Discard, because the text stays in the running workspace.
- **File changed on disk** (Save, or Save while closing, finds a newer file):
  **Overwrite** (save your version), **Discard** (load the disk version),
  **Compare** (choose each change), **Cancel**. The one-line detail states what
  each choice does. Cancel is focused. The same choices without Cancel are the
  disk bar above the editor (`ui.NoticeBar`): state that lasts, not a modal;
  the dialog closes by itself when the state ends elsewhere.
- **Changes not applied** (edits in a view did not reach the shared document):
  **Discard**, **Compare**, **Keep**. Discard keeps a private backup first.

Dialogs never explain internal state (revisions, private drafts, shared
documents). Give the state in one question and the result of each button in one
short detail line.

## Control states (buttons, rows — mirrors `ButtonColors`/`ListRowColors`)

Precedence: disabled > focused > selected > pressed > hovered. Colors resolve
only through `TokenSet` semantic roles — never raw theme hex.

- **Keyboard focus of a button** = the button fill (`ColorPopupButtonBg`, or
  `ColorError` for a destructive one) + contrast ink + bold.
- **The row that the keys act on** = the fill of the cursor row in the file tree
  (`TokenSet.TreeCursorBg`) in every list, table and menu, also while a query
  above the list has the focus. The selected row of a list without the focus has
  `ColorSelection`. No row has the accent fill.
- **Mouse hover** = subtle `ColorHover`/`ColorPopupButtonBg` tint — never the
  accent/variant fill. Hover and focus must be distinguishable at a glance:
  pointer hover must never fake keyboard focus, and hovering must not steal
  focus (`SetConfirmHover`, not `SetConfirmFocus`).
- Dialog focus moves with arrows/Tab (`ui.MoveConfirmFocus`) **in place** —
  never rebuild the component tree for a focus change. Every visual change
  must mark window content dirty (`MarkContentDirty` bridged via
  `ComponentWidget.SetMarkContentDirty`, wired automatically by
  `wm.NewFloatingWindow`): Host paint flags alone never reach the compositor.

## Interaction defaults

- Arrows/Tab (Shift+Tab reverse) move focus; Enter activates the focused
  button; Esc triggers the safe action (cancel).
- Direct letter shortcuts per dialog are optional (S/D/C, Y/N).
- **Safe default focus**: destructive dialogs land on the non-destructive
  choice (Cancel) so accidental Enter cannot destroy work.
- Stop agent uses the session decision form in the visible session’s deck
  or in a window for a background agent. Keep running (or Keep for retry)
  has focus. The shared **Do not ask again** check box stands above the answers.
  It counts only with **Stop**, and only if the original run can still be stopped.
- Workspace navigation uses the same question-severity confirm, with the exact
  destination and **Open workspace / Cancel**, Cancel focused. It owns consent
  only: no destination attachment starts until approval; dirty-file and draft
  checks follow. **Do not ask again** uses the shared checkbox, and saves the
  application preference only on **Open workspace**, not on Cancel. Its owner/generation fences reject late decisions, and direct
  input invalidates both the dialog surface and the shell presentation gate.
  Git LFS tracking uses the same workspace confirmation and checkbox.
  Model-switch consent is a run request: it uses the retained agent confirmation
  screen in the visible family's deck. Only the normal background-agent rules
  place it in an owner-labelled window, with **Inspect agent** to move the same
  screen into the deck. Both presentations share the remembered-choice save.
  **Cancel** (also Esc) saves nothing, pauses the run, and keeps its context.
  Project replacement uses a scrollable, read-only exact diff review in the
  same modal frame, **Apply replacements / Cancel**, Cancel focused. Outside
  clicks never dismiss it; accepted execution disables actions until its exact
  result arrives. Local History safety capture and unchanged-source validation
  precede commit. Error results replace Apply with Close, not an unsafe replay.

## Compositor contract (for any in-place visual change)

Floating windows composite from cached surfaces; content re-renders only when
`FloatingWindow.contentDirty` is set. Any code that changes dialog visuals
without a tree rebuild must end in a path that calls
`ComponentWidget.MarkContentDirty()`.

## Test checklist for new dialogs

1. Label-sized buttons (no stretch).
2. Severity border accent + single title icon.
3. Variant per action semantics.
4. Focus move repaints (content-dirty), wraps, Enter/Esc act on the right
   button, safe default focus.
5. Hover ≠ focus fill; hover does not steal focus.
6. Long detail wraps; no stray markers in text.
