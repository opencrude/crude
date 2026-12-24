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
- **At most one icon per dialog**: the severity glyph lives in the title bar
  (`frame.SetIcon`). Content text never repeats it. Use Nerd Font severity glyphs or
  `x` for danger and `!` for warning. Use the severity enum,
  never inline literals in product code.
- Severity tints the border accent (`SetBorderAccent`): danger → `ColorError`,
  warning → `ColorWarning`, otherwise default popup chrome. The accent is a
  role, and dialog text rows set only an ink role over the frame's fill
  (`dialogLabel`), so a theme switch recolors an open dialog
  (`TestConfirmFrameFollowsThemeSwitch`). Never bake a resolved color or a
  background into dialog content.
- Dialogs are **movable by the frame title row** (`wm.WithMovable(true)`).
  Row 0 of the frame is the title bar whether or not WM decoration is on.
- Terminal resize constrains modal windows to the available screen, retires
  their old drag/resize gesture and relayouts the same content. Decisions and
  keyboard focus stay reachable; non-modal floating views keep their geometry.
- Modals keep `WithModal(true)` + outside-click ignore: click outside never
  silently dismisses a destructive dialog; the user must choose. Z-order is
  the standard WM stack — a modal blocks clicks to windows below it, and it
  may itself be stacked above other windows (nested confirm over picker).

## Content

- Question: one line, bold `ColorFg` on `ColorPopupBg`. No icon prefix.
- Detail (path, filename): muted, wrapped to dialog width — word wrap, and
  `/`-boundary breaking for path-like tokens (`splitLongToken`). Optional
  `DetailMaxLines` cap collapses overflow to `…`.
- Spacing comes from a single spacer row above the action row; the frame
  chrome supplies the rest.
- Dirty-state markers (`●`) never enter dialog text: use `editor.BaseTitle()`
  when the tab title carries the modified marker.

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

- Sized to their labels, packed left with gap 2 (`Stack` with expand-last
  **off** — the default). Confirm frames and action bars use `packActionRows`:
  wrap complete actions in focus order, not one row per button. Confirm
  frames reduce the gap to one cell if this saves a row. A full-width
  accent slab in a dialog is a bug.
- **Variant by action semantics** (`actionVariant`), not dialog severity alone:
  - Save / Allow / affirmative → `VariantPrimary` (accent fill on focus)
  - Discard / Deny / Delete / destructive → `VariantDanger` (error fill)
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

- **Keyboard focus** = variant accent fill + contrast fg + bold.
- **Mouse hover** = subtle `ColorHover`/`ColorPopupButtonBg` tint — never the
  accent/variant fill. Hover and focus must be distinguishable at a glance:
  pointer hover must never fake keyboard focus, and hovering must not steal
  focus (`SetConfirmHover`, not `SetConfirmFocus`).
- Dialog focus moves with arrows/Tab (`ui.MoveConfirmFocus`) **in place** —
  never rebuild the component tree for a focus change. Every visual change
  must mark window content dirty (`MarkContentDirty` bridged via
  `ComponentWidget.SetMarkContentDirty`, wired automatically by
  `wm.NewFloatingWindow`): Host paint flags alone never reach the compositor.

## Hints

- Standard hint row, muted italic: `←→ switch · enter confirm · esc cancel`.
  Below 48 columns, use `←→ move · Enter OK · Esc back`.
- Text prompts: `enter <verb> · esc cancel` with the kind-specific verb
  (create/rename/submit).

## Interaction defaults

- Arrows/Tab (Shift+Tab reverse) move focus; Enter activates the focused
  button; Esc triggers the safe action (cancel).
- Direct letter shortcuts per dialog are optional (S/D/C, Y/N) and must be
  mirrored in the hint row when present.
- **Safe default focus**: destructive dialogs land on the non-destructive
  choice (Cancel / No) so accidental Enter cannot destroy work.
- Stop agent uses the session decision form in the visible session’s deck
  or in a window for a background agent. Keep running (or Keep for retry)
  has focus. Only the separate **Stop and do not ask again** button saves a
  choice, and only if the original run can still be stopped. It has no shortcut.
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
