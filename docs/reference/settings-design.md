# Settings Design Language

> Status: **Authoritative** for every Application/Workspace Settings page and its
> editors. Reviewers reject a page that invents its own anatomy, control dialect,
> unit spelling or save model. Update this document before introducing an
> exception.

Settings is used rarely and in a hurry. Every page therefore has the same shape,
every value reads as a sentence, and nothing asks the reader to know a wire
format. The reference implementation is `tui/screens/settingspages/surface.go` (anatomy),
`tui/ui/form_field.go` (controls) and `tui/screens/settingspages/language_server_catalog.go`
(a list → detail page).

## Page anatomy

```
 Search settings  ⌕ │ Title  12                         ← accent title, muted count
 ───────────────── │ One sentence saying what this page is for.
 AI                │
  Accounts         │ Section ─────────────────────────────
  Agents         ● │ ▎Label                 [ ‹ On  › ]      ← focused: accent edge + label
  …                │
                   │  Label                 [ 300      ]  ms
                   │
                   │  Label                  Errors Warnings Info Hints
                   │ What the hovered (else focused) setting does.
 ──────────────────┼─────────────────────────────────────────────────
  Application  Workspace │ Page notice            ● Unsaved  [ Save ]  [ Close ]
```

- **Header (three rows)**, painted by the surface for every page, list or form:
  title, subtitle, one breathing row. Editors show a breadcrumb trail
  (`Language Tools ▸ Go (gopls)`): parents are muted and clicking the first
  segment goes back; the current page is accent and bold. Collections show their
  size as a muted count after the title. Catalogs never paint their own title.
  Detail pages use the subtitle for their install state and description.
- **Body**: one row per field with one breathing row between fields, two before
  a section heading and one after it. Every settings form is built by
  `newSettingsForm`; no page sets its own gap or description policy.
- **Field help** reads in the body's last row, the breathing row directly
  above the footer rule (`WorkspaceSettingsSurface.paintHelp`): the hovered
  field's description, otherwise the focused field's, or its validation errors
  in error ink. One row, ending with `…` when longer; it takes no body rows and
  nothing moves when it changes. While Save locks the fields, this row shows
  what the save waits for; a narrow footer keeps the short Waiting state.
  Completion restores ordinary field help.
  Write one useful sentence that fits an ordinary 80-column content pane;
  retain behavior and important constraints without turning help into a
  paragraph. Narrow panes elide at their actual width.
