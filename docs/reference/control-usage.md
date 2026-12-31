# Control Usage Map

> Status: Current reference. Maps control categories to their `tui/ui` implementations.

Maps current interactive control categories to their implementations and the
target replacement under `tui/ui/`.

## Text entry

Form fields with one-line controls may highlight their label row. Multiline
`TextArea` and `KeyValueGrid` fields keep the label on the containing surface
even when focused or hovered; only their separate editor body gets the control
fill. The shared `ui.FormField` painter owns this rule for every consumer.

| Category | Current implementations | Target |
|----------|------------------------|--------|
| Full input engine | Chat via `shellinput` + `ui.TextArea` (shell `ColorBg`, or a framed `ColorPopupBg` field on a touch phone, no leading `❯`); composer + text overlay via `ui.TextArea` screens; find/replace via `ui.TextEdit` + `ui.TextField` (`BuildFindReplaceFrame`) | `ui.TextField` / `ui.TextArea` |
| Project search query | native `ui.SearchField` in `tui/screens/findinfiles` (SearchGlyphEnd, `SetFlat`; Aa/ab/.* case, whole-word and regex toggles on the right) | same |
| Project replace field | native `ui.TextField` on the Find in Files sibling (Replace in Files) | same |
| Form field editor | native `ui.Form` / `FormField` / `TextField` (workspace/session/question/background); `FieldSelect` paints a bordered overlay dropdown (`PaintOverlay`) so opening it does not grow form height or push later fields; `Form.Paint` clips to the viewport so scrolled fields cannot leak into chrome; docked forms use `SetArrowExitsForm(true)` so Up/Down cycle onto the ActionBar; Settings forms cycle between the page controls and its actions; Esc emits `form.cancel`; Tab/Shift+Tab still leave the form; spacious settings forms paint one row per field with a breathing row between fields, never fill a row, align every control box on one value column and show the hovered (else focused) field's help in the shared bottom-left guidance area (see [Settings design language](settings-design.md)); one control stands for each kind of choice ([controls](settings-design.md#controls)): a check box with its label beside it, a track of two or three choices, a list for more; compact docked rows keep the `‹ value ›` stepper whose halves step back/forward and whose ends hold; unit and `Numeric` fields are short boxes with a muted unit; compact `FieldNav`/`FieldCycle` share `planCompactTable`: leftover width follows the last value and precedes any trailing control (never filler periods), `·` is a separator only, labels/values use `ColorFg`, inherited/meta use `ColorMuted`, focused row uses `ColorHover` + accent label. Lists/menus use the same `TableMinGap` + `MenuInk`. Only available drill-ins use a trailing `TreeCollapsed` (`▸`), without an input fill. Commands use `ActionFieldState` with the shared `RowButton`. Facts use `ReadOnlyFieldState`. Settings uses one **Advanced** `SectionFieldState` with plain topic separators inside it. The shared `DisclosureRow` starts its bold title at the content inset, the column of the content it opens, and ends with `ui.AccordionChevron`: down while closed, up while open (codicon chevrons with a Nerd Font, `▾`/`▴` otherwise). Focus and hover change only ink. Section notes start under the title. Never `❯`. `FieldKeyValues` (`ui.KeyValueGrid`) edits a keyed list as a Name/value table below the label — captions from the field's two `Columns` (default `Name`/`Value`), an append row named by its `Placeholder` (default `Add header`), row removal with the shared `Close` glyph; pointer input uses grid-local coordinates; Tab/Shift+Tab visit every cell and the add row before `Form` moves focus, Up/Down leave at the table's ends, `Form` lets an open cell take Esc first, and `Form.focusIndex` blurs the open cell editor on every focus change. The containing field owns the box fill (`SetFill`); the focused row takes `ColorSelection` and the focused cell the accent `FocusEdge`. `StoredValue` masks write-only values. A read-only text field with `Progress` paints the shared `ui.ProgressBar` at the start of its value box and its text after it (plan usage windows); never draw a bar with text glyphs. | `ui.Form` / `FormField` over shared TextEdit engine |
| Hand-built prompt | `tui/ui/text_prompt.go` (product: TextEdit + WindowFrame) | `PromptField` |
| Append/backspace filter | palette, launcher, settings, session model/provider pickers | `FilterField` / `SearchField` with `SearchGlyphEnd` + `PromptEnd` (magnifier at the trailing edge) and `FilterSurface` (`ColorPopupSubtleBg`) so the input never shares the list/dock fill. Text of the field and of the rows below it starts on one column; for rows with an inset use `FilterField.SetInset` |
| File/workspace picker filter | Native `ui.TextField` beside **Sort** and, in folder pickers, **New Folder**. The path and item count share the row above. Keep the word **Sort** when the current order does not fit. | same |
| Report a bug | `ui.FormDialog` with stacked full-width editors, a gap between fields and a ruled, wrapping `ActionBar`. Fit the window to the form. Log consent starts off. | same |
| Save File values | `ui.Form` with a bounded File name text box and compact `FieldSelect` Encoding dropdown, plus one right-aligned ruled ActionBar. The shared picker header supplies the Crude identity, purpose and short instruction. The dropdown opens over the browser without shifting rows; the parent supplies overlay room and the form owns paint and outside-click dismissal within it. `FieldState.Width` bounds spacious control boxes without a separate field dialect. Encoding settings use the same native field dialect. | same |
| Document editor | `tui/editor/` PieceTable; main viewport `shelleditor` Host; gutter paints diagnostics then Git line edits (`+`/`~`); blame is in the header, the editor menu and an optional lane of the gutter, not a sidebar | Specialized `DocumentEditor` (kept) |

## Buttons

| Current | Target |
|---------|--------|
| Confirm / dirty / tree-delete ActionBar | `ui.ActionBar` / `ui.Button` via `BuildConfirmFrame` and friends. Floating bars right-align (`alignEnd`); `NewDockedActionBar` packs from the left with a top rule. The decisions of a chat dock (permission, plan, question) stand at the right, as in a window. Constrained rows first omit displayed shortcut hints, then reduce button gaps, then shrink the widest buttons within the supplied width; no trailing decision may escape the parent's paint/hit bounds. Button labels elide inside their chips; widening restores hints and shortcuts remain active throughout. Buttons are the [chips of a dialog](dialog-design-language.md#buttons). Up/Down leave the bar (`actionbar.exit.*`) so forms and buttons cycle together; Left/Right wrap among buttons. `SetHint` puts muted guidance on the button row itself, at the end opposite the decisions; a row too narrow for both keeps every button and drops the hint whole, never a fragment. |
| Find in Files / Replace in Files | native `ui.ActionBar` (Open/Close; Replace/All on the replace row), right-aligned |
| State above content | `ui.NoticeBar`: use a banner for a persistent, nonblocking decision about this view, not for general news or a successful action. The editor disk banner uses the shared warning icon and a short message. Plan review and command output use the same component as a contextual heading with their own mark. The shared `ActionBar` renders trailing command links, moving to a second row when needed and available. Activation carries the view owner's payload. The banner disappears when the state ends. |
| Attachment viewer/editor | Crude is the default destination (General → Attachments configures it). Retained `ui.ActionBar` with `SetShowRule(true)` and popup surface fill inside the existing `WindowFrame`. The screen reserves the bar's measured height (rule + decisions) before laying out its body; the rule spans the full frame content width. Editable composer text attachments show `[ Save (Ctrl+S) ] [ Cancel ]`; text/image previews, loading and read errors show only `[ Close ]`. `textoverlay.Screen.OpenImage` replaces only the body with an aspect-fitted image: capability-probed original-pixel Kitty placeholders, or alpha-composited half-block fallback over popup fill. Both share the same frame, dismissal, epoch and footer lifecycle. The caller decodes/prepares immutable pixels off-UI and validates ownership before delivery; the single terminal writer owns resource upload/deletion. Short frames shrink the body to zero before constraining the bar; no fabricated body row may overlap the footer or frame border. |
| Agent question actions | native `ui.ActionBar` in `tui/screens/question` | same |
| Request cards on a phone | A blocking request in the session deck is a card when the deck calls `SetPhone` (`ui.PanelDeck.PhoneContent`): approvals (`confirmation/phone.go`), questions (`question/phone.go`) and decisions (`decision/phone.go`). The card has the whole title, the text to read, then the answers as touch buttons, with no field names and no shortcuts. A question's choices are one touch target each and the write-in is the last of them; one question sends from the card (**Send**, or **Skip** without an answer), more questions end with the review. A short card scrolls its text and keeps its answers. The state, answers and drafts are those of the desktop form. | `ui.CardTitle`, `ui.NewCardText`, `ui.PaintRoundedRow`, `ui.ActionBar.TouchHeightBeside` |
| Touch buttons of an ActionBar | For a finger the bar lays its buttons out as rounded touch buttons when they leave room for the content, else as compact buttons. Captions never name a key. The first primary action has the accent fill; every other action is quiet (`SetQuiet` makes them all quiet). | `ui.ActionBar`, `ui.TouchButtonRects` |
| Tool confirmation / YOLO actions | native PanelDeck `ui.ActionBar` with typed quick keys and Escape actions | same |
| Plan host permission and plan decision | Read-only dock text wraps inside its own scroll area. Page Up, Page Down and the wheel scroll the details without moving the actions. The docked action bar wraps whole labels and shortcuts when it needs more than one row. Enter defaults to **Do not run** for host permission and **Keep planning** for a proposal. | `ui.NewDockedReadingForm`, `ui.ActionBar` |
| Background job controls | The **Job** link reveals its originating call. Native Output and Stop buttons target the exact job. Only running rows offer Stop; it becomes the close glyph on narrow grids. The status column carries the phase and progress for capabilities. Arrows navigate the control grid; Tab follows reading order. Opening is passive. | same |
| Chat Latest | Exact-screen native `ui.Button` centered in the existing activity gap when scrolled up; materializes the tail and re-arms follow, without extra transcript height. | same |
| Footer panel controls | Contiguous theme-derived `ui.ActionSpans` in order: `Problems`, `Terminals`, `Git`, `Performance`, `Workspace`. Each destination shows a text label. With Nerd Fonts enabled, add its matching icon, except when severity counts already identify Problems. Icons share the label's hit target and width budget. The Git pill carries no count; the changed-file count stays in the header Git identity. Only the open panel has a full fill; it stays inside its own row. A closed panel is a quiet tint of its hue, a stronger one when it has news. The pointer adds a little of the same hue (`StatusStripHoverColors`), never the general hover fill. `Segment.Primary` gives a full fill to one action such as **Send**. While the bar at the right edge is not shown, Workspace groups counts for unread notices, running jobs and connected MCP servers (`@1`) on the same fill. Each count opens the matching page. Keep all three counts available in compact mode; Performance is an app utility with no session slash command. All remain available without an active agent. The selected destination, actionable attention and Workspace take priority when space is constrained; a reserved `More` target exposes every destination without clipped pills. Ranked guidance and completion feedback retain up to half the row before navigation overflows, except that the selected destination, actionable attention and `More` always keep their room when the row can hold them. The Workspace pill opens Notices by default. Previous agents are searchable on Agents. Local History actions open Local History. |
| Text command links | `ui.ActionLink` gives enabled labels the link color. The underline comes with the pointer; a terminal without the icon font or with few colors has it always. Panel links use `VariantSecondary` (`ColorAccent2`), matching Problems. Focus adds the shared selection fill and bold ink; disabled links stay muted and do not activate. New command links use this control, not a local underline or bracket wrapper. |

