# Interaction Matrix

> Status: Current. Phase 0 baseline of keyboard/mouse contracts the component system must preserve.

Phase 0 baseline of keyboard/mouse contracts that the component system must
preserve or intentionally improve.

### Keyboard layouts

Crude asks the terminal for alternate key codes. If a shortcut has a
non-ASCII key and no text, Crude uses the reported US-layout key. An ASCII
letter stays logical: Ctrl+A on AZERTY still uses the A key. For registered
shell and editor shortcuts, an alternate symbol is a fallback only when the
logical symbol has no matching action. This does not change typed text or
rewrite an ASCII symbol sent to a focused terminal.

Keypad keys act as their main-block keys: numpad Enter is Enter (also with
Shift, Ctrl or Alt), the Num Lock-off keypad arrows, Home, End, Page Up/Down,
Insert and Delete move and edit like the main keys, and keypad digits and
operators are the characters the layout reports. The kitty keyboard protocol
reports them as separate keys; `ui.NormalizeKeyMsg` maps them once at key
ingress for every program, matcher and focused terminal.

Crude Window (Ghostty) and Kitty report the alternate key. Alacritty does
not report the US-layout key for non-Latin shortcuts. Use Crude Window or
Kitty if you need those shortcuts without switching layouts. A terminal
that consumes a shortcut or omits its key information cannot pass it on to
Crude.

## Global

At 60 usable columns or fewer, **☰** replaces the rail. Its tooltip and
accessible name are **Menu**. Files, Chats,
Workspaces, Remote and Settings take the content width. **Back**
returns to the current tab. The same menu opens Errand, Terminal, Git,
the Command Palette and, for split groups, Panes. **More** opens the normal
workspace panels. In the editor, **Edit** opens editor actions and **Save**
uses manual save. In chat, the rightmost action follows the current draft
and run. Use **Stop agent** in the menu to keep a draft while stopping.

