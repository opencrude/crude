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

By default the Settings gear opens the shared category navigator. Each category has one
normal tab, with its own icon when Nerd Font icons are enabled. The tab names
the page; the page does not repeat the title. A detail starts with a breadcrumb:
the page, then the item (**Accounts ▸ Personal**). Each parent goes
back to its level, one Esc per level. Never put **Back** in the breadcrumb.
The bottom panel names the page because it has no tab strip. Tabs and the
bottom panel use the main content background.

With **Open Settings in → Window**, the modal frame says **Settings**. The
page names the category. Use the window fill (`ColorPopupBg`) for the whole
page and navigator. `ui.WindowTokens` keeps fields and hover distinct from
that fill. The initial width is the terminal width minus four columns, up to
124. Use the rows between header and footer, up to 42. In a terminal shorter
than 24 rows, leave two rows outside the window. Phones use full pages.

Put search and the category list on the left and the selected form on the right.
Align the first content row with search and both panes at the bottom.
Keep one blank row between category groups even when the window scrolls.
The shell sidebar can close these gaps on short screens.
Leave exactly one empty row after a page title or breadcrumb, including
before in-page tabs. Back goes up one level, never to a sibling or another
category. Hide it when unavailable. Align the plain Back arrow with the first
content column. Leave one cell before the breadcrumb. Do not show Forward here. In tab mode,
use the shell arrows. On a phone, Back leads the header when viewing a detail.
In the window, the divider adjusts the category and form widths. Do not show
page tabs or a category popover. In-page tabs still work. In a compact
window, **Categories** returns from the form to the same navigator.

**Esc in the window.** Esc dismisses an open choice or leaves one level of
detail first. In the navigator, Esc clears a search first. In
compact mode, Esc from the unfiltered category list returns to the form.
When nothing inside handles Esc, it closes the whole window, just like ×.
A pending save can hold it open. An unfinished editor asks before discard.

- **Scope:** one Application / Workspace switch below search in both the
  shell sidebar and the window. It changes
  all open pages in place. Accounts always belong to the application.
  Workspace pages name the workspace. In Application, a pencil or `W`
  marks a page with workspace choices.
- **Page:** keep instructions in the shell hint row, never below a breadcrumb.
  Field hints have priority over page guidance. Keep live notices, errors and a quiet reset link in the page. **Restore defaults**
  removes the page's application choices. **Use Application settings** removes
  the page's workspace choices. Show the latter only when there is a choice to
  remove. Reset owns only that page's fields. **Find** (Ctrl+F, or Find on page
  in the field menu) searches the active form's sections, labels and help, not
  its input values. Enter, a click or a tap reveals the field. Esc returns
  without changing the draft. A desktop page shows no Find or Back link.
- **Form:** align controls in a value column when there is space. Stack the
  controls below their labels in narrow panes. Use the shell's single
  bottom-left guidance area for the compact field hint, not a second hint.
  Use a complete sentence when it fits. When it cannot fit, show **F1 Help** instead of cutting it short. Tap the hint or press F1 to read the full description. Esc returns to the field.
  Wrap important descriptions and validation at the actual value width. Fit
  plan values to their full text. When space is tight, put the meter beside
  the label or above the value so the reset time stays visible.
  Do not reserve a help row on the page. Put validation beside the field and
  keep operation notices on their page.
- **Actions:** collections and item editors place actions at the bottom left.
  Leave one blank row between the content (including any notice) and the first
  row of bottom buttons. If there are no buttons, leave only one blank row at
  the bottom of the content.
  Keep creation, Cancel and choices with independent effects. Do not repeat Back. Close belongs to
  the shared tab, window, or deck. Do not add a page-wide Save or dirty footer.
- **Phone widths:** at 60 usable columns or less, show the navigator or the
  selected page in the content column, not both. **Categories** and the gear
  return to the navigator. Keep the short **Reset** label in the header. A
  **Find** link opens Find, and Find shows **Back** before its field, because a
  touch screen has no Ctrl+F or Esc.
  Keep navigation and actions usable by touch and keyboard at narrow and short
  sizes without changing the owner or losing edits.

