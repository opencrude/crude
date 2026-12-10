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

The Settings gear uses the shell's activity rail. The adjacent sidebar uses
its standard filter, grouped list and resizable outer divider. The selected
category opens in a normal Settings tab. There is no Settings overlay or
second sidebar in the page.

```
 Settings sidebar     │ Settings ×
 Search settings   ⌕  ├────────────────────────────────────────────
 IDE                 │ Title
   General         ◇ │ One sentence about the page.
   Editor          ● │  Application  Workspace   project-name
 AI                  │
   Accounts          │ Section ────────────────────────────
   Agents            │ ▎Label                   [ ‹ On › ]
                     │ Field help or validation
                     ├────────────────────────────────────────────
                     │ Notice     [ Restore defaults ] ● Unsaved [ Save ]
```

- **Header:** title, subtitle and scope switch. Editors use clickable
  breadcrumbs. Collections show a muted count beside the title. The workspace
  name follows the scope switch on Workspace pages, including moved pages.
- **Body:** one row per field, with one breathing row between fields. Use
  `newSettingsForm` for field spacing and help. Each collection owns its
  search, rows and detail actions. The content never draws category navigation.
- **Field help:** the hovered or focused field's help or validation reads in
  the last body row above the footer rule. During Save, the row can say what
  the operation waits for. Elide to the actual pane width. Numeric controls reserve room for the
  number and caret before the unit. A short pane may elide the unit, not the number.
- **Footer:** the page notice and Save state share a row with decisions. Reset
  shortens to **Reset** when necessary; long status shortens to **Unsaved**.
  Hover the unsaved status, or Tab to it and press Enter, to see pending field
  and draft names, never their values. Editors use their own Save and Back
  actions. Close belongs to the tab, pane window, or bottom panel.
- **Sidebar:** the current category is selected; **●** identifies unsaved work.
  In Application scope, **◇** marks categories with Workspace choices. Unsaved
  takes precedence. Enter on a search result and clicking a category use the
  same navigation. Hover and wheel do not change pages.

The IDE group starts with **General**, then Appearance, Editor, Terminal,
Notifications, Code Intelligence, Language Tools and Local History. AI,
Security and Network follow. General contains updates, workspace and Git
confirmations, conversation behavior and attachment opening. A moved field's
search terms, overrides and reset still follow its owning category.

Switching categories or scopes does not abandon unsaved work or start a Save.
Use the [shared placement actions](main-view-panes.md#settings-pages) to keep
one page visible while working on another. An exact link reveals an existing
page instead of opening a competing editor. Esc and breadcrumbs navigate out
of details; closing a dirty page opens a shared confirmation.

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
