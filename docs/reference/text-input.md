# Text Input and Composer

> Status: Current reference — shared text controls, cursor, clipboard, composer pastes, attachments and prompt history.

Every non-document text control (fields, areas, the chat composer, popup
filters) shares one editing, cursor and clipboard contract; add behavior to the
shared control, never to one popup.

## Text controls

- `ui.TextEdit`, `ui.TextField`, and `ui.TextArea` own the non-document editing
  contract: selection replacement, undo/redo, word/document/page movement,
  Ctrl/Super shortcuts, copy/cut, bracketed paste, owner-keyed async Ctrl+V,
  multi-click selection, and captured outside drag with autoscroll. Add behavior
  there, never to one popup.
- Explicit clear actions use `ClearWithHistory`, one reversible edit in the
  native history. Composer Escape, unselected Ctrl+C and menu Clear/Cut preserve
  the earlier undo chain and attachment identity restrictions. Filter Escape
  uses the same reversible contract and notifies its collection on clear,
  undo and redo. Submission and replacement content still reset history.
  Switching draft owners keeps each owner's retained history separate.
- A nonempty search shows **×** in place of its search icon. Click or tap
  it to clear the query and cancel its results without leaving the field
  or dismissing the surface. The shared field measures the same prompt
  for painting, editing and hit testing. Replacement text is not a query.
- Overlays whose text outlives their rebuilt frames (editor find/replace, the
  command palette filter, tree create/rename prompts) bind the frame's field to
  their retained `TextEdit` with `TextField.BindEdit`; keys and bracketed pastes
  go through `routeOverlayText` and presses through `overlayFieldPointer`, and
  `ComponentWidget` hosts keep window pointer capture for the drag. Never mirror
  overlay text into a frame copy or hand-roll its keys (the removed
  `HandleTextEditKey` path lost clipboard, undo, selection and paste).
- A `TextPromptSecret` binds its field in password mode on every frame rebuild.
  Masked fields do not export their value through control semantics, copy or cut.
  An optional submit label puts a touch action row in place of the keyboard hint.
- TextArea cursor geometry and paint share one logical-to-wrapped-segment mapping.
  A cursor inside continuation whitespace omitted by WordWrap maps to the next
  segment's column zero without changing the draft or cursor offset; never slice
  from a visible segment start past a logical cursor in that omitted gap.
  At a full row boundary the caret uses the next row. If the last row of an
  editable line is full, the projection adds an empty insertion row. It adds
  no source newline. Keyboard and pointer navigation both reach it. At a full
  read-only line, the caret marks the final whole grapheme without adding a row.
  Spaces omitted at the end of a short row still map to its visible end.
- TextArea PageUp/PageDown moves the native viewport with its cursor by one
  viewport minus one row. The first page gesture advances reading immediately,
  in editable and read-only areas; unchanged paint/layout never restores the
  former page. Composite documentation shortcuts reuse this native behavior.
- TextArea owns one `ScrollModel` for its reading position. `ui.TextReader`
  composes a read-only TextArea with the shared ScrollbarControl bound to that
  same model. It reserves a scrollbar column only when the wrapped content
  exceeds the assigned height; keys, wheel and thumb dragging cannot diverge.
  Wrapped rows retain the two most recent widths and the content, chip and
  terminal-width profile generations. Repeated layout does not rewrap unchanged long text.
  Use `SetLinks(true)` for plain prose, not editable fields or literal code.
  For Markdown and pictures, use the [shared document reader](./rich-content.md).
- TextArea may color individual graphemes by their starting flat rune offset.
  Semantic roles follow theme changes and native selection contrast. Content
  edits retire the colors; they never change wrapping, copy text or input routing.
- Read-only Form text areas open replacement content at its first line, so a
  source or warning cannot start below the visible viewport. Unchanged Form
  refreshes retain the user's reading position and selection. Editable areas
  keep their ordinary end-of-content insertion behavior. The form routes
  keyboard, selection and copy to read-only text controls without enabling
  editing. Wheel input over a text area scrolls that reader first; at its
  boundary, the containing form can scroll. Escape clears a text selection
  first; without a selection it always goes back, so a focused text control
  never swallows it.