A choice applies at once. Text applies after a short pause. Only valid values
are sent; a failed write leaves values available to correct or retry. A write
never shifts the caret or scroll. Switching tabs and moving a page do not stop
its writes. Scope and placement use [shared tab and shell rules](main-view-panes.md#settings-pages).
Pending valid edits are sent before closing the page or changing scope. Only
unfinished item editors require a discard decision when closing.
A page that is closed during its save closes when the save ends. If that save
fails, the page stays open and shows the reason. Crude does not send the same
values again by itself: a second close or a workspace switch leaves the page,
and the values that were not saved go with it. A scope change shows that page
and waits until the value is correct or the page is closed.

## Controls

A form has one control for each kind of choice, so a person knows what a control
does from its shape:

| Value | Control | Look |
|-------|---------|------|
| On/off | `BoolFieldState` / `ToggleFieldState` | A check box with its label beside it. Check boxes that follow each other are a group without blank rows. A click on the box or the label changes it |
| 2 or 3 short choices | `SegmentedFieldState`, `CycleFieldState` | One track that holds every choice. The selected one lies on it |
| More choices | `SelectFieldState`; a longer `CycleFieldState` becomes one | A list that opens, as wide as its longest choice. Left and Right change a closed list that was a cycle. Browsing the open theme list does not change the window. Enter or a click applies the choice |
| Number | `NumberFieldState` (unit) or `Numeric` | A short box with a muted unit |
| Text | `TextFieldState` | A box of the shared width |
| Name → value list | `KeyValuesFieldState` with `Placeholder` (append row) and two `Columns` (captions) | One box with captions and a row to add a value. An empty table shows only that row |
| Drill-in | `FieldNav` | A plain summary and a trailing `▸`, only for an available destination |
| Command | `ActionFieldState` | A content-sized `RowButton`. Click it or use Enter or Space. Right never runs a command |
| Fact or link | `ReadOnlyFieldState` | Plain selectable text. Wrap long values without an input fill or arrow |
| QR code | `QRFieldState` | Center a fixed grid. Use the darker theme color for the marks and the lighter color for the paper and four-module quiet zone. Offer **Dark QR** on dark surfaces. Keep the link available if the code cannot fit |

Rules:

- Every box starts on the value column of the form and has round ends. Text
  starts one cell in. Rows are never filled: focus makes the label bold, and hover
  and focus light only the control's own box.
- Text fields, tables and text areas share a normal width of 60 columns. Let long
  values, navigation summaries and data tables use spare columns before clipping.
  Respect an explicit field width. Do not grow a password box with its contents.
- A track that has no room for its choices is a list there, and a track again
  when the form is wide enough (`Form.fitTracks`).
- An ordered scale is in its natural order, with the default at its own value and
  Unlimited last (`dialFieldOptions`). Its ends hold.
- A click beside a control only focuses the row.
- Docked session forms are compact tables and keep the `‹ value ›` stepper.
- Workspace Trust uses segments for **Ask when the folder opens**,
  **Restricted**, and **Trusted**; application scope shows **Workspace only**.
- Workspace prediction consent uses these same segments and exact numeric
  input on **Errand → Background work** (mode and hourly limit); the connection
  is on **Errand → Suggestions**. Application scope replaces both rows with
  read-only **Workspace only** rows; no disabled fake picker, inherited On
  value or synthesized spending default is shown. Scope changes replace both
  mounted row states and their collection baselines together, preserving live
  sibling validation.
- `agentRoles` owns each built-in role's destination and storage root.
  Navigation, search, editor tabs and page resets use that definition. Use
  `ActiveForm()` to address the current tab: a page's category can own a
  different form. The same role fields feed the editor and search. Opening
  background preferences alone never fetches a model list.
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
- Tab strips: a click selects the page and gives it keyboard focus. With the
  keyboard on the strip, only the open tab gets a fill and a heavier underline.

## Model capabilities

The model catalog is installed only in the core process. Agent editors therefore
prefetch their account's model list through the core when they open and whenever
the account changes (`Model.prefetchModels`); capability rows fill when it
arrives, without opening the dropdown. A catalog update refetches loaded lists
through the core instead of re-deriving cards in the catalog-less shell.
The shared Model dropdown filters the selected account’s catalog. Typing or pasting
an unlisted ID adds a **Use …** choice, even if the catalog is empty. Enter commits
the highlighted choice; filtering alone never changes the saved model.
Session Settings, the agent header and Model dropdowns use the same model
rows. Size the open picker from the whole catalog, including the widest name,
ID or detail, the measured data columns and the control gutters. Keep the
columns still when filtering. Leave any extra width after the data.
Use spare height for more whole choices without moving the form's other
fields. If a name or ID still does not fit, shorten the middle to keep
variant names and regional suffixes visible. Only shorten the display.
In the session picker, the header or status message starts directly below
the filter at its left edge. Keep one cell for the last Nerd Font icon's
overhang inside the highlight and a blank cell outside it before the
scrollbar. Filtering can hide the track without moving the columns.
**In/1M**, **Out/1M** and **Cache/1M** are USD per million input, output and
cached input tokens. Show fractional cents. An account's reported price pair
wins over the public catalog, including an explicit zero. A missing price is
blank, not a free offer. These are listed rates, not a quote for a particular
upstream endpoint. Reserve price columns before optional context and output
limits. Put the model ID, capabilities or rates on additional lines inside
the same selectable row where needed. Keep **Back** and the active choice
visible in a short picker; show units even when there is no header.
Image, PDF, Video, Audio,
Tools and Decision have fixed slots. If the names would no longer fit,
short text labels share one aligned column without empty slots. Nerd Fonts
replace the labels with icons, including the music note for Audio. Searching
still uses the words. An empty slot makes no claim of
support. Video means model input, not a local preview or a hosted app.

OpenRouter's provider multi-selects use the same price columns for model
endpoints. Reserve the checkbox width for the header and every detail line.
Keep the exact routing ID separate from uptime, quantization and rates.
An incoming list must not clear a filter, change the selected IDs or reorder
a draft. Account defaults offer the provider directory, not endpoint quotes.

The model page puts Speed beside Account, Model and Thinking. Named agents label
the inherited Speed Role. **Enabled** is the first row of every agent's Model
page (Main Agent has none), because it decides whether the rest applies. An
empty Account or Model always says what it uses, in the same words on both
rows: `<account name> · <Parent>` and
`<model ID> · <Parent>`, with the same choice first in the list
(`syncConnection`). Researcher, Crafter and Errand follow Main Agent, named
agents their role, Memory Agent and Auto Review follow Errand, and Errand's
suggestions follow its Model tab. With nothing to inherit the rows say
**Choose an account** and **Choose or enter a model ID**; agent rows never say
Not set. An account that no longer exists is **Removed account**, never an ID.

## Optional sections

Use one **Advanced** heading per form. Start it folded. Its `ui.SectionFieldState`
uses `DisclosureRow`: trailing chevron, bold
title, rule and field count. Use ink, not background fill, for focus and hover.
Keep it on one line even when labels stack. Click or tap anywhere on the row,
press Enter or Space to toggle, or use Right to open and Left to close.
Align the chevron with the page's left edge. Inside, use plain separators
for topics. Keep the same value column when the group opens or closes.
Hidden inputs stay in the
draft and in Find, but not in focus traversal. Show the first hidden error with
its field name. Find and validation reveal the setting they focus.

The Model tab keeps the account, model, thinking and speed visible. Group
**Model limits and attachments**, **Long chats** and **Style of the answers**
by purpose.
Account editors use **Server and authentication**, **API requests** and
**Timeouts and retries**. Language Tools keeps both JSON fields under
**Server options (JSON)**. Opening **Advanced** never adds a breadcrumb level.

## Collections (list → detail)

Accounts, Agents, Language Tools and Skills/MCP/Sources share one
rhythm: header, toolbar row (search first, then filters), the collection, a
status row, then a left-aligned action row (`[ Add … ]` primary first,
destructive last). Opening an item replaces only the right pane and adds a
breadcrumb; Esc and the breadcrumb parent return with selection,
query and scroll retained.

Keep the collection actions in place during confirmation. Use the shared
Settings dialog above the page, never a question or replacement buttons in
the footer. Removing a named agent defaults to **Keep agent**. When navigation
would discard an unfinished draft, default to **Keep editing**. Only a
confirmed discard continues to the requested destination.

Remote access uses **Access**, **Paired devices** and **HTTPS**. The two
collections use shared search, tables, row menus and detail forms. On narrow
screens keep names and put additional details below the table. Browsing a
certificate never applies it. File rows lead to the shared single-file picker.

**Reachable from** uses the shared searchable multi-select. Show the host's
adapter names once, with a compact IPv6 indication on dual-stack adapters.
**IP version** uses the shared segmented control. Keep long, selectable
addresses on the page where they can wrap, not in the closed control. An adapter toggles independently. A preset or typed address replaces the
selection. Keep the picker open during live status updates. **Refresh** reads
the host adapters again.

**Pair a device** sits at the bottom left of Access. Its breadcrumb detail
replaces the tabs and settings, not the Access draft. Show the remaining time,
**Copy link** and **Cancel**. Show the complete QR code only when it fits.
The host identity is in Access, not here. A request replaces
the link and QR code with one device, its four pictures and both decisions.
Start each new comparison on no button, even when the request was waiting
before the page opened. Never transfer keyboard focus from **Copy link** to
**They match**.

**Remove…** on Paired devices reviews checked devices in table order, or the
cursor device when nothing is checked. An unmarked row menu still targets
only its own device. Freeze each identity, confirm each one and submit nothing
until the final confirmation. Cancel keeps all devices. A partial failure
reports how many removals completed and refreshes the host view.

Use the Agents table layout for all collections. Measure the headings and
values together. Keep adjacent columns two cells apart when space permits.
Leave spare space after the last column. The full row retains its themed
selection and hover fill, with the menu at the far edge.

Keep the checkbox on the left, before the name. The trailing **…** opens the
same menu as right-click or Shift+F10. Checked rows form a group independent of
the browsing cursor. **Actions for N** and **Clear** replace the description;
do not show page reset beside group actions. Copy only displayed cells, not
credentials. Named agents and language configurations can be enabled or
disabled together. Every collection offers Remove for one row and for a
selection: right-click, Shift+F10, **…** or **Actions for N**. A group action
acts on the selected rows it applies to and never disappears because one
selected row cannot take it. Removing accounts or agents asks once for the
whole group; accounts are then removed one at a time and the footer reports
the result.

Shift+F10, **…** and **Actions for N** open the menu below the control that
asked (the row's name or the link), over the page. Right-click opens it at the
pointer. A menu never opens beside the far end of a row, outside the page.

Narrow Agents tables keep the name and show the focused account and model
below the table. Account setup puts ChatGPT and **Custom** above the API-key
list, so both fit on a phone. Show sign-in only after the user chooses
ChatGPT. A short breadcrumb keeps the current page and nearest parent first.
Connection sections share the account draft. On saved ChatGPT accounts, usage
bars show the allowance left. The reset picker precedes confirmation of one
offer. See [ChatGPT accounts](settings.md#chatgpt-accounts).

Collection pages do not reserve form-help rows: Accounts, Agents, Skills,
MCP, Language Tools and Sources anchor their last action row immediately
above the bottom inset (flush with the scope row in a Settings window). Status stays above the actions, never below
them; wrapping actions on narrow panes does not introduce blank bottom rows.

Valid changes to existing servers apply automatically. Choose **Add server
manually** to create a complete custom definition. The new server exists only
in its editor until **Add server** succeeds; page refreshes (server health,
inventory) never close it. Invalid text remains in the editor and cannot
replace the last valid configuration.

Language Tools joins launch configurations and installed tools in one table.
**This project**, **Installed** and **All** filter the same collection. The
chips wrap below the search on narrow panes. They are one keyboard stop: Tab
enters the chosen chip, Left and Right choose another, and Down or Tab continues
to the table. The workspace table shows each tool's **Start priority**. On
narrow screens the table keeps the tool, project state and priority. The
installation source and language configurations remain in Details.

The collection's action bar holds only **Set up servers with Errand**, **Add
server manually**, **Refresh** and, when Crude installed a tool, **Review
unused tools**. It uses short labels on narrow screens. The server limit is a
Code Intelligence preference and has no second control here.

A tool's row menu and its page offer the same explicit actions: **Start** or
**Stop** by the live state, **Restart**, **Enable** or **Disable**, **Remove**
and **Delete…**. Remove deletes a server you added, or turns a catalog
suggestion off and takes it out of **This project** (All still lists it, with
Enable). Delete… opens the exact review that uninstalls a Crude-installed
program. The menu adds **Edit configuration** and
**Open details**; only Open details goes to the tool page. Selecting several
rows (or all results) gives the same actions once for the whole selection.
Every action reports its result in the shell's feedback line.

The tool page is one short page without tabs: Start priority (Workspace
scope), selectable Details text, Files for a Crude-installed tool, then one
row per language configuration that opens its editor. The actions sit on the
page's action bar; the body has no action buttons.
Removal always uses an exact review and the shared Cancel-default confirmation.
Loading and errors retain the page; stale reads cannot replace a newer reader.

## Skills, MCP and Sources

`capabilityCatalog` is one page for all three. Skills and MCP put the same part
in the same place and use the same words for the same action; a change to one
is a change to both (`TestSkillsAndMCPShareOnePageAnatomy`).

- **List.** **Installed** is a table, like every other collection: Skill, Use and
  Source, or Server, Status, Tools and Runs on. Rows have checks, a menu and
  group actions (**Turn on**, **Turn off**, **Remove…**).
- **Never cut a text off.** No column holds free text. The caption below the last
  row (`capability_caption.go`) shows the whole text of the selected row: what a
  skill or tool does, or how a server is and the next step. Its height fits the
  longest text, so the table does not move with the selection.
- **Browse** shows what the sources offer as cards, because a result is chosen
  by its description. Without a search it offers a few searches to start with.
  The search text stays when the person switches between Installed and Browse.
  **Installed** never uses the network. The shared list tracks checked cards
  by ID. Copy names or IDs as a group. Open and Install address one card only.
- **Live search.** Typing arms a 350 ms quiet period (`capabilitySearchInput`,
  `CapabilitySearchTickMsg`); only the newest generation for the exact settings
  model may search. A newer live search replaces a running one
  (`CapabilityRequestMsg.Supersedes`), so results always match the search. Enter
  searches at once. Another source searches again.
- **Loading** uses the shared `ui.ProgressRule` below the toolbar. While a search
  runs the surface reports `NeedsAnimation`, which moves the shell to frame-rate
  ticks (`wantsFastTick`); a caret blink alone never does.
- **One item** replaces the list, with tabs only for what it has. An installed
  item starts with a short form. Its first field is the switch, which applies at once. Status says
  what is wrong and what to do. The first button is that one next step
  (`nextStep`): Approve and connect, Set up, Sign in, Try again or Connect. The
  list menu offers the same step.
- **Overview** uses the document reader below those controls, or the whole
  body for a Browse result. A public result can request publisher details on
  open, never on hover or selection. The immediate **Install** command
  supersedes that read. The exact review stays a literal form.
- **Instructions and files** load when their tab opens. Markdown files
  and descriptions use `markdownlive.Reader` and the read-only chat screen.
  Layout reuses one parse through resizes. Above 16 KiB, the shell's worker
  runs one projection per reader at a time. Only the current page, width,
  theme and document can accept it.
  Images use the shell's data-only picture source. Web links keep their
  confirmation; publisher text cannot open workspace files. Installed pages
  start no connection or network request.
- **Editors** cover the item until Save or Cancel. They show only the fields of
  the chosen type and keep the other input in the draft. Rare fields are under
  **Advanced**. An ID comes from the name.
- **Notices** are one line above the buttons. Only a request that a person waits
  for has one, with **Stop**. A quick change shows its result at once; a second
  one waits for it (`submit`, `ContinueCapabilities`).
- **Remove** asks once, also for several items. A workspace turns an Application
  item off and does not hide it, because nothing could show it again.
- **Phone.** A row is a title and its facts, a tap opens it, and only the one
  next step is a button. The other commands are in the app bar's menu.

## Removed on purpose

- Font settings are removed: a terminal application cannot choose the host
  terminal's font. Icon glyph compatibility stays on the Nerd Font toggle.
- `LSPSettings.Servers`/`ServerArgs` were a second, extension-keyed server
  authority beside per-language definitions; Languages is the only one.
- The Code Intelligence page's raw "Custom servers / advanced JSON" editor is
  replaced by the Language Tools collection and per-language editor.