| Action | Binding (current) | Notes |
|--------|-------------------|-------|
| Talk with Agent | Ctrl+Alt+V | In manual mode this ends the turn. Otherwise a second press stops the conversation. Stop voice closes audio without stopping the agent. Esc in chat stops voice after higher-priority input owners. |
| Command palette | Ctrl+Alt+P | Not Ctrl+P; tmux Shift issue. The single discovery surface for global commands and their shortcuts; there is no Help window. It lists only commands that can act now: **Recently used** first, then the **Editor** group of the active editor tab, then the global groups. On desktop the initial height is the command count plus 12 rows, clamped to 16–28 and then limited to the screen height minus six (minimum six). Filtering fits the list rows plus five rows of chrome, up to the opening height. The top stays in place. See [session commands](session-commands.md). |
| Open File | Ctrl+O, palette **Open File**, or right-click a tab or blank tab strip | Browse the active file's folder or enter a full path on the connected host. Space, Ctrl+click or **Mark** toggles files across locations. **Open Files** opens the marked set in the requesting pane. The sort control on the search row, and **Sort by** in the list menu, order folders by name, date modified, size or type, in either direction, with folders first or mixed; folder windows sort by name or date. Search results keep their shallow-first order. The choice is kept for every file window of this client, including Save File and Attach File. A terminal keeps its keys. Ctrl+P in a project search still visits query history. |
| Find in Files | Ctrl+Alt+F | Not Ctrl+Shift+F under tmux 3.4 |
| Go to File | Ctrl+Alt+Y | Find project files by name. Shallower files come first, even before a deeper exact name. Enter a full path to open an existing file on the core host, including outside the project. Not Ctrl+Shift+N (new window in Windows Terminal). |
| Replace in Files | Ctrl+Alt+H | Sibling of Find in Files; not Ctrl+Shift+H under tmux |
| Toggle sidebar | Ctrl+B | Hides or shows the sidebar body. On desktop, the activity rail and its fixed border stay visible. Drag the sidebar's outer edge to resize the pane, not its icon rail. |
| Files / Chats / Terminals / Git | Ctrl+Shift+E / A, Ctrl+Alt+U / G | Files and Chats are rail destinations; Terminals and Git are bottom-dock destinations (footer pills). Rail and panel bodies expose destination-aware context menus |
| Workspaces | Rail below Chats; palette **Switch Workspace** | Search comes first, then **New workspace**. Refresh is a menu action. Most recently accessed first (successful core attachment, not session creation or background activity). One click on a name, or Enter, requests opening; every different-workspace route (home, rail/context menu, folder picker, cross-workspace session resume) previews the exact destination with Open workspace / Cancel and Cancel focused. Approval proceeds through dirty-file/draft safety; Esc or outside clicks never silently switch. Opening Current promotes a file-only shell in place; otherwise it is a no-op. New workspace opens the folder picker; context-menu Refresh retains usable rows on failure. Short rails keep it reachable through More and the palette. |
| Workspace switcher | Click the workspace path in the header | **Search workspaces** starts focused. Search full paths and names with the same fuzzy match as Home and the rail. Use Up/Down, Page Up/Down, the wheel or the scrollbar to browse. Click or Enter previews the selected workspace. Esc clears the search first, then closes the popup. **New workspace** and **Refresh recent workspaces** stay below the list while it scrolls. At very short heights, scroll to the commands. The popup does not cover the shell footer. |
| Workspace resources | Row menu, Shift+F10 or right-click in Workspaces and Home; right-click in the header switcher | Search across unsaved documents, open terminals and running agents, or enter a group to narrow the results. Open one item, all listed unsaved documents or all listed terminals. Esc clears the filter before returning to the parent menu. |
| Agent Controls | Agent header or Command Palette → **Agent Controls** | Select **Manual** or **Auto Review** for this session, or **Full Access** for all chats (Settings → Command Safety can keep it in one chat). Full Access asks in a window. `/yolo` asks in the deck. **Reasoning effort → ∞ Persistent** keeps the selected model and effort on model APIs. On ChatGPT it offers the supported models. The **Skills** count opens session skills. **Session MCP servers** opens the server switches. **Use workspace setting** clears a local review choice. Choose an account, then its model. Esc before model selection keeps the existing connection. **Default** restores inherited reasoning effort. On narrow screens **Agent** groups the connection controls. |
| Agent usage | Open the context line in the header or **Agent Controls → Agent usage** | Point at the line to see the tokens in its place. Open it to check remaining context, the latest cache hit rate and cumulative usage for this agent. Select a figure to open the full breakdown in **Workspace → Chats**. Esc closes the dropdown. |
| Session cost | Select the cost in the header, or **Agent Controls → Session cost** | The header shows what the session and all its subagents cost; `~` marks an estimate and `≥` a sum without the requests whose price is unknown. The dropdown lists the cost of each agent, the most expensive subagent first, and of each model. Select an agent to open its details. In a subagent's tab the figure covers that agent and its own subagents. The header shows a cost from one cent up. The menu omits an unknown price but shows a known zero. |
| Application Settings | activity-bar gear | Bottom rail gear opens Application Settings (VS Code manage control); right-click also offers Workspace Settings |
| Performance | Bottom-bar **Performance**; **More** on narrow terminals; palette **Performance** | App-owned dashboard, available without a session. Open it to stop a critical alert from blinking. Tab to **Mute for 1 hour** or **Unmute** for one finding and press Enter. Tap the button or use the phone menu. The panel still shows muted findings and the end time. No session slash command. |
| Core connection details | Hover/click the **Crude** wordmark; palette **Connection Details** | Healthy brand stays quiet; connecting/reconnecting tides, slow links show ! and unavailable links x. Passive native popover shows the backend, a color-coded State value, transport, round trip and any recovery guidance. The card grows so that its buttons stay on one row; they wrap only when the window is too narrow. It has **Connections** and **Report a bug** actions (a bug mark leads the label with a Nerd Font). Report a bug opens the bug report window; leaving the popover or Esc closes it, so it has no Close button. Moving into it keeps it open; explicit click or palette opening enables keyboard reading, Tab reaches actions, and wheel/PgUp/PgDn browse. Copy selected text explicitly. Hover never changes the draft or active pane. Leave/Esc/outside/modal/workspace changes dismiss it. |
| Report a bug | Connection popover **Report a bug**; palette **Report a Bug**; an agent's `bug.report` draft | A single column holds Title, What happened, Steps to reproduce and **Include run logs** (off). **Attach** → **Add files…** opens the multi-file picker. **Paste screenshot** adds a clipboard image. The menu shows the count and lets you remove individual attachments. Tab moves between the form and **Open on GitHub** / **Attach** / **Cancel**; the commit chord opens the report and Esc cancels. Without a title the dialog says what to write. While diagnostics save, Open is disabled and the dialog says so; a failure keeps the draft. The report opens in the browser and selected files and optional logs in the file manager; over SSH the link goes on the clipboard. A second request while it is open is refused, never replaces the draft. |
| Rail counts | Upper/lower-right of destination icons | Normal-size bold digits keep the script-like placement without tiny Unicode glyphs: Every destination uses the top row of its three-row band. Counts above nine use `+` at the same level. Badges sit diagonally beyond the measured icon, never widen the rail or overwrite the panel rule, and remain inside their destination's whole-band click/hover target. Zero counts disappear. |
| New terminal | Ctrl+Shift+` | Ghostty-pinned PTY; docks in the workspace terminal dock |
| Summon / leave terminal | Alt+F12; Ctrl+` and Ctrl+Alt+T aliases | Focuses the last-used PTY in its existing dock/window placement, creates one if none exists, and returns focus to content on repeat. The function-key chord avoids layout-specific backtick/AltGr encoding. Never bypasses modal/dirty decisions. Shifted `~` encoding also activates Ctrl+Shift+` New Terminal. |
| Notices → Terminals | Bottom-row pills | Changes the painted panel even when a new terminal's create receipt arrives before its inventory. Notices restore on cold core start and new workspace notices reach all connected shells |
| Modified Enter | Semantic chords, captions resolved per terminal | Ctrl+Enter / Shift+Enter exist only where the terminal disambiguates them (Windows console, kitty keyboard protocol); tmux and legacy terminals send plain Enter, and Windows Terminal takes Alt+Enter for fullscreen. Every caption comes from `ui.FormatShortcut` of a chord token and every matcher from the same token: **commit** (`CommitChord`) and editor **code actions** (`CodeActionsChord`) accept Ctrl+Enter and Alt+Enter; **new line** (`NewlineChord`) accepts Shift+Enter, Alt+Enter and Ctrl+J (LF, delivered everywhere); **previous match** accepts Shift+Enter and Shift+F3; **replace all** accepts Ctrl+Alt+Enter and Alt+Enter. A caption always names a key this terminal delivers; `TestNoHardCodedModifiedEnterCaptions` rejects hard-coded ones. |
| Close, then quit | Ctrl+Q | Close the focused window or active tab first. In a Trust or AI setup prompt, close without choosing or saving a decision. With nothing left to close, quit the shell. Dirty-work checks still apply. |
| Close active editor tab / empty pane | Ctrl+W | Editor uses the dirty-close Save / Discard / Cancel prompt; an empty focused group alone is removed without closing neighboring resources; terminal focus keeps the key as PTY input |
| Cancel/back | Plain Esc | When a modifier is held, Esc does not run Back or Stop. This includes the Windows shortcuts Ctrl+Shift+Esc and Win+Esc. The Windows console sends Win+Esc as the same bytes as Esc, so the Windows input reader checks the physical Windows key when an Esc arrives and reports Super+Esc. A focused PTY can receive the modified key. Never Ctrl+C for Back. In the editor, Back closes the tab after it dismisses transient controls. On a tool permission dock, Esc asks before stopping and leaves the permission pending; Deny / `n` explicitly rejects it. In the composer, Esc drops the selection, then clears the draft, then asks **Stop agent?** for the active work, or a run parked for retry, of the agent whose tab or pane has focus. The visible session uses its deck. A background session uses a window. **Stop** ends this run only. Esc or the default **Keep running** (or **Keep for retry**) leaves it alone. Only **Stop and do not ask again** turns off confirmation for future stops. Restore it in **Application settings → General → Ask before stopping**. Consent never transfers to another run. **Stop agent** in the agent menus asks the same question. The question closes by itself when the run ends. Agents in other tabs and panes keep running. Esc with nothing to stop does nothing. It never stops a turn twice. **Cancel Agent** on an idle agent says "Nothing to stop". |
| Previous / next tab | Ctrl+[ / Ctrl+] | Within the focused main group, outside terminal key ownership, including editor focus |
| Main tab actions and focus | Click tab / ×; middle-click a closable tab label to close it; tab context menu; close shortcut | Pointer selection and close return keys to the selected editor/chat, or workspace home when the last tab closes. Hover and overflow browsing never pin keyboard focus to the strip. Deliberate Ctrl+T + arrow/Home/End navigation retains strip focus until Enter/Down/Tab/Esc commits or leaves it; closing ends that navigation. Dirty-close Save / Discard / Cancel keeps its safe modal and never restores stale strip focus. Background tab updates preserve the current focus. |
| New unnamed buffer | Double-click empty main tab-rail space | Opens in that pane. Save opens the Save File window. Automatic save does not affect it before the first explicit save. |
| Tab tooltip | Rest the pointer on a main tab | After a short delay a passive tooltip shows the workspace-relative path (absolute for an external file) and file icon when enabled (and **Unsaved changes** when dirty) or the agent's name, role and state with its model. Moving to the next tab while it is open shows that tab's tooltip at once. Leaving the tab, a key, click, wheel or paste closes it; it does not return for the same tab until the pointer leaves and comes back. It never takes focus or changes the selection. |
| Desktop files | Drop on Files, a pane or a draft | Review the destination. Copy to a folder, open in the receiving pane or attach to the draft. Remote transfers show progress and **Stop**. If the terminal supplies only a path, **Place…** selects the destination and **Paste text** preserves the original paste. See [desktop file drops](text-input.md#desktop-file-drops). |
| Attach file / choose folder | Ctrl+P attaches; Ctrl+O in a folder picker chooses | Ctrl+P opens Attach File from non-terminal shell views; the chat input's menu also offers **Attach file** and **Clear attachments**. A focused picker owns both keys. An Open Workspace picker confirms its highlighted folder, or its current root without a highlight. |
| Copy | Ctrl+C / Ctrl+Shift+C | Copies the selection of the chat input, chat messages, editor, overlay editors and every inline text control. A focused terminal follows native terminal conventions: Ctrl+C belongs to the child (interrupt) even with a selection, and Ctrl+Shift+C copies and never falls through to interrupt. Where Windows terminals copy with Ctrl+C, a terminal selection is copied by Ctrl+C and Ctrl+C without a selection is the interrupt. Unhandled Ctrl+C clears the chat draft, and Ctrl+C never navigates back. Composer copy and cut keep the attachments of the copied text for a paste in any composer of this window. |
| Undo a cleared input | Ctrl+Z; Ctrl+Y or Ctrl+Shift+Z to redo | Composer Escape, unselected Ctrl+C, Clear input and whole-draft Cut are reversible. Filter Escape is reversible too. Undo stays with its draft owner; submission and replacement content reset history. |
| Terminal controls | Ctrl+C/D/Z/\\/S/Q/V and application key bindings | The focused PTY owns these before shell/editor selection handling. Ctrl+V is the child's literal-next key (^V for shells, block select in Vim); Ctrl+Shift+V, Shift+Insert and Cmd+V paste. Where Windows terminals paste with Ctrl+V, it pastes. Ctrl+C interrupts when the child enables processed input/ISIG; Ctrl+D is EOF under Unix canonical input, Ctrl+Z is Unix suspend or Windows child-specific EOF, Ctrl+\\ is Unix quit, Ctrl+S/Q are child/TTY flow control. Crude forwards keys, never guesses Unix signals on Windows or kills unrelated processes. Raw/extended-keyboard children receive their negotiated key encoding. Only exact Shift+PgUp/PgDn/Home/End scroll local primary-screen history. |
| Cut | Ctrl+X | Text controls: cuts the selection, or the whole value when nothing is selected (masked fields refuse it). Source editor: cuts the selection, or the caret's whole line when nothing is selected; Ctrl+C then copies the line. Shift+Delete, Ctrl+Insert and Shift+Insert are cut, copy and paste there. |
| Drag selection | Drag over text; Ctrl+C or right-click → Copy selection | Releasing keeps the selection and never writes to the clipboard. Ctrl+C copies without clearing the selection. Opening or dismissing the menu also keeps the selection; choosing **Copy selection** dismisses the highlight without closing the reader or changing the text. The bottom-left strip confirms a successful clipboard write. Esc clears the selection first. A drag in a thinking pane stays in that pane, even when it scrolls past the pressed row. For painted text in labels and lists, a plain click follows the control's click rule, but dragging only selects its text. Buttons, tabs, trees and menu-style lists keep their pointer behavior. Text controls and the editor support double-click for words, triple-click for lines, and Shift+click to extend. Embedded terminals keep their own [copy shortcuts](in-app-terminals.md#terminal-capabilities). |
| Detail list or table | Click to select; click the focused selection or press Enter to open | There is no double-click deadline. Hover does not select. Right-click uses the row under the pointer without opening it. Menus and immediate choices still act on one click. See [collection rows](control-usage.md#collection-rows-details-vs-commands). |
| Advanced settings | Click or tap **Advanced**, Enter or Space to toggle. Right opens and Left closes. | Find opens **Advanced** and focuses the match. Folding keeps edits and shows validation errors. |
| Group Settings rows | Tap the left checkbox, press Space or Ctrl+click. Shift extends a range. Ctrl+A selects all results. | **Actions for N**, **…**, Shift+F10 or right-click opens the menu of the group. While a row is checked, a click on a row checks or unchecks it and opens nothing. Enter opens the row under the cursor. Esc, **Clear** or the last uncheck ends the group. A row action and a cancelled confirmation keep the checks. |
| Keyboard text selection | Shift+arrows / Home / End | Insertion-boundary semantics everywhere: at `abc` then caret then `def`, Shift+Left selects `c`, Shift+Right selects `d`, despite the block cursor covering `d`. Whole graphemes, stable anchor through reversal, plain Left/Right collapse to directional edge. Pointer hits retain their complete original source unit for backward drags; keyboard ranges never acquire pointer capture. |
| Name → value table (headers, variables) | Click a cell; Tab / Shift+Tab; Enter; Up/Down; Esc | A click opens the cell under the pointer with the caret there; the x removes its row and **+ Add header** starts a new one. Tab and Shift+Tab visit each cell with its text selected, then **Add header**, then leave the table. Enter moves to the next cell. Up/Down move between rows and leave at the ends. Esc cancels the open cell edit first and only then goes back. A row left empty disappears. Pasted `Name: value` lines become rows. A stored value shows masked; typing replaces it. |
| Text clipboard menu | Right-click on a text control | **Copy selection** copies the range. **Copy** (or **Copy all** when a range is selected) copies the whole value. **Cut** removes the selection, or the whole value if nothing is selected. In the composer, **Copy** and **Cut** act on the whole draft. In editable form fields, **Paste** works even if the terminal takes Ctrl+V. Masked fields allow Paste but not Copy or Cut. |
| Chat menu | Right-click in the transcript | Copy is always first: **Copy selection** with a selection, else **Copy last response**. **Read aloud** comes after the copy actions |
| Copy a prompt with attachments | Ctrl+C / Ctrl+X on a composer selection, or **Copy selection**, **Copy** or **Cut** from its menu; then paste | The clipboard gets the text with attachment labels. Pasting exactly that text into a composer of the same window brings the attachments back: the same attachment in the same session, an own copy in another session, with the new labels. The paste lands at the caret, holds Send until it completes, and never reuses an older copy for other text. |
| Paste | Bracketed paste primary (the terminal's own paste: Ctrl+V on Windows Terminal, Ctrl+Shift+V on Linux terminals, Cmd+V on macOS); Ctrl+V / Ctrl+Shift+V fallback | Routes to the focused control; launcher/tree paste never leaks into hidden chat input. Overlay text fields (find/replace, palette, tree prompt) take it through the same owner path as their keys. A Ctrl+V clipboard read re-enters through the exact control that asked (its composite sees it like a bracketed paste: searches run, forms track it) and is dropped if that owner is gone. Over SSH the terminal’s own Paste action supplies external text. If Ctrl+V reaches Crude without a Crude or tmux copy, a supported terminal can answer an explicit [text paste](text-input.md#clipboard). Windows Terminal image-only clipboard pastes arrive as empty bracketed pastes: only the chat composer asynchronously reads and attaches the clipboard image. Non-empty text remains exact; an empty paste without an image is a silent no-op, never a read of unrelated clipboard text. |
| Copy target | System clipboard; OSC 52 when unavailable | Copies from files, chat, fields and terminals use one ordered shell worker. When a desktop write is unavailable, Crude can still paste its last explicit copy inside the shell and sends that copy to the terminal with OSC 52. Use the terminal's own paste command for external text when Crude cannot read the system clipboard. |
| Large text paste | Substantial overflow, not a line count alone | Attach at 4 KiB; also at eight logical lines with at least 512 bytes of trimmed payload, or ten wrapped rows with at least 1 KiB of trimmed payload. Wrapped evaluation uses the real text column with a 40-column floor. Short prose/small lists stay literal even on a tiny grid. Terminal and image-first clipboard routes share the policy; the full Pasted text attachment loads off Update. Pending storage preserves paste order and blocks Send; owner/draft changes invalidate late insertion and failures never dump the payload. |

Clipboard images use binary `CreateRequest.Data` through local and connected
reference stores; `Content` is text, never a Base64 image transport. Inline and
chunked RPCs preserve original bytes. MIME/signature validation rejects encoded
text before publication. Faulty stored image evidence produces an exact exclusion
and warning while retaining the original message and good media, without editing
history. Permission, ownership and storage failures remain fail-closed.

## Main view panes

Current ownership, lifecycle and limits: [Main View Panes](main-view-panes.md).
Groups are recursive side-by-side/stacked leaves with independently selected
tabs. Agent and session identities move, never duplicate; a file may be shown
in any number of panes, one view per pane, all editing one document. Each client
remembers docked editor files and split layout per workspace and restores them
on return or restart. Header telemetry follows the focused group.

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Split right / down | Ctrl+Alt+L / Ctrl+Alt+D; `Ctrl+` splits right | A file is shown again in the new pane at the same caret and scroll; other tabs get an empty pane. Ctrl+Alt+Right/Down aliases may be intercepted by the OS |
| Split with chat / file | Tab menu **Split right with chat** / **Split right with file**; palette **Split Right with Chat** or **Split Down with Chat** | The last chat (or a new chat) / the last file (or the file picker) opens beside the tab |
| Open in / move to the pane on a side | Tab menu **Open in pane to the right**, **Move to pane to the right** (and below, to the left, above); palette | Open adds or selects a view of the file there; Move moves the tab. With no pane on that side, a new split is made |
| Go Back / Go Forward | Alt+Left / Alt+Right; mouse back / forward buttons; header ← → | Returns to the previous place (tab, caret, scroll). In Settings, Back goes up one level and stops at the category root. Both arrows always keep their place in the header; one that has no place to go is muted. A focused diff keeps Alt+Left/Right for previous/next file. |
| Previous / next pane | Alt+[ / Alt+] | Visual leaf order; remains available in compact presentation |
| Grow / shrink pane | Ctrl+Alt+= / Ctrl+Alt+- | Shared split sizing with minimum bounds |
| New Chat in Pane | Group +; Ctrl+Alt+N; Ctrl+T then N/+ | + stands at the right end of the tab bar, in one place, never beside the × of a tab. A right-click on it opens the same menu as the arrow beside it |
| Empty split actions | **New chat** / **Open file** / **Open a chat** / **Close pane**; N / O / R / C; Ctrl+W closes the empty split | Tab/Shift+Tab or arrow keys choose and Enter/Space activates; workspace home does not offer Close pane |
| Open a chat in an empty split | Type to filter; Tab switches between search and list; arrows choose; Enter or one click opens | The Chats list replaces the actions inside that split. Esc clears the filter first. Back or Esc with no filter returns to the actions. |
| Reorder tab | Drag tab along its own strip | Other tabs slide aside with a short ease-out; no split preview while the pointer stays on the strip; release moves only the order |
| Detach a tab | Drag to the top header, or outside Windows Terminal | The preview names a desktop window or a window in Crude. Only a confirmed handoff can close the original tab. Esc cancels the gesture. See [main panes](main-view-panes.md#ownership-and-identity). |
| Copy a file out | Drag a file outside Windows Terminal, or Alt+drag a file or file tab in Windows Terminal or Kitty with drag support | Offers the saved local file for copy only. A remote path never becomes a local desktop offer. Ctrl+click still selects rows. |
| Inspect a Markdown image | Click the image, then use the wheel or +/- | The existing image viewer opens the original. Dragging selects instead. |
| Move tab | Drag tab off its strip to a body center or another group's strip | Off its strip the tab becomes the shared drag ghost at the pointer, which states the drop (**Move tab here**, **Split right**, **Drop on a pane**). Existing identity moves; strip drop inserts before hit tab or appends; empty source collapses |
| Edge split preview | Drag to left/right/top/bottom body edge | The exact resulting area is tinted with ColorHover and outlined in the accent color until release; the ghost names the split. Esc or release outside a valid target cancels; floating windows are not drop targets |
| Divider resize | Drag a pane separator, or click it and press the arrow keys | Host capture keeps the drag active outside the separator. When a narrow window hides a side-by-side layout, widening it restores the split. |
| Split/move/merge/open/new/resize/focus/close | Shortcuts above; tab context menu for split/move/merge | Registry-backed operations retain modal and terminal input ownership |
| Too-small terminal | Automatic compact layout | Preserves the recursive tree and selection; shows focused group only, restores all groups on enlargement |
| Phone navigation (touch) | **Menu**, or swipe right; tap a row; tap the darkened workspace, Esc or swipe left to close | The drawer slides in from the left over a darkened workspace and lists the same places as the desktop rail overflow, plus Terminal, Git, Command Palette, Errand and Settings. On a navigator, **Back** is on the left and **Menu** on the right. Closing never presses what lies behind. Dock icons and labels share a target. Files, Chats, More and any file actions share the width evenly. |
| Composer (touch) | Tap the message field. Tap **Send** or **Stop** inside it. | The button acts only on the draft or run it showed. A tap beside it stays in the text. |
| On-screen keyboard (touch) | Tap into a file, the composer, a terminal or a text field | Crude asks the browser for the keyboard when the focus moves into text and puts it away when the focus leaves text. A rendered Markdown document takes no text, so its keyboard stays down. The key bar shows while the keyboard is up. |
| Menus (touch) | Tap **More**, hold for a context menu | Every row is two lines tall; a press on either line chooses it. On a phone, a view that opens in a window on a desktop fills the screen instead. |
| Close agent tab | Tab × / close action | Hides the tab in this window. Only an [unused new agent](main-view-panes.md#closing-an-agent-tab) ends automatically. Minimize and Terminate remain separate actions. |
| Close tabs in a pane | Right-click a tab or its row in Chats, then use **Tabs** | **Close this tab**, **Close other tabs**, **Close all tabs**, **Close tabs to the left** and **Close tabs to the right** stand in this order in the first level. Other/all/left/right includes agents and other closable tab types. **File → Close saved files** closes only unchanged named files, images and 3D models. Relative actions use the clicked tab's position. Cancel stops the remaining closes |
| Markdown, Typst or SVG file | File tree, Open File or a file link; left tool strip, Alt+V or the palette's Markdown commands switch Preview / Side by side / Source | Edit Markdown and Typst directly in Preview. In Side by side, click the pane to edit. Ctrl+click opens a link. SVG Preview uses image zoom, Fit and pan. Ctrl+S saves the source. Wheel and drag over the drawing control only its view. |
| Inline drawing in live Markdown or Typst | Click and release to edit. Drag to select. Shift+click extends the selection. | A press keeps the drawing in place until release. Selection includes the whole drawing. A click opens only that part. Esc leaves editing before Back. |
| Live Markdown | [Formatting strip and shortcuts](editor.md#markdown-typst-and-svg-files); click **Edit source** or the diagram body for Mermaid | Format the selection or current text. Ctrl+Z undoes the command. Enter continues a list or leaves one empty level. Tab moves between cells and adds a row after the last cell. Alt+Shift+R adds a row below. Alt+Shift+J adds a column after the current cell. Esc ends editing before Back. |
| Image file viewer | File tree or Open File in Pane; wheel or `+`/`-` zoom, `0` fits, arrows / drag pan, Shift+wheel pans sideways, Esc or Ctrl+W closes | Mouse zoom keeps the source point under the pointer where bounds permit. Read-only PNG, JPEG, GIF first frame, WebP and BMP tabs; SVG remains source. Independent pane views use Kitty or Sixel pixels when supported and a cell preview otherwise. Close and reopen to read external file changes. |

| 3D model view | File tree, Go to File or Open File in Pane opens an OBJ, STL, PLY, OFF, glTF, GLB, 3MF, PCD, LAS, XYZ or PTS file; see [3D model view](#3d-model-view) | Read-only. Each pane view has its own camera. Kitty or Sixel pixels when supported, a cell preview otherwise. A change to the file in the project folder reloads the model and keeps the camera; see [3D model files](main-view-panes.md#3d-model-files). |
| PDF view | File tree, Go to File or Open File in Pane opens a `.pdf` file; see [PDF view](#pdf-view) | Read-only. Each pane view has its own place and zoom. Kitty or Sixel pixels when supported. Text terminals show wrapped text or a half-block image. A change to the file in the project folder reopens it at the same place; see [PDF files](main-view-panes.md#pdf-files). |
| Notebook view | File tree, Go to File or Open File in Pane opens an `.ipynb` file; see [Notebook view](#notebook-view) | An editor tab that shows cells. Alt+V shows the JSON source and again the cells. Cell changes are editor edits, so Undo and Save work as in every file. Kernels run in the core. |

### 3D model view

The view takes the keys while its tab is focused. Shell chords (tab
switching, palette, Ctrl+W, quit) work as in every tab.

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Turn the view | Drag; arrows or H, J, K, L | The model follows the pointer in every direction, also over its top and bottom, without a limit. One arrow step turns 15 degrees. A drag across the shorter side of the view turns half a circle |
| Turn the picture | Ctrl+drag around the middle; `,` and `.` | Turns the picture as a wheel turns. With a finger, small circles do the same |
| Move the view | Right-drag, middle-drag or Shift+drag; Shift+arrows | A right press on the view opens no context menu; on the toolbar it keeps its menu. Host capture keeps any drag active outside the pane until release |
| Zoom | Wheel at the pointer; `+`/`=` and `-`/`_`; toolbar Zoom in / Zoom out | The point under the pointer stays in place |
| Reset the view | `0` or R; toolbar Reset view | Returns to the first view of the model, or of the new model after a reload |
| Change the style | W; toolbar Change style | Solid, solid with edges, wireframe |
| Show or hide the axes | A | |
| Tool strip | Tab / Shift+Tab move along the buttons; Enter or Space presses | View keys still work while a button has focus |
| Close | Esc or Ctrl+W | Closes the tab, as Esc closes an image tab |

### PDF view

The view takes the keys while its tab is focused. Shell chords (tab
switching, palette, Ctrl+W, quit) work as in every tab.

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Scroll | Wheel; arrows or H, J, K, L; Ctrl+D / Ctrl+U half a screen; Page Down, Space / Page Up, Shift+Space a screen | Shift+wheel scrolls sideways. Short vertical steps glide on Kitty and direct Windows Terminal with Sixel rectangle copying. Other Sixel terminals jump directly. |
| Start, end | Home or G; End or Shift+G | |
| Next or previous page | `]` / `[`; Ctrl+Page Down / Ctrl+Page Up; strip arrows | |
| Text or page image | T; strip Text | The text view wraps the current page. Scans without text stay in image mode. Zoom and Fit show the page image. |
| Reload | R or F5; strip Reload | Read the file again, including after a failed open |
| Go to page | `:`, Ctrl+G or a digit, or click the page in the header; then a page number or label and Enter | Esc cancels. A page that does not exist says so |
| Zoom | Ctrl+wheel at the pointer; `+`/`=` and `-`/`_`; strip Zoom in / Zoom out | `0` shows the actual size. The point under the pointer stays in place |
| Fit | W fits the width (also the strip); F fits the page | |
| Find | Ctrl+F or `/`; strip Find | Typing searches at once. Enter / Shift+Enter or F3 / Shift+F3 step; Alt+C match case, Alt+W whole word, Alt+R regular expression; Esc clears the find. The row also has previous, submit and close controls |
| Select and copy | Drag from text; double-click a word; triple-click a line; Ctrl+A the page; Ctrl+C or Ctrl+Y copies | Drag past any edge to scroll. Both drag directions copy in document order. Esc clears the selection |
| Ask Crude | Ctrl+K or strip **Ask Crude**; **Explain** and **Solve on the page** in Annotations | Asks about the selected text. Without a selection, drag over a part, or click two opposite corners. Enter takes all that shows. Esc cancels. The chat opens beside the page. |
| Annotations | A or Annotations | Search, revisit, edit, move or delete marks. Ctrl+Z undoes a change. Ctrl+Shift+Z redoes it. The original PDF stays read-only. |
| Bookmark | B or Bookmark page | Toggle a page bookmark. Rename it in Annotations. |
| Highlight | M or Highlight selection | Mark a selection in text or page mode. Selection and Find remain independent. |
| Draw | D or Draw; P pen, H marker, L line, A arrow, R box, O ellipse, E eraser; 1 to 7 color; S width | Drag on the page. A marker that starts on words highlights them. Scroll and zoom keys still work, but P, H, L, A, O and digits choose tools. Tab moves along the palette. Ctrl+K asks about what you drew around. Esc drops the stroke in progress, then closes the palette. A narrow view keeps the shapes, colors and widths behind one button each; it opens them above the bar and a choice closes them. |
| Fingers | One finger moves the pages, two zoom at the place between them, a long press selects a word | With the pen out, or while you mark a part for Ask Crude, one finger draws at its exact place and two fingers move and zoom. A second finger drops a stroke in progress. |
| Drawing | Draw it, or ask an agent for it | Click it to go to, rename, move, delete or ask about it. Drag over it to pan. Ctrl+Z undoes one stroke, or all the changes of one agent request. |
| Agent at work | Click the note over the page or in the footer | Goes to the place where the agent works. The pages also follow the agent when you have not used the view for five seconds. |
| Comment or text box | C or X, or use Annotations | Click a page or press Enter to place the note. Type and press Enter to save. Esc cancels. A comment on selected text uses the selection. |
| Pan | Drag a margin, figure or scan. **P** or **Drag to pan** lets you drag anywhere, even over text and links. | **P** or Esc leaves Pan. Alt+drag, right-drag and middle-drag also pan. A right press with selected text offers Copy selection. Zoom past Fit width to move sideways. |
| Check figure colors | **I** or **Show original colors** | Compare the printed page with the dark view. Press **I** again to return. Keeps the same position, zoom and selection. Only affects this pane. |
| Follow a link | Click | An internal link scrolls to its place; a web link opens with the shell's link policy |
| Contents | O; strip Contents | Up/Down or J/K select, Enter or a click opens, Esc closes. Drag the panel edge to change its width. "This PDF has no contents" when it has no outline |
| Password | Type it in the row above the page, then Enter | Shown as dots |
| Scrollbar | Click or drag | |
| Tool strip | Tab / Shift+Tab move along the buttons; Enter or Space presses | View keys still work while a button has focus |
| Close | Esc or Ctrl+W | Esc first clears a selection |

### Notebook view

The view takes the keys while its tab shows the cells. Ctrl+S saves and
Alt+V shows the JSON source in both modes; other shell chords work in
command mode.

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Select a cell | Up/Down or K/J; Home/End or G/Shift+G; PgUp/PgDn; click | Command mode |
| Edit the cell | Enter; double-click | Edit mode uses the file editor inline. Esc goes back to command mode |
| Run | Shift+Enter runs and selects the next cell; Ctrl+Enter runs and stays; Alt+Enter runs and adds a cell below; a click on the count of a code cell runs that cell, or stops it while it runs | Both modes. A phone has Run at the end of the row above the cell. Shift+Enter on the last cell adds a code cell. The first run starts the kernel. Where the terminal sends Shift+Enter as a plain Enter (tmux, legacy terminals), Alt+Enter or Ctrl+J runs and selects the next cell (`ui.RunCellChord`) |
| Complete code | Tab | After a word the kernel gives completions. Otherwise Tab uses the editor indentation settings |
| Split the cell | Ctrl+Shift+- | Edit mode, at the cursor |
| Add a cell | A above; B below | Commands also adds a code or Markdown cell below |
| Delete and undo delete | Press D twice; Z | Z restores the last deleted cells, up to 64 |
| Cut, copy, paste | X; C or Ctrl+C; V below, Shift+V above | |
| Cell type | M Markdown; Y code; R raw | |
| Move or merge | Shift+Up/Down or Shift+K/Shift+J; Shift+M merges with the cell below | |
| Outputs | O shows or hides; Shift+O clears | The cell menu has Copy output and Open output as text for the full text. Commands has Clear all outputs |
| Cell input | Shift+H hides or shows the selected cell's input | Edit mode shows the input again |
| Line numbers | L shows or hides the line numbers of all code cells | Also in the editor |
| Commands | P, the toolbar Commands button, a right click or a long press opens the menu of the cell; Enter or click runs a row; Esc closes | Run, edit, add, change, move, cut and copy the cell; run all, all above or all below; Restart kernel, then all cells; kernel and output commands. A restart asks in the shared dialog |
| Link in an output | Click | Opens the web page or file |
| Kernel | Press I twice to interrupt. Press 0 twice to restart after confirmation; toolbar Kernel or P → Kernel → Choose kernel opens the picker | Installed kernels, environment folder, masked Jupyter server URL, setup with Errand, refresh and shutdown |
| 3D figure | F focuses the selected cell's figure; Esc gives the keys back | The figure has the [3D model view](#3d-model-view) keys |
| Ask Crude | Ctrl+K or Commands → Ask Crude | Attach the cell or selected source text, not the JSON |
| Input prompt | Type the answer and press Enter or Send | A new prompt scrolls into view, even after long output. Passwords stay masked. |
| Leave | Esc in command mode | Goes back as in every tab |

Main chats retain independent projections, including per-main-agent inline
subpane embedding. A session family has one composer/deck owner even with root
and child visible together. Focus aliases are bindings to the authoritative
group, not shadow state. Settings outside-click Ignore policy remains unchanged.
Main-resource floating pop-out/composition remains deferred. Git and local
read-only comparisons participate in the main groups; their aligned split reader
and immutable snapshot lifetime are documented in Main View Panes.

## Chat and Workspace

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Inspect active plan | Hover the chat activity line | Passive, exact-pane WindowFrame reader with complete steps and native scrolling. Moving into it keeps it open; dragging over its text selects and copies it on release, and a click enables keyboard navigation/Ctrl+C for the whole plan. Leave/Esc/outside, a modal, hidden owner or completed plan dismiss it. No composer/draft/session switch. |
| Jump to latest chat | Centered `↓ Latest` above activity while scrolled up; existing End with empty composer | Uses the existing reserved gap, never adds transcript height. Reaches the actual virtualized tail and re-arms stream following for that pane only. |
| Find in chat | Ctrl+F; Enter, Down or F3 next; Shift+Enter, Up or Shift+F3 previous; Esc closes | The [Find strip](#find-in-a-document) above the transcript, with the `Aa ab .*` filters, `↑ ↓` and the `N of M` counter. It searches the lines the chat paints, ignoring case, so a phrase that wraps still matches. Every match is marked; the selected one uses the accent and the others the secondary accent. The match nearest the view is chosen first. A match already in view does not move the transcript; any other lands in the middle with context and stops following new messages. Esc closes without touching the draft, and the text comes back on the next Ctrl+F. Each chat tab or window searches its own conversation. |
| Composer growth/scroll | Automatic one-to-six text-row viewport; wheel or cursor navigation | The composer can use a third of the available pane height, or half while the slash list is open without a session deck. Excess draft text scrolls internally; a quiet `↑↓ first–last/total` range appears beside its rule when it fits. Wheel browsing survives repaint, hit testing uses the painted offset, and navigation/edits reveal the caret. Typing/restoring/resizing never converts the draft to an attachment or trims content. |
| Browse prompt history | Up / Down at composer boundaries | The prompts of this project. Prefix-filtered recall preserves text and attachment snapshots; Down past the newest match restores the original draft. File I/O runs outside Update, with session and input-generation checks. |
| Plan, goal and scheduled-loop status | `/plan`, `/goal`, `/loop`; Goal/Loop header labels | Plan changes apply to the next turn. Goal/Loop open the shared read-only, scrollable session snapshot with full text and commands; Esc closes, and session switches close the old owner's reader without consuming drafts. Goals and loops reject attached inputs while retaining the draft. |
| Slash suggestions | Type `/` at the start of a word anywhere in the draft. Click or Enter to choose. Up/Down and wheel browse. Esc closes the list. Tab completes a command line or runs a command inside a prompt. In every draft, the list opens for the same matches: name prefixes first, then description matches. Only the visible list can run a description match. | Pointer and keyboard consume the exact selected item through the same input owner and open the actual destination. A command inside a prompt removes only its name; the prompt, attachments and undo stay. Paths stay prose. An unknown name alone stays in the draft for correction. Release, non-left clicks, padding and empty rows never activate. |
| Agent questions | One choice: click/Enter/Space chooses and goes to the next step. Several choices: click/Space marks, Enter goes on. Down from the last choice, a click, or typing on a choice enters the own-answer write-in; Up on its first line returns. Down on its last line moves to the actions. Up returns to the write-in. Arrows stop at the outer edges. The write-in is the composer itself (attachments, chips, large-paste promotion, Ctrl+V images, Ctrl+P Attach files): Enter next, newline chord breaks the line. Tab visits write-in/actions. In review, Down after the last answer focuses Back. Right selects Submit. Enter activates the focused button. Up from the top button row returns to the answers. The wheel, PgUp/PgDn, Home/End read | Question text, multiline options and the final review wrap inside one bounded VirtualList with a native scrollbar. The write-in starts on the row after the last choice and shows its mark; it also owns the empty rows under it, so a click anywhere there focuses it. Text chooses it and clearing the text releases it. Actions stay pinned; long write-ins scroll internally; the deck keeps its height while one request is answered. Short grids hide the question rail before starving the reader; Esc climbs to actions there before cancelling. The rail numbers questions only; review is reached through the pinned **Review answers** action, and the hint sits at the far end of that button row. Last-answer activation always opens Review answers, never sends. Review shows every complete question and answer, allows correction, ends with one blank row so the tail never glues to the viewport edge, and exposes the only **Submit** button (no modified-Enter caption). A human may skip any question: Next never blocks, Submit stays live, and the model receives `(no answer)` for it. |
| Open question | An agent asks and goes on | The question opens above the composer. You can send other messages while it waits. The question icon beside **Stop** puts it aside with what you wrote, and shows it again. Your answer is your next message in the chat: a running agent reads it at its next step, and an idle agent starts again. Cancel closes the question and tells the agent that there is no answer. The question stays after the turn, after Stop and after a restart of Crude. |
| Navigate while answering | Ordinary panel/sidebar/tab/editor/terminal controls | Approvals, and questions that the agent waits at, block continuation and ordinary composer Send, not the IDE. Select another deck tab without answering the pending prompt. Confirming `/yolo` lets the session recheck and resume waiting tool permissions. It never answers questions or bypasses required human consent. Deliberate focus moves keys to the selected surface; panel Hide/switch/resize and agent minimize/restore retain exact answers and composer state. Returning restores the same request and review. True modal decisions (dirty close, YOLO) keep their shielding. |
| Search prompt history | `/history` | Searchable single-line summaries show time, prompt preview, and attachment count. Click or Enter expands full text and attachment details; **Use in composer** restores without sending. Missing media fails closed and leaves the draft intact. |
| Turn capabilities off/on for a session | `/skills`, `/mcps` | Separate Skills and MCP servers views. Switch click or Space toggles for the selected session and all its agents. Click a card body or press Enter to expand its details. Esc closes. These controls preserve the draft and never start MCP or grant access. **Install & manage** opens Settings. |
| Reference a skill or an MCP server | Type `@` at a word boundary in the composer | The input keeps focus. Up and Down browse; Enter, Tab or a click insert the exact chip without sending. Esc closes without editing. No-match Enter does not send. Open the chip to see its registration in Settings. |
| Open attachment | Click its composer chip, posted transcript span or linked history attachment | A code reference goes to its exact source in Crude. Other attachments follow **Settings → General → Attachments → Open attachments in**, unless the menu names a destination. **Open in editor** or **Open in image viewer** reuses a named file's existing tab, even in a hidden or floating pane. A captured attachment with no source opens in its viewer. Exact IDs and spans survive hydration; missing identity is unavailable, prose is not a link, and selection/drag wins over opening. See [composer attachments](text-input.md#composer). |
| Edit pasted text in the draft | Attachment menu **Open in → Open in editor**; ordinary click when **Open attachments in** is **Crude** | The paste opens in a normal editor tab. Crude reuses that tab if it is open. The editor owns the draft, Undo, Save and disk conflicts. The composer does not change or send. A sent or saved snapshot without a source opens as an editable unnamed copy; edits never change the snapshot. |
| Reveal attachment | Attachment context menu **Open in → Show in file manager** | Windows Explorer selection, macOS Finder reveal, or the containing folder in the Linux file manager. Paths are arguments, never shell commands. |
| Remove attachment | Separate three-cell `x` target on the chip | Detaches tokens from the draft without deleting references owned by sent messages. Overflow and wheel navigation keep hidden chips reachable. |
| Session account / model | `/settings` | Account labels only, no template groups. Model discovery uses that account's resolved connection and cannot update another session's deck. |
| Compact context and queue input | `/compact`, then Enter in the composer | Both connected shells show **/compact · Waiting** with a blinking dot during the current step, then the same row shows progress. Prompts run in order after successful compaction. Only the submitting shell's unchanged draft is consumed. Stop of a session compaction cancels extraction and all waiting messages. Each remains **Cancelled** in chat after reopen. Closing without Stop preserves the queue for passive resume. |
| Continue unfinished run | Automatic transport/DNS cooldown; inline **(Retry now)**; retained `/retry`, context **Continue run** | Transient failures continue without human polling. Retry now shortens the exact incident/generation's cooldown; no draft consumption, silent tab switch or historical tool replay. Needs attention is an owned pause, not completion. Passive restart remains explicit. Sending a new message to a parked main agent continues past the failure: the incident settles as **continued with your message** and the message runs as the next turn; no `/retry` is needed. |
| Recovery disclosure | Compact header/chevron or ordinary chat disclosure shortcut | Expands the actual full reason/remediation; clock updates change only the red square/countdown header. Drag selection/copy takes precedence over disclosure and Retry now. Settled incidents have no retry target. |
| Network controls | Application Settings > Network (rail's last group); recovery row **Network settings** | Connection / Proxy / Certificates share application authority. Workspace values are read-only. Changes validate off the UI thread and keep the edited values if validation or persistence fails. |
| Session default agent | `/settings` > Default agent | Pick Main Agent, a built-in role, or an enabled named agent for future root turns. Selection alone does not pin its account/model; only explicit session edits override the live definition. Switching choices retains other root settings; disabled/removed selections require repair. |
| Agent speed and named-agent settings | `/settings` > agent; Application/Workspace Settings > Agents | Built-in and named agents are listed from the current catalog. Speed is beside the model controls and inherits until explicitly edited. Session edits target the exact role or named profile; root requests and newly launched children use the chosen tier when supported. Fast may cost more. |
| Auto Review Agent | Application/Workspace Settings > Agents | Use Errand’s workspace account and model or select a separate connection. Edit bounded extra restrictions, and configure thinking, response format, timeout, retries, token growth/ceiling, denied/unresolved behavior, and request/recovery bounds on the Review tab. There is no review-count cap. Every exact non-hard-blocked call, including unknown commands, can be reviewed. Each root and child has an independent reviewer lifecycle. YOLO bypasses the owning session tree only. Unresolved can ask or safely deny for unattended continuation, never approve. Security > Auto Review Policy is a synchronized view of the same persisted policy. |
| Permission Auto Review choice | `Auto Review…` (`r`) on a tool confirmation | Shown only while the Auto Review Agent is off and the request is not hard-blocked; it comes last so Allow / Always allow / Deny keep their positions. It answers nothing: the request stays pending and the shell opens Application Settings › Agents › Auto Review Agent, where the user turns it on with an account and model. The modal and docked prompts build their buttons from one `confirmation.Choices` list, decided each time the request is shown, so a waiting request drops the choice once Auto Review is on. The pending request keeps its existing lifecycle. Ordinary Settings browsing does not make the shell modal. Turning Auto Review on reviews the waiting requests and later ones. It is not YOLO: the reviewer still asks or denies when unsure, and hard blocks stay enforced. |
| Permission completion | Allow / Deny / Always / cancel | An accepted decision clears that exact owner's pending approval in the same frame as the deck/modal closes. Deny rejects the operation, not the turn; command and file paths publish correlated completion before their rejected tool result, so subsequent frames/tab switches cannot revive “Needs approval”. A late completion cannot clear a newer request. Esc asks before stopping. Cancelling Stop preserves the approval and does not send a denial. Completion never clears or rewrites composer text, attachment references, selection, undo state, or history position; only explicit send/clear actions consume a draft. |
| Agent prompt presentation | An agent asks a question or requests permission | A visible family's request opens in its retained deck at once, also while the user types, without moving the caret or keyboard focus. A drag finishes before the layout changes. If another panel in that deck has focus, the new request appears as an attention-marked tab without displacing it. Enter in the composer or a click moves focus to the request: while an approval waits the composer cannot send, and with an open question only an empty composer goes to it. A background family uses the FIFO modal without switching tabs or sessions; it takes focus, so it still waits for an input pause on every surface, including the editor, composer, terminal, search, and Settings. Automatic session decisions (plan and goal offers) follow the deck rule. Permission choices accept keys only after the user focuses the buttons. Owner/subtree termination removes its active and queued requests. |
| Breadcrumb navigation | Click an individual ancestor label | Settings editors retain discard confirmation; session settings retain staged role edits. File-tree ancestors reveal their row, and file-picker ancestors navigate directories. Separators do not navigate. |
| Browse Settings | Gear, **Ctrl+,**, palette, or `settings.open` | By default each category has a tab. On narrow screens **Categories** returns to the navigator. In **Window** mode, search or choose a category on the left. The scope switch stays below the category search. Change Application or Workspace in the sidebar or window. Preferences apply as you edit. |
| Find a setting | **Find**, Ctrl+F or the field menu | Search the active form. Enter or tap to focus a match. Esc or Back returns to the form. Text inputs keep their clipboard menu. |
| Add a computer | Remote → **Add a computer** | Paste a complete pairing link to start. For a plain address, choose **Pair** and compare the four pictures. Closing the window or leaving the page stops an unfinished request and keeps the link. |
| Pair a phone | Remote → **Pair a device** | Scan the code or copy the link. Check all four pictures before you accept. Use **Cancel** to stop. Both Remote actions open a window on wide screens and a page on narrow screens and phones. [Pairing](network.md#client-connection-manager) explains ownership and expiry. |
| Pair a device | Remote access → Access → **Pair a device** | Copy the link or scan the code. Back, the parent breadcrumb and Esc return to Access without extending or stopping pairing. Return with **Resume pairing** or **Answer the device**. Each new comparison starts on no button: Enter does nothing, and Tab goes to **They match**. **Stop pairing** on Access closes the window. |
| Move Settings | Tab placement menu or drag; bottom-panel placement buttons | The same Settings page, draft, filter and pending save move together. |
| Close Settings | Tab ×, pane window ×, bottom-panel Close, Ctrl+W or Esc in the Settings window | Close the page, or all pages in the dedicated Settings window. The last page returns the sidebar to the previous tool and visibility. Only unfinished item editors ask for a discard decision. Esc goes back within a detail or clears the category search first. From the compact category list it returns to the form. Otherwise an unhandled Esc closes the Settings window. |
| File-tree search and deep folders | Type while the tree is focused, or click its search field | Both paths edit the same retained filter and request the async path projection. Backspace on the final letter clears it; late results cannot restore the query. Search keeps matches under their real, expandable parent rows. A matching folder does not include unrelated children. On narrow trees, shared offscreen ancestry is compacted into a clickable breadcrumb; when visible rows reach another root branch, the normal top-row breadcrumb stays while absolute guides return. Narrow breadcrumbs keep the nearest folders visible. |
| Workspace panel | Footer **Workspace**; **More → Workspace** on a phone | Notices, Jobs, Tools, Overview, Chats, Board, Memory, Local History, Storage. The MCP, Jobs and Notices icons on the right open Tools, Jobs and Notices. Press the active icon again to close Workspace in its dock, tab or window. A different icon switches pages in place. Without that bar the footer has their counts, which open the same pages. The footer toggles the panel where it is placed and opens it on Notices. Agent usage opens the selected agent’s details on Chats. Tab walks the strip and the page controls in reading order, including in a main tab or window. Each page keeps its own search, selection and scroll during refresh. |
| Workspace row selection | Notices, Chats, Board, Memory and Local History | Space, Ctrl+click or **Select** starts a group and shows the selection count. Click `[-]` to select all results. Click `[+]` to clear them and hide the count. Click a row or its checkbox to include or exclude it; nothing opens while a row is checked, and Enter opens the row under the cursor. Shift extends the selection. Ctrl+A selects all results. Use the actions beside the filter or open **Actions** on a narrow panel. Esc, **Clear** or **Deselect all** removes the checks, not the resources. |
| Open unsaved documents | Workspace panel header: **Unsaved documents (N)** | Appears on every page while the workspace has unsaved changes. Opens all dirty documents, including unnamed buffers and those without a tab. Save on an unnamed buffer opens Save File. |
| Chats page | Workspace panel | The **Chats** tab adds prompt counts and cost, including subagents. Overview and Storage count chats. Click a row or press Enter to open details. Back keeps the selection and checks. |
| Local History | Palette **Local History**; file tree **Show Local History of this item**; chat **Review** on the activity line for one turn, **Review this turn** on an earlier prompt, or **Preview Bisi's changes** for all of Bisi's edits | The Local History page of the Workspace panel. Up/Down select a point and show its files; Enter opens the diff on a narrow panel and Esc returns; `[` / `]` hide the list or the diff; Ctrl+R reads again. **All changes ▾** switches to one agent's edits. Undo changes… and Restore to here… open Restore preview. |
| Restore preview | Undo changes…, Restore to here…, `/undo`, chat Undo, Undo this restore | Space ticks the selected file, E replaces a file that changed later, Tab moves list → diff → actions, Esc cancels. Restore applies; Cancel is focused. |
| Storage cleanup | Workspace panel **Storage** | **Remove…** (temporary files of closed agents), **Clean up…** (Local History retention) and **Remove finished…** (worktrees without unsaved work) each open a warning confirmation with Cancel focused. The result line names what was removed, freed and kept. |
| Stop an agent | **Stop** on the activity line, compact primary action or **Stop agent** | Ask about this exact run unless confirmation was turned off. Keep the draft. |
| Background jobs | Session deck, **Workspace → Jobs**, running count or **Background Jobs** in the palette | In the full chat view the session table opens automatically. In the compact view, select the jobs icon beside **Stop** to open or close it. Choose the count to see jobs from all sessions without reading Notices. Use arrows, Tab, Page Up/Down or the wheel to reach other rows. |
| Stop a background job | Its Stop button or compact Stop icon | Only running rows offer Stop. Click, Enter or Space stops the exact process or activation. Up/Down and Tab move between controls; Esc returns to the composer. The owner, handle, start time and process or task identity must still match. Other jobs and the session remain alive. |

Submitting text captures an immutable input identity and returns an off-UI
admission command. Only its exact session, agent, owner epoch, turn generation,
draft revision and workspace receipt can consume that submitted draft. Text,
references, cursor, selection, scroll and undo/edit ABA changes all invalidate
that consumption. A floating composer cannot consume the separate shell draft
or close a changed/reopened composer. Duplicate acknowledgement repeats neither
chat nor prompt-history effects.

Stop preserves the admitted original once in immediate chat and durable future
context without returning it to the composer. A newer unsubmitted draft remains
byte-for-byte and interaction-state intact. Rejected steering creates no human
chat row or accepted history. Exact-owner late semantic stream/tool evidence is
retained while stopping and after terminal acknowledgement, but never reactivates
animation; only a genuinely new runtime generation can start new work.
Ordinary stopped boundaries and cancelled recovery notices remain durable but
have no transcript rows or height; the fixed strip says only `Stopped`. Authentic
recovery actions and interrupted tool evidence are not hidden.

Prompt history owns content-addressed media beside `history.json` with
owner-only permissions. Multimodal entries never merge by text similarity.
Restoration imports fresh session references and rewrites only the recorded
chip spans; literal bracketed prose is not treated as an attachment. Imported
media is session-owned, so pruning the bounded history cannot break a resumed
session. Individual binary reads are limited to 64 MiB. Capture failures are
reported and marked unavailable rather than silently recalling text-only
versions. Application shutdown flushes pending history before closing sessions.
After terminal exit, idempotent UI teardown flushes private composer drafts and
accepted editor commands, retains unresolved editor recovery, and closes client
views/collectors. Connected project and lazy document watchers belong to the
retained core, not shells. Local/test adapters still close their UI-owned watchers.
Shell detach never closes shared sessions, LSP servers or PTYs.

Composer ownership changes at session activation, never during rendering. The
destination reference store is bound before recalled attachment IDs are installed,
including text-only recalls that must not capture same-named media. Warm sessions
retain the complete editor (text, attachment selection, cursor, selection, undo and
history navigation); cold drafts load off Update with activation/revision fences.
A recall intent outranks an earlier disk load, and pointer edits invalidate a late
recall just like keyboard edits. An unmodified loading projection must not save
an empty draft over unread persisted content. Teardown flushes inactive queued
drafts too. Stale paste completions never consume another session's pending paste
or release its Send barrier merely because numeric paste IDs coincide.

Regression journeys cover mixed image/text/file/MCP references, exact image bytes
reaching a local provider after Up → edit → Enter, literal-label collisions,
missing media, session switching with undo, cold-load races, failed saves, and
opposite completion orders for two sessions' pending pastes. Existing text editing,
capability selection, clipboard and attachment suites remain required gates.

Windows background-command termination uses the retained Job Object for both
pipe and ConPTY commands; normal completion cleans descendants before waiting
for inherited output pipes. Native acceptance remains a Windows-machine check:
`go test ./workspace/commandrun -run 'TestWindows(KillRef|CompletedCommand|InteractiveCommands)|TestKillRef|TestSettledCommand' -count=1`.
These tests do not skip missing/broken process ownership: failures include
`TODO(Windows)` and the exact ownership, child-cleanup, unrelated-process or
ConPTY behavior to investigate. Linux cross-compilation is not a native pass.

## Find in a document

Ctrl+F opens one strip in every document: code, Markdown, notebook, PDF, Git
review, comparison, large file and chat. It docks at the top of the pane, below
the tabs, and the document moves down below it. No match hides behind it, and
nothing floats over the text. Ctrl+H adds the Replace row where the text can
change. Opening Replace moves nothing in the first row.

| Action | Binding / control |
|--------|-------------------|
| Next, previous match | Enter or F3, Shift+Enter or Shift+F3, the two chevrons |
| Letter case, whole words, pattern | `Aa` Alt+C, `ab` Alt+W, `.*` Alt+R |
| Show or hide Replace | Ctrl+H and Ctrl+F, or the replace icon |
| Move between the two texts | Tab |
| Replace, replace all | Enter in the second text, Ctrl+Alt+Enter, or the buttons |
| Clear the text | × at its end |
| Close | Esc or × at the end of the strip |

A press in the document keeps the strip open. The strip closes with its
document. A phone shows it as a touch bar below the app bar.

## Editor context

Dirty state means an exact byte difference from the accepted disk savepoint,
not a different revision number. Manual reversal, undo/redo, and an in-flight
save acknowledgement all use the same immutable piece-span checkpoint. Restoring
saved bytes cancels pending autosave deadlines and closes without a save prompt.

The Git gutter uses an immutable HEAD baseline plus an exact incremental live
diff. Additions, modifications and deletion boundaries update on the edit, as
do change inspection and next/previous-change navigation. There is no speculative
local marker or separate settled representation. Background refreshes of the
same HEAD update metadata without replacing live hunks; branch/HEAD changes
establish a new baseline. Shared views and grouped undo beyond the edit-log
window derive from current bytes, not replayed change guesses.

| Action | Binding | Notes |
|--------|---------|-------|
| Undo / redo | Ctrl+Z / Ctrl+Y or Ctrl+Shift+Z | Atomic editing commands, adjacent typing groups; exact bytes and private caret/selection where valid. Pending shared history preserves every gesture and subsequent input order |
| Drag to scroll | Hold text/word/line selection at a viewport edge | Repeats with a stationary pointer in both axes; whole-line gutter drag works too. Release stops immediately and retains editable selection. Cancel, tab unmount, resize, terminal blur and modal takeover stop stale repeats |
| Move line/selection | Alt+Up / Alt+Down | One undo step each |
| Select next / all occurrences | Alt+N / Alt+F3; Editor actions | Next first selects the current word. Literal source matches become private ranges, bounded to 256. Overflow leaves the previous selection unchanged. |
| Add caret above / below | Ctrl+Alt+Shift+Up/Down; Editor actions | Adds at the same source column, snapped to a whole character. Existing Split shortcuts keep their bindings. |
| Minimap | Editor Settings, then click or drag the miniature | Uses the editor scrollbar and pointer capture. Moves the viewport, not the caret or selection. Typing and author Undo reveal the original caret. Narrow panes hide the miniature without changing the preference. |
| Multiple carets / rectangle | Alt-click / Alt-drag in source | Click toggles one caret. Drag selects source columns over visible rows; empty ranges remain carets. Shift belongs to terminal selection and is not required. Escape keeps only the primary caret before selection-clear and Back. Copy joins source pieces; paste repeats the literal block. |
| Format selection | Alt+F8, editor menu, Editor actions | Formats selected source through an advertised range formatter. One Undo restores all ranges. No selection or unsupported server shows a notice; no whole-file fallback or implicit Save. |
| File indentation | Header **Spaces: N** / **Tabs: N**; Editor actions | Change style, indent size or tab width without changing source. Detect, Use project settings and Reload EditorConfig use the same policy. Conversion is explicit and undoes once |
| Fold / unfold block | Alt+- / Alt+= | View-local folds; gutter chevron also toggles. Fold all, Unfold all and Fold level are in Editor actions and semantic controls. Source, dirty state and Undo do not change |
| Wrapped line motion | Up/Down, PgUp/PgDn, Home/End | One visible-row map with folding. Home/End first reaches the continuation edge, then the logical source edge; pointer and selection use the same source positions |
| Duplicate line/selection | Ctrl+D; Ctrl+Shift+D alternate | Selected text copies after the selection; otherwise the current line copies below. One Undo step |
| Delete line(s) | Ctrl+Shift+K | Kitty/CSI-u terminals |
| Editor actions | Alt+/; editor menu **More editor actions** | Searchable native picker over the exact editor source and selection; globals remain in Command Palette |
| Join lines | Ctrl+Shift+J | Combines selected lines or the current and next line with one space; one Undo step |
| Start line below / above | Shift+Enter / Ctrl+Alt+Enter; Ctrl+Alt+O / Ctrl+Alt+Shift+O fallback | Shared terminal profile chooses the displayed chord. Preserves indentation and document line endings |
| Select line | Ctrl+L | Repetition extends down one line |
| Expand / shrink selection | Alt+W / Alt+Q | Current syntax ranges, bracket interiors, line/paragraph/file; reversible range stack, retired on independent movement or edits |
| Name-part movement | Alt+B / Alt+F | Grapheme-safe camel/acronym/underscore/digit boundaries; Alt+Shift+Left/Right extends selection |
| Paragraph movement | Ctrl+Up / Ctrl+Down | Shift extends selection; skips adjacent blank rows from a blank boundary |
| Match bracket | Ctrl+Alt+B; Shift extends | Current source only; strings/comments excluded; matched delimiters use accent ink |
| Toggle case | Alt+U | Selected text or word; more case, sort/reverse, transpose and indent commands in Editor actions |
| Toggle line comment | Ctrl+/ (legacy Ctrl+_) | The marks of the [place in the code](editor.md): `//`, or one pair such as `{/* */}` around the lines. The second press gives back the exact source |
| Indent / outdent selection | Tab / Shift+Tab | Shift+Tab outdents the current line without a selection |
| Ask Crude | Ctrl+K or direct **Ask Crude**; editor submenu **Crude**: **Ask in a new chat**, **Explain this code**, **Fix this problem** (at the clicked problem), **Finish this change** (after a local edit) | The `[file:lines]` chip uses the whole lines of the selection. If the selection ends at a line start, it stops at the line before. Without a selection, the chip uses the innermost fold of up to 120 lines, with a following bracket-only line, or the caret line. Ask Crude attaches the chip to the draft and gives the composer focus without waiting for the save. Explain, Fix and Finish [wait for the save](editor.md#ask-crude-save-and-send) of a modified file before sending. The same unchanged lines reuse one chip. Click it to open those lines in the pane that asked. An unnamed file asks the user to save it first. |
| Plan review comments | Ctrl+Alt+C comments on the selection or caret line (edits the comment at the caret); Alt+F9 / Shift+Alt+F9 next / previous comment; click a card to edit it; editor context menu **Plan review** | Only in a session's plan file (open it with **Review** or **Review Plan**). The comment prompt saves on Enter; Esc closes it and keeps every saved comment. An empty text deletes the comment. Sent comments are read-only. The bar above the plan sends comments, requests changes, or implements the plan. See [plan review](session-commands.md#plan-review). |
| Errand suggestions | `Alt+` asks; Tab takes the change; Ctrl+Right takes one word; Alt+End takes one line; Esc dismisses | Ask with one caret and no selection when suggestions are on. **As I type** also asks after a pause. At a marker, the first Tab moves to the change and the next applies it. Ctrl+Right and Alt+End apply only to insertions. The rest stays at the caret, including when you type the exact prefix. Esc dismisses the change without closing the editor. Crude remembers the change across display forms. It stays away automatically while the affected source lines match. `Alt+` clears that memory. See [inline prediction](editor.md#inline-prediction-projection) for Tab precedence and follow-up changes. |
| Completion and selected documentation | Ctrl+Space; automatic pause when enabled; Up/Down/PgUp/PgDn/Home/End browse; Enter/Tab or row activation accepts | One caret-anchored native List and passive read-only documentation pane. Ctrl+PgUp/PgDn pages only docs; pointer selection and Ctrl+C copy literal text. Escape/outside dismisses; ordinary typing dismisses and forwards once. A sole visible supported row accepts Tab without Down. Enter still needs a choice; Enter-only settings leave Tab to the editor. A provider commit character accepts the chosen (or sole Tab-acceptable) row and is typed after it. Keys typed before the insertion commits wait behind it and keep their order; if another shell changed the file first, the insertion is dropped, a notice explains it and the keys still apply. Exact original-row resolve changes only docs/detail; acceptance revalidates original edits/source. Null/empty/unsupported and incomplete-state evidence stay distinct; automatic absence/failure stays quiet. |
| Numeric completion fields | Tab / Shift+Tab while a snippet is active | Visit positive numeric stops, then the first surviving final landing; first Shift+Tab never wraps or indents. Accepting a completion with Tab does not also advance its first field. Suggestions work inside a field: Tab accepts visible inline text, a chosen row or the sole visible supported row; otherwise it moves to the next field. Ordinary typing/paste updates mirrors in the same undo group; Undo/Redo restores bytes without reviving private interaction |
| Snippet choices | Ctrl+Space on a choice field; Enter/Tab or pointer selects | Native WindowFrame/List; Escape/outside dismisses the picker without discarding text. Escape in the editor then retires snippet interaction before Close Tab; true focus/owner departure retires it too |
| Smart Home | Home | Toggles first non-blank column and column 0 |
| Qualified locations | Alt+. definition; Alt+T type definition; Alt+M implementation; Alt+; references; editor Code menu; Ctrl+click definition, Ctrl+Alt+click implementation (Ctrl+hover underlines the symbol; Ctrl+click on a declaration shows references) | Results open in the pane that asked. One source/provider/context-bound family. Single internal definition-family target may jump directly; multiple/external targets and all references use the compact caret-anchored native chooser. Enter or a click opens the chosen location directly. Esc or a click outside retires it; no close button or Close-only footer. Manual searches wait up to two minutes for startup and the answer. Missing target versions are never inferred. |
| Symbol occurrences | Rest the caret on a symbol in the focused editor | Other reads and writes of that symbol get a quiet fill (writes slightly stronger). Moving inside the symbol keeps them; moving off it or any edit hides them. No selection, caret move, notice or edit. Follows the Find references preference; an unsupported server shows nothing |
| Parameter information | Server-advertised characters (usually `(` / `,`); Alt+I; Ctrl+Shift+Space where delivered; editor Code context action | Advertised characters start passive assistance. Argument typing/deletion, Enter, indentation, arrow keys and snippet-field Tab refresh it for the exact acknowledged source and caret. Suggestions and parameter information remain readable together without taking editor focus. Alt+I/context opens the full focusable reader with scroll/select/copy. Esc closes suggestions, then help, before the file; outside clicks dismiss the reader. Source/focus/invocation and pushed context generations fence every reply. Trigger/retrigger context follows the current file's server. A language-specific parser and dynamic registration remain open |
| Symbol documentation | Rest the pointer on a symbol for 300 ms; Alt+K at the caret | One passive card shows problems at that point, then the signature and documentation as rendered Markdown. It stays while the pointer is on the symbol or the card and closes 300 ms after it leaves both. Wheel over the card scrolls it; wheel elsewhere, typing and an outside click close it; a click focuses it; Escape closes it and does nothing else. Alt+K opens the focused reader. No card for an empty answer or a server without hover. **Help on hover** turns the pointer path off |
| Diagnostic readers | Editor context menu **Show diagnostics**; pointer hover | Details anchor to the clicked source point even with a retained selection; keyboard context entry uses the mounted caret. Hover remains passive until an explicit click, wheel browses without stealing focus, and the full native reader supports paging/select/copy. Source/fact/selection/owner departure retires stale inspection. Escape/outside closes details without consuming the source or private draft. |
| Inlay hints | Alt+J inspector; palette Show/Hide/Refresh; editor View menu | Default-Off opt-in read-only labels; label/padding clicks land at source anchors, not provider edits/commands/locations. Enter inspects the original row; detail defaults to Close, Back/Esc cancels the selected reader and returns to list, then Esc closes. Tooltip Resolve is an explicit advertised read. Show/Hide is private to one view and cannot override settings or Trust. |
| Code actions | `CodeActionsChord`; editor Code context action | Native source/selection-bound list. Enter or a click on an available row enters the shared immutable Cancel-default review for ordinary multi-file edits and new files. A command action runs once; a server apply-edit is captured for that same review, while a browser result opens its page and shows the message. Unavailable rows explain why when selected. Rename/delete resources and notebooks remain unsupported. |
| Format document | Shift+Alt+F; editor context menu **Format document**; palette | Formats the current buffer with its catalog formatter without saving. A connected editor sends the exact revision to the core. Formatting is one undo group; Esc and unrelated focus changes do not apply it. |
| Format project | Editor context menu **Document → Format project**; palette | Formats saved project files with their catalog formatters through one transactional owner and one Local History safety snapshot. Open documents are skipped and reported. More than 200 changed files or 16 MiB is refused instead of partially applied. |
| Auto-close pairs | ( [ { " ' | Type-over closers; openers wrap an active selection; Backspace deletes an empty pair |
| Close tab / contextual back | Ctrl+W / Esc | Both use the dirty-safe close path; Ctrl+W is the explicit Close Tab command |
| Git line edits / blame | Editor menu **Git → Annotate with blame** or Command Palette **Annotate with Git Blame** | The header keeps current-line blame. The column shows a short name and an age (`3d`, `7mo`, `2y`) at the first line of each commit block. Hover for the message, the author and the exact time. Click for a commit tab. Right-click for Open commit, Copy commit hash, File history or Hide blame. Changed lines have no commit. |
| Editor history | Editor menu **Local History** or **Git → File history** | Local snapshots and committed versions are separate. A saved selection can show line history. Git stays available on clean files. |
| File not on disk | **Create** or Ctrl+S; **Close** or Ctrl+W | A tab opened for a path that does not exist, for example from a link, says so. Create writes the text only if the file is still absent. |
| File deleted from disk | **Recreate** or Ctrl+S; **Close** or Ctrl+W | Recreate writes the current text only if the file is still absent. Close asks before discarding unsaved edits in the last view. |
| Horizontal scroll | Two-finger horizontal / wheel-left/right; Shift+wheel, or Alt+wheel where the terminal keeps Shift+wheel (Windows Terminal) | Scrollbar extent is the widest line in the whole document and does not change with vertical viewport. Some terminals keep horizontal gestures for themselves (Ghostty 1.3 on GTK switches tabs); there, drag the horizontal scrollbar or move the caret and the view follows |
| Text cursor | Shared 400 ms phase after 800 ms activity hold | Muted reverse-video block; idle shell remains at 2.5 FPS so blink never freezes |
| Compare with disk / saved version | Editor context menu; Compare in **File changed on disk** or the disk bar | Complete main tab, native split divider, synchronized old/new vertical scroll, unified fallback, Ctrl+F find. Keep one side or both per change from the decision bar (1/2/3, n/p, Tab reaches its buttons) or the gutter boxes; Save (Ctrl+S) writes the result. Follows newer text and disk versions by itself and keeps unchanged decisions; closes when nothing is left to choose. Esc / Close never consume source edits. Tab menu: Find, presentation, Open the file, Copy path. |
| Discard unsaved changes | Editor context menu **Document**; **Discard** in the close and disk-conflict dialogs | Returns the file to its saved text as one undoable change; never writes the file. |
| Private editor drafts / discard backups | Palette **Recover Editor Drafts** | Metadata-only private profile/workspace listing, explicit Preview/Copy/Open draft/Compare, default Close/Esc. Exact CAS protects unread/newer recovery. An already-open draft is compared, never replaced; reopening retains unknown command evidence without replay. |
| Large file | Ctrl+G or Go to line; Ctrl+F or Find; Ctrl+Shift+D or Compare this section | Jump to a line, line:column or percentage. The Find strip offers Next, Previous and Close. Compare opens a read-only section against disk. The last scrollbar row follows the tail on append. |
| Go to line | Ctrl+G; editor View menu **Go to line**; cursor position or line count in the header | The shared text prompt states what it accepts (1-N, or line:column), pre-filled with the cursor's line and selected so typing replaces it. Enter jumps, Esc leaves the cursor where it was. Input that is not a line, or a line this file does not have, keeps the prompt open and states the cause in the dialog's guidance row (the first edit clears it); nothing moves. A column past the end of the line lands at the line end. |
| Go to / search result landing | Go to line, LSP navigation, Find in Files Open | A target already visible does not shift the viewport. Pre-render jumps wait for actual geometry; short files stay at the top. An off-screen target lands with surrounding lines above and below. A visible, non-editing landing range clears on input/edit; typing never replaces the destination as a selection. |

Find in Files retains query Home/End, routes Tab through the folder, the file
names, result/preview/actions,
and supports full-file preview scrolling, selection and copy. Double-click a
preview source cell in Find, Replace or Go to File to open that source location. File preparation runs off Update
and preserves the selected pane/resource and newer buffers. Old-query activations
are rejected; an edited target is used only if the exact range survives or has
one unambiguous occurrence on the same line. File-only matches preserve an
already-open document's cursor. Fuzzy results retain useful identifier/path
abbreviations but reject loose accidental subsequences; no good match shows an
explicit empty result instead of unrelated suggestions.

## File tree context

Right-click a row to act on that file or folder, not the current selection.
Use **More commands** on the path row or right-click empty space for
**Refresh**, **Collapse folders**, and **Show hidden files**.

| Action | Binding | Notes |
|--------|---------|-------|
| Search files | Click **Search files**, press `/`, or type | The count includes matches, not repeated parents. The shallowest matches come first. Esc clears the search. Pending results cannot open files, change checks, start a drag or receive a drop. Git and diagnostics stay on file rows. |
| Move between search and files | Tab or Shift+Tab | From search, Up, Down or Tab focuses the first match, not its parent. In the tree, arrows navigate the visible rows. Up on the first match or Tab from any row returns to the query at the same caret position. Enter opens the selected file or toggles the folder. |
| Refresh tree | Ctrl+R | Relocated from `r` (typing now filters) |
| Toggle hidden files | Ctrl+. | Dotfiles are visible by default in the workspace tree and file/folder pickers. The workspace tree's General setting can choose a different default. The picker toggle is local to its open view. An active tree search is rerun with the selected visibility. |
| Reveal an open file in the tree | File tab context menu **Reveal in tree**; palette **Reveal in Tree** | Opens the file explorer, clears its search, loads and expands the file's ancestors, and selects and scrolls to the file. The tab menu targets the clicked file without activating its tab. If the path contains a hidden entry, hidden files are shown. A newer tree action or workspace change cancels a pending reveal. Missing and outside-workspace files report a failure. |
| Reveal a file/folder on the desktop | Tree context menu **Reveal in Explorer** (Windows), **Reveal in Finder** (macOS), **Show in file manager** (Linux) | Targets the clicked row, not the keyboard cursor; available without an agent session. Same-host authenticated cores reveal the original path (Linux opens its containing folder). Foreign-host files materialize a bounded client-local preview; folders open an explicitly labelled local listing preview, never a remote path passed to the local OS. Workspace switches cancel pending opens; shell shutdown joins them and removes previews. |
| Reveal an open file on the desktop | File tab context menu, same platform-specific reveal action | Targets the clicked file without activating its tab; uses the same same-host and foreign-core behavior as the tree. |
| Open / toggle | Click a row; context menu **Open**, **Expand folder**, or **Collapse folder** | Files and the picker activate only on release on the pressed path. Blur, resize, refresh, a new model or another search cancels the press. Only complete painted rows are targets. Click **…** in a path to choose a hidden folder. |
| Drag ghost | Drag a file or checked rows | One row follows the pointer. It shows the name or file count, then the action in muted text. Without a valid target only the name or count remains. A long destination shortens in the middle before the name does. |
| Move by drag and drop | Drag to a folder, a file’s parent, a path part or the empty area for the root | Only the receiving folder lights up. Rest on a folder for 700 ms to open it. Rest on the first or last row to scroll. Esc, blur or resize cancels. Release asks once for all checked paths. A checked parent includes its children. The question excludes existing names and identifies repeated names. Crude never chooses a replacement name for a move. |
| Open by drag | Drag files to a pane | The center previews a tab. An edge previews one split if it fits. Release opens up to 12 files in tree order in the previewed pane, with the first active. Folders do not open as tabs. |
| Cut / Copy / Paste | Ctrl+X / Ctrl+C / Ctrl+V on the selected row; context menu **Edit** | Paste targets the selected folder, or the folder of the selected file. Cut + Paste moves; Copy + Paste copies, picking `name copy`, `name copy 2`… when the name is taken. Internal moves belong to one workspace. Local Copy also offers a file list to the desktop. Paste from a file manager reviews the destination before copying or uploading. |
| Duplicate | Ctrl+D; context menu | Copies beside the original with a free copy name. |
| Rename / Delete | F2 / Delete; context menu | Same prompts as the menu. Delete keeps a Local History copy first when Local History is on. |
| Undo move | Ctrl+Z in the tree; context menu **Undo move** | Returns all files moved by the last drag or cut and paste. If a move back fails, Ctrl+Z retries only the entries that did not return. |
| Open to the side or in a window | File context menu **Open in** | Opens the clicked file in a split beside the active pane or in its own window. |
| Create a file or folder | **New file**, **New folder**; on a file row use **New beside this file** | Creates inside the clicked folder or beside the clicked file. On the panel background it creates at the root. |
| Copy absolute or relative path | File or folder context menu **Copy path** or **Copy relative path** | Copies the clicked row's full path or its path relative to the workspace root. |
| Set syntax highlighting | File context menu **Language** | Shows the current choice. Search and select a language without opening the file. **Automatic** clears the override. Raster images and folders do not offer this action. |

Every pointer, key and menu file action runs one owner
(`tui/viewmodel/tree_file_actions.go`); the tree (`shelltree/tree_drag.go`)
only proposes actions. Moves use `RenamePath`; copies use `CopyPath`, which
builds the copy in a hidden staging entry beside the target (`os.CopyFS`,
links copied as links) and publishes it with one rename, so a failed copy
leaves nothing. Both refuse an existing target and run through the core's
shared document authority, so local and remote shells behave the same. Copies
run off the update goroutine and drop stale results across workspace switches.

Connected trees project the core Git snapshot and versioned LSP diagnostics,
including status arriving before a directory page and collapsed or filtered
descendants. File/index changes refresh status without opening Git; clean state
clears old markers. Shells never add a local Git resolver or project watcher.

## Git panel (bottom dock)
| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Open / focus / hide | Footer **Git** pill, `Ctrl+Alt+G`, header Git identity menu | The Git button shows the same change, push and pull counts as the header when they fit. On a phone the drawer shows them after the branch name, and the Changes tab has the number of changed files. Opening focuses the change list; repeating with focus inside hides the dock |
| Select a repository | **Repositories** tab (`4`, `Alt+R` focuses its filter); type to filter by name, path or branch; arrows and Enter, or click a row | One full-width row per worktree: name, current branch and location. The name of the open repository is bold; rows carry no marker, so names line up with the filter and the status row. Enter opens it and shows its Changes; **Open path…** opens a worktree outside the automatic scan. Only the Git panel changes: Files, terminals and agents keep the workspace root. When the workspace folder is not a repository, the panel opens the repository of the file in the active editor, or the only repository in the folder, on Changes; with several and no such file it opens on this tab and nothing is open until you choose. `Alt+A` or **Repository actions** opens the selected row's actions: all Git actions for the open repository; Open, Open history, Open branches, Reveal in tree, Open as workspace, Copy path and Open Git console for another one. |
| Work across worktrees | Changes opens on every repository when the workspace has several; **Current repository** or `Alt+A` switches scope | Collapsible groups per worktree with left checkboxes. Space checks a row or a whole group; Ctrl+A checks every unstaged file. **Stage selected** / **Unstage selected** act per worktree in one step. D or `d` reviews a working change before Discard. The message and **Commit N staged files in K repositories** commit each staged index after one confirmation; checks choose files for Stage and Unstage only. Enter or double-click a file opens its worktree at that change. Left folds a group. **Ctrl+R** checks all worktrees. |
| Create or clone a repository | **Create Git repository…** or **Clone repository…** in **Repository actions**. When a repository is open, use **Repository setup**. | Init adds Git to an existing folder. Clone requires a new destination. Set the history depth or include submodules. The new checkout opens in Changes. |
| Exclude or include a repository | **Repository actions → Repository list** | Exclusion affects automatic lists and group operations in this workspace. It does not close an open worktree, erase a draft or change files. |
| Ignore a file | Files → **Add to .gitignore…** on an untracked file | Check the literal rule and destination. The file stays on disk. |
| Compare two branch versions of a file | Branches → **Compare with** → select a changed path | Search by filename. The review stays on the two original commits even after a branch moves. |
| Resume stashed work | **Revisions, tags and stashes → Manage stashes…** | Stash selected files, keep the index, or restore a stash onto a new branch at its original base. The backup remains available. |
| Undo a local commit | Right-click the latest commit → **Undo last commit…** | Moves only the local branch back one commit. Files and index stay unchanged. A recovery branch keeps the original commit. Use Revert for shared commits. |
| Fetch full history | **Repository actions → Remote settings → Fetch Full History** | Available for a shallow worktree. Downloads missing ancestors without changing working files. **Stop** cancels the fetch. |
| Open what the header counts | Click the pencil, `↑n` or `↓n` beside the branch | The pencil opens the changed files. `↑n` shows the commits that are not pushed in History, `↓n` the fetched ones that are not pulled, each with the files of all of them. Long paths and branch names shorten before the counts disappear. Each visible count is complete and has its own click target. |
| Switch branch or repository from the header | Click the branch in the header | The header names a repository inside the workspace before its branch, and shows the branch alone when space is short. The popup lists local and remote branches and, like the workspace switcher, the known repositories with the open one first; type to search, Enter switches. **All repositories** opens the Repositories tab. |
| Manage repository | **Repository actions** menu | Edit fetch and push URLs separately; manage local branches, tags and stashes. Review the destination before pushing a tag. Commands apply to the current repository. |
| Git console | **Open Git console** in **Repository actions** | Opens the standard terminal at the selected worktree. Does not run a Git command. |
| Update, switch or push multiple repositories | **Repository actions → Multiple repositories** | Select the repositories and review each target. Updates default to fast-forward only. **Update method…** selects merge or rebase and optional autostash of tracked edits. Group Push never forces or merges. The header also offers **Common branches…**. A failed checkout returns earlier clean, unchanged worktrees to their original branches. Smart Checkout keeps a backup in **Manage stashes** and restores staged and unstaged edits separately. Results name each worktree. |
| Commit staged changes across worktrees | **Repository actions → Multiple repositories → Commit staged changes in repositories…** | Select worktrees, review their staged paths, enter one commit message and confirm. Checks every index before the first commit. A later failure stops the group without undoing completed commits. |
| Recent commit messages / Commit and push | The clock above the message and **Commit and push…** beside Commit on a wide panel; **Repository actions → Commit options** at every size | Reuse a recent message, or commit and then review the push. Push requires a separate destination confirmation. |
| Format files to commit | **Commit options → Format files to commit**, or **Git → Format before commit** in Settings | Format selected saved files across the reviewed repositories in one transaction. Open documents stay with the editor. If a file changes, review the edits in Changes. No staging, commit or push follows that request. |
| Explain changes | History → commit menu → **Explain commit…** or **Pull → Explain this pull…** after selecting a pull | Confirm the selected revision or range before sending the diff to Errand. Esc closes the reader and cancels outstanding work. |
| Suggest conflict choices | **Suggest choices…** (`S`) in Resolve conflicts | Review the file name and confirm. Only undecided regions can receive a suggestion. The file stays unchanged until **Resolve file**. |
| Set commit options | The gear above the message, or **Repository actions → Commit options** → **Commit with options…** | Review the staged files, author, sign-off, hook and signing choices. These choices do not change Git configuration. The gear also has the checks before a commit and the message in a window. |
| Optional checks before commit | **Repository actions → Commit options** | See retained diagnostics for staged paths or run an explicit test command in the selected worktree. Checks do not certify index contents, commit or push. |
| See what a pull brought | History, **Pull** | Choose a pull, or **Not pulled yet** for fetched commits that the branch does not have. The log shows its commits, and the files of all of them stand beside it. Select a commit for its own files; the download icon goes back to the whole pull. **All commits** ends it. |
| Read a title that does not fit | Chats, Workspaces, Remote and the subjects in History | Rest the pointer on the row. The title walks slowly to its end, waits and starts again. It stops when the pointer leaves. |
| Show a whole file or only its changes | A comparison of one file, **W** or the fold icon | The choice stays for the next files. A whole file starts at its first change. |
| Read incoming or outgoing commits | **Repository actions → Incoming and outgoing commits** | History shows commits on only one side of the selected worktree’s upstream. Fetch first for current remote information. Branch comparisons offer the same two history ranges. |
| Search and filter history | **Search commits** or `/`; **Filters** or `Alt+F` | Fuzzy search matches the subject, author, hash and refs across the selected history, not just loaded rows. The Filters dialog applies message, author, path, date, revision and parent options together. The button counts applied filters; **Clear filters** leaves the fuzzy search intact. |
| Browse older commits | Scroll, drag the scrollbar or navigate to the end of the list | History loads the next page without jumping or selecting another commit. The graph connects loaded commits to their visible parents. ↑ Local and ↓ Incoming compare the current branch with the last fetched upstream. Fetch updates the comparison. Scroll down again to retry a page that could not load. |
| Patch of chosen files | Menu of a changed file: **Copy as patch**, **Save as patch…** | Takes every checked file when the row is checked, in the state that it shows. The files must be in one repository. |
| Compare a commit with disk | Commit menu: **Compare with files on disk** | Lists the files that differ from the saved files, new ones included. A file opens as a read-only comparison. |
| Delete a tag on a remote | **Tags** → a tag → **Delete on a remote…** | Reads the tag on the remote first and names what goes. Your own tag stays. |
| Resolve simple conflicts | `R`, or **Resolve simple conflicts…** in the conflict window | Finds conflicts in which the two sides changed different words, says how many files change, and writes them after you agree. Local History keeps the files from before. The other conflicts stay for you. |
| Browse a project at a commit | History → **All files**, or the commit menu → **Browse files at this commit** | The menu opens a full-width tree even on a narrow screen. Back returns to the original row. Open folders and read files as they were. **Changed files** goes back to the diff tree. The choice and expanded folders follow the selected commit. |
| Take out changes | Commit file or folder menu; in one commit file, right-click a changed line, press `x` or choose **Take out a change…** | Choose a new commit, staged changes or removal. This is never an action on a whole pull. Review the recovery branch before changing history. |
| Find a regression | **Find the first broken commit…** on the working commit, then **Resume regression search…** in Repository actions | Use the test worktree. Mark Works, Fails or Skip, undo a mark, or review a test program. Stop cancels the current test. End search removes only the reviewed test checkout. |
| Undo, redo and recovery | **Repository actions → What Git did…** | Select an action to review the branch, commits and files that change. Restore an earlier state, or make a branch there without moving the current branch. An undo itself offers Redo. **Find lost commits…** searches local logs first. Search all objects only on request. |
| Move commits | **Move the commits after this to…** on a commit, or Rebase from a branch | The question names the destination, the commits and the recovery branch. Keep merges when the range has them. |
| Tags | **Manage local tags…** → **Tags on a remote…** | Review the object and destination before deleting. Restore recently deleted tags in this window. An existing tag blocks restore. |
| Signing | **Commit options → Repository signing…** | Set the format, key and signing defaults for commits and tags. **Use Git defaults** removes a local override. |
| Submodules | **Update submodules…** | See what will move and what must stay. Only clean detached checkouts with locally available target commits can move. |
| Files of a commit | The right half of a wide History. Click a file or press Enter; Right and Left open and close folders; `Shift+F10` for the menu | A file opens as its own change. The next file replaces it in the same tab, and the keys stay on the list. **Show the change in a new tab** keeps both. The menu also compares the file with the one on disk, opens it, and shows its history. The buttons over the list open every file, and open or close every folder. |
| Commit row menu | Right-click a commit, or `Shift+F10` / `Alt+A` on the selected row | Pointer actions open or copy the hash of the clicked commit without changing selection. Esc or an outside click closes the menu. **Edit message…** changes the message of any commit on the branch and nothing else: staged and unstaged work stays, and merges stay. It gives that commit and the later ones new IDs, so it asks first when a remote branch already has them or a signature would be lost. **Amend…** opens the latest commit’s message, adds the staged files, then asks before replacing it. An action that cannot run opens a window that names it and gives the reason. The menu also opens the exact commit, compares or checks out a revision, creates refs, or previews cherry-pick, revert, undo and interactive rebase. With checked commits, a right-click on one of them cherry-picks or reverts all of them as one action. Use Continue or Abort if Git stops for conflicts. |
| Commit one file | Editor menu **Git → Commit file…** | Opens Changes on the file's own repository with only this file checked, and goes to the message. It commits nothing itself. Files that are staged already stay in the commit, and the button says so. |
| Compare a file with another version | Editor menu **Git → Compare with revision…** or **Compare with branch or tag…** | Choose a commit of the file's history, a branch or a tag. The saved file opens beside that version in a read-only review, also when the file had another name. The version stays the same when a branch moves. A version without the file says so and opens nothing. |
| Line history | Select saved lines, then **Show line history** in the editor context menu | The file must match its committed version. Open each result in the file's own repository. |
| Favorite branches | **Manage branches** in **Repository actions** | Mark local branches as favorites for this client and repository. Favorites appear first in branch menus. |
| Shelves and changelists | **Repository actions** menu | Shelve selected tracked modifications with Local History. Restore only over the original base; restore keeps the shelf. Changelists are private to the current shell session and never change the index. |
| Set up a new worktree | **Worktrees → Create worktree → Setup command** | Optional. Enter a program and arguments, not a shell expression. Review the branch, folder, copied files and command. In a trusted workspace the core runs it once in the new checkout. Setup failure does not remove the branch or folder. |
| Worktrees and patches | **Repository actions** menu | List, create, move, lock or unlock linked worktrees; remove clean checkouts and prune individual missing registrations. Apply a patch from a file or the clipboard. Review the affected files and confirm. Local History keeps their original content; Git does not stage the changes. |
| Browse changes | Up/Down, PgUp/PgDn, Home/End | Click a file or press Enter to open its review tab. The checkboxes and row actions do not open a review. Deleted tracked files show `D` here. They are no longer listed in Files. |
| Fold changes | Click the header label or arrow, or focus the header and press Enter. Left folds; Right expands. | Folding hides rows without changing their checkboxes or the Git index. |
| Track a file with Git LFS | Explorer → **Track file with Git LFS** | Offered for a file in the selected repository only if Git attributes do not already track it. Confirm before changing `.gitattributes`. Cancel keeps both the file and the preference unchanged. |
| Select files | Click a file or section checkbox, or focus its row and press Space. **Select all** or Ctrl+A selects eligible unstaged files. Esc clears the checks. | A section checkbox shows none, some, or all. A right-click on a checked file acts on every checked file and says how many; an action for the one file then names it. The Staged section has its own checkboxes. Conflicts are resolved separately. |
| Stage / unstage | **Stage** / **Unstage** on a row or a section title, or check files and use **Stage N** / **Unstage N**. Without checks, **Stage all N** takes every file that is not staged | Only that row, that section or the checked files change. Stage refuses files with unsaved edits. |
| Discard | Row `D`, `d` | Danger confirmation with Cancel focused, exact preimage, Local History recovery; untracked files are never deleted |
| Open file | `o` | Opens at the first changed line |
| Generate message | `[ Generate ]` beside Commit; `[ Stop ]` or Esc in the message while writing | Errand (the narrow-task model role) drafts from exactly what Commit would record; text streams into the message under an animated progress rule; Stop, failure or timeout restore the previous draft. Commit is disabled while writing |
| Amend the last commit | **Amend** above the message on a wide panel; **Amend…** in the row menu of the latest commit | The check mark puts the last message in the box and keeps your draft. Commit then replaces the last commit: the message alone, or with the staged and checked files. **Commit** names what it takes. It asks first only when a remote branch already has the commit. The draft comes back when you clear the check mark, when the amend is done and when the branch moves. |
| Resize the files and the commit half | Drag the divider (or focus it and use ←/→) | A wide Changes tab has the files on the left. The branch, the message and Commit are on the right, and the message takes the height. A narrow panel puts the same form above the files: a short message uses one row, a longer draft up to three. |
| Commit | **Commit** button, commit chord (Ctrl+Enter, or Alt+Enter where Ctrl+Enter is not delivered) in the message, `c` focuses the message | Commits the shown staged set via Git (hooks/signing apply); checked files are staged and committed with it. The button names each step: **Commit 2 staged files**, **Stage and commit 2 files**, **Stage 2 and commit 4 files**; only with nothing staged and nothing checked does **Stage and commit all N files** take every listed path. Without a message a press goes to the message field and says so; a different staged set or a conflict fails closed |
| Changes / History / Branches | Tabs, `1` `2` `3` (`4` is Repositories) | Each tab has the whole panel and keeps its selection. A wide History is a table of subject, author and age, with the search beside the branch, and shows the selected commit in its right half. There a click on a commit selects it; a click on the selected commit, or Enter, opens its read-only review in a main tab. Without that half one click opens the review; a branch row's menu offers Switch, Compare, Merge into current, New branch from it, Rename and Delete |
| Full commit message | **Edit…** beside the message | Dialog with the whole message, Save / Commit / Cancel and the repository's commit conventions. A blank editor starts with the pending Git operation message or `commit.template`; an existing draft wins. |
| Fetch / Pull / Push | Status-row buttons (**Fetch**, **Pull ↓n**, **Push ↑n**, **Publish** without upstream); **Stop** while running | For an explicitly selected repository, choose a remote for Fetch, a remote branch and merge strategy for Pull, or review the destination before Push. **Pull with options…** is also available for the workspace repository. Select fast-forward only, a merge commit, squash, stop before committing, or rebase. The default Pull merges (`--no-rebase`). Ordinary Push never forces. **Review push…** offers an explicit lease for a divergent topic branch. Review the old and new tips, then type the destination. A changed remote tip blocks the push. Authentication is never prompted on the terminal. |
| Merge conflicts | Status row **Resolve n**, **Abort**, **Complete** during a merge | Resolve opens Current and Incoming. On a wide screen, Result between them previews the choices. On a narrow screen, use the same choices on the combined lines. Right-click a changed line to choose Current, Incoming or Both, or to clear that choice. Use **Files** (`F`) to switch files in a narrow view. Choices stay with the reviewed bytes until **Resolve file** or Close. Each save takes a Local History snapshot; Complete is enabled only when no conflicts remain |
| Refresh | Ctrl+R | Explicit refresh shows "refreshing…"; watcher reconciliation stays silent |

## Git review (main area)
| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Navigate | Up/Down/PgUp/PgDn/Space, `]` `[` (Alt+→/←) file, `n` `p` (Alt+↓/↑) hunk | The file navigator follows the reading position; clicking a file scrolls to it |
| Fold | Click a file header or press `z` for the current file. Use **Expand all**, **Collapse all**, or `Z` to toggle all. | Multi-file reviews start with only file headers. A single-file comparison opens directly. Click a `⋯ N unchanged lines` gap to expand it. |
| Per-file actions | Words at the right of a file header, or in the first row when the review has one file: Stage / Unstage / Mark resolved / Discard / Open; `s` `u` `d` `o` | Stage/unstage records the painted bytes and fails closed when they changed |
| Per-hunk actions | Words at the right of the row above the lines: Stage hunk / Unstage hunk / Discard hunk; `+` (stage, or unstage when staged), `-` unstage, `x` discard | That one row also says how many unchanged lines it hides; click it to show them. The actions target the hunk at the reading position; only that hunk's lines change in the index or on disk. Discard asks first and captures Local History; any newer change fails closed |
| Stage or unstage selected lines | Select changed lines in one unified hunk. Use **Stage lines** or **Unstage lines** on the file or hunk header, or in its phone menu. The stage and unstage keys use the same selection. | Only these lines change in the index. A selection that ends at column zero excludes that last line. Select one hunk at a time. Esc clears the selection and restores the file and hunk actions. |
| Select / copy | Drag or Shift+↑/↓ to select, Ctrl+A current file, Ctrl+C to copy, Esc to clear | Copies source text only: no gutters, markers or split alignment rows; split selections stay on the side they started |
| Find | Ctrl+F opens the [Find strip](#find-in-a-document); Enter / Shift+Enter or F3 / Shift+F3 step, Esc closes | Case-insensitive across every shown line; folded files and gaps are not searched. Every match is marked: the selected one in the accent, the others in the secondary accent, so a page of matches never reads as one block. Chat search uses this same strip and these same marks. |
| Read a long line | Drag the bar under the diff; Left / Right; two-finger horizontal, Shift+wheel or Alt+wheel; the wheel over the bar | The same in Git reviews, Local History and Compare. A phone wraps long lines |
| Open a line | Double-click any line | Opens the editor on that line (deleted lines land on the nearest surviving line) |
| Stage one change | The check box on the first line of a change; `+` for the whole hunk | A filled box is staged. A press stages or unstages only the lines of that change. Without a Nerd Font, and on a touch screen, the row over the hunk has **Stage hunk** |
| Message of a commit | `m`, or the hash in the first row | Shows and hides the whole message, the author, the time and the branches that have the commit |
| Presentation | `v`, or the view button in the first row | Side by side is the default. It needs 88 columns; a narrower review shows one column and keeps the choice. The next review opens as you left the last one. The changed words of an edited line have a stronger fill |
| Tabs | Every review is its own main tab: all changes (`[ Review all ]`), one file (click or Enter in the panel), a folder or file (Explorer/editor **Show changes**), one commit (History), one file of a commit (its row beside the log) | The tab has the name of the file or folder, or the short hash, after the icon of a review or a commit. Any number stay open, move and split like documents; reopening the same scope or commit activates its tab. A scoped tab has a button for all changes; Esc returns to the tab it came from |

## Problems pane

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Go to a problem | Double-click a problem row; Enter | Opens the file at the problem, including from a continuation line. A **Not confirmed** problem does not open. A superseded report leaves a file status with no problem locations |
| Read a setup problem | A row tagged **Setup** | The server cannot find a header or module the file uses, most likely because of its project setup (for example a cgo file whose include path only the Go build passes). Listed after the code's problems, summarized as "N setup", not counted; it opens normally |
| Read a long problem | Three wrapped lines initially; click its chevron or press Space / Right to expand | Expands the complete message in place. Left collapses it. The shared pane scrollbar reads overflow; Copy retains the complete original message. |
| Fold a file | Click a file row; Left / Right; Enter | Left on a collapsed problem moves to its file row first |
| Select rows | Drag; Shift+click; Shift+Up/Down/PgUp/PgDn/Home/End; Ctrl+A | A file row stands for all of its problems |
| Copy | Ctrl+C; right-click **Copy** / **Copy all** | One plain line per problem: `path:line:col  severity  message  (source)` |
| Filter | Tab moves between list and filter; Down from the filter returns to the list | Matches file, folder, message and source |
| Language status | Bottom-left shell footer while Problems is open | Shows the short check status and available progress. Select the status for the full reason and check details. Repair actions remain in the Problems header or context menu. |
| Restart a failed server | Header status action **Restart *server*** (or **Restart failed servers** when several failed) | Requests only the failed servers through `LSPService.ControlServers`. The action wraps onto its own row when the header is narrow. Running servers keep their work and Settings does not open. The core's refusal is shown; acceptance means requested, not yet running. |
| Control one language tool | Settings → Language Tools: **This project** shows Running, Starting, Failed or Stopped while a server exists; right-click the tool (or a selection of tools) or open it for **Start** / **Stop**, **Restart**, **Enable** / **Disable** and **Delete**; the shell's feedback line reports each result; **Restart Language Servers** in the command palette restarts all | Settings only projects the shell's `LSPServerHealth` snapshot (`LanguageServerHealthMsg`) and requests exact instances (`LanguageServerControlMsg`); the workspace LSP manager owns the lifecycle. There is no Pause: for a language server it is the same as Stop. |
| Refresh problems | **Refresh** link before the status action, or the Problems context menu | Checks again without restarting working servers (`LSPService.Recheck`): requests a new report, reopening only the server view when an open file uses versioned push diagnostics, closed files with problems are named to their server, and Crude's closed-file results are checked again. Only failed servers restart. Files with superseded reports show a status instead of old messages and counts. Shown only while servers can run. |
| Restart language servers | Problems context menu; palette | Restarts every server (`lsp:restart-all`) and removes the stopped servers' results for files that no editor holds. Use it when a server keeps a fixed problem after Refresh; the restart discards its index. |

## Pane windows

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| Open a tab in a window | Tab context menu **Open in window** | Moves the same tab (editor, agent, surface, review) into a movable, resizable window |
| Open a file / agent in a window | File tree **Open in window**; Chats sidebar **Open in window**; **Open window** on a Started-agent row | Sub-agents never open by themselves; **T open** opens a main tab |
| Open a dock surface as tab / window | Dock header **T** / **W** | The surface leaves the dock; closing its tab returns it there |
| Focus | Click inside the window; click the main area or sidebar to leave | Keys follow the focused window's editor or composer; popups opened from it keep it focused |
| Return to the main area | Title **D**, window **x**, tab menu **Move to main area** | Tabs are never closed by closing the window; a lone dock surface returns to the dock |

## Chats

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| New chat | Click **New chat**, or press Enter or Space on the start row | Down from search reaches the start row. Right opens its choices. Esc returns. The palette offers **New Chat**, **New Incognito Chat** and **New Chat With…**. The **Chats** command opens this sidebar. |
| Browse chats | Up and Down; Tab between search and the list | Working chats appear under **Active**. The other headings reflect last use. Headings are labels, not controls. A running agent does not hide saved chats. |
| End the agent | Tab or row menu **End agent** | Stops the run and closes its live views. Reopen a saved chat to read it without restarting the turn. Ending an incognito chat removes it. |
| Search chats | Type in the search field | One search covers live and saved chats. A result shows the conversation title. Hover for the title and who works in the chat. |
| Open a chat | One click or Enter; **Previous Chats** / Ctrl+Alt+S for earlier chats | The chat opens in a tab. Use Shift+F10 or the row menu for **Copy title**, **Minimize chat** or **Delete chat…** when available. |
| Fold / unfold an agent's subagents | Click the `▾` / `▸` chevron before the row; `Left` folds and `Right` unfolds the selected row | Only rows that have subagents show a chevron. One click on the chevron folds; it never selects or opens the agent. A folded row shows the number of hidden agents on the row or in its tooltip. A running marker takes priority when any child still works. Only a deliberate minimize action adds the minimized label. Fold choices belong to this shell and survive list rebuilds. Open saved branches stay open during the workspace attachment. Guarded by `tui/screens/activitylist/list_test.go` and `tui/viewmodel/activity_test.go`. |
| Errand | **Open workspace Errand** in the Errand menu | The permanent workspace agent opens as a normal tab with its own composer. Before the core has returned Errand, the tab opens when it arrives. A failed start opens Errand's settings. Errand is not in the agent count and cannot be terminated. |
| Errand icon | Click or right-click above Settings. On phones use **Menu → Errand**. | **Account usage** shows what is left on each account that reports it: a limit in percent, or a balance. Select an outline pin to pin that account to the ring. Select the filled pin to return to the first account. Without Nerd Font the same rows say **Pin** and **Unpin**. |
| Errand needs the user | Modal agent prompt | After the same shell-wide pause, Errand's questions and confirmations open in the modal even while its own tab is visible. The current tab and draft stay unchanged. |

## Terminal panel

| Action | Binding / control | Notes |
|--------|-------------------|-------|
| New / float / close | `+` `W` `x` header icons | Panel header, right of the tabs (VS Code style) |
| Select terminal instance | Compact numbered tabs; **Ctrl+Alt+U** or picker `≡` for overflow | Tab labels and terminal actions share one row; selecting retains the same PTY and focuses its body. All tabs use the shared baseline and active-tab scrolling. |
| Browse overflowing tabs | Horizontal trackpad/wheel, wheel up/down over strip, `‹` / `›` | Browsing never changes the active PTY or snaps back on repaint. Labels are `Terminal 1` / `Terminal 2`, adapting to `T 1` / `T 2` when cramped; picker numbers match and placement is named, never `0`. |
| Dock a floating terminal | `D` title-bar button | Same PTY, no restart |
| Scrollback | Wheel, Shift+PgUp/PgDn/Home/End | Primary screen only; typing snaps to bottom |
| Selection / copy | Drag; double-click word; triple-click line | Selecting never writes the clipboard; the selection stays until the next input. Ctrl+Shift+C or menu Copy copies it (Ctrl+C too where Windows terminals copy). Shift bypasses app mouse tracking |
| Input control | Type, paste, or menu Take input control | One window at a time sends input. Showing a terminal takes control when no window has it. Keys and pastes typed into a terminal that another window controls wait, and are sent once this window gets control; they are dropped with an explanation if the other window keeps it. Typing also takes control from a window that lost its connection. Take input control takes it from any window. |

Workspace puts its page tabs and placement controls on the same header row. Notices puts search below the tabs. Problems puts its filter, counts and actions on that row. Check status and
keyboard hints use the bottom-left footer. Memory and Board put their own tabs or detail title below the Workspace tabs; browse search and local actions share a row. Narrow panels replace the
local buttons with a same-row More button; its action list preserves all commands
and restores the retained search/query on Back or Esc. Extremely constrained
slots retain a vertical action fallback rather than clipping buttons.

## Focus precedence (current)

1. Floating window (WM)
2. Explicitly focused session Panel Deck (focus only; no deck is shell-modal)
3. Focused workspace terminal dock
4. Launcher
5. File tree
6. Tab bar
7. Editor
8. Chat input

Passive background-job panels update their owning session deck without taking
focus or displacing an active interactive panel. Failed and killed jobs request
tab attention until the panel is activated or closed.

## Click-outside policies (current)

| Behavior | Surfaces |
|----------|----------|
| CloseAndRoute | context menu, LSP popups, diagnostics |
| KeepAndRoute | find/replace, find-in-files, replace-in-files, composer, palette, textoverlay, floating terminals |
| IgnoreAndConsume | dirty prompt, workspace-switch confirmation, tree prompt, tree delete, filepicker, Settings confirmations |

## Collection navigation baseline

| Control | Up/Down | Page | Home/End | Wrap | Enter |
|---------|---------|------|----------|------|-------|
| Command palette | yes | yes | no | clamp | activate |
| File picker | yes | yes | yes | clamp | open |
| Find in Files | yes | yes | yes | clamp | open; Up or Down from the query focuses the first hit. Up on that hit returns to search. Aa toggles case, ab toggles whole words, .* or Ctrl+R toggles regex. |
| Replace in Files | yes | yes | yes | clamp | same search surface; Replace/All on the right of the replace row; the commit chord does what that button does. With selected results the button is **Replace N selected…** and takes only those |
| File tree | yes | custom | no | clamp | expand/open |
| Context menu | yes | yes | yes in the list | wrap | Run the selected action or open its submenu (also Right). With the search empty, Left or Esc returns to the parent. |
| Launcher | Up/Down | viewport | yes outside the prompt and the search | clamp | open exact resource; Tab/Shift+Tab visit the prompt, agent, chips, chats, search, workspaces, skills and MCP; hover never redirects keyboard activation |

### Shared folder-picker movement

Startup and in-project workspace selection use the same native picker and movement owner.
Files and recursive pickers show the same [ranked tree](#tree-search-order).
Up, Down or Tab from a nonempty search focuses the first hit, not its parent.
Up on that hit or Shift+Tab in the tree returns to the query. In folder
searches the next Tab after results reaches **New Folder**. Left and Right
edit the query in the field and navigate branches in the tree. Enter or
a double click browses a folder. Clear the query to restore browsing.
**Places** shows Start, Home, Desktop, Documents, Downloads and Pictures
when available on the host. **Drives** or **File system** contains the
roots. Start returns to the original folder. One
click or Enter browses a location. The path above the tree links to its
ancestors. Open, Attach, Save and New workspace share these locations.
Nerd Font uses a measured icon column and the same filled symbols as Files and Settings. Selection changes the background, not the icon weight.

Detached startup is fully keyboard navigable. Enter/Space activates **Let's go!**.
The start page answers "where was I?" first. The workspace used last is a card
under **Continue** and has the focus: Enter, Space or one press opens it. The
other workspaces follow as rows, newest first, with their folder, what runs
there and when they were open. **New workspace** comes last and is the main
button only when there is no workspace yet. From seven other workspaces on, the
page has a search: any letter starts it, a name that matches comes before a
folder that does, and Enter opens the first match. Esc clears it, then returns
to the card. On a phone the search takes the whole page while it is in use, and
the device's Back leaves it. Up/Down traverses the card, the search, the rows,
New workspace and Quit; Home/End and PageUp/PageDown remain list-owned. Tab/Shift+Tab
visits controls in either direction, skipping the empty list and disabled
**More folders**. When browsing, Tab visits locations, search, **New Folder**, the tree,
**Open Workspace**, and **Cancel**. The footer owns the last two buttons. Ctrl+L focuses the path,
Ctrl+O confirms the folder, and Esc follows the ordinary picker back ladder.
An issue reader retains its own arrow scrolling and is reachable by Tab.

| Input | Result |
|---|---|
| Enter on a highlighted directory | Replace the current root with that directory. Do not expand it in place. |
| Right Arrow | Expand the highlighted directory in place, or move to its child when expanded. Keep the current root. |
| Left Arrow | Collapse the highlighted directory or move to its tree parent. Keep the current root. |
| Single click on a directory | Select the row and retain the current inline expansion behavior. |
| Backspace in search | Edit text only. An empty search does not navigate. |
| Backspace in the tree or action controls | Navigate to the parent of the current root. A filesystem root is a no-op. |
| Right-click a folder or blank list space | Open, browse, create a folder, copy the path, show hidden files or refresh. Blank space targets the current root. Opening a different workspace still asks for confirmation. |
| Open Workspace or Ctrl+O | Confirm the highlighted directory. Without a highlighted directory, confirm the current root. |
| New Folder | Enter a single folder name in the tree under the highlighted directory, or the current root without a highlight. Create and Cancel sit beside the field or in the footer where space is limited. Create runs on the selected core; success browses the new empty folder without opening it. Open Workspace remains explicit and in-project switching still asks for consent. Errors retain the name; Esc/Cancel returns to the prior picker. While creation is pending it cannot be submitted twice; an unknown outcome requires returning to inspect the parent before trying again. |
| Esc | Clear search, then clear the row highlight, then close. Skip empty stages. |

Initial display and root navigation do not implicitly highlight the first child.
Pointer hover does not select a row.
The row highlight remains visible when focus moves to the action controls.
Cancelled or failed reads preserve the previous root and usable rows.
Owner, open-epoch, and intent checks prevent late results from restoring obsolete selection or navigation.

Startup folder confirmation has no workspace-switch prompt because no workspace is attached.
In-project confirmation still uses the exact-destination confirmation and existing dirty-file and draft checks.
See [startup admission](core-client-protocol.md#startup-before-workspace-attachment) for implicit startup and explicit top-level folder choices.

### Workspace home

A finger gets the phone page: **New session** and the last chat as cards,
the other workspaces as touch rows, and **New workspace** on the bottom margin.
From seven other workspaces on, the rows have a search; it takes the page while
it is in use. A tap on a card or a row opens it, and a long press on a row
gives its menu.

**Workspaces** opens a sidebar, not the home page. Search comes first,
then **New workspace**. A row shows the workspace name. Its path is available
on hover and in search. Click or press Enter to review the exact destination
before switching. A refresh never moves the row targets. The current workspace
comes from the attached root, not the keyboard cursor or the last hovered row.
The list remains available with any main-pane topology or floating
editor open. Both views consume one asynchronous, cancelable catalog, including
after home unmounts. Search, selected identity, scroll and width survive sidebar
destination changes. Right-click offers the same Open/Copy path/Delete workspace
resource menu as Home, plus New workspace/Refresh. Delete is disabled on the current workspace. Open is available there only in a
file-only shell. Old-menu callbacks cannot act on a replacement attachment.

Connected switching keeps the old attachment, tabs and processes until the
destination is ready. Unsaved shared editors offer Save / Keep unsaved / Cancel;
Keep unsaved retains shared unsaved bytes and authorizes only that exact revision.
Save completes before the same switch intent continues. Cancel, failed saves,
peer/local edits during preparation and failed attachments keep the current
workspace and drafts. Pending local edits and history settle through the existing
document coordinator, never a blocking UI-thread flush. Opening/preparing status
and Esc-to-cancel remain visible; cancellation invalidates the exact sequence even
when the backend ignores its context. Prepared but unadopted attachments have a
single cleanup owner through cancellation, timeout and shutdown. Switching away
does not terminate the old core's agents or PTYs.

- Failed New Session/Resume opens a native recovery modal with exact reason,
  useful repair guidance, and explicit Settings/account repair action. Notices
  are independently registered but optional; error text under New Session or a
  “go check Notices” instruction is prohibited. Close/Esc keeps the launcher and
  never automatically retries, resets, or selects another account.

- The prompt has the keyboard when the page opens. Typing writes the first
  message, Enter starts the session with it, and Down or Tab goes on to the lists.
  Text stays when the start fails or another account is needed.
- The sparkle in the prompt shows each frame for ten seconds on the idle clock:
  ✨, 🌟, ✨, 💫, ✨, ⭐. A session that is starting replaces it with progress, and a
  second Enter does not start another one.
- Tab visits the prompt, the agent, the chips, the chats, the search, the
  workspaces, the skills and the MCP servers in this order. In a list Up and Down
  move the row, Home and End go to its ends, and Enter or a click opens it. A
  right-click on a workspace gives its menu.
- Loading uses a thin `ProgressRule` ink sweep, not blinking dots or fake
  percentages. The last successful listing stays usable during refresh. Only
  the current owner/generation can settle loading; errors expose Retry.
- Capability state is initialized without starting a session. Superseded refresh
  cancellations cannot paint failure over a newer result. Last usable skill/MCP
  rows stay accessible on observation failure; configuration attention outranks an
  idle transport, and cached discovery alone never claims connected.
- Right-click a workspace name or path offers Open, Copy path and Delete
  workspace. Delete opens an asynchronous review with Cancel focused. It moves
  saved workspace/session data into recovery storage; project files are never
  removed. Undo in the completed dialog refuses a later replacement workspace.
  The selected core releases an unused retained workspace before preparing the
  review; opening it earlier in that core is not a deletion blocker. Actual peer
  views, running work/terminals and finishing operations are explained with a
  next action and **Review again**, without stopping them. A lost acknowledgement
  exposes **Check result**, which observes the original receipt, never replays it.
  Recovery location is recorded in Notices and an on-disk manifest; after the
  dialog closes, recovery is manual. The bare D key never deletes saved data.

## Known defects to fix during migration

1. TextPrompt cursor byte offsets. **FIXED**: prompts use shared grapheme-aware TextField/TextEdit geometry.
2. Form TextItem shift-selection. **FIXED**: shared TextField/TextArea own selection, drag capture, and shortcuts.
3. FindInFiles reimplements input paint. **FIXED**: native `tui/screens/findinfiles` uses `ui.SearchField` surface paint and debounce identity.
4. Multiple filter strings without selection/word motion/paste.
5. Scrollbar colors hard-coded outside theme.
6. Three chrome systems disagree on padding and close buttons.
7. Modal=true combined with CloseRoute on some popups (contradictory).
8. Blocking PanelDeck pointer shielding. **FIXED (whole class)**: no docked
   panel is shell-modal. Agent question/confirmation docks and session decisions
   (goal resume/replace, plan implementation, YOLO) use normal Host focus, hit
   testing and capture; the bottom workspace dock, terminals and every other IDE
   control remain usable without answering, and the pending request or offer is
   retained. Only floating `OverlayHost` windows (dirty-close prompt and similar)
   shield. Guarded by `TestQuestionDockJourneyCapturesSurviveAndTrueModalsShield`
   (including `goal_resume_` / `yolo_decision_leaves_bottom_dock_usable`).

## Connected shared-editor decisions

Editor open, edit, undo/redo, save, format and close use exact core document
identities/revisions with attachment epochs. Each shell retains cursor, selection
and viewport; author undo does not undo another shell's accepted group. Dirty
unsaved text is shared, not silently written to disk. Rename preserves document
identity and dirty text; conflicted delete fails closed.

F2 **symbol rename** is a separate, saved-source workflow: source-anchored native name prompt,
immutable core review, initially focused Cancel, then explicit Apply. Escape or
an outside click cancels the name prompt without changing source. The review
requires an explicit choice; Enter on Cancel changes nothing. Peer edits or equal-text Undo invalidate approval.
The read-only review supports wheel and line/page keys. Committed sparse edits
preserve peer-private anchors. Unknown outcomes show Check result/Close, never a
second Apply; recovery uses the exact retained Local History snapshot.

**Changes not applied…** in the editor context menu (enabled only when edits in
the view did not reach the shared document) opens Discard / Compare / Keep. Keep
(default/Esc) changes nothing. Compare opens read-only file/your-text snapshots.
Discard keeps a durable private backup, then clears only the exact private
recovery record by tombstone; it never rewrites collaborators' text. Unknown
commands settle by receipt first, never replay. A file that changed on disk uses
**File changed on disk** instead (see [editor](editor.md#unsaved-changes-discard-and-disk-conflicts)).

## Tree search order

Every hierarchical search uses `textsearch.SortTree`. Count levels from the
searched root, not from a drive or the root of a cached catalog. Sort by
increasing depth before exact name, fuzzy score, or alphabetical order. Keep
stable ties. A new query starts on the first hit, not a parent shown for
context. In Files, path pickers and agent trees, insert the ancestor chain
before each ranked hit. Share the prefix with the preceding hit. Repeat a
parent only when a later branch needs it, without counting or highlighting
the parent as a second hit. Paint, arrows, Enter and right-click use the
same visible occurrences. Clearing the query restores browsing and folds.

Files, file and folder pickers, and project filename discovery share
`textsearch.PathQuery`. A plain search such as `agent` matches the entry's
own name. A folder name alone does not match every path below it. Use a
separator for a relative path, or include folder and name terms together.

This applies to Files, recursive pickers, Go to File, Find/Replace in Files,
filtered Git repositories and Problems file groups, and trees within each
sidebar section. In searchable menus, nearer commands precede deeper submenu
commands. A flat list of recent workspaces has no shared search root.
Searching within a document still follows source order.

## File tree filter and guide geometry

- Wheel, track clicks and thumb drags browse without moving the selection
  or changing a file picker's confirmation target. Keyboard navigation
  reveals the cursor again. In Files, the sticky path scrolls with the tree
  on wheel input; clicking a path segment still reveals that folder. Count
  the path as chrome, not a file row, so the final file is reachable.
- File glyphs come from the pinned `go-devicons` catalogue, generated from
  nvim-web-devicons, rather than a private extension/codepoint table. Nerd Fonts 3
  JSON, PowerShell (including modules/manifests), Lua, Vue/Svelte, C and common
  config/build/document formats keep their actual glyphs. Resolution uses the
  existing filename/entry identity without a filesystem stat during paint.
  Upstream icon colors are not imported: theme file/directory/symlink colors and
  the existing non-Nerd-Font fallback remain authoritative.
- Connected trees project the header/panel's one core Git snapshot and retained
  diagnostics, including unloaded descendants and filtered search matches. Both
  ordinary file and Git metadata changes arm reconciliation. Directory response
  order cannot erase status; clean snapshots clear it. Never add client resolvers
  or project watchers to repair missing replica metadata.
- `shelltree.FilterField` is the single text owner for clicked input AND
  type-to-filter while the tree has focus. `FileTreeModel` may derive its
  in-memory projection when no async path-search service is installed; the
  product's async search never writes legacy model filter text over the input.
  Clearing the final character cancels the old generation, so late results
  cannot resurrect a removed query.
- `filetree.NewTreeRowPainter` keeps two columns per level. A child uses
  `├╴`, the last child `╰╴`. ASCII themes use a vertical stroke or backtick,
  followed by a hyphen. The picker starts guides at the second level and
  phones omit them. Normal-width trees keep absolute columns while scrolling.
  A narrow tree can omit shared ancestors shown in the path. Where the
  deepest rows have no room for two columns a level and eight cells for the
  name, every level has one column and the name keeps four, so that a child
  still stands under its folder. Deeper trees omit the outer rails. A click
  on **…** opens the hidden folders, shallowest first. Eight or more folders
  get **Find a folder**, which also matches the relative path.
  The vertical guide continues through all descendants of an ancestor that
  has a following visible sibling. The tree projection owns that decision:
  hidden or filtered-out rows do not leave dangling guides. Do not replace
  this with single-child path flattening or row-local indent math that makes
  rails jump.