- Explicit wheel reading survives vertical expansion, including a popup's
  opening reveal. Adding visible rows cannot hide the caret and must not snap
  back to it. Width reflow or shrinking can reveal the caret again; an actual
  cursor/edit action resumes the native caret-following path.
- `Form` is a composite pointer owner because its retained fields are not Host
  children. Once an inner input starts a drag, `Form.pointerField` must route
  every captured motion/release to that same field before hover-focusing.
- Child bounds stay parent-local during paint as well as layout. A FormField
  passes its own origin unchanged to TextArea; pre-adding the textarea's Y=1
  shifts its background into the description row.
- Text drag selection uses theme `TextSelection`/`TextSelectionFg`, distinct from
  list/chip Selection. Apply readable ink across input/chat/editor/diff/terminal
  consumers. Programmatic editor jumps reveal only when necessary after actual
  viewport geometry; landing highlights are not destructive edit selections.
- Syntax and other colored text retain distinct ink under selection. The shared
  selection palette keeps an already readable color unchanged; otherwise it
  adjusts that color toward the contrasting selection foreground only as much
  as needed for 4.5:1 contrast. Selection fills are restrained tints rather than
  mid-tone blocks that force all syntax colors toward white or black. The bounded
  palette cache is reset on theme changes. Comparisons, Git reviews and embedded
  terminals use the same selection projection.

### Selection semantics (all editable text)

- A block cursor visualizes an **insertion boundary before** its covered
  grapheme, not a selected character. At `abc|def`, Shift+Left selects `c`;
  Shift+Right selects `d`. Extensions retain the original boundary through
  reversal; returning to it collapses. Plain Left/Right collapses a non-empty
  selection to its corresponding edge without an extra move. The document
  editor, TextField, TextArea, composer bridge and popup inputs follow this
  same rule. Never add the covered character to keyboard selection merely
  because the caret is drawn as a block.
- A plain pointer press instead retains the **hit source unit**. Backward
  dragging includes the originally pressed grapheme; forward dragging starts
  at its leading edge. Reversal projects from those immutable bounds. Shift
  pointer gestures extend the existing caret/selection boundary instead.
  Double/triple-click-hold retains whole-word/line units. Release applies its
  final coordinate, and only the initiating button can finish the gesture.
- User character movement, selection and deletion cross complete graphemes
  (combining sequences, flags and ZWJ emoji), never a partial source rune.
  Cursor/storage offsets remain rune-based in non-document inputs and
  document-source-based in the editor. Source units and terminal columns are
  never interchangeable. Atomic composer references remain indivisible.
- Pointer capture and a retained keyboard selection are different lifetimes.
  Hover/release cannot extend or clear a keyboard range; typing/paste, new
  content, owner replacement and capture cancellation end only the pointer
  gesture. Every composer mount forwards to TextArea's gesture owner; there
  is no parallel press/motion implementation in the input model.