- **Footer (rule + one row)**, owned by `WorkspaceSettingsSurface.layoutFooter`
  and resolved per page by `footer()`: the Application/Workspace switch, a `│`
  separator continuing the rail divider (joined to the rule with `┼`), the page
  notice (a pending decision, an error, an operation's progress), then
  `● Unsaved changes`/`Saving…`/the save error and the buttons. Field help is
  never footer content. A native value edit invalidates this footer's layout as
  well as paint, including clean → dirty → clean without a resize. At constrained
  widths dirty status uses **● Unsaved** before eliding; the page reset caption
  shortens to **Reset** before crowding out readable dirty/save-error status
  beside Save. Gaps between footer button groups shrink next, so the smallest
  native window keeps Unsaved readable. One cell still separates status text
  from the buttons. Its confirmation still names the exact page and reset effect.
  Hover **Unsaved changes** for the affected pages, fields and editor drafts.
  Tab to that control and press Enter to read the same details. The list
  shows labels only, not entered values or credentials.
- **Decision buttons live in the footer**, and `[ Close ]` is always the
  rightmost one, on every page; closing with unsaved work opens the discard
  decision. Preference pages show `[ Save ]` (enabled only when dirty) before
  it. Every editor or detail page puts its own decisions there instead of Save,
  primary first and Back last: `[ Save changes ] [ Back ]` (account),
  `[ Apply agent ] [ Back ]`, `[ Restore default ] [ Done ]` (language server,
  edits apply live), `[ Install ] [ Back ]` (capability detail). Page operations
  (Read file, Connect, Disable, …) stay in the body above the footer.
- **Rail**: categories grouped under quiet headings. A page holding unsaved edits
  shows a warning-ink `●` at its right edge, so work is never lost off-screen.
  In the default Application scope, a muted `◇` instead marks sections with
  workspace choices. One existing subtitle line explains switching scope to
  review them; no extra row, banner, dialog or automatic navigation is added.
  Unsaved `●` wins, and Workspace scope does not repeat the marker.
- **Navigation** has one path, `openCategory`, shared by rail clicks and search
  Enter: a clean editor closes, a dirty one asks first and the navigation resumes
  after the decision. Hover and wheel over the rail never navigate.
  The Application/Workspace switch loads the other layer in the same window.
  It keeps the current page and scroll where available, and asks before it
  discards unsaved work.

The rail starts with IDE, then AI, Security and Network. Settings opens on
**General** unless a command asks for a specific page. General holds updates,
workspace and Git confirmations, conversation behavior and attachment opening.
**Appearance** holds the theme, file tree (including Nerd Font icons), window
layout and text display. Editor and Terminal follow, then Notifications, Code
Intelligence, Language Tools and Local History. Moving a field between pages
does not change its setting path: search, workspace markers and page reset all
follow the page that owns it. Updates is a General section, not another rail
page. In Workspace scope, the update control shows **Application only**.

## Controls

Every control is a box that starts on the form's value column; text inside a box
starts one cell in. Rows are never filled: focus is an accent `▎` edge plus an
accent bold label, and hover/focus light only the control's own box. Inputs,
dropdowns, steppers, drill-ins, tables and text areas share one width (capped at
60 columns), so their right edges line up; numbers are short boxes that reserve
space for their complete unit caption before shrinking the input; switches and
segments are content-sized. Multi-line editors start on their label's row.

| Value | Control | Example |
|-------|---------|---------|
| On/off | `BoolFieldState` / `ToggleFieldState` | `‹ On ›` / `‹ Off ›` — a compact box in the stepper's language, sized to its widest state. Never `●`/`○`. Clicking anywhere on the row flips it |
| 2–6 short choices | `SegmentedFieldState` | ` Errors  Warnings  Info ` — one pill; the selected segment is accent-filled with contrast ink; a click selects that segment |
| Many choices | `SelectFieldState` dropdown, or a `‹ value ›` stepper when previewing live (theme) or stepping an ordered scale | `‹      30s (default)      ›` — value centered, arrows on fixed columns |
| Number | `NumberFieldState` (unit) or `Numeric` | `[ 300      ]  ms` — short box, muted unit |
| Text | `TextFieldState` | shared wide box |
| Name → value list | `KeyValuesFieldState` with `Placeholder` (append row) and two `Columns` (captions) | captions on the table's own fill, `+ Add variable`; the table is one control box (idle, hover and focus fills like every box), the focused row takes the selection fill and the focused cell the accent `▎` edge, never an accent slab |
| Drill-in | `FieldNav` | a box: `11 of 12 on                 ▸` |

Rules:

- Steppers are ordered scales: the left half steps back, the right half forward,
  and the ends **hold** (the spent arrow dims) — Left/Right keys too. Ladders are
  built in natural order with the default at its own value and Unlimited last
  (`dialFieldOptions`), so `‹` always means less.
- Clicking beside a stepper or segments (the label column) only focuses the row.
- Segments fall back to the stepper automatically when they do not fit.
- Workspace Trust uses segments for **Ask when the folder opens**,
  **Restricted**, and **Trusted**; application scope shows **Workspace only**.
- Workspace prediction consent uses these same segments and exact numeric
  input on Code Intelligence (mode and hourly limit); the connection is on
  **Agents → Errand → Suggestions**. Application scope replaces both rows with
  read-only **Workspace only** rows; no disabled fake picker, inherited On
  value or synthesized spending default is shown. Scope changes replace both
  mounted row states and their collection baselines together, preserving live
  sibling validation.
- Form focus prepared before mounting is revealed once against its first actual
  viewport. Later layouts preserve the reader's scroll; validation-driven height
  changes reveal the current input using the current field geometry.
- `DescriptionImportant` (a description painted under its control) is reserved
  for exceptional per-field state — a denied tool, a catalog disagreement.
  Routine explanations are the focused field's inline help.
- Units are never written into labels (`Idle timeout (seconds)`); `liftUnit`
  converts any remaining parenthesised unit. Sizes use the unit people think in
  (MB/KB, not bytes) and keep exact stored bytes when untouched.
- Lists are typed the way people write them: shell-style arguments
  (`--stdio "a path with spaces"`, `splitShellWords`/`joinShellWords`),
  comma-separated extensions and markers, name/value tables for environment,
  headers and rules. JSON is reserved for values that are JSON by protocol
  (LSP `settings`, `initializationOptions`).
- Copy: labels are short nouns or verbs ("Recall memories", "Skip files over");
  descriptions say what happens, in the second person where natural. No internal
  identifiers in labels.
- Filter chips (Installed) are padded labels that take the selection fill and
  accent ink while on — no glyph.
- Tables share the list ink: a focused or selected row carries every cell in the
  row's own ink, so secondary columns stay readable on the fill.
- A name → value table edits like text inputs: a click opens the cell under
  the pointer with the caret there; Tab and Shift+Tab visit every cell, then
  Add header, then leave; Enter moves to the next cell; Up/Down move rows and
  leave the table at its ends; Esc cancels the open cell edit before it goes
  back; a row left empty disappears; pasted `Name: value` lines become rows.
- Tab strips: a click selects the page and hands the keyboard to it; the heavy
  focus baseline appears only after deliberate keyboard navigation.

## Model capabilities

The model catalog is installed only in the core process. Agent editors therefore
prefetch their account's model list through the core when they open and whenever
the account changes (`Model.prefetchModels`); capability rows fill when it
arrives, without opening the dropdown. A catalog update refetches loaded lists
through the core instead of re-deriving cards in the catalog-less shell.
The shared Model dropdown filters the selected account’s catalog. Typing or pasting
an unlisted ID adds a **Use …** choice, even if the catalog is empty. Enter commits
the highlighted choice; filtering alone never changes the saved model.
The model page puts Speed beside Account, Model and Thinking, before the longer
capability section. Named agents label the inherited Speed Role. **Enabled** is
the first row of every agent's Model page (Main Agent has none), because it
decides whether the rest applies. An empty Account or Model always says what it
uses, in the same words on both rows: `<account name> · <Parent>` and
`<model ID> · <Parent>`, with the same choice first in the list
(`syncConnection`). Researcher, Crafter and Errand follow Main Agent, named
agents their role, Memory Agent and Auto Review follow Errand, and Errand's
suggestions follow its Model tab. With nothing to inherit the rows say
**Choose an account** and **Choose or enter a model ID**; agent rows never say
Not set. An account that no longer exists is **Removed account**, never an ID.

## Collections (list → detail)

Accounts, Agents, Language Tools and the Skills/MCP/Sources store share one
rhythm: header, toolbar row (search first, then filters), the collection, a
status row, then a left-aligned action row (`[ Add … ]` primary first,
destructive last). Opening an item replaces only the right pane and adds a
breadcrumb; Esc, the breadcrumb parent and `[ Back … ]` return with selection,
query and scroll retained.

Collection pages do not reserve form-help rows: Accounts, Agents, Skills,
MCP, Language Tools and Sources anchor their last action row immediately
above the shared footer rule. Status stays above the actions, never below
them; wrapping actions on narrow panes does not introduce blank bottom rows.

Language Tools server edits apply to the settings draft immediately (the rail marker
and Save follow); an incomplete custom server stays open with guidance instead of
being half-saved, and Save refuses an invalid inventory with the reason.

Language Tools joins server configuration and the core's installed-tool
inventory in one table. Installed by identifies Crude-managed and external
artifacts; an unmatched configuration says Not checked unless the project's
assembly reports it missing. This project, Installed and All filter the same
collection. They are adjacent chips on the search row (wrapped below it on
narrow panes), with the shared progress rule beneath the toolbar while the
tools load. The rule is the table's top edge, so the column captions follow it
on the row where Accounts and Agents start their tables. The tool name keeps
its natural width and Languages takes the rest. **Server limit** is a link at
the end of the last action row. The secondary actions wrap below the primary
ones before the link leaves that row; only a page too narrow for both moves it
to the end of the status row above the actions. The three chips are one keyboard stop: Tab enters the chosen one,
Left/Right choose the neighbouring scope and hold at the ends, Up returns to
the search and Down or Tab continues to the table. Only Enter or a click
opens a tool; Shift+Tab from the table returns to the scope. A tool's
subtitle states who installed it and its state in this project. This project
uses an assembly snapshot and Ready means an executable was resolved, not that
a server is running. The Installed filter is limited to the store
Overview, Launch, Files and History tabs, with the latter two for managed tools.
Overview and Files use selectable read-only text; Launch opens each associated
language's editor. History provides Remove unused. Remove and Remove unused
first show exact folders, files and measured size, then use the shared native
Cancel-default confirmation. External and unrecognized entries never gain a
destructive action. Loading/error states retain the page; stale page/scope/close
results cannot replace a newer reader. These operations do not wait for Settings
Save.

## Skills and MCP store

- **Live search.** Typing arms a 350 ms quiet period (`capabilitySearchInput`,
  `CapabilitySearchTickMsg`); only the newest generation for the exact settings
  model may search. A newer live search supersedes an in-flight one
  (`CapabilityRequestMsg.Supersedes`), so results always match the query. Enter
  still searches immediately. Changing the Source filter or turning Installed off
  re-arms the search; Installed-only never touches the network.
- **Loading** uses the shared `ui.ProgressRule` beneath the toolbar — the same
  ink tide as the launcher — and the empty state reads "Searching your sources…".
  While that search runs the surface reports `NeedsAnimation`, which moves the
  shell to frame-rate ticks (`wantsFastTick`); a caret blink alone never does.
- **Toolbar**: search field, then the `Installed` filter chip (`ToggleButton.SetChip`)
  and `[ All sources ▾ ]  [ Most relevant ▾ ]` choice buttons on the same row
  when wide, wrapped below when narrow.
- **Cards**: selection is a quiet selection fill with the `FocusEdge` glyph and
  accent title; the card's own `[ Install ]`/`[ Manage ]` stays legible. One
  breathing row separates the results from the toolbar and from the status row.
- **Detail pages**: read-only text aligns each run of `Key: value` lines on one
  value column; an empty Tools/Resources/Prompts collection says why it is empty.

## Removed on purpose

- Font settings are removed: a terminal application cannot choose the host
  terminal's font. Icon glyph compatibility stays on the Nerd Font toggle.
- `LSPSettings.Servers`/`ServerArgs` were a second, extension-keyed server
  authority beside per-language definitions; Languages is the only one.
- The Code Intelligence page's raw "Custom servers / advanced JSON" editor is
  replaced by the Language Tools collection and per-language editor.