A `ui.Button` without a named variant is quiet. Use `VariantPrimary` for
an action that leads the bar. Do not rely on the zero value to pick it.

A text button is a [chip](dialog-design-language.md#buttons): a quiet fill with
round ends, everywhere in Crude. Without the icon font or with few colors it is
`[ label ]` in the same columns, with brackets quieter than the label. A button
that is only an icon has neither: its hover fill and its tooltip say that it is a
button.

A check box is an icon where the font has it, and `[ ]`, `[x]` or `[-]` where it
does not. `ui.CheckboxWidth` is its room; never assume three columns. Choose
filled icons. An outline is only for the empty state of a filled icon, such as a
check box without its check.

Use the shared `ui.ActionSpans` for fitted header and footer actions, `ui.RailButton`
for the multi-row rail, `ui.Breadcrumbs` for navigable form titles, and
`ui.ToggleButton` for a checkable action. Native controls use the same mounted
bounds for hover, focus and activation. A separator is not a target. Virtual
lists use `ui.RowButton`, `ui.RowCheckbox`, `ui.DisclosureRow` and
`ui.DisclosureMark` with exact row-local bounds. Do not mount controls for
rows outside the viewport. Inline transcript actions use the shared link
colors on the same logical text cells used by selection. A drag over those
cells selects text; only a click can activate the action.

A floating ActionBar can use `SetLeadingCount` to keep its first actions at the
left and its remaining actions at the right. Both groups use the same width
budget, native buttons, focus sequence and hit testing. The Connection popover's
update action uses this contract; it must not overlap another full-row bar or
disappear at a constrained width.

On a wrapping action bar, use `KeepWithNext` to keep related actions on one
row when their full labels fit. At a smaller width they wrap separately.

## Collections

Changing the search text starts a new result set at its first row. Live
updates of the same query retain the reader's selection and scroll position.
Interactive filters without a regex switch use `textsearch.CompileFilter`
or `CompileListQuery`. A valid expression such as `^report.*\.md$` uses
case-insensitive Go regex matching. For rows with multiple fields, `MatchRow`
applies anchors to each name or detail separately and keeps literal phrases
across columns. Ordinary names such as `report.md`, Windows paths and
incomplete expressions keep the surface's literal or fuzzy matching.
Ranked searches without **Aa** prefer the typed case among equal matches.
`agent` favors `agent` and `Agent` favors `Agent`. Both remain eligible.
Use `CasePenalty` after depth and match quality, before a stable tie-break.
Explicit case, word and regex switches remain authoritative for Find and
Replace. Do not infer a replacement expression.

Use `SetRowActions` on `List` and `Table` for resource collections with
joined operations. Checkbox, Ctrl+click and Space toggle independent marks.
Shift extends the range. Ctrl+A selects filtered resources, not subcommands,
headings or disabled rows. Escape clears marks. The trailing menu, right-click
and Shift+F10 act on a checked group only when the addressed row belongs to it.
Memory reviews checked deletions together. Notices can mark or dismiss a group.
Agents, Board and Local History can copy a group. Open, restore and
other single-destination operations never fan out across checked resources.

In Notices, Workspace lists, Local History, Memory, Board, Background jobs
and project search, a context click uses the resource on the painted row, not
the keyboard selection. The row menu uses the shared Git-style menu and calls
the same actions as the panel. Notices and Memory also accept Shift+F10 on the
selected row. Git History uses the same menu for the commit at the pointer or
for Shift+F10 on the selection. Omit dismiss-only menu items: Esc and outside
clicks close the menu. Keep Cancel where it is a separate confirmation or form
decision.

Wheel reading survives pointer departure, focus changes and unchanged layout or
content refreshes. `Table.SetRows` retains selection by row identity without
revealing it; catalog consumers do not reselect it afterward. `VirtualList`
reveals on explicit selection, not every layout or refresh. Keyboard navigation
and explicit reveal still bring the selected row into view.

Data table columns fit the widest heading or displayed value. Leave spare
space after the data, before the row menu or actions. Only controls reserve
fixed space. A short name must not push the next value across the pane.
At constrained widths, `ui.FitTableWidths` keeps short columns whole
when possible and protects readable minimums. Background Jobs uses the same
fit for Job and Status after reserving its row controls. Headers and rows use
the same column positions, independent of scrolling and selection. Column
captions are muted bold text on the table's own fill. A caption band would sit
on the first row and look like a second selected row.

For a sectioned `ui.List`, start the headings where the rows start. In a
menu, use the icon column if the first group starts with icons throughout.
Otherwise use the label column. Optional marks later in the menu do not
move its headings. `List.SetDetailColumn` aligns explanations and caps their
start at half the available width.

A `ui.Table` row with a fill extends one cell into the margin on each side.
Keep both cells free. The first and last cells of an isolated highlight form
round ends with Nerd Fonts. Without that font the fill has square ends.
The extra cells do not move the text or the hit targets. `TableCell.Icon`
reserves one icon column across all rows, even on rows without an icon.

| Current | Target |
|---------|--------|
| Command palette list | `ui.List` with section headings, in the same column as the rows |
| File tree | `ui.Tree` via `shelltree` |
| Activity lists (Workspaces / Agents / Remotes) | `ui.VirtualList` via `activitylist`. Resources may supply a secondary line; workspace paths sit under their names in theme-muted ink, with no blank separators. Keep the leading padding clear. The open destination uses an accent icon; other destination icons are muted. Without a destination icon, `TokenSet.ResourceLabel` marks the open row with bold `ColorFg` text. On a focus fill it keeps the contrasting row ink. Do not add a stripe or underline. Command rows keep a theme-derived `ColorSubPaneBg` idle fill and share the sidebar focus/hover palette. The launcher's `ui.ProgressRule` sits beneath search, with loading motion on the Host clock and no loading-text row. Agents is an accordion of titled sections in the same list control: a header row (bold title, quiet rule, count, end chevron) above a body that scrolls on its own with its own `ScrollbarControl`. Rows and inline bodies start at the title's column; no column is reserved for a chevron. A row that folds a family ends its count badge with the same chevron, and the badge and chevron are one touch target before the detail column. Trees with nested levels (Files, Problems, Find in Files, Git changes, diff files) keep their leading tree disclosure, which marks the depth. The last open body takes the spare height, including inline forms. Collapsed headers stay above or below open bodies in order. Terminals and Git live in the workspace dock, never in the activity rail. |
| Git change list | `gitpanel` grouped list with shared `RowCheckbox` controls for files and tri-state section headers. A shared checkbox `ToggleButton` selects all files eligible for staging; Stage N / Unstage N buttons act on the checked sets; without checks Stage all N takes every unstaged file, and Unstage does not show. Row buttons (plus, minus and an arrow back, or words without a Nerd Font) stage, unstage or discard the row under the pointer or the cursor. Every button at the right of a pane ends on one column (`actionEnd`): the status row, the message, the list toolbar and the rows, and the file and hunk headers of the diff. A blank column keeps them clear of the scrollbar, and they stay there without one. **Commit** is the only primary action. `gitdiff.PaintPath` shows a file as icon, name and quiet folder in every list of changes. The files and the commit half share a `SplitDivider` when both fit. Click or Enter opens a main-area `gitdiff.Document` review (sticky headers, folded gaps, unified/split). In the review each run of changed lines has a `RowCheckbox` that says whether it is staged. The line numbers of a split stand beside the middle, and the fill of a change crosses it (`flow.go`). |
| Git repositories | `gitpanel` uses a native `VirtualList` with a scrollbar. The exact worktree root identifies a row. The displayed repository is independent of browsing focus. The visible list refreshes from the workspace Git catalog without taking focus or selecting a repository. |
| Message list | ✅ `chatprojection.Renderer` export; `shellchat` paints message-level `ui.VirtualList`; all rows native `PaintLine` (markdown/thinking bridged at render time via `BridgeAnsiLine`); main `ScrollbarControl` |
| Context menu | `ui.ContextMenuState` in a WindowFrame with the shared List and ScrollbarControl. See [context menu hierarchy](#context-menu-hierarchy). |
| Read-only value being read again | `FieldState.Loading` on a read-only `FitValue` text row keeps the row and its last value, and puts the shared `ui.ActivityDot` in front of the value. The owner reports `NeedsAnimation` only while it reads. Plan usage on the Accounts page uses it. |
| Tabs | `ui.Tabs` only for actual content/mode tabs — consumers include `shelltabs` (main tab bar), `ui/panel_deck.go` (session deck), and `termdock` (compact numbered terminal instances). Provider templates use a table and focused editor, not tab pages. The Application/Workspace scope switch sits below category search. It is not a tab strip. The workspace panel has no duplicate destination strip; the footer owns dock switching. |
| File picker entries | Native `ui.Tree` with the shared file-tree row painter and `ScrollbarControl`. Startup and in-project pickers share [folder movement](interaction-matrix.md#shared-folder-picker-movement). |
| Find in Files results | native `ui.VirtualList` + `ui.ScrollbarControl` |
| Header workspace switcher | Popover `WindowFrame`, `FilterField` and a uniform `List` with `ScrollbarControl`. Match full names and paths with the shared list query. Pin workspace commands below the scrolling results. On very short grids, scroll the commands too rather than clipping them. |
| Launcher workspaces | VirtualList name/path pairs with non-interactive separator rows in the right pane; dedicated-row FilterField, ScrollbarControl and ProgressRule; one shared row stride drives paint, scrolling and context menus. A phone uses `WorkspaceRows` touch rows with a search field and its own `ScrollbarControl` |
| Recent Workspaces sidebar | The same retained `activitylist` screen as Agents/Skills/MCP: `panelchrome` icon/search/count header, launcher-standard ProgressRule, name/path pairs in one variable-height resource item (accent on the attached root), + New workspace command row with a persistent idle fill, ScrollbarControl and SplitDivider. Paths use theme-muted text and remain visible beneath names; no empty separator rows. Both lines share selection, hover and context targeting. A single resource click or Enter requests the exact-path switch confirmation; it does not attach until approved. New workspace activates on one click. Refresh stays on the Files-style header or background menu. Open/Copy path/Delete use the same row-menu builder as Home. Home and rail share one recent-access catalog and the same Cancel-default navigation confirmation. |
| Connections (Remotes) sidebar | Shared `activitylist` header/search/progress/list/divider and Workspaces' visible-only loading cadence. Names and host/status lines target one connection-aware row menu: Connect/Open, Test, Edit/Pair, and Remove. The header and background offer Add and Refresh. Local has no saved-connection operations; current remotes cannot be removed. Refresh has no dedicated list/footer row, preserves the usable catalog on error and clears its error on retry. The mandatory globe stays beside Recent Workspaces and offers no ineffective pin/reorder controls. |
| LSP popup lists | List |
| Completion and selected documentation | Content-sized caret-anchored WindowFrame with one native List/Scrollbar and read-only TextArea, adjacent on wide frames and stacked when constrained. Thin native wrappers observe selection intents without another item, cursor or scroll model; Host inventory and identity validation read the promoted native List source. Wrapper descriptors retain exact IDs with unresolved effects until the contextual shell owner authorizes them. Selected documentation is passive; Ctrl+PgUp/PgDn uses native page movement; Enter/Tab revalidates only the original insertion ([completion documentation](editor.md#completion-documentation-and-original-insertion)). |
| Parameter information | Content-sized WindowFrame/TextReader: native delimiter input opens a passive caret-anchored card after canonical acknowledgement, while Alt+I/context explicitly requests the complete focusable reader. Overflow uses the native scrollbar. One request/source/context owner; quiet automatic absence, normal explicit feedback, Escape/outside retirement. Neither surface writes source ([parameter information](editor.md#parameter-information)). |
| Diagnostic readers | Content-sized WindowFrame/TextReader for pointer hover and editor-menu details. Complete literal messages and severity, without internal metadata. TextArea and native ScrollbarControl share one scroll model; overflow alone adds the bar. Mounted source geometry, native wheel/page/select/copy, and exact publication/input lifetime. Hover is passive until an explicit click; details keep outside-close-and-route ([diagnostic readers](editor.md#diagnostic-readers)). |
| Read-only inlay hints | Opt-in source-to-cell labels in the specialized editor; Alt+J opens a content-sized WindowFrame with native List, read-only TextArea, shared ScrollbarControls and ActionBar. Enter inspects exact original rows; useful hint text is literal and copyable, not a protocol dump. Close is the detail default, Back cancels the selected reader, and Load details is an explicit advertised read. Palette Show/Hide/Refresh never overrides settings or Trust. No hint command, edit or location activation ([inlay hints](editor.md#read-only-inlay-hints)). |
| Numeric snippet choices | WindowFrame with a native List and ScrollbarControl; the containing interaction component handles row actions, never a second key/pointer selection path. Immediate typed-popup reveal; exact editor/source/selection/invocation token. Ctrl+Space opens alternatives; Enter/Tab, pointer and semantic row activation share one edit ([numeric snippets](editor.md#numeric-completion-snippets)). |
| Reviewed rename | Native name prompt, then read-only WindowFrame/TextArea and Cancel-default ActionBar. Ordinary keys, pointer and exact-owner semantic activation use the same immutable core plan and typed disk/safety receipt. Unknown results retain Check result/Close, never a new Apply ([reviewed rename](editor.md#reviewed-symbol-rename)). |
| Current plan hover reader | Passive WindowFrame with VirtualList and ScrollbarControl over the plan owner's complete immutable step projection; drag selection uses the shared chat line painter's selection columns and copies on release; no tool-JSON parsing or storage reads on paint | same |
| Connection details | Passive WindowFrame anchored below the Crude wordmark, one color-coded **State** value in the complete read-only TextArea and native Connections/Close ActionBar. **This window** and **Core** show `version / executable hash` for each process. **Open for** and **Running for** come from the shell's start and the core start reported in `Welcome.CoreStartedAt`. The core build and uptime are labelled as the last connection while the link is down. The shared TextTide animates only the connecting/reconnecting wordmark ink. Transport facts and observed core identity come from BackendLink, never I/O on paint. Palette Connection Details supplies keyboard access. | same |
| Tooltips | One shell-owned passive WindowFrame (`FramePopover`) with a read-only wrapped TextArea. Controls implement `ui.TooltipSource` (hover text + local anchor); never build a per-control tooltip window. `ui.Tabs` supplies tab tooltips lazily through `SetTooltipFunc`, so nothing is computed per frame. See [interaction matrix](interaction-matrix.md) **Tab tooltip**. |
| Agent question choices and review | `question.Screen` composes one wrapped `ui.VirtualList` + `ScrollbarControl`, bounded `TextArea`, optional question `List` rail and pinned `ActionBar`. Source/width changes alone derive wrapped rows; continuation clicks hit the same option. Mandatory complete-question/answer review supports Edit before explicit Submit. | same |
| Skills/MCP/Sources | `FilterField` and a `scopeStrip` (**Installed**, **Browse**: chips that are one keyboard stop, shared with Language Tools) over a `ProgressRule`; installed items in the shared `Table` with checks and row menu, and a caption for the text of the selected row; results as `VirtualList` cards (quiet selection fill, accent edge) with one inline button; an item in `ui.Tabs` over a `Form`, `Table`, `Tree` or read-only `TextArea`; commands in one bottom `ActionBar` |
| Session capability switches | `capabilitypicker.Screen` in modal WindowFrame; separate Skills / MCP servers views (no `Tabs`), padded body heading, local `FilterField`, one-column card list + scrollbar, one **Install & manage** `ActionBar` button. `/skills`, `/mcps` and the Session Skills / Session MCP Servers palette actions. A card's switch (click or Space; semantic `…/switch` activate/set_checked) changes only the owning session's gate; clicking elsewhere on a card, Enter or the card's semantic activate expands/collapses its full details in place (Right/Left open/close). Up/Down move between cards and back to search; Esc closes. Never starts a server or grants access. |
| Memory / Board | retained workspace-panel owners, native knowledge/episodes or threads/participants tabs, search and scrollable copyable evidence detail; tabs/title share their first row with host controls, browse search and local actions share a row, narrow rows expose local actions through a same-row More button and accessible list; no floating memory overlay or session-deck mount |

### Context menu hierarchy

Section headings start in the label column. In a menu whose first row has an
icon they start in the icon column, on the left edge of the rows. The check of a
chosen row (`ContextMenuItem.Checked`) stands after its value, in every menu.
Only that row gives it room, unless other rows have a value too: all values end
on one column. A mark can still lead the row.
The model list reveals the current choice unless the user has entered a filter.
By default a menu reserves one measured mark column for all rows, including
rows without a mark. `MarkTone` colors a mark for a state, such as a running or finished agent.
Two columns separate the mark from the label, because a Nerd Font glyph is
wider than its cell. Command icons are the menu icons of `tui/ui/icon_button.go`;
give one to each row of a first-level menu that has a clear picture, and none in
plain mode. A row without a picture keeps its label in the same column.
Keep account or resource names in `Label` and right-align values in `Detail`.
For a file row, pass the real path in `ContextMenuItem.FilePath`. The same
file icon and gap stay with the name in both the menu and ancestor search
results. Never infer a file from a command, terminal title or folder path.

Put frequent actions first and keep them direct: Open, clipboard, Rename,
Delete, Find, and Close. Only group choices with a clear shared purpose.
Do not add a submenu to a short menu that already fits. A row menu acts on
the clicked item; panel or collection commands belong on the header,
background, or named panel control. Preserve the existing confirmation or
review after a destructive action. A group is not a confirmation.

| Surface | Direct actions and groups |
|---|---|
| Editor | Clipboard, Find, Find and replace, Go to line, common edits, Ask Crude, and available frequent code actions are direct. Ask Crude runs the question, and its chevron opens the other questions. Lines and selection, Document, Compare, Code, Git, and Plan review collect secondary actions when applicable. |
| Files and tabs | Open, copy paths, file operations, every close action of a tab, and common placements stay direct. Use Open in for alternate destinations, New beside this file for sibling creation, and Layout or Move to pane for extra directions. Every tab, the blank strip and an empty pane end with the same **Agents** section: New agent and New incognito agent are direct; New agent with and Restore agent are searchable lists. Every list of agents, accounts and models is the same three levels (`App.leadRows`, `App.leadAccountRows`, `App.modelsMenu`): the start page, New agent with, and the account and model of the chat header. A level that reads from a service or a long list sets `ui.ContextMenuState.Lazy`, so the search of its parent leaves it out until a person opens it. |
| Composer, attachments, transcript and terminals | Clipboard and primary actions are direct. The chat input adds Select all, **Attachments** (Attach file, Clear attachments with the count) and **Prompt** (Prompt history, Clear input). An attachment has Open plus alternate destinations under Open in. Place terminal contains alternate placements, not a second copy of the current placement. |
| Git | Repository actions keep common branch, sync, and path actions direct. Groups hold setup, patches, multi-repository operations and other secondary actions. Search matches commands inside those groups. Commit rows keep Open and Copy commit hash direct. |
| Resource and status panels | Keep short row menus flat, including Problems, Notices, Local History, Board, Memory, Background Jobs and Language Tools. Keep shelf and catalog pickers distinct from action menus; their search filters resources and retains fixed commands. |

Both plain and searchable levels use the same scrollbar when they overflow.
Only a level that declares a search field shows one. Its height follows the
filtered rows. Build large secondary lists when opened or searched, not when
the root opens. Submenus open on the right, then try the left, and overlap the
parent only if neither side fits. Align the first result with the parent
row, including when a touch hits its second line. Reserve a blank row below
search even for one result unless this would hide the only usable row.
Pointer-opened levels start without a highlighted action. Loading results
does not move the pointer or choose an action. Right and Enter enter with a
keyboard selection. Left or Esc returns to the parent once any search is empty.

### Tab bar contract (one look)

Main-view groups each retain their own `shelltabs.Screen` + `ui.Tabs` and
independently selected tab. Topology and resource identity belong to `Window`,
not the strip. See [Main View Panes](main-view-panes.md) for the current
workspace-scoped, process-only layout and focus/ownership contract.
Main strips opt into the shared drag gesture; body edge preview is theme
`ColorHover` and commits only on release, while center/strip drops move/reorder
the same identity. Esc/outside release cancels. The **+** button starts an agent.
It and its menu arrow stay at the right edge. Each uses three columns of the
label row. Below
40 columns only **+** remains. Ctrl+T then N/+ and Ctrl+Alt+N also start an
agent. The baseline continues under the buttons and belongs to `ui.Tabs`.
It neither takes clicks nor shows a button hover.

Every tab bar uses the same control and appearance as the Workspace panel
strip. `ui.Tabs` owns the structure; `TabsChrome`
selects only the background the strip sits on (shell `ColorBg` vs popup
`ColorPopupBg`), and no consumer may restyle it.

- **Two rows, owned by the strip.** Row 0 is labels, row 1 is the baseline rule.
  `ui.StripHeight` is the row count every host reserves when it mounts a tab strip.
- **Active tab**: bold `ColorFg` label with an accent underline under just
  that tab. The other labels are muted.
- **Keyboard focus** adds `ColorHover` and a heavier underline (`━`) to the
  open tab only. The rest of the baseline stays thin. Hover alone fills the
  tab under the pointer without adding an underline.
  The main strip reserves this treatment for deliberate keyboard navigation.
  Pointer selection/close returns focus to content; overflow browsing and hover
  do not retain strip focus. After close decisions, the first rendered frame and
  next keystroke already belong to the surviving content, not the tab bar.
- **Inactive labels** are muted. Truncation is `…`; the close affordance (` ×`)
  and the attention marker (`● `) are additive and never restyle the tab. The
  marker is a prefix, so it can never collide with a label's own trailing
  characters; consumers mark a state with it instead of editing label text. The
  main bar uses it for an editor tab with unsaved changes (`window.TabModified`,
  synced per frame from the live editor by `viewmodel.syncEditorTabPresentation`).
- **Agent status** uses `ui.TabStatus` on the name, including inline
  question and approval tabs. With Nerd Fonts, the Agents rail robot stays
  in place through all work phases. A one-cell glyph gets a space after it;
  a two-cell glyph fills the same slot. Without Nerd Fonts, only the name
  changes color. The theme's primary accent blends toward the foreground
  and back every 2.8 seconds on the shared clock. Waiting for input, failure,
  completion and stop stay steady. A steady terminal icon and accent color
  replace the check while background commands outlive the turn.
  Neither the name nor the close button
  moves when the phase changes. The selection rule is independent.
  Incognito uses the same mask on the Agents list, tab and chat activity
  switch. The switch is reversible in the creating window until first input.
  It rests on the chat background. Use muted ink for off and bold accent
  ink for on, including when locked. Only hover or focus adds a fill.
- **Sizing** is content-sized. Short labels are never padded into fixed slots, so
  the active underline matches the label. The cell is exactly `label + close
  affordance`, marker included: `idealTabWidth` measures the composed label the
  painter draws, so a marked tab never grows padding columns between its name and
  its close glyph. When a desktop strip does not fit, use compact labels
  first. `shareTabWidths` caps the longest tabs at one width, no lower than
  `tabMinW` (20). Then the strip scrolls to keep the active tab visible; arrows
  wrap (Left from the first tab selects the last).
- **Overflow browsing** uses wheel/trackpad left/right, wheel up/down over the
  strip, and visible `‹` / `›` controls. Scrolling browses without selecting a
  different tab and survives repaint and same-active projection updates. A new
  selection reveals itself; Home/End select and reveal the first/last tab.
  Tabs shorter than 20 columns keep their own width.
- **The baseline row always starts at the strip's own left edge.** The rule is
  the row's spine and so is the active underline: both reach the row start, never
  begin inside the row with empty columns to their left. Inset the strip's
  *bounds* only when some chrome owns those columns; otherwise the row reads as
  floating stray space.
- **Only the label content may be inset.** `SetLabelInset(n)` indents the label
  content (and, with it, the truncation budget) while the tab's *cell* still
  reaches the row edge: hover fill, hit area, and the active underline start at
  the cell start, so the first tab's indicator touches the bar's start. That is
  the main tab bar's shape (`shelltabs.RailInset`, one column): `Main Agent`
  gets one column of air beside the navigation rail while the underline still
  begins on the rail. No other strip takes an inset — the session deck
  sits inside its own chrome, while the workspace panel
  and tab-statistics modal intentionally have no mode strip
  (`TestRailInsetIsMainBarOnly`).
- **Rule bleed** is only for a strip that does not span its row: the parent
  publishes the row geometry (`SetRuleFullBleed` + `SetRuleBleed`) so the
  baseline still reaches the row edge while labels stay on the content rail.
  The shell tab bar and session deck span their row and need no bleed. Settings
  scope is not a tab strip. Terminal mode places compact numbered instance tabs
  beside its action glyphs on one label row, with a full-width baseline and PTY
  body. Terminal labels use suffix numbers (`Terminal 1`, `Terminal 2`); their
  default names and user-chosen names truncate within 16 columns. Numbers stay
  stable when a terminal moves or another one closes. Cramped
  strips use `T 1`, `T 2`, … before shared overflow scrolling. The picker keeps
  the same numbers and names Docked/Tab/Floating placement instead of raw enum values.
- **File tabs show their file icon.** A tab for a text, image, 3D model or PDF file paints the
  file-type icon the file tree and Find in Files show, in its file ink, before
  the label (`ui.TabItem.Icon`, resolved once by the App for every pane and
  window strip). Other tabs, and terminals without Nerd Font icons, keep the
  label only: the fallback glyph is the unsaved-changes dot.

## Splits

| Current | Target |
|---------|--------|
| File tree vs main view | `ui.SplitDivider` in `shelltree` / `activitylist` + `split.resize` → `Tree.Width` |
| Activity icons vs sidebar or main view | Fixed toolbar border. Uses `ui.SplitDivider.SetResizable(false)` for shared paint without a hit target or resize action. |
| Settings category sidebar | Shared activity list with the ordinary shell divider |
| Find in Files results vs preview | `SplitDivider`: side by side for a wide file picker, stacked otherwise |
| Launcher left pane vs recent workspaces | Wide: full-width New Session, then `ui.SplitModel` + `SplitDivider`; New workspace starts the left pane and Skills/MCP split its remaining height equally after one blank row, while recent workspaces occupies the right. Cramped: actions stack with one blank row, capability pane hides, recent workspaces becomes full width. A phone has no split: cards, then touch rows. |
| Two-child containers | `ui.SplitPane` (owns model + divider, Host capture) |
| Recursive main tab groups | `window.PaneNode` topology; shared `ui.SplitModel` + mounted `ui.SplitDivider` per branch under root Host capture. Nested width/height splits preserve per-leaf selection. Too-small geometry presents only the focused group without discarding the tree; group cycling still works. |
| Git / local comparison | `screens/diffview` owns an aligned immutable projection, shared SplitModel/Divider, one vertical ScrollModel/ScrollbarControl and independent horizontal controls. Unified fallback preserves preferred split/ratio; source copy excludes alignment blanks and gutters. |
| Review changes in Git | `screens/gitdiff` shares the rendered split with source selection and find. The divider only occupies aligned source rows; file headers and actions keep their full width. Long lines pan under one horizontal `ScrollbarControl` on the last row, on the columns of the text. Its range is the widest line on show: folded files and gaps do not count. A phone wraps instead and has no bar. |
| Conflict, restore and question views | `SplitDivider` partitions the conflict list and comparison, restore list and diff, or question rail and answer pane. Narrow layouts hide or stack those panes without discarding the wide split position. |

An externally positioned divider takes its starting size from layout. While
it owns a drag, later layouts of the last presented slot cannot replace the
latest pointer resize. Geometry updates on each motion; the frame gate only
coalesces painting.

Empty main groups use retained native `ui.Button` controls for New session and
Open File. N/O activate directly, Tab/Shift+Tab chooses and Enter/Space activates.
Ctrl+W removes only an empty group; resource closing keeps its existing safety
and agent-minimize semantics. Palette operations use the shared ActionRegistry.

## Scrollbars

| Current | Target |
|---------|--------|
| ~~`tui/scrollbar.ScrollBar`~~ | **DELETED** — use `ui.ScrollModel` + `ui.ScrollbarControl` only |
| Main chat | `shellchat.Screen` — external `ScrollbarControl` + `ScrollModel` on `VirtualList` |
| Nested thinking/compact subpanes | Per-pane `*ui.ScrollModel`; compact rows are `chatprojection.PaintLine` → native `CellBuffer` paint in `shellchat` RowPainter (selection-capable; gutter column painted separately); thinking pane lines use the same render-time ANSI→PaintLine bridge; persistent nested gutter when overflow (no fade timers) |
| Find in Files inline glyphs | deleted |
| Launcher inline glyphs | deleted; ScrollbarControl owns the final pane column |
| File picker | native `ui.ScrollbarControl` |
| Find in Files | native `ui.ScrollbarControl` over `ui.VirtualList` |
| Shell tree / editor main | `ui.ScrollbarControl` (`shelltree`, `shelleditor`) |
| Settings left/right panels | `WorkspaceSettingsSurface` — `ScrollbarControl` on the category list and form, mounted only when `Needed()` (content overflows) |
| Find in Files editor preview | cell-buffer `Editor.Render` adapter in `findinfiles` screen (no `Editor.View()` / `scrollbar_ansi` bridge) |

## Chrome

**File labels.** Show the file tree's type glyph on known files in lists,
menus, tabs, search results and other file references when both file icons
and Nerd Fonts are enabled. Pass the file identity separately from display
text. Use `ListItem.FilePath`, `ContextMenuItem.FilePath`, `ui.FileLabels`
or `TokenSet.PaintFileIcon`. Measure the whole glyph and its gap. Keep both
out of the hit identity, search key and copied text. Omit both when disabled
or when they would crowd out the name.

Words in a dense document, such as the hunk actions of a diff, use
`RowButton.Bare`: no chip, muted ink, and the color of the action under the
pointer. `RowButton.Current` gives the words at the reading position full ink.
`RowButton.Icon` shows an icon in place of the label; the owner of the row shows
the label as the tooltip. Every other button is a chip.

Compact header actions use `ui.IconButton`: native Button activation and
focus, one hover fill (`ColorHover`), and the accessible label as the tooltip.
Use Nerd Font icons when enabled and ASCII or plain labels otherwise. Only
the launcher animation uses emoji. This restriction applies to Crude's own
controls, not user content, documents or terminal width probes. A text label
needs no fallback icon. A bare rail uses `F A W R S`. `TokenSet.Rebuild`
resolves font-specific glyphs for every host. Errand uses the drop of
the Crude font and alternates with its half-full form while working. Without
the font it uses `✦` and `✧`. With Nerd Fonts, information uses an uncircled `i` and
errors use an uncircled `×`. `ui.ActionIcon.Count` puts digits directly before
the glyph. Its ink can extend into the gap between badges. Measure and fit
the whole badge. Do not change terminal width profiles for ink. Git Discard
uses the undo arrow. The Git header reserves one blank cell after its pencil
so Ghostty can draw it at full size. Snapshot Workspace uses the save icon.
Window and tab close actions share the close icon or `x`. Recent-workspace
badges use the same spacing for the agent, terminal and pencil counts.
Without Nerd Fonts, append `A` (agents), `T` (terminals) or `U` (unsaved).
Filter placeholders stand alone; a bare query can use `/` and replacement `->`.
Trailing search and replace icons reserve one blank cell inside the field for
Nerd Font ink. A prompt yields to the value if both cannot fit.
File viewers use `panelchrome.ViewerStrip` beside the content under the tab.
It owns the shared `ui.SplitDivider` with one disclosure triangle at the
start. The fixed four-column strip never collapses the document side. Image,
3D, notebook, PDF, live Markdown, Typst and SVG viewers mount their own actions
in the same strip in docked and floating panes. The active mode has accent ink.
`panelchrome.ViewerButton` uses `ui.Button` with an unbracketed,
centered icon and room for Nerd Font ink. Each tool has two rows
(`ui.RailStride`), and the whole band accepts clicks. Short panes
reserve **More tools** for a menu of the remaining actions with their names,
shortcuts, disabled states and checks. The host mounts only the visible actions,
More and the handle. Tab follows that order in readers. A choice returns to
the original pane and uses the same command as the button. A changed action,
closed tab or replaced owner invalidates the choice.
The default content inset is one cell on each side; the
scrollbar and its separator are separate from that inset. Pointer activation returns keyboard focus to the owning pane;
keyboard traversal can still focus and activate individual actions.
Dock actions use a tab, an outward arrow, a bottom panel and a down chevron
or `T` (tab), `W` (window), `D` (dock) and `_` (hide).
Terminal termination uses an outlined bin or `X`, distinct from hiding a pane. The shell and terminal tab rails
share `ui.NewTabButton`. The host places the button. On the main strip it
stays at the right end, beside the menu arrow when that arrow fits. Neither
rail paints another plus or handles its pointer input separately.

| Current | Target |
|---------|--------|
| Popup chrome | `ui.WindowFrame` only; the old string chrome helpers are deleted (a WindowFrame reveal animation is pending; state-level menu tests live in `context_menu_v2_test.go`) |
| `wm` decoration (deleted) | `ui.WindowFrame` |
| Hand-drawn ╭─╮ in LSP popups | same WindowFrame |

## Host pointer routing

Wheel routing is a separate, uncaptured gesture. `ui.WheelGesture` retains an
exact mounted scroll owner through a continuous burst (500 ms idle boundary),
with two columns or one row of deliberate movement from its origin starting a
new target. A sibling surface/window boundary immediately chooses that exact
mounted surface; keyboard focus never changes. A direct scrollbar can name a
mounted ancestor via `WheelTargetProvider`, so the owning screen arbitrates its
wheel without replacing the scrollbar's click/drag/capture math. Source/mount
replacement, resize, click, key, blur, modal and attachment boundaries end stale
ownership; ordinary content/export revisions do not.

Chat carries exact outermost-to-leaf pane ancestry with each rendered row. An
ongoing conversation scroll is not stolen by a pane moving under a stationary
pointer. A fresh gesture or deliberate movement into pane content scrolls it;
its gutter stays directly draggable. At a boundary only unconsumed signed rows
chain to logical ancestors, never siblings or windows, and subsequent events
stay with the ancestor until new intent. Direction reversal resets acceleration,
not ownership. Acceleration is computed once per physical wheel event; no
near-tail snap may consume extra rows. Headers/spacers target their enclosing
content rather than silently scrolling the pane whose title they paint.

Persistent shell screens, including recursive main groups, mount under the
viewmodel's root `ui.Host`; retained session decks and floating bodies use their
own adapted Hosts. Host hit-tests pointer messages,
updates hover, and dispatches to the resolved target.

### PointerPolicyPassthrough

Components such as paint-only `ui.VirtualList` children (launcher workspaces,
find-in-files results, shellchat message rows) implement `PointerPolicyProvider`
with `PointerPolicyPassthrough`. On pointer messages, Host walks from the hit
component toward the root while policy is passthrough and dispatches to the
nearest ancestor that does **not** passthrough (typically the owning screen).
Keyboard focus and non-pointer messages are unaffected — passthrough applies
only to click / motion / release / wheel routing.

Default policy (`PointerPolicyDefault`) keeps dispatch on the hit component.
Launcher and find-in-files VirtualLists use default policy and retain direct
list click / wheel behavior.

### Pointer capture

After a **handled left** `MouseClickMsg`, Host captures the resolved dispatch
target (post-passthrough). While captured:

- `MouseMotionMsg` and **matching-button** `MouseReleaseMsg` route to the capture
  owner regardless of the current hit target or hover.
- Non-matching `MouseReleaseMsg` does **not** clear capture; it routes to the
  current hit target under normal hit-test semantics.
- Hover tracking still follows the pointer for paint feedback.
- Matching `MouseReleaseMsg` clears capture, even when the target disappears or
  returns unhandled.
- `SetRoot`, layout registry changes, and removed capture targets clear stale
  capture before the next dispatch.

Without capture, `MouseReleaseMsg` uses the current coordinates and hit-test
(not stale hover).

Viewmodel routes captured motion/release through the root Host before normal
region routing, so shellchat selection, tab drags, main/sidebar divider drags
and scrollbar manipulation remain owned outside their original bounds. Main
groups use parent-local child bounds; the Host derives local pointer coordinates
from screen geometry, including captured points outside the owning component.

When a component unmounts, Host layout validates capture and cancels stale
ownership. `Host.CancelPointerCapture()` runs optional
`PointerCaptureCanceller` hooks (selection/autoscroll, scrollbar/tab/divider
drag), so stale gestures cannot resurface after a component returns.

Keyboard dismiss during chat text selection and `setMode` switches call the same
teardown: cancel root Host pointer capture when armed, then
`shellchat.Screen.ClearSelection()` for any remaining range. In-progress
selection or scrollbar drag cancels capture without swallowing unrelated keys; a
non-empty `HasActiveSelection` range still consumes the dismissing keypress.

Precedence for motion/release (after global WM drag/resize):

1. Active product Host pointer capture (chat selection, scrollbar thumbs,
   **split dividers**, input selection, deck gutters). Capture keeps routing
   after the pointer leaves the handle — including the file-tree sidebar
   divider (`shelltree` `ui.SplitDivider`).
2. Popup hover pre-selection (focusable floating windows)
3. Normal region routing (sidebar, editor, chat, input, …)

Editor pointer ownership enters through its mounted `shelleditor.Screen`, which
adapts the editor engine and shared scrollbars. Floating overlay content Hosts
use the window-manager forward path,
not this persistent-Host elevation.

API: `HasPointerCapture()`, `CancelPointerCapture()` on each product Host;
`PointerCaptureCanceller` on components that hold drag/selection across capture.

## Interaction contract tests (Phase 15)

| Surface / policy | Test path | Notes |
|------------------|-----------|-------|
| Shell tree keyboard (expand/collapse/Home/End/filter/Esc) | `tui/screens/shelltree/tree_contract_test.go` | Host-level table; filter typing; visible row/selection/expand state |
| Tree focus + filter routing (viewmodel) | `tui/viewmodel/tree_focus_contract_test.go`, `tree_filter_contract_test.go` | sidebarHost gating, two-step Esc, Ctrl+C not back, hidden tree, open-once |
| Overlay click-outside (20 static product overlays) | `tui/viewmodel/overlay_click_outside_contract_test.go` | Full declared policy matrix plus real-opener integration by policy group; includes the modal capability picker. Dynamic terminal owners use separate IDs. |
| Shell header | `tui/screens/shellheader/header_contract_test.go`, `tui/screens/shellheader/connection_test.go`, `tui/viewmodel/connection_health_test.go` | Keyboard chords stay in the global registry; independent pointer segments include the connection-aware Crude wordmark. Its passive reader preserves draft/pane focus and uses exact painted hit bounds. |
| Shell status hints | `tui/screens/shellfooter/footer_test.go`, `tui/viewmodel/status_keyboard_contract_test.go` | **Display-only** Screen; chords via ActionRegistry |
| Status hint chords (save/undo) | `tui/viewmodel/status_keyboard_contract_test.go` | `dispatchEditorKey` + `Text: "ctrl+…"` form |
| Shell tabs / input | `tui/screens/shelltabs/tabs_contract_test.go`, `shellinput/input_contract_test.go` | Prior pass |
| Workspace home | `tui/screens/launcher/home_test.go`, `tui/screens/launcher/phone_test.go`, `tui/viewmodel/launcher_lifecycle_test.go`, `tui/viewmodel/launcher_keyboard_contract_test.go` | The prompt has the keyboard and keeps its text; Tab order, lists, search, chips and capabilities; what a low or narrow page drops; loading, failure and empty lists; starting feedback; context delete and undo |
| Session PanelDeck (docked) | `tui/viewmodel/panel_deck_contract_test.go`, `tui/viewmodel/session_deck_test.go`, screen `*_test.go` | Blocking capture, settings Esc/Tab, confirmation `y`/Esc, question cancel, YOLO Esc, passive background jobs, session isolation |
| Agent chat list | `tui/screens/shellchat/scroll_contract_test.go`, `host_test.go`, `tui/viewmodel/chat_keyboard_contract_test.go`, `host_capture_test.go`, `mouse_capture_test.go` | PgUp/PgDown/Home/End, wheel disarm/re-arm, scrollbar drag, selection copy once, capture teardown, input-empty routing |
| Text selection & clipboard chords | `tui/ui/text_area_clipboard_test.go`, `tui/ui/text_field_clipboard_test.go`, `tui/input/clipboard_test.go`, `tui/viewmodel/text_clipboard_menu_test.go` | Ctrl+C / Ctrl+Shift+C copy, Ctrl+X cut (selection → whole value), Esc selection-first ladder, editable and read-only drags keep their selection; masked fields accept Paste but refuse Copy and Cut, whole-text Copy/Cut menus (composer + popup forms) |

## Text selection visibility

Text selection uses `ColorTextSelection` / `ColorTextSelectionFg`, not the quiet
list/chip `ColorSelection`. The theme owns both colors. Shared text controls,
chat, document editors, comparisons and embedded terminals use visible selected
fills; syntax ink is retained only when readable. Runtime theme changes preserve
selection state. Search/navigation cues use contrast-checked ink, never reverse
video over coincident syntax and highlight colors.
The default dark theme uses a neutral gray text-selection fill with readable
light ink; colored preset identities and semantic search/diff accents remain
separate from drag-selection coloring.

## Async I/O boundaries

- Viewmodel clipboard helpers enqueue typed requests into one app-owned FIFO
  worker. Reads and writes therefore preserve user order (copy followed by
  paste cannot read the previous clipboard value) without blocking `Update`.
  Results carry their editor, find/replace `TextEdit`, or session owner, and
  stale generations cannot paste into a newly focused control. Clipboard-image
  file/SQLite persistence is a second `tea.Cmd`; only its owner-bound completion
  inserts the reference into the active input.
- File-picker directory reads run off the update goroutine. The picker keeps
  its last successful rows while showing `Loading…`; pointer + open-epoch +
  intent-sequence + request-generation ownership drops close/reopen ABA and
  reordered intents. Closing cancels ownership immediately, reads have a
  bounded wait, and errors restore the previous raw directory listing without
  duplicating the synthetic parent row.

Source-control snapshots and mutations also run as `tea.Cmd`, with one
30-second context deadline covering the mutation and its follow-up snapshot.
A wedged Git subprocess therefore resolves back into the normal error state
instead of leaving the panel loading indefinitely
(`TestSourceControlMutationHasDeadline`, `git_panel_mutation_test.go`).

## Compact chrome language

- Prefer established, theme-aware symbols over spelled-out words in constrained
  chrome when the symbol is meaningful and consistent elsewhere in Crude. Keep
  text when a symbol would be ambiguous; never introduce one-off icon dialects.
- **One tab-bar look**: every tab bar is the shared `ui.Tabs` strip (labels row
  + its own baseline rule, bold foreground and accent underline on the active tab,
  fill and a heavier line on the open tab while the strip is focused). Never hand-paint a tab row,
  never add a bespoke segmented switch, and never restyle per consumer —
  `TabsChrome` only picks the background, `SetLabelInset` only indents label
  content. `ui.StripHeight` rows are reserved by every host, and the baseline row
  — rule and active underline — always starts at the strip's own left edge
  (empty columns to its left read as a broken bar). Contract:
  `docs/reference/control-usage.md` (Tab bar contract).
- Workspace docks share their first content row with the host's More/Maximize/Hide
  controls: searchable status panels reserve trailing search space, while Memory
  and Board reserve it beside their tabs or detail title. Browse search and local
  actions share a row; constrained widths replace local buttons with More and
  an accessible action list rather than splitting ordinary dock chrome.
  Terminal instances use compact numbered `ui.Tabs` beside the terminal controls,
  with one full-width baseline and a full-width PTY body, never a side instance rail.
  Numbers follow titles (`Terminal 1`); cramped strips use `T 1`. Shared Tabs
  overflow is independently browsable by wheel/trackpad and `‹`/`›`, preserving
  manual position across repaint/same-active projections. Selection alone reveals
  the active tab. Picker numbers match dock tabs; placement is Docked/Floating,
  never a raw enum.

## Hover

- **`ui.ColorHover`** (theme `Hover`) is the one hover background token; never
  hard-code a hover color in a component.
- **Priority: focused (keyboard) > selected > hovered > nothing.**
- **Icon rails have one shape.** The navigation rail (`ui.RailButton`) and the
  tools beside a document (`panelchrome.ViewerStrip`) have an icon on every
  second row (`ui.RailStride`), from the first row of the page. The first icon
  stands on the row of the search field and the tabs, and **Settings** stands
  on the last row. Icons are muted, the pointer makes one brighter, and accent
  ink marks the open view or mode, as in `ui.Tabs`. A rail has no tile, no fill
  and no edge mark, and a closed panel has no accent. Only keyboard focus has a
  fill. A count stands below its icon, never in the row of the icon. The
  Errand icon is one of them. Do not add another
  width, distance, mark or place for a count. Rows in the drawer and in
  workspace, repository and branch pickers use the icon or label instead.
  Keyboard focus, hover and checked rows are separate from that identity.
  A pointer click on a disclosure never leaves keyboard accent ink behind.

## Scrollbar direct manipulation

- `ui.ScrollbarControl` is the only click/drag/wheel interaction math. Nested
  chat panes and terminal scrollback adapt their models to it; never duplicate
  thumb mapping or track-click formulas.
- Keep the painted stroke one cell. `PointerHitBounds` expands inward toward the
  content, capped by the configured target, and explicit hit bounds outrank
  deeper content descendants in `Host.HitTest`. Adjacent scrollbars must cap
  expansion so their targets never overlap. Settings scrollbars set a 1-column
  target (`SetPointerTargetSize(1)`) and reserve a blank gutter column
  (`ui.ScrollbarWidth+1`), so a click aimed at the field, filter, or list row
  beside the bar cannot land on the scrollbar.
- Changed lines have one viewer, `gitdiff.Document`. Git, Local History, the
  Restore preview, the editor's change window and the reviews of Rename, code
  actions and Replace in Files all mount it; a dialog uses `gitdiff.Review` or
  `SetReviewOnly`. `PatchFiles` prepares it from a patch and `HunkFile` from one
  hunk. Do not paint a diff in a text area or in an editor preview.
- Show a bar wherever text can end past the edge. A wheel gesture alone is not
  enough: Windows Terminal keeps Shift+wheel for itself. `Event.WheelAcross`
  is the one reading of a sideways wheel: left and right, or Shift or Alt with
  a vertical wheel. A horizontal thumb has at least four cells to grab.
- A changed offset invalidates layout AND paint: retained forms encode scroll
  in child bounds while lists consume it during paint. Offset-only tests are
  insufficient; assert that painted content moves.
- Exact Host hits do not bubble pointer events through the parent. Consumers
  with an authoritative mirror (notably file tree and terminal scrollback) use
  `ScrollbarControl.OnScroll`; never rely on a parent fallback handler to copy
  the offset.
- Mounted scrollbars route through Host capture. Manual composite routing uses
  `ui.ChildEventContext`, never unchanged parent-local coordinates. Editor
  pointer input enters through `shelleditor.Screen` so drags release outside.
- Decide visibility with `NeededForViewport(candidateViewport)`, not stale
  previous-frame viewport state.

## Collection rows: details vs commands

In the shared `ui.List` and `ui.Table`, a click on an unselected detail row
or an unfocused collection only selects the row and focuses the collection.
Click the focused selection again, or press Enter, to open it. There is no
double-click deadline. This is the default in Language Tools and other detail
collections. Hover does not select. Headers, separators, and disabled rows
do not activate. Right-click actions use the hit row without opening it.

Use `SetRowActions` on `List`, `Table` and `VirtualList` for grouped
operations. Custom rows reuse `RowGroup` and `RowGutters`. Desktop row menus use right-click or Shift+F10. Do not allocate a menu
column, hidden click target or hover glyph. On compact grids only, show a
touch action for the hovered row or keyboard cursor. Use the shell viewport,
not the width of a sidebar, split or floating window. Sidebar rows extend to
the divider or visible scrollbar. Only the compact menu belongs at the end.
Give every checked row the theme's selection fill, even without keyboard
focus. Keep the fill continuous across checkboxes, tree guides and menus.
Keep the trailing tap target separate from the scrollbar. A bound row-action
collection owns its last content cell; the scrollbar must not extend over it.
Anchor the menu to the addressed visible row, never to the screen center.
Jobs already have Output and Stop. Tap the status for other actions.

Use `ui.SelectionHeader` for browse lists, including Workspace pages,
sidebar lists and search results. Until the first check, reserve no
space or hit target for selection. Then show `[-] N selected` or `[+] N selected`.
In an accordion, align the active section's selector above its row checkboxes.
Leave other headings alone. Shorten the selection label in a narrow pane.
Tap the header to check all filtered resources, or clear a full selection.
Each accordion section owns its own group. Do not count commands, headings,
disabled rows or continuation lines. Use `RowChecksOnSelection`: only the
first mark reveals `[x]` and `[ ]` at the left of the rows. Show applicable
group actions and remove them with the last mark. Keep single-row restore
and undo out of group actions. Keep permanent checkboxes for explicit
selection tasks such as Git Changes and Settings. Docked tables use the same background as the panel for headings,
idle rows and empty space.
`RowMarks` tracks IDs, not positions, and drops hidden targets. The store's
virtual cards use the same marks. Space toggles; Shift extends the range;
Ctrl+A marks every result. While a row is marked, a click on a row marks or
unmarks it; Enter opens the row under the cursor. **…**, right-click and
Shift+F10 open the applicable menu. An unmarked row never inherits the group.
A group menu offers every operation that makes sense for several rows. Its
label has the number of rows that the operation takes, and it asks once.
Esc or **Clear selection** releases the group before navigating back.
Unmarking the last row ends it too. Nothing else releases it: a row action, a
confirmation that opens or is cancelled, and an operation that keeps its rows
all leave the checks in place. Rows that leave the list (a deleted resource,
another search) leave the group with them.
`BatchReview` freezes the targets for one decision or a sequence of individual
choices. Skip omits an item. Cancel discards all pending choices. The resource
owner rechecks each approved target, including revision and preview tokens.

The Host records focus before moving it on press. If it defers a press to
distinguish a click from a text drag, release must still hit the same mounted
row. A sort, filter, or scroll must not redirect that click to another item.

Use `SetActivateOnClick(true)` for a list of immediate choices. A menu
that follows the pointer retains one-click activation. Mark button-like
rows such as **New Terminal** with `ui.ListItem.Command`.
`activitylist` arms resource rows on the first click and activates on the
second for picker-style collections. Workspace navigation uses the shared
single-click activation policy to request its existing confirmation. Command
rows always fire on a single click — a
button that needs a double click reads as broken.
Command rows retain `ColorSubPaneBg` when focus or hover leaves; focus/hover
feedback never provides their only visible background. This is control chrome,
not a current-resource marker. **New Agent** and **New workspace**
are ordinary command rows directly below the search rule. Keep **New Agent**
above both agent headers so that closing either group never hides the command.
Remotes has no command row: **Add a connection** and **Pair a device** are
accordion sections whose bodies hold their inline forms
(`activitylist.SectionBody`). A form body uses the shared Form and ActionBar on
the sidebar background and aligns labels, instructions and actions with the
section title. Give up space between blocks before clipping actions. Opening one form closes the other and gives it the keyboard;
Esc goes back to its header.

The same `ui.ProgressRule` used by the launcher and settings sits directly under
sidebar search. Its row stays reserved so catalog refresh never moves the item
hit targets. Loading changes only the rule's ink, not labels or row count; the
catalog owner stops animation on completion and only visible loading views use
the fast frame clock.

`ui.ListItem.Subtitle` retains an optional secondary resource line. The shared
VirtualList owns its two-row height, scrolling and hit lookup; names and paths
are never separate selectable entries. Subtitles use `ColorMuted` from the live
theme and middle truncation at the pane width, without extra separator rows.

## Workspace panel rows

- The bottom dock insets its controls and pages by the composer's `PadLR`
  on both sides. Tab baselines and separator rules span the entire dock.
  Keep the terminal grid at full width. Align each page with its tab strip.
  Start the first control directly below the rule. `ScrollbarControl.LayoutRight` gives just the
  last column to an overflowing collection, below any fixed table heading.
  The adjacent cell belongs to the row or its action, not the scrollbar.
  A floating window supplies its own frame; do not inset the page again.
- The Agents page mounts `activitylist.NewPanel`: the sidebar list with no
  leading inset (`panelchrome.Title.Flush`), quiet headings instead of
  accordion sections, and `SetSelectionBar` for joined group actions. Its
  rows, folds, menus and group operations are the sidebar's owners
  (`agentTreeItems`, `savedAgentRows`, `resourceRowMenu`, `resourceGroupOps`).

## Icons, bars and rows

Use the named `ui.ActionIcon` from `tui/ui/icon_button.go` for the same
meaning in a menu, page, rail or palette. An action can keep its own plain
fallback letter. The palette shows only the label without Nerd Fonts.
`ui.LargeIcon` selects the phone drawing and adds its size mark. The table
lists the source glyphs, not their large forms. See `TestSharedIconCatalog`
for the checked names and aliases.

| Meaning | UI name | Nerd Font glyph | Code point |
|---|---|---|---|
| Agent or new chat | `AgentIcon` | `nf-md-robot` | U+F06A9 |
| Previous or restored agent, prompt or local history | `HistoryIcon` | `nf-fa-history` | U+F1DA |
| Account, person or New Agent With | `PersonIcon` | `nf-fa-user` | U+F007 |
| Skills | `SkillsIcon` | `nf-fa-magic` | U+F0D0 |
| MCP server or externally driven agent | `MCPIcon`, `DrivenIcon` | `nf-fa-plug` | U+F1E6 |
| Connect to a kernel | `ConnectIcon` | `nf-fa-plug` | U+F1E6 |
| Memory | `MemoryIcon` | `nf-fa-book` | U+F02D |
| Workspace index or Sources | `DatabaseIcon` | `nf-fa-database` | U+F1C0 |
| Git, a branch or blame | `BranchIcon` | `nf-oct-git_branch` | U+F418 |
| Commit or Git History | `CommitIcon` | `nf-cod-git_commit` | U+EAFC |
| Merge | `MergeIcon` | `nf-cod-git_merge` | U+EAFE |
| Background jobs | `JobsIcon` | `nf-fa-tasks` | U+F0AE |
| Performance | `PerformanceIcon` | `nf-fa-heartbeat` | U+F21E |
| Copy | `CopyIcon` | `nf-md-content_copy` | U+F018F |
| Suggestion, code action, code intelligence, hint or tip | `LightbulbIcon` | `nf-md-lightbulb` | U+F0335 |
| Ask Errand for a Suggestion | `ErrandIcon` | `nf-fa-droplet`; the drop of Crude in Crude RTL | U+F043 |
| Open or read a file | `OpenFileIcon` | `nf-fa-file_text` | U+F15C |
| New file, generic file or page | `FileIcon` | `nf-fa-file` | U+F15B |
| Folder or workspace row | `FolderIcon` | `nf-fa-folder` | U+F07B |
| Open folder | `OpenFolderIcon` | `nf-fa-folder_open` | U+F07C |
| Workspaces rail or Workspace panel | `WorkspaceIcon` | `nf-fa-briefcase` | U+F0B1 |
| Messages | `MessagesIcon` | `nf-fa-comments` | U+F086 |
| Reasoning effort or thought | `ReasoningIcon` | `nf-md-brain` | U+F09D1 |
| Decision or successful check | `CheckCircleIcon` | `nf-fa-check_circle` | U+F058 |
| Plan or Review Plan | `PlanIcon` | `nf-md-clipboard_check` | U+F014E |

- `ui.IconText` puts an icon before a word. The font draws many icons into the
  next cell; these get a second space, so a person sees one gap everywhere. A row
  with an icon column gives every icon the same columns: three from the icon to
  the name in a tree and a tab.
- `ui.ShareBar` is a thin line, filled in half cells over a `ShareTrack` in the
  color of a border. The bars of rows below each other stay apart.
- A mark that a person set, in a list, a tree or a question, has `ColorAccent2`,
  the color of a check box. The accent marks the open view and the main button.
- A filled row of a list or a tree has round ends in its blank first and last
  cell. Give the row that margin (`PaintConfig.Inset`, `List.SetInset`); never
  move its text for the fill.
- `ui.ShortPath` writes a path for a person: the home folder is `~`. Use it for
  each folder outside the project, and `FileLabels` for files.