The keyboard boundary/collapse model follows established
[CodeMirror character selection](https://github.com/codemirror/commands/blob/main/src/commands.ts)
and [VS Code cursor movement](https://github.com/microsoft/vscode/blob/main/src/vs/editor/common/cursor/cursorMoveCommands.ts).

## Cursor

- Every product text cursor is a blinking reverse-video block overlay. Never
  paint `|`, `│`, a bar, or an underline cursor.
- The cursor preserves the grapheme under it and toggles `cell.AttrReverse`;
  at end-of-input it reverses the existing blank cell. It never inserts a
  glyph, shifts placeholder text, or consumes layout width.
- Right-to-left text: each line of a text area and the value of a text field is
  a paragraph with an automatic direction; a Persian paragraph is right-aligned
  and its letters are joined. The block caret is painted at its logical cell
  before the row is arranged, so it travels with its character; at the end of a
  right-to-left line it sits left of the text. Pointer columns, Up/Down goals
  and Left/Right map through the arranged row ([bidi](bidi.md)).
- Native TextField/TextArea and editor paths share `ui.PaintBlockCursor`
  semantics. Embedded terminal applications may control blink/steady timing,
  but DECSCUSR shape requests are normalized to the same block geometry.
- Cursor visibility derives from the App-owned Unix-millisecond frame clock;
  floating Hosts receive the same frame through `ComponentWidget`. Focused
  frame-sensitive windows alone invalidate on idle ticks. `ColorCursor` maps to
  the softer muted palette before reverse-video, never full foreground white.
- A caret paints only for the actual input owner. Nested deck and floating-window
  Hosts retain their own focused control, but parent/window focus gates its paint.
  Terminal focus reports suppress every caret on blur and restore the remembered
  owner on focus, without changing text, selection or keyboard focus. A terminal
  that does not send focus reports cannot signal OS-window blur.

Windows console text is decoded once, before routing to the composer, editor or
field. Key release is not a second text insertion. ConPTY can commit UTF-16
text on an Alt release; discarding those records loses joiners and variation
selectors.

## Clipboard

- **Bracketed paste (`tea.PasteMsg`) is the primary paste mechanism.**
  Ctrl+V (KeyPressMsg) is a fallback: the control emits `ActionTextPaste`, the
  clipboard is read off Update, and `nativePasteDelivery` re-enters the text as
  a `tea.PasteMsg` through the exact component that asked (dropped when it is
  unmounted or replaced), so composites observe Ctrl+V exactly like a bracketed
  paste. Never insert into the leaf directly: wrappers would miss the change.
- **Pasted line breaks are decoded once.** A terminal sends the line breaks of
  a bracketed paste as CR (xterm, Windows Terminal), and the Windows clipboard
  holds CRLF. `App.Update` passes every `tea.PasteMsg` through
  `ui.PastedLineBreaks`, so the composer, fields and terminals receive LF and a
  multi-line paste keeps its lines. Direct TextArea and composer paste entry
  points use the same idempotent decoder because clipboard delivery can target
  a retained control without re-entering App.Update. The editor then applies
  the document's own terminator. Never strip a pasted CR before decoding it.
- **One clipboard owner per shell.** Editors, composer, terminal and mounted
  controls submit exact text to the same ordered worker before scheduling I/O.
  Explicit clipboard reads and writes run in request order. Each result returns
  to its initiating control, even after a focus move; a closed or replaced owner
  cannot receive a late paste. Repeating Paste does not cancel an earlier paste.
- The local system clipboard is authoritative when readable. If a local write
  fails, or Crude runs inside SSH with no local desktop, Crude sends the copy to
  the host terminal with OSC 52 and can paste that explicit copy within the same
  shell. When a desktop read fails, that copy takes precedence over an OSC 52
  query, which tmux may not answer. **Copied in Crude** confirms only the
  in-window copy.
- **tmux gets every copy itself** (`clipboard.CopyToTmux`). With its default
  `set-clipboard external`, tmux drops the OSC 52 of a program, so a copy reached
  neither tmux nor the terminal. `tmux load-buffer -w` works with each setting:
  tmux keeps the text for its own paste and sends it to the terminal of the
  client, also over SSH. A desktop write does not replace this, because tmux
  keeps the display of the place where it started. `Ms` in `tmux info` means
  tmux knows how to send a request, not that the outer terminal accepted it.
  The footer confirms only the tmux copy. When no desktop clipboard can be
  read, Paste takes the newest tmux copy, from any pane.
- **Paste from the computer that runs the terminal:** use the terminal's
  own Paste action. It sends the current text as a bracketed paste, even
  when the terminal refuses clipboard reads. This is also the way to replace
  an earlier Crude or tmux copy with text from another application.
  If Ctrl+V reaches Crude over SSH and neither tmux nor Crude has a copy,
  an explicit text paste can ask the terminal for text (OSC 52). Zellij
  0.46.2 blocks these reads by default. To paste between its panes, use
  the terminal’s own Paste action. No change to Zellij permissions is needed.
  For tmux, `refresh-client -l%0` (for pane `%0`) asks the client to reply to this pane
  only. Crude checks the active pane, its tty and the single attached client;
  it never imports the desktop's text into a shared tmux buffer. Older tmux,
  a shared session or a nested terminal may not provide this route.
  There is no remote clipboard probe at startup, for snippets, for image-only
  paste, or for a browser. A paired browser gets every copy through OSC 52,
  and its shell uses no clipboard of the computer. A bracketed paste supersedes an outstanding SSH
  read. After two seconds without a reply, use the terminal's Paste action.
  Late replies are discarded. A readable empty clipboard is final.
- **When a copy stays in tmux:** check `tmux info` for `Ms`. If it is missing,
  `set -as terminal-features ',<TERM>:clipboard'` can describe a terminal
  that supports OSC 52. With two layers of tmux, or tmux on the local side
  of SSH, the outside tmux must also allow applications to set the clipboard
  (`set -s set-clipboard on`). This gives all programs in that server the
  ability to change the clipboard. Crude never changes this policy. See
  [tmux clipboard support](https://github.com/tmux/tmux/wiki/Clipboard).
- **One clipboard per desktop session** (`internal/clipboard`). Crude reads
  the clipboard of the display server it runs in. Linux uses native X11 selections or
  Wayland ext/wlr data-control without helper packages. The copy owner serves the
  selection until replaced. A compositor with data-control (KWin, wlroots,
  Hyprland, niri, COSMIC) is read directly, never through XWayland, whose copy can
  be older. Mutter (GNOME) and its forks have no data-control but give XWayland each
  new selection at once, so Crude uses XWayland there, in Vim's Wayland-then-X11
  order. Without either, wl-clipboard or the local terminal (OSC 52) can answer an
  explicit paste. A readable empty selection is final. Unsolicited or stale
  terminal replies are ignored. X11 can also use xclip or xsel. macOS, Termux and
  Windows keep their own system clipboard paths. On Windows Crude
  reads a picture from the clipboard itself: the original `PNG`, else `CF_DIB`.
  Every image-first paste asks for a picture before the text, so never start a
  helper program there; PowerShell alone took from half a second to seconds.
- Composer Ctrl+V checks for actual image bytes before it attaches an image.
  Some X11 clipboard owners send plain text in response to an image request;
  in that case the composer reads the text format. An empty bracketed paste
  remains image-only and never reads unrelated text.
- **Text areas splice pastes in one linear pass.** `TextArea` insertions never
  loop rune by rune, and wrap segment offsets come from one
  `rendering.WordWrapRuneRanges` walk per line, not one per visual row. Only the
  composer promotes large pastes off the UI; every other text field inserts
  the payload in place, so a multi-megabyte instructions paste must still
  return promptly.
- **Ctrl+C is copy, NOT back.** Never reuse Ctrl+C for navigation.
  Esc is the universal back.
- **One owner for text selection and copy**: `ui.TextClipboardTarget` +
  `textClipboardChord` in `tui/ui/text_clipboard.go`. Every text control
  (TextArea, TextField, and the composites that wrap them) accepts Ctrl+C and
  Ctrl+Shift+C (copy the selection), Ctrl+X (cut the selection, or the whole
  value when nothing is selected) and Esc (drop the selection, then fall
  through when there is no selection). Mouse release ends pointer capture
  and keeps the selected range in both editable and read-only controls. Only
  explicit Copy writes the clipboard. Hosts add policy on top:
  the chat composer clears its draft on an unhandled Ctrl+C. Its Esc ladder is selection,
  visible slash list, draft, then cancel the turn.
- **Line breaks and commits use the semantic chords** in `tui/ui/chords.go`:
  where Enter sends (the composer, single-line areas) the newline chord
  (Shift+Enter, Alt+Enter, Ctrl+J) breaks the line; in multi-line areas the
  commit chord (Ctrl+Enter, Alt+Enter) submits. Captions come only from
  `ui.FormatShortcut(token)`, resolved from the terminal keyboard profile, so a
  hint never names a key the terminal swallows.
- **Text clipboard menus** use `App.textClipboardMenuSection`
  (`tui/viewmodel/text_clipboard_menu.go`) for popup forms, filters, search
  fields and question-deck write-ins. **Copy selection** copies the range;
  **Copy** (or **Copy all** when a range is selected) copies the value.
  Opening the menu keeps the selection. Choosing **Copy selection** dismisses
  the highlight; Ctrl+C keeps it. The bottom-left footer confirms a successful
  write for both paths. Starting a new selection restores its copy hint.
  **Cut** follows Ctrl+X and uses the owning component's `Handle` so composite
  models stay in sync. The composer keeps separate actions for copying a
  selection and copying or cutting the whole draft, including attachments.
- Editable text and password fields in forms offer **Paste** on right-click.
  Use this if the terminal takes Ctrl+V. A late paste cannot enter a
  replacement field at the same position. **Masked controls (`TextSecret`)**
  accept paste but refuse Copy and Cut.

### Files and the desktop clipboard

Files uses the same ordered shell worker as text. **Copy** offers the selected
local paths, not a string with their names. Windows uses a Unicode `CF_HDROP`
list. On Wayland and X11 the file list is `text/uri-list` with `wl-clipboard`
or `xclip`. Without a supported desktop clipboard an internal copy still works.
**Copy path** and **Copy relative path** remain text commands.

**Paste** reads file references only, on request. The folder is the one
addressed at the time of the request. An external selection opens the same
copy or upload review as a desktop drop. A Windows Terminal empty paste
on a file row uses this route; a search field still owns its text.
An outside program cannot ask Crude to delete sources. A cut moves only
inside its original workspace. On Windows the paths and the clipboard
sequence must still match. SSH and browser shells never read the host's
clipboard, and a remote repository's paths never go to the local desktop.

## Desktop file drops

Drop on a **pane** to open a file, on **Files** to copy into the folder
under the pointer, or on a **composer** to attach. A file row names its
parent; space below the rows names the workspace root. An open file keeps
its regular editor or viewer. A single local folder can open as a workspace
through the normal switch and trust flow. A remote pane offers **Upload and
open**. Uploading to a draft stores a private attachment, not a workspace file.

- The paired browser and Kitty's [OSC 72](https://sw.kovidgoyal.net/kitty/dnd-protocol/)
  report cells. The shell checks the mounted tree, pane and composer at release,
  not the last hover. A drag offers copy only, never move. For a terminal across
  SSH, the terminal must supply the bytes. A path on the other computer is not
  a path on this one.
- For a local file, **Alt+drag** from the tree or a named file tab offers a
  copy to Kitty. The window manager must pass Alt+drag to the terminal.
  Kitty can report the first movement cell rather than the press cell; the
  captured tree row or tab still determines the file. A terminal request
  alone does not authorize an export. On Linux X11, Kitty 0.50 can show the
  incoming hover without delivering a drop. The same GTK drop completed
  with Kitty 0.51.1+nightly.2026-12-21.9775db3406. If a drop does not
  arrive, use the path paste below or open the file in Ghostty.
- Other terminals can forward a drop as a bracketed paste. Crude recognizes
  whole lists of absolute native paths, terminal quoting, escaped spaces and
  local `file:` URIs. It never evaluates shell syntax. Windows Terminal can
  also supply a pointer hint from the focused text grid. Because a paste is
  indistinguishable from a drop, review the target first. **Paste text**
  keeps the original text. **Place…** lets you point at a different destination.
  Settings fields, other popups and embedded terminals keep their paste behavior.
  A terminal that sends only keystrokes does not identify a drop.
- Choose at most 128 regular files, up to 64 MiB per transfer. Links, directory
  uploads and remote URI authorities are not file transfers. Existing names
  are not overwritten. **Stop** cancels remaining work; completed files stay.
  The desktop source is never removed. Approval to attach is not Send.

## Composer

- On desktop a nonempty main draft offers **Send**, or **Note** while the
  agent accepts steering. Text, chips and suggestions share the same reserved
  width. The action uses the same draft receipt and dispatch as Enter. It
  cannot submit a newer draft. The activity line keeps **Stop** separate
  while you type. A compact composer with an empty draft shows Stop only
  once, in its existing action slot.

- On touch phones the main composer is an inset field above the dock. Its
  recipient hint stays visible while empty, including during focus. The
  existing `TextArea` wraps inside the outline, leaving a separate Send or
  Stop target. Taps in the text never expand into that target. The shell
  checks the draft revision or exact run again before acting. A short grid
  gives the last text row priority over the bottom border. The desktop
  line count needs a separate header. It never covers a phone draft.
- Elsewhere an empty, unfocused main composer shows a short hint for the recipient,
  the current send or steer action and how to attach files (the Attach File
  shortcut, and right-click when there is room). Words drop at narrow widths;
  none is cut. It disappears when the composer owns focus,
  even while the caret blinks, and never enters the draft. A blocking decision
  leaves space to draft but does not promise that Enter will send.
- Type `/` at the start of a word anywhere in a draft to open the full-width
  list immediately. While it is open, Send gives its space to the list.
  The list shows up to eight rows, with name prefixes first, then matches in
  descriptions. For example, `/model` offers **settings** before or after prose.
  Click a choice or press Enter to run it. Esc closes the list without changing
  the draft. Tab completes a whole command line
  or runs the choice inside a prompt. A command inside a prompt removes only
  its name and keeps the rest of the draft. With no list, Enter never chooses
  a description match. A path such as `/usr/bin` stays plain text.
- Type `@` at a word boundary to search installed skills and configured MCP
  servers above the composer. The caret stays in the draft. Up and Down
  select a row; Enter, Tab or a click replace only `@query` with its chip.
  This does not send the draft. Esc closes the list and keeps the text.
  Enter cannot send through a list with no selectable row. Email addresses,
  pasted text and restored `@` tokens do not open it. Undo restores the
  typed token in one step. See [composer mentions](capabilities.md#composer-mentions)
  for send, steering and scope checks.
- An inline attachment stays on one row. If it does not fit beside the text,
  the whole chip moves to the next row. A chip wider than the text column
  fills its own row with a shortened label. Movement, selection, edits and
  undo use the full chip, not the shortened text. Space before it inserts a
  space. To open the attachment, click its chip.

- Enter acknowledges on the next frame: the submitted draft stays intact and
  dimmed until the core's durable receipt clears it (`MarkSending` /
  `ClearSending` by draft revision); editing it ends the sending state. The
  composer carries no status text: the chat activity strip reads "Sending"
  while this shell's admission is pending (`AgentSending`, shell-local) and
  "Preparing" within a frame of the receipt.
- Composer height is a viewport, never the draft's total row count: grow from
  one to six text rows and scroll internally without trimming text. The composer
  can use a third of the pane height, or half while the slash list is open
  without a session deck. Paint a quiet visible-row
  range when clipped. Unchanged layout must not reset wheel scroll; cursor
  navigation/edits and real geometry changes alone reveal the caret.
- Composer pastes attach at 4 KiB, or eight logical lines with at least 512 bytes
  of trimmed payload, or ten wrapped rows with at least 1 KiB of trimmed payload.
  Wrapped checks use the actual text column with a 40-column evaluation floor so
  a tiny terminal cannot promote a little text. Short prose and small lists stay
  literal; typing/resizing/restoring a draft never promotes it automatically.
  Bracketed paste and image-first Ctrl+V share this policy.
  Persist large pastes off Update, preserve gesture order, block Send until
  persistence completes, and fence results to session/agent/workspace/draft.
  A failed or unbound store never falls back to dumping the wall into the input.
  With **Open attachments in → Crude**, a composer pasted-text chip opens a
  normal editable document tab in the initiating pane. A file-backed paste
  opens its original file on the core host. An inline paste becomes a private
  session file on first editor open, preserving its ID, label and exact bytes.
  The normal editor owns unsaved changes, Undo, Save and disk conflicts. Opening
  the tab never submits or clears the composer draft.
- Clipboard images use binary `CreateRequest.Data` throughout the connected/local
  capture path, never Base64 text in `Content`. Validate MIME/signature before
  storing. Faulty already-stored image captures are explicitly excluded from
  preparation with durable context evidence and a user warning, preserving the
  original input, good attachments and files while work continues. Ownership,
  permissions and storage failures remain fail-closed; never replay old effects.
  Connected image admission reuses its already-committed recovery envelope at run
  start. Token estimation decodes each multipart message once and never counts
  Base64 payload as text. Ctrl+V and bracketed paste are exercised with both inline
  and multi-megabyte chunked images under the race detector, retaining exact bytes
  once in the provider request and the existing user-visible completion deadline.
- Attachment paint and hit testing share `ReferenceChips` geometry. With Nerd
  Fonts a pill starts with the icon of its kind, and the brackets of its token in
  the text paint as round ends. Copied and sent text does not change. Filename
  bodies open; separate three-cell remove targets only detach the draft.
  In Crude, a named file uses its existing tab, including hidden tabs in
  nested panes or floating windows. Prefer a view in the initiating pane,
  then a view already shown elsewhere, then a hidden view in tab order.
  If no view exists, open the file in the initiating pane. Do not create a
  file when its source is missing.
  Ask Crude records the selection start or caret as an exact source position.
  Opening it in a draft, sent message, or saved prompt lands at that line and
  column. A Markdown preview shows Source for this jump; Side by side stays
  Side by side. A file-only attachment keeps the view mode and caret.
  The attachment label names both the chip and the inline token. Named
  captures start with the file or source name; pastes without a source name
  get a numbered label. A rename or collision suffix affects both surfaces.
  Recall preserves custom labels. If an older named capture has a generated
  label such as `Code4`, recall uses its saved source name in the new draft.
  The saved prompt and sent text do not change. References without a known
  source location show captured content; a snapshot path is not a source.
  Captures without a named source open in normal floating pane windows:
  an image viewer for images or an editable copy for sent or saved text. They move,
  resize, dock and close like named files. Opening a capture again focuses
  its existing tab, not another window. Draft pastes that open for editing
  still use their regular document tabs. Images decode bounded media off Update;
  connected reads use the exact reference owner's verified media download, not
  a server path interpreted on the client. Bulk read metadata omits captured text;
  it is validated against the complete entity's opaque revision and never replaces
  that entity in the client replica. Preview decode is bounded to 32 Mi
  pixels. Loads are fenced to the reference, session, pane and workspace;
  workspace replacement cancels shell I/O and shutdown joins it.
  Existing text-store reads/imports are bounded synchronous operations
  off Update and may finish before cancellation takes effect; stale results
  never reopen the window. Exact-content saves retain the editor on failure.
  External opens run off the UI thread through `fileio.OpenDesktopPath` (native
  Windows associations, macOS `open`, Linux `xdg-open`) for explicit desktop
  actions and other file types. History previews import session-owned copies;
  they never edit history assets.
- Composer copy and cut keep what they put on the clipboard: Ctrl+C/Ctrl+X on
  a selection, Ctrl+Shift+C, Cut without one, and menu Copy/Cut record the text with the
  exact attachment spans it shows (`input.PromptFragment`) in one per-window
  `PromptClipboard` shared by every composer and session draft. Other
  applications get the text with labels. A paste whose normalized text equals
  the recorded text reproduces the attachments off Update: the same session
  keeps the same attachment, another session of the workspace imports its own
  copy (`reference.import` with `source_session_id`), and labels follow the
  destination. The paste joins the ordered paste queue, holds Send, lands at
  the caret, and cleans up copies if its draft owner changed. Plain copies
  clear the record, so unrelated text never gains attachments.
- Memory Off excludes new prompts and attachments from application history.
  The submitting shell checks the session at submission and acceptance. The core
  checks the session again before recording, including requests from stale shells.
  Existing entries and the conversation are unchanged.
- Prompt history entries retain exact chip spans and immutable attachment
  snapshots, not session-local labels alone. `history.Store` is the sole recall
  source; input emits owner/generation-keyed recall events, and
  `promptrefs.Store.RestorePrompt` imports session-owned media off the UI
  thread. A late result never overwrites a newer draft. Missing media fails
  closed; history eviction must not delete a session's restored attachments.
  **Memory → Prompts** reads the application store in any project. Its Project
  column shows the sender's project, or **Unknown** if the saved entry has no
  origin. New entries keep additive project/session fields in the current
  versioned file; older entries are not relabeled by guessing from text.
  Up and Down in the composer walk only through the prompts of the open project
  (`syncPromptRecall`), also after a switch to another workspace. `/history` and
  **Memory → Prompts** show those of every project and name the project of each.
  Deleting one entry updates the same store as `/history` and removes unused
  history assets, not the original conversation or imported attachment copies.
- An answer draft browses a history only when its owner sets one
  (`SetHistory`).
- An edit of a recalled prompt ends the walk through the history. This includes
  a new line, a paste and a cut. Down then never replaces the edited text.
- `input.SendControl` is the one definition of Send for a mouse and keys. The
  chat composer shows it only when there is something to send.
- Composer session activation owns reference binding and draft restoration,
  never Paint. Warm sessions retain their complete editor; cold loads are
  activation/revision-fenced and cannot overwrite explicit history recall.
  Bind the destination store before installing exact spans. Typing a chip
  label does not attach it. Send, queued input and steering keep each chip's
  identity and rune offsets through admission and transcript reload.
  A cleared conversation gives its unsent prompt to the agent that replaces it
  (see [Clear a session](session-commands.md#clear-a-session-clear)).
  Flush inactive queued drafts, and never let a stale paste completion consume
  another session's numeric paste ID or release its Send barrier.
- Permission, question and tool-projection lifecycle events never own the chat
  composer. An automatic deck never moves focus; a floating modal may do so.
  Opening or completing either must preserve the exact draft text, attachment
  references, cursor, selection, undo state and history position. Only explicit
  send/clear/cut actions consume those values; `blocking_complete` must never
  reset the input model.
  Docked agent questions/confirmations are pending continuation, not global shell
  modality. Deliberate composer focus may edit a future draft, but plain Enter
  cannot send or steer while that prompt remains unresolved; it keeps the draft
  and moves focus to the visible deck instead. Slash commands and newline
  editing remain available. Question write-ins use the composer keys:
  Enter goes to the next step (the review after the last question) and the
  newline chord breaks the line; nothing bypasses the explicit Submit.
- A question write-in **is** the composer: each question owns an
  `input.Model` made by `NewAnswerDraft` (answer mode), so editing, undo,
  chips, large-paste promotion, copied fragments with attachments, Ctrl+V
  image-first paste, empty-paste image capture and Attach files have one
  implementation. Answer mode only changes the deck keys (Enter → next step,
  Up on the first line → choices, Down on the last line → actions) and removes prompt history, slash commands
  and the top rule. The shell's attachment handlers take a `composerTarget`
  (the session composer or one question answer) instead of `App.Input`; each
  asynchronous result carries its target and draft epoch and is dropped when
  that question is resolved, replaced or the session changes. Write-ins store
  attachments in the **asking** agent's session, which can differ from the
  active one (a floating Errand request). Attach files (Ctrl+P) from anywhere
  in a focused question attaches to the question on screen. A chip of a
  background session's request opens after Inspect agent. Submit sends each
  answer's reference IDs (`question.Result.References` →
  `ResolveQuestion`/`Decide`/`QuestionControlRequest.References` →
  `conversation.BlockResponse.HumanReferences`); the run resolves them with the
  prompt-attachment reader into the question tool result, after the answer
  text, and the asking model's media policy admits each media part. An
  attachment that cannot be read or sent becomes an `<unavailable_attachment>`
  note in place; it never fails the run. Cancel and options-only answers send
  no attachments. The run also names those references by label
  (`tools.ToolResult.References`): the live `tool_result` event and the
  persisted result row carry them as `attachment.Target` spans of the answer
  text, so the transcript shows each label as a chip that opens the exact
  reference, live and after reopening, as a prompt chip does. Results stored
  before this change have no spans; their labels stay plain text.
- Submitted-input receipts also fence draft/editor state, owner epoch, generation
  and workspace. Cursor, selection, scroll, references and undo/edit ABA changes
  protect a newer draft from consumption. Stop preserves admitted input in chat
  and context, never in the composer. Stop of a session compaction retains
  waiting messages in chat only, marked **Cancelled**. A session compaction
  takes messages, not steering notes. Exact-owner late semantic evidence remains
  static after terminal acknowledgement; only a new runtime generation reactivates
  work. See `docs/reference/interaction-matrix.md`.
- Connected Enter uses one core admission path for both normal input and steering.
  The execution owner chooses steering, queued input or a fresh turn; a lagging
  shell cannot send to an already-completed inbox. Steering acceptance requires
  the exact immutable event/run/epoch receipt, and storage/transport uncertainty
  never causes an alternate send or consumes a newer draft.
