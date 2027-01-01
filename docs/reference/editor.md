# Editor and Language Servers

> Status: Current reference — editor geometry, motion, dirty/save authority, gutter projection and LSP transport.

Live text in connected shells is owned by the core's shared document service
([core client protocol](core-client-protocol.md#shared-resources-and-private-state));
editor PieceTables are optimistic projections of it. This page covers the editor
engine and its invariants.

`crude PATH` opens an existing file directly in the editor and uses its parent
as the workspace. A missing leaf opens as a named draft until manual Save.
The file tree starts collapsed for this launch, not as a saved preference.
Ctrl+B shows it again. The file shell does not request language servers for
this view. **Open folder as workspace** in Notices promotes the attachment
in place, retaining unsaved text and undo. See [startup](core-client-protocol.md#startup-before-workspace-attachment).

## Shared document publication

A named editor open requests the project indentation settings with the initial
text. The core reads them for that view and reports a configuration error
separately from an open failure. Reload still uses the same settings reader.

Edits queued while an earlier edit crosses the link travel together. The core
checks the base revision once and commits the ordered groups and their receipt
in one transaction. A bad later group commits nothing. Each original group
keeps its own revision, undo history and peer publication. No delay is added
to collect keys; the first ready edit still goes immediately.

Every connected open registers one document topic. The first publication is a
snapshot boundary; subsequent publications carry ordered revision operations and
savepoint/path state, not another complete text fetch after each command. The
core remains the text, LSP, undo and save authority. Edit/undo/redo/format/save
results are private command evidence; they do not replace the shared publication
clock or consume another editor's pending draft.

On Update, the adapter validates the owner, document, base revision and exact
subscription token, prepares the full canonical update plus optimistic edit and
anchor rebase, then commits all prepared state atomically. Failed preparation
leaves the previous editor state intact and retains private recovery evidence.
Only successful application releases the topic's applied ACK. Cursors, selection,
scroll and pending optimistic text remain private. Ordinary typing, save and
idle ticks do not invoke `SyncDocument`; explicit recovery and final shutdown
reconciliation retain that API.

After the program exits, shutdown fences document topics and reconciles pending
text against the exact canonical revision before using the same command capturer.
This source-readiness evidence is local to that exclusive flush and expires when
the revision changes. It does not fabricate a topic-applied ACK, unlock ordinary
Update admission, save the file implicitly or replay an uncertain command. A
refused read leaves pending private text available for the recovery barrier.

A warm retained-session resume continues the applied topic cursor. A cold reset
cannot prove that an unresolved private edit was applied: it enters conflict
instead of silently replacing text or replaying it under a new identity. A
request still in flight is sent again with its original identity; the core
returns the recorded outcome, and only an outcome it lost asks the user.
Close/reopen, draft resolution, workspace switch and shutdown invalidate exact
per-open generation tokens, including publications already queued to Update.
Switching away and back to the same port does not revive an old token. Discarding
edits that did not reach the shared document backs up private evidence first; it
grants no permission to overwrite an external disk conflict. See [private shared-editor recovery](core-client-protocol.md#shared-resources-and-private-state).

## Unsaved changes, discard and disk conflicts

The core document owns the decision state; the shell only asks.

The Workspace panel header shows **Unsaved documents (N)** when the workspace has
unsaved changes. Select it to open all of them without saving or discarding
anything. It uses the same live documents as the workspace row menu.

**Unsaved documents** in the workspace row menu includes dirty shared
documents without a visible tab, including unnamed buffers. The selection
uses `document.open_unsaved` to check the retained identity and dirty state
while attaching the editor. It never substitutes disk contents or a file
viewer, even for a missing file or a text buffer with a viewer extension.
Saving or discarding before the action makes that selection stale. Private
editor recovery is separate.

- Closing the last view of a changed file asks **Save / Discard / Cancel**
  (`ui.BuildDirtyCloseFrame`). Discard sends one `document.reload`: the text
  becomes the saved file as one author undo group, then the view closes. An
  unnamed document becomes empty, so closing frees it. Closing one of several
  views of the same document never asks. The editor context menu has
  **Document → Discard unsaved changes**, the same reload without closing.
- An open file that changes on disk is applied at once by the core
  (`livedoc.Service.reconcileLocked`), never at the next Save or close:
  - Saved text follows the file with the smallest exact edits
    (`worktree.TextEdits`), so carets, selections and folds away from the
    changed lines stay where they were. An in-place writer can truncate a
    file before writing its replacement. For a watch notification that would
    erase all saved text, recheck the file after 16 ms. A nonempty write
    supersedes the pending check immediately. A lasting empty file is a real
    edit. Explicit reloads and transaction checks never wait for the timer.
  - Unsaved text takes the external changes when they touch no unsaved edit: a
    strict three-way merge (base = saved text, ours = document, theirs = file;
    `mergeDiskEdits` with `document.Rebase`, which refuses touching edits). A
    change made the same way on both sides is no conflict. The file becomes the
    save baseline and the user's edits stay unsaved. Both commits use
    `document.DiskRequestID`, so shells know the user did not make them.
  - Anything else (overlapping edits, a changed encoding, an unreadable file,
    a save in flight) marks the document in conflict and refuses saves with
    fault code `document_conflict`. A later file that merges, or the saved
    bytes coming back, settles the conflict by itself. A deleted file also
    sets `Snapshot.Removed`.
- One shell policy decides what the user hears (`editor_disk_awareness.go`).
  It speaks only when unsaved work is affected, and once:
  - Saved text that followed the file: nothing.
  - External changes merged into unsaved text: one info notice, which opens
    the file.
  - A conflict or deletion: every view of the file shows the disk bar
    (`ui.NoticeBar`, `editorDiskBar`) with **Compare** / **Overwrite** /
    **Discard** (deleted: **Recreate** / **Close**); the tab is marked and its
    tooltip says why. A warning notice comes only when no view of the file is
    visible.
  - Each file says each thing once until its text is saved or discarded.
    Notices raised within 300 ms (a branch switch, a formatter run) are one
    notice naming up to three files. Whatever ends the state (any choice, the
    file changing back, another window) removes the bar and closes a waiting
    **File changed on disk** dialog.
  The shell does not autosave a conflicted file. For a deleted file, **Recreate**
  and Ctrl+S write the open text in its original encoding, without formatting.
  The write can only create a missing file. A new file at that path is never
  accepted as a baseline or overwritten by this action. Failed writes leave the
  text and savepoint intact. **Close** closes only that view. With unsaved
  edits in the last view, the normal close prompt applies. Discard restores
  the last saved text as an undoable edit without writing the missing file.
  For a changed file, a manual Save opens **File
  changed on disk** (`ui.BuildDiskConflictFrame`): **Overwrite**, **Discard**,
  **Compare**, **Cancel**; a save that meets the conflict in the core opens
  the same dialog. The bar and the dialog share `applyDiskChoice`.
- `document.reload` with a `document.Resolution` settles the conflict: the
  current file becomes the save baseline and the text stays (Overwrite) or
  becomes the resolved text (Compare, then Save). A resolution made against a
  compared file carries that file's hash; a newer file fails as a conflict, so
  an unseen version is never accepted. A resolution also carries the editor
  revision it was made against; later typing refuses it before any command.
- Definitive save or reload failures are notices, never a blocked editor. Only
  edits that did not reach the shared document open **Changes not applied**.
  If the disk fills during a write, the notice or **Save File** window tells
  the user to free space. A failed staging write keeps the original file and
  the unsaved text. Save again after freeing space.

## Motion

- Display geometry is never source text. PieceTable positions resolve through
  the shared grapheme/tab conversion; arrow motion, pointer landing, selections
  and deletion use complete source units. A tab is one unit, not its expanded
  spaces; a combining/ZWJ/modifier cluster is never split by a visible edit.
  Exact inverse edits use byte offsets, including inside a newly joined cluster.
  A selected source range returns an owned string copied from that range, not a
  copy of the whole document; later edits cannot change the returned text.
- Backspace within leading whitespace removes to the previous indentation stop,
  never into following words. At line start it joins the previous line; Delete
  at a line end (including an empty line) removes the complete terminator. CRLF
  is one terminator, excluded from line content. Enter follows the document's
  first terminator and uses the catalog's Smart Enter rules, including matching
  bracket pairs and comment leaders. Paste gives every pasted line break (LF,
  CRLF or a lone CR)
  that same terminator, so a paste never mixes terminators or leaves a bare CR
  inside a line. A terminal sends the line breaks of a bracketed paste as CR;
  see [text input](text-input.md#clipboard).
- Left/Right without Shift collapse an existing selection to its directional
  edge. Tab indents every selected line, including a single-line selection;
  Shift+Tab outdents. Vertical motion retains its desired column while snapping
  each landing to a valid source boundary.
- **`Editor.moveWordLeft` must keep climbing across blank lines**: word-left
  from a line start must skip whitespace-only lines and land on the previous
  line's last word start (guarded by `TestMoveWordLeft_CrossesLines`). A
  b323a3b rewrite once replaced the climb loop's `continue` with `return`,
  parking the cursor on blank lines — and SA4004 flagged it as a dead loop.
  When a "dead loop" warning appears, check for a swallowed `continue` first.

### Native editing actions

The editor owns one typed action path. Keyboard shortcuts, the editor menu,
**Editor actions** (Alt+/), and exact-view semantic controls use the same
operations. The searchable action picker reuses the command-palette frame and
filter; the global palette still omits context-bound commands. A retired picker
or menu cannot edit a different view or a newer source/selection.

- Ctrl+D duplicates the line or selection; Ctrl+Shift+D remains an alternate.
  Alt+Up/Down moves lines; Ctrl+Shift+K deletes them. Ctrl+Shift+J joins lines
  with one space. Joining is lexical, not a language-aware rewrite.
- Shift+Enter starts a line below; Ctrl+Alt+Enter starts one above. On terminals
  without modified Enter, the shared chord labels show Ctrl+Alt+O and
  Ctrl+Alt+Shift+O. Each uses the document's indentation and line terminator.
- Ctrl+L selects the line, then extends by a line on repetition. Alt+W expands
  the selection; Alt+Q restores its exact prior range and caret. Current
  native syntax nodes and lexical bracket interiors precede line/paragraph/file
  ranges by containment. Independent selection, movement, source or buffer changes
  retire the growth chain. No stale parse is used as a source range.
- Ctrl+Up/Down moves between paragraph boundaries; Shift extends the selection.
  Alt+B/F moves across identifier parts, including camel case, acronym boundaries,
  underscores and digits without splitting a grapheme. Alt+Shift+Left/Right
  extends the selection (Shift+Alt+F remains Format Document).
- Ctrl+Alt+B goes to the matching bracket; Shift extends the selection. Exact
  syntax/lexical results exclude strings and comments. Both delimiter cells use
  restrained accent ink. Missing or stale results never manufacture a match.
- With no selection, Ctrl+C copies and Ctrl+X cuts the caret's whole line,
  including its line break, as with VS Code's default
  `editor.emptySelectionClipboard` (`tui/editor/clipboard.go`, ported from
  `getPlainTextToCopy`, `DeleteOperations.cut` and `_simplePaste`). Pasting that
  line inserts it above the caret's line and keeps the caret on its text. Several
  carets on one line copy the line once. Whole-line metadata belongs to the
  shell, not the process, and a copy from another surface clears it.
  Shift+Delete cuts, Ctrl+Insert copies and
  Shift+Insert pastes in the editor, as in JetBrains IDEs and VS Code on Windows;
  so Shift+Delete with no selection removes the line. Text fields and the chat
  composer keep their own Shift+Delete meaning.
- Ctrl+U undoes caret and selection moves, and **Redo caret move** in the action
  picker redoes them (`tui/editor/cursor_undo.go`, a port of VS Code's
  `CursorUndoRedoController` and its tests). They never change text or the
  document's Undo history; any source change clears them, and they keep the last
  50 states. Alt+Shift+I (VS Code) or Alt+Shift+G (JetBrains) adds a caret at
  the end of each selected line. VS Code's Ctrl+Shift+L and Ctrl+F2
  also select all occurrences, and `Ctrl+Shift+\` also goes to the matching
  bracket. Alt+PgUp/PgDn scroll the view by a page without moving the caret,
  as in VS Code. Terminals that cannot report these modified keys still offer
  every action through the action picker.
- The action picker also offers case conversion, line sorting/reversal,
  character transposition, indentation and comment toggling. Text mutations
  are one native transaction with one Undo step; read-only views expose only
  selection and movement. Ctrl+W still closes; Ctrl+Y still redoes.

An action queued behind connected Undo retains its action ID in private recovery
alongside keys and paste. Recovery validates the ID and reconciles the original
history receipt before replay; it does not turn an old menu into authorization.
The tests cover native keys, picker filtering, menus, exact-view controls,
Unicode/CRLF, two shells, imported snippets, history and deferred recovery.

### Indentation and block-only comments

Tab, Enter, Backspace and selected-line indentation use one policy on the shared
source table. Explicit file choices override applicable EditorConfig, workspace
and application choices, detected indentation, then defaults. Indent size, tab
width and tabs/spaces remain separate. Changes reproject existing source anchors
without editing bytes or history. Linked panes share the policy; another shell
has its own explicit file choices.

The header's **Spaces: N** / **Tabs: N** opens the existing native menu. It offers
style, indent size, tab width, Detect from text, Use project settings and Reload
EditorConfig. The two conversion actions rewrite only leading whitespace, preserve
its display width and line terminators, and undo once. Indent/outdent replace the
complete leading run: a two-column step inside an eight-column tab does not delete
the whole tab or misplace a selection. Explicit Reset wins over late pane restore.
The action picker, editor context menu and semantic controls share these operations.

Detection inspects at most 2,000 lines and 256 leading spaces per line. It caches
by shared PieceTable revision and uses the most frequent neighboring space-indent
step of 2–8 columns, or tabs. Ambiguous content uses the effective tab width. Enter
between a padded matching pair consumes the old padding and aligns the closing
line in the same Undo transaction. Explicit comment-continuation text keeps the
source padding required before its closing marker.

Smart Enter uses ordered `on_enter_rules`, `indentation_rules` and `brackets`
from the catalog's `editing` data. The built-in rules are copied from 22 language
entries in VS Code's pinned language configurations; each authored note includes
the file, commit and SHA-256. The consumer follows VS Code's Enter, inherited
indentation and electric-bracket support, with no language-named Go branches.
Explicit rules take precedence over bracket fallback and indentation inference.
Comment leaders, case labels and one-line body indentation follow those rules,
not a Crude language heuristic. A new catalog pack uses the same consumer.

Current source syntax removes configured brackets from string/comment/regex
contexts before matching. Provisional paint and stale syntax never authorize an
indent rewrite: Enter then inherits only the current leading whitespace, and a
closing key stays literal. The electric fallback aligns a first closing bracket
with its proven opening line when no indentation pattern applies. Paste and
completion remain literal insertions. Scalar and multiple-caret plans share one
recipe and the existing document/history transaction, including tabs, independent
indent/tab sizes, CRLF, linked views, selection replacement and one-step Undo.

Patterns retain ECMAScript lookahead, backreferences and flags through the pinned
`regexp2` dependency, not a partial RE2 translation. Matching errors fail closed.
Input matching skips lines over 16 KiB; inherited indentation and bracket lookup
stop after 2,000 preceding lines and refuse an unknown match. The engine's timeout
is a safety check with a coarse clock, not a strict two-millisecond input-latency
guarantee. No native parsing, file I/O or LSP on-type formatting runs in Update.

The pinned official EditorConfig parser owns parent traversal, `root`, section
order, glob matching and `unset`. Crude consumes `indent_style`, `indent_size`
(including `tab`) and `tab_width`; it never executes project code or rewrites a file
on open. Reads run on the selected core, fenced by live document owner/path and
shell generation. Initial file-open preparation supplies policy before mounting.
Saved project-file changes refresh retained views; Reload also checks ancestor
files outside the workspace watcher. Four background refresh reads may run per
shell; cancellation retains a slot until the exact read retires. Shutdown joins
all reads through the existing client-I/O owner. Invalid or oversized configuration
keeps the last valid policy and offers Reload; it is not a successful partial read.
Configuration files must be regular and at most 1 MiB. Widths use the editor's
existing 1–32-column bound. Private pane memory restores sparse file overrides;
EditorConfig and inherited preferences are read again, never stored as overrides.
Other EditorConfig save policies are separate work; reading indentation does not
silently enable whitespace cleanup, encoding conversion or line-ending changes.

Ctrl+/ uses catalog block delimiters when the language has no line prefix.
Each nonblank line is wrapped. Mixed selections keep already-wrapped lines;
all-wrapped selections unwrap. Partial block delimiters are left intact rather
than nested unsafely. Cursor/selection and Undo remain on the normal edit path.
General multi-line block-comment editing remains in the
[complete editor plan](../plans/editor-parity.md).

## Display preferences

The existing Editor preferences apply to new and open document views, including
linked splits and settings changes received from another shell. Reset removes
the scope's choices and restores live inheritance. They do not change source,
selection, history, the savepoint or dirty state.

- **Tab size** controls tab-stop width (1–32 columns), and the default indentation
  for files without a detected style. Every linked view of one table shares it.
  Cursor, selection and retained history use source-byte anchors across changes;
  syntax, diagnostics, search, inlays, ghost text and pointer hits reproject through
  the same width. Native parsing and canonical source revisions do not change.
  Back/Forward retains line and source-byte column, not an old display column.
- **Line numbers** is on by default. Stored editor choices decode onto the
  built-in defaults, so an editor section without `line_numbers` keeps the lane;
  only an explicit off hides it. Hiding removes only the number lane. Diagnostic and change lanes remain
  visible and actionable. A changed gutter retires pointer capture and reveals
  the same source caret in the new geometry.
- **Syntax colors** selects the pinned Chroma palette's source-token colors.
  Application chrome and selection keep the application theme. Light variants are
  used where available; source ink meets 4.5:1 contrast on the editor background.
  Theme/palette changes clear projected colors, not the current parser result.
- **Show whitespace** paints spaces as `·` and the first cell of each tab as `→`.
  **At edges** shows only leading/trailing whitespace; **Always** includes internal
  spaces and tabs. Expanded tab cells keep their source geometry. Markers never
  enter copy, search, save, snippet text, inlays or ghost suggestions. Per-line
  whitespace geometry is cached with the exact source line, not rebuilt per frame.

- **Word wrap** fits long source lines to the text viewport. **Wrap at column**
  uses the full viewport at 0 (the default). A positive value caps the width in
  terminal columns, and narrower panes still wrap sooner. The column has no effect
  when Word wrap is off. Continuations show a muted mark. Up/Down and page keys
  move by visible rows; Home/End first use that row, then the source line. A soft
  boundary has two visual caret locations but never adds a source byte. Horizontal
  scrolling is absent while wrapped geometry is ready.

- **Line direction** changes reading order, not alignment. Every source row
  starts at the left margin. **By line** (default) follows the direction of
  prose inside the code. Indentation, code delimiters and blank lines stay on
  the source grid. Horizontal scroll moves a window over the arranged row;
  it cannot change glyph order or which source character a visible cell hits.
  Only soft wraps change row boundaries. See [bidi](bidi.md).

**Indent with** and **Indent size** supply inherited policy. Detect and zero
select source detection; project/file choices still take priority.

### Markdown, Typst and SVG files

A Markdown file (marked `"preview": "markdown"` in the language catalog, such
as `.md` or `.markdown`), a Typst file (`"preview": "typst"`: `.typ`) or an
`.svg` file opens in an ordinary editor tab with the same left tool strip as image files: **Preview**,
**Side by side** and **Source**. The active mode stays highlighted when the pointer
leaves. Hover over an icon for its name. The
**Open documents in** setting (`editor.markdown_view`) chooses how a tab opens;
Preview is the default. The toolbar, Alt+V (next view) and the palette's Markdown
Preview, Markdown Side by Side and Markdown Source commands change one tab.

- A command that needs the source opens it in the same tab before it runs.
  This includes Go to Line, Git Blame, line changes and line history, code
  navigation, rename, code actions, formatting and folding. A notebook shows
  its JSON source. Other tabs, even another view of the same file, keep their
  mode. Find, copy, zoom and the reader's own navigation stay in the reader.
  A reader without a source view keeps its own shortcuts, such as Ctrl+G
  for a page in a PDF.
- Text that is still being written stays on screen. An SVG file that does not
  exist yet (`crude new.svg`) and an SVG tab that just gained a preview (its
  first Save, or a rename from another type) open Side by side when the setting
  is Preview, because the SVG preview alone ignores typing. A Markdown Preview
  takes typing itself. A rename within the same format keeps the view. A rename to another format rebuilds the preview or
  lets the editor take the whole tab.

- The editor stays the only owner of the text, save, undo, recovery and
  language features. A Markdown Preview is the live view
  (`tui/screens/markdownlive`): the rendered document that you edit in place.
  It shares the caret, the selection and the undo history with the source
  editor, so a switch to Source or Side by side keeps the caret where it was.
- Click or move the caret to edit. The active line shows its heading,
  emphasis, link and inline-code delimiters without losing their styling.
  Lists keep their markers and tasks keep their checkboxes. Tables stay
  grids so a cell cannot move the columns when it gains focus. Use Source
  to edit the literal table syntax. A fenced block shows the language on
  its opening rule, with the file-type icon when enabled and space permits.
  Edit the opening fence to change the language. Copying code excludes the label.
- HTML in Markdown edits the same way (see
  [HTML in Markdown](rich-content.md#html-in-markdown)). An HTML block shows
  its result until the caret is on one of its lines. Then each of its lines is
  a row at the margin: the text keeps its styles and the tags show quietly, so
  the arrows reach every line, including lines that hold only tags. An inline
  tag shows its markup only on the line being edited.
- Esc clears a selection first, then leaves live editing without closing
  the tab or throwing away edits. Ctrl+Z undoes an edit. Ctrl+W closes the
  tab. A text click anchors the hit grapheme's row across layout changes.
- In Markdown and Typst, drag across an inline drawing to select it with
  the surrounding text. The drawing stays visible. Every row of a tall
  drawing takes the highlight, but only its baseline is a keyboard stop.
  Click and release to edit one formula. Esc returns to the drawing.
  Copy uses the original source, including the formula delimiters.
- Typing in a block formula, a Mermaid diagram or a Typst part keeps its last
  drawing in place until the new one is ready; there is no loading block per
  keystroke. Only the newest source is drawn. A failure waits for a pause in
  typing before it shows. See [first drawing](rich-content.md#pictures).
- **Settings → Editor → Markdown headings** chooses how to size the six
  levels. Automatic tries sized text (OSC 66), then Kitty or Sixel graphics,
  then standard text with the Markdown marks. Both halves of a scaled line map to the same graphemes.
  The caret, selection and links use those positions, not image pixels.
  Graphics use bundled fonts. A character they lack is left to the terminal.
- The left strip starts below the tab. Click its triangle to hide or show
  the tools. **More tools** cycles through pages in short panes. Use a tool on a selection or
  at the caret. Each command edits the document in one undo step. The same
  commands work in large Markdown files within the loaded part. Hold
  **Alt+Shift** and press **H** to cycle heading levels, **B** for bold,
  **E** for italic, **S** for strikethrough, **C** for inline code, **K** for
  a link, **Q** for a quote, **L** for bullets, **N** for numbers, **T** for
  tasks, **D** for a code block or **A** to insert a table.
  In a table the strip offers **Insert row below** (Alt+Shift+R) and
  **Insert column after this cell** (Alt+Shift+J). Both place the caret in
  the new cell and preserve container prefixes and column alignment.
- Typing and the editing keys work as in the editor: arrows, Home, End,
  Ctrl+Home, Ctrl+End, Page Up, Page Down, Shift to select, Ctrl+A, Ctrl+C,
  Ctrl+X, Ctrl+V, Ctrl+Z and Ctrl+Y. The caret moves by graphemes and by the
  rows on the screen, also through wrapped lines and table cells. Structural
  keys:
  - **Enter** continues a list, a task list or a quote. On an empty item it
    leaves one level. The new caret appears after the marker, before typing.
    Deep containers shorten their outer gutters, not their source indentation.
  - **Backspace** at the start of an item removes its marker first.
  - **Tab** and **Shift+Tab** indent and outdent a list item. In a table they
    go to the next and previous cell, and Tab in the last cell adds a row.
  - **Ctrl+Enter** checks or clears a task. A click on the task box does the
    same.
  - **|** in a table cell types `\|`, so the cell keeps its text.
- A click places the caret. A double click selects a word and a triple click a
  line; a drag across table cells selects whole cells. Ctrl+click opens a link.
- Click a rendered Markdown image to open its original in the standard
  [image viewer](main-view-panes.md#image-files). Use the wheel or **+** and
  **-** to zoom. Closing the window returns to the document. A drag across
  the image selects its Markdown instead. A formula or diagram keeps its
  editing gesture.
- Pictures draw through Kitty or Sixel when the terminal shows them, and as
  half-block cells otherwise. Images come from the shared
  [picture pipeline](./rich-content.md#pictures). TeX math (`$x$`, `$$…$$`,
  `\(…\)`, `\[…\]` and math fences) draws with KaTeX, aligned on the text
  baseline. A standalone `\[` opens a display block: a line containing only
  `=` inside it is math, not a heading underline. Without native pictures, TeX uses Unicode text. A pending
  diagram shows a block of animated shading until its image is ready. Click **Edit
  source** or anywhere on a Mermaid diagram to edit the first line of its
  body. The drawing stays below the source. Move out to collapse the source.
  A diagram or formula that fails to draw shows its source and the error.
- The live scrollbar measures rendered rows, including pictures. Until the
  whole document is measured, its thumb uses a fixed estimate for the document
  and viewport, not the byte count currently on screen. Once measured, painting
  and dragging use the same cumulative row heights. Scrolling does not force
  offscreen images to render just to size the thumb.
- With **Nerd Font icons** on, task boxes, alerts and images use Nerd Font
  icons. Without them, the view uses plain characters
  that every font has.
- Right-to-left text uses the shared [bidi](./bidi.md) layout. Each paragraph,
  list item and table cell takes its own direction, and right-to-left text
  aligns right. A table whose first directional header cell is right-to-left
  puts its first column on the right. With **Arrow keys: Move on screen** (the
  default), Left and Right move to the cell on that side, also across the
  columns of a right-to-left table. Right crosses to the left edge of the
  next display row. Left crosses to the right edge of the previous row. With **Follow text order**, Left is always
  backward. Tab still goes to the next cell in reading order.
- The view reparses changed blocks (`mdsyntax.Tree`) and paints only visible
  rows. Long blocks with disjoint, ordered stops use a binary search for
  caret movement. Overlapping rows, such as wrapped table cells, retain the
  nearest-stop search.
- Side by side shows the source editor and the live view, scrolled together.
  The editor takes the keys until you click the live view. Moving the source
  caret does not expose markup in the other pane. In Preview, Ctrl+F
  finds in the document and Ctrl+S saves. Go to Line and a heading link move
  the caret and reveal its line. A switch to Source opens the editor at the
  caret.
- A Typst file shows in the same live view, read as Typst markup:
  headings (`=`), lists (`-`, `+` and `N.`), term lists (`/ Term:`), emphasis,
  raw text, links, labels, references and comments show as they will look and
  edit in place. Equations (`$x$` inline, `$ x $` on their own lines) and code
  (`#figure(...)`, `#table(...)`, `#box[...]` and other expressions) draw
  with the bundled Typst compiler, after the document's own `#import`,
  `#set`, `#show` and `#let` rules. A Markdown `typst` fence is a separate
  document. Both support the bundled packages offline, including CeTZ,
  Fletcher, Touying, Lilaq and charged-ieee. Trust the folder to load
  other versioned `@preview` packages
  and local modules or bibliographies under the document folder. See
  [Typst import limits](rich-content.md#typst-imports).
  Fenced raw blocks show literal code even if the language is `typst` or
  `mermaid`. A wrapped line inside an inline equation is not a new list.
  Simple spacing and break directives keep their editable source while the
  compiler checks them; a redefined directive still shows its resulting picture.
  Enter continues a Typst list, and `\`
  at the end of a line breaks it. A part that fails to draw shows its source
  and the error.
- A text file larger than the editor limit opens in a
  [large file tab](#large-files).
- Relative links and images resolve from the file's folder and open in Crude;
  `#heading` links open the heading's line. Web links ask before they open.
- SVG Preview starts at Fit. Preview, Side by side, Source, Zoom out,
  Zoom in and Fit share one strip. The image viewer owns zoom, pan, Fit and
  terminal image placement in Preview and Side by side. Zoom and pan
  change neither the source nor the caret. If drawing fails, the preview
  reports the error and keeps the last drawing at the same size, if available.
  See [rich content](./rich-content.md) for image sources and formats.
- Side by side splits left and right when the pane has 61 columns, otherwise
  top and bottom; the divider drags. A divider or window drag keeps the
  rendered width until it ends, then the document rewraps once.
- The live view shows one row for each blank source line, so the caret can
  reach every line. A scrolling view keeps one column for its scrollbar.

### Large files

The shared editor holds up to 16 MiB of decoded UTF-8 (`document.MaxBytes`).
A BOM-marked UTF-16 file can use up to twice that space plus the BOM on disk
when its decoded text fits. Larger UTF-8 files open in a large tab instead (`tui/screens/largeview`,
`tui/largetext`, `tui/viewmodel/large_files.go`). A Markdown or Typst file
shows the same live view as its Preview. Any other text file shows as source
code with line numbers and syntax colors. The tab can open and navigate a
multi-gigabyte file without waiting for the full scan. Saving streams the
result to a new file, so it needs disk space for that file, not RAM for it. A NUL in the first MiB of a paged input gives a binary-format error, not a
size warning. The first page may end inside a UTF-8 character. This probe is
not a full-file validation. Large UTF-16 sources whose decoded text exceeds
the document budget need a UTF-8 copy.

The editor and the large tab are one text source to the live view
(`tui/textsource`): `textsource.Text` is the editor's whole document and
`textsource.Window` one part of a large file. The live view, its caret and
its edits work the same on both.

- **Memory.** The tab keeps a 128 KiB working window and reads the
  rest from the core in 1 MiB pages (`client_files.read_range`), at most 65 pages at a
  time. When the view comes within 16 KiB of the part's edge, the part moves.
  A single unbroken line uses an overlapping 16 KiB window. The core scans
  in version-checked 16 MiB batches (`text/fileindex`), returning cumulative
  line counts, up to 256 KiB of indexed setup (Typst rules or Markdown link
  definitions), and places where a block can start: after a blank
  line outside Markdown fences and math, outside Typst raw text, comments and
  brackets, and at any line start in source code. When no nearby checkpoint exists, the window uses a local line or character boundary. A block longer than the window can lose its surrounding markup. The scan also counts lines, so line
  numbers stay right after a jump; a jump past the scan shows no numbers
  until the scan reaches it.
- **Moving.** The wheel, the arrows, Page Up, Page Down, Ctrl+Home, Ctrl+End
  and a click or drag on the scrollbar move through the whole file. The
  scrollbar and the percent in the status row show the place in the whole
  file. Only two page requests can be in flight. A newer gesture replaces
  a pending jump. Resize keeps the displayed source byte or the end of the file.
  The client remembers the viewport and caret of clean, still-open tabs.
  A longer file with the same initial 4 KiB can keep its offset or follow
  the tail. Plain text continues the index from the last scanned byte when
  the 4 KiB sample ending at that byte also matches. A mismatch restarts
  the scan. These samples are navigation hints, not proof of append-only
  writes: an interior rewrite during growth can make line counts inaccurate.
  They never authorize a save against changed bytes. Markdown and Typst
  rebuild their context after the writer pauses.
- **Go to line.** Ctrl+G, the viewer strip, the position in the header and the command
  palette open the shared prompt. Enter a line, `line:column`, or a position
  such as `65%`. A line jump waits for the relevant counts. Percentages,
  Ctrl+Home and Ctrl+End do not wait for indexing. Back and Forward retain
  the source anchor across jumps in clean files.
- **Editing.** Typing, Enter, Tab, Backspace, Delete, paste, Ctrl+X, Ctrl+C,
  Ctrl+A, Ctrl+Z and Ctrl+Y (or Ctrl+Shift+Z) work as in a Markdown Preview,
  and so do the structural keys. In source code, Enter keeps the line's
  indent. Wait for a jump or save to finish before editing. Copy and cut take at most 64 MiB.
- **Find.** Ctrl+F shows the [Find strip](interaction-matrix.md#find-in-a-document).
  Enter or F3 finds the next match and Shift+Enter the one before; Esc closes it. A query in lower case
  ignores case. Find wraps. For a clean file and a query up to 64 KiB,
  the file host searches overlapping ranges and sends only match offsets.
  A dirty file searches its edited pieces. Find, Next, Previous and Close
  are also on the collapsible viewer strip.
- **Save.** Ctrl+S sends only the edits: the core copies the unchanged parts
  of the file and writes the new file in place of the old one in one step
  (`client_files.splice`). The core checks the file size, mode, modification time and
  filesystem change time. If the version changes, it stops the save. This
  check does not hash the entire file. Save accepts at most 48 MiB of new
  text and 65,536 pieces. The editor checks the save budget before a new
  edit. Undo holds inverse changes, not a copy of every piece list.
  The save worker remaps undo and redo to the new
  file and retains overlapping deleted ranges once. A successful save can
  keep an undo step only if its deleted bytes were still in memory. A failed
  save keeps the original history.
- **Status row.** The last row shows the file name, its size and the place on
  screen, `Reading…` while pages load and `Indexing N%` while the scan runs.
  On the right it shows `● Unsaved`, `Saving…`, `Saved` or an error.
- **Close.** A tab with unsaved changes asks **Save**, **Discard** or
  **Cancel**. Save closes the tab after a successful write. Save or close dirty large files before switching workspaces or restarting.
- **Limits.** One tab shows a large file. The tab has no Source or Side by side
  view. Language services, unsaved draft recovery and Local History do not
  apply to it. Watcher changes and periodic metadata checks on the active tab
  refresh clean files. A dirty tab keeps its edits. **Compare this section**
  (Ctrl+Shift+D) opens a read-only comparison against the disk range at
  the original byte offset, up to one page. It does not merge or overwrite.

### Wrapped and folded rows

`sourceRows` is the one source-line/visible-row index for wrapping and folding.
Paint, scrollbars, pointer/drag, vertical motion, search/navigation, diagnostics,
inlay hit testing and popover anchors use it. The unprojected case is its identity
mapping. Each view owns width and collapsed choices; source/history stay shared.
A tab may span rows as display padding, but remains one source unit. Other
multi-cell graphemes remain atomic even if wider than the wrap column. Copy and
edits contain neither hints nor continuation/fold markers.

Fold/Unfold, Fold all/Unfold all and Fold level use the shared native action
registry, menu, searchable Editor actions and `editor.action` control. The gutter
chevron stays available with line numbers hidden. The collapsed source header
shows an ellipsis and hidden-line count. Expanding a parent retains nested choices.
Fold ranges are a port of VS Code's indentation range provider
(`tui/editor/indent_folds.go`, MIT), the provider VS Code uses when no language
server supplies folding ranges. A line folds the following lines that are indented
more; in a brace language the closing line stays visible below the folded
header. Each block has one chevron, on its header. Region markers (for example
`// region` / `// endregion` in Go) fold whatever their indentation. The only
language facts are the catalog's `off_side` flag (trailing blank lines stay
outside the block) and `folding_markers`, both copied from VS Code language
configurations with the source file and commit in each authored note. Marker
patterns run as Go RE2, where `\s` is ASCII whitespace. Over 5,000 ranges
(VS Code's default limit) the least-indented ranges are kept. Each view caches the
indentation and marker kind of every line; an edit marks only the lines it
touched through the buffer's line-change journal, so a keystroke reads those
lines and rescans cached facts. A tab width or language change, or a gap in
the journal, rebuilds the cache. Crude does not request LSP folding ranges.
The gutter marks a fold header with a chevron (`FoldExpanded`/`FoldCollapsed`
glyph tokens): VS Code's codicon chevrons with a Nerd Font, `⌄`/`›` otherwise.
Folding never moves the rows above the change: the view keeps
its top row and wrapped offset. Only a caret that becomes hidden moves, to its
fold header, and the view then scrolls just enough to show it. A gutter click
never scrolls to a caret that was already offscreen. No language-name branch
guesses a fold.

Disjoint source changes shift retained folds; changes touching their lines open
them. Replacements and missing journal entries discard them. Navigation into hidden
source reveals it; typing at a collapsed boundary opens the affected block. Source
selection still spans hidden lines. Docked panes persist separate collapsed choices
through the existing private client view memory, qualified by exact source hash;
changed file bytes cannot inherit stale folds. Closing a view does not change peers.

Cold row metrics run in a cancellable source worker on the existing editor worker
pool. Exact buffer/revision/tab-width/generation checks reject late work. Main and
floating editor job drains deliver completions and shutdown joins both row and
syntax jobs. Source and ordinary unwrapped editing remain usable while cold work
is pending. Incremental changes up to 64 KiB of affected source lines remeasure only
those lines; larger changes take the owned worker. Width-only reflow reuses metrics.
Painting folded content prepares colors only for actually visible source lines,
not the whole hidden interval. Uniform wrapped rows use arithmetic runs rather
than one object per displayed row.

## Go to line

- Ctrl+G, the editor View menu, and the header position or line count
  open the shared text prompt with the lines
  this file has and the cursor's line pre-filled and selected, so a typed
  number replaces it. Enter jumps; Esc leaves the cursor and view untouched.
  `line:column` is accepted, and a column past the end of the line lands at its
  end. Rejected input (not a number, or a line beyond the file) keeps the
  prompt open and states the cause in the dialog's guidance row, which the
  next edit clears; nothing moves.
- The jump sets the cursor and marks the whole target line as a landing cue: a
  visible highlight that is not a selection, so typing inserts instead of
  replacing the line. An already-visible target does not move the viewport; an
  off-screen target lands with context above and below through the same reveal
  path as LSP navigation and search results.

## Pointer selection and scrolling

- One gesture owns character, whole-word, or whole-line selection, including
  line-number drags. Double/triple-click-hold extends by its original unit in
  either direction; Shift+gutter uses the current selection/caret anchor.
- A plain text press places the insertion caret at the hit source unit's leading
  boundary, without selecting. A backward drag anchors at that unit's trailing
  boundary so the initially pressed character is included; forward drags retain
  the leading anchor and exclude the endpoint caret's character. Reversing uses
  the original unit bounds, and returning to that unit collapses the range.
  Wide/combining graphemes and tabs remain whole source units. Empty-line/EOL
  presses, Shift+click/drag, keyboard and programmatic selections retain ordinary
  half-open caret boundaries; a backward drag must not add an EOL terminator.
  The block caret denotes the insertion boundary before its covered grapheme:
  at `abc|def`, Shift+Left selects `c`, not `cd`. This is the shared text-control
  contract, not an editor-only exception; see [text input](text-input.md#selection-semantics-all-editable-text).
- Dragging to a viewport edge continues scrolling with a stationary pointer,
  vertically and horizontally. A 50 ms repeat uses bounded distance-based speed,
  not the number of terminal motion events. Endpoints clamp to the text viewport
  and stay on source boundaries even while crossing gutters or scrollbar chrome.
  Document bounds stop the repeat; returning inside stops it immediately.
- Motion, wheel, repeat, and final release project through the same selection
  logic. Release keeps the range without copying in editable and read-only
  documents, including Find in Files previews. Shared scrollbar thumbs apply their
  final release coordinate, only for the button that began the gesture.
- Repeat delivery goes through the mounted capture owner, including floating
  editors and Find in Files previews, never keyboard focus. Exact editor and
  monotonic tick epochs fence late/duplicate callbacks after release, cancellation,
  replacement, unmount, close, resize, terminal blur, or a modal taking over.
  Peer deltas transform the gesture's original unit boundaries with view anchors.
- This follows the established captured-gesture/repeating-edge-scroll model in
  [CodeMirror mouse selection](https://github.com/codemirror/view/blob/main/src/input.ts),
  rather than separate one-off behavior for each kind of drag.

## Indentation guides and minimap

The existing Editor page contains **Indent guides** (on by default) and
**Minimap** (opt-in). They follow live application/workspace inheritance and reach
open, linked and new views. Neither writes source, changes selected bytes nor
adds an Undo record. Guides are a dim dashed rule (`╎`, border color) at each
effective indentation step in leading whitespace. Tab stops, explicit file
indentation and EditorConfig use the same geometry. Guide levels are a port of
VS Code's `getLinesIndentGuides` (`tui/editor/indent_guides.go`, MIT): a line
with text has ceil(indent / indent size) guides; a whitespace-only line takes
its level from the nearest lines with text above and below, so a block's guides
do not break at blank lines. The only language fact is the catalog's
`off_side` flag, copied from VS Code's `folding.offSide`: in those languages a
blank line before a dedent takes the level below. Guides are derived per frame
from the current text, with one scan per blank run, so they follow edits
immediately. At a guide position the guide replaces a whitespace marker; other
whitespace markers remain visible. Guides never overwrite source text or inlays.

Minimap widens the existing vertical scrollbar, not the editor document or its
state. Its sampled Braille image uses four visual-row samples per cell and the
first 32–64 columns of each sampled row, bounded to a 1 KiB source prefix.
Later wrapped content beyond that prefix shows `…`, not a misleading empty row. It is
a compact orientation aid, not a complete source or diagnostic overview. Wrapped
and folded rows come from the same projection as scrolling; hidden rows are not
sampled. Image work/storage is bounded by pane geometry. Source, tab width,
row/fold/inline geometry and terminal width profile invalidate the image; cursor,
scroll and theme changes do not resample it. Colors reproject through theme tokens.

The shared `ui.ScrollbarControl` paints the image, its viewport tint and one
track. Clicking jumps to the indicated area; dragging uses its normal pointer
capture and final release. There is no second viewport or minimap drag state.
The miniature hides when fewer than forty source columns would remain; it returns
when the pane grows. Ordinary scrollbars retain page-on-track-click behavior.
Source hit testing and horizontal/wrapped layout exclude the full reserved width.

Scrollbar offsets are visual rows. They pass through `setScrollRow`, never an
assignment to a logical source line. Canonical author Undo reveals its restored
caret after restoring private view state, like standalone Undo; it does not move
another shell or a sibling view's caret. Typing after scrolling the minimap returns
to the existing selected source, not to the miniature's clicked location.

## Multiple selections and carets

Alt+N selects the current word, then the next literal occurrence. Alt+F3 selects
all occurrences. Ctrl+Alt+Shift+Up/Down adds a caret on the adjacent source line.
These actions also appear in Editor actions, the editor context menu and exact-view
semantic controls. Alt-click adds or removes a caret. Alt-drag replaces the set
with a rectangle over visible rows. Shift is not part of this gesture: common
terminals use it to select terminal output instead of reporting mouse input.
Ctrl-click and Ctrl+Alt-click keep their definition/implementation behavior.

The header shows the caret count only when more than one exists. Escape first
keeps the primary caret/selection; a later Escape clears that selection before
closing the file. A normal click or explicit source navigation ends the extra
carets. Captured rectangle drags reuse the ordinary Host, scroll repeat, final
release and cancellation path. Empty rectangles retain insertion carets. Wrapped
rows, tab stops, inlays and complete grapheme boundaries use the same projection.
A rectangle that crosses a bidi run boundary can select disjoint source pieces
on one row. Each piece becomes an ordinary selection; Delete touches only the
highlighted text and one Undo restores the set. Add caret above/below follows
the visual column, not the byte or source column of the original caret.

Each view holds immutable UTF-8 selection ranges with independent motion goals
and wrap affinity. Overlapping ranges and duplicate carets merge deterministically;
adjacent nonempty ranges remain separate. Source deltas transform every range.
Whole-source replacement discards stale carets. Linked views and peer shells do
not inherit a later selection choice. History retains the exact private set;
unresolved recovery stores and validates its byte offsets, not display columns.

Typing, pair wrapping, deletion, Enter, Tab, paste and native text/line commands
produce one original-coordinate edit vector and one Undo group. Line operations
visit each touched line once even when it holds several carets. Identical plans
share one edit while retaining their separate caret positions. Conflicting plans
are refused before any bytes change. Copy joins selected source pieces in source
order with the document terminator. Paste repeats the complete literal block at
every caret; line counts never implicitly distribute clipboard text.

Adding multiple carets retires a snippet interaction without undoing its accepted
source. Automatic suggestions stop while multiple carets exist; explicit completion
asks for one caret. Late replies and direct acceptance cannot edit only one member
of the set. The limit is 256 carets; Select All reports overflow without partially
changing selection. Rectangle endpoints stop at the same bound. Use Replace All
for larger literal changes. Ordinary editing does not require a language server.

Standalone grouped Undo/Redo and received canonical deltas apply one source vector,
not one buffer rebuild per caret. Exact vectors update only affected horizontal
width entries when line counts stay fixed. Paint caches selection geometry by
source revision, tab width and immutable selection identity.

## Edit transactions and history

- Ctrl+Z undoes; Ctrl+Y and Ctrl+Shift+Z redo (Super equivalents when delivered
  by the terminal). Undo steps follow VS Code's undo stops
  (`tui/editor/undo_stops.go`, ported from `cursorCommon.ts`,
  `cursorTypeEditOperations.ts`, `cursorDeleteOperations.ts` and `cursor.ts`),
  not typing speed. A step stays open while the user does the same kind of edit
  at the caret it left: a word, a run of spaces, a run of Backspace or of Delete.
  A space after a word joins the next word (`ab cd` is one step); two spaces
  start a new one. Changing between typing, deleting left and deleting right,
  deleting across a line break, auto-closing a pair, an automatic dedent, Enter
  (which then joins the typing after it), a caret move, focus change, command,
  paste or a change from another view or shell starts a new step. Tab, line
  moves/duplicate/delete, cut, completion, formatting and replacement are atomic
  commands. Replace All is one transaction, not one step per match.
- Undo and Redo restore the step's carets and selections and then reveal them
  with the least scrolling, as VS Code does. They never move the viewport back to
  where it was when the edit was made.
- Reaching the end of the requesting author's undo or redo history is an
  accepted no-op. It changes neither text, revision nor history and shows no
  error. An actual refusal states its cause without inventing another author.
- Logical groups originate at the editing command, never the network drain.
  Core history is author-specific and follows the same group across paced or
  burst RPCs. A new edit after Undo invalidates Redo. Whole groups are retained
  or retired; pruning cannot leave half a command.
- Every Undo/Redo gesture is ordered. Input arriving behind pending history
  waits for its exact receipt and canonical topic revision, then runs at the resulting
  caret. Save/close wait too. Ordinary queued key/paste input is retained in private
  recovery evidence; restored evidence is not automatic permission to replay.
- Standalone views restore pre/post caret and selection with exact source bytes.
  Connected views restore private pre/post state only for an exact matching undo
  request/group. Peer or formatter changes invalidate historical coordinates;
  current anchors transform through deltas instead of jumping to guessed places.
- Core undo records explicit inverse provenance and normalizes cancelled pairs
  before rebasing. Disjoint peer edits survive; genuine overlap or ambiguous
  touching boundaries fail closed. Previously stored operations without inverse
  provenance remain opaque and can still refuse overlapping history traversal.
  History remains bounded, not unlimited.
- Find/replace stores original source byte spans, not case-folded byte offsets
  or display-column ranges. Unicode case folding cannot shift a match, and a
  match inside a grapheme can be replaced and undone exactly. Search projections
  refresh by buffer revision before navigation/replacement or visible paint.
  Closing Find releases its matches. A read or paint does not run the retained
  query again until Find opens. Ordered hits share one walk of the source for
  their display positions, including when the tab width changes.
- Document Find is verbatim (case-insensitive by default); whole-word and regex
  are explicit options. It never uses fuzzy discovery. Ctrl+F/H seeds the
  selected source, quoting it when regex is retained; tabs/newlines use escaped
  literal regex text. The query field is selected for immediate replacement.
  Query changes preserve the document selection/caret. Find/Replace transforms
  retain query/replacement edits, options and navigation; invalid regex is shown
  in the strip and cannot mutate text. Replace advances beyond
  the replaced source rather than matching its own output. Replace All is one
  exact-source undo group, including capture expansion and zero-width matches.
  Dense Find keeps a compact index of byte ranges and resolves captures only
  for replacement. Find in Files supplies display marks separately. If a
  replacement needs more than one document command's edit count, group hits
  into source ranges, preserving linked caret and selection boundaries. The
  unchanged gaps in a grouped edit are part of its conflict range. A shared
  replacement that cannot fit fails before changing any text.
- Diagnostic spans belong to the editor revision at installation. Editing or
  Undo/Redo cannot keep painting/hovering spans from the previous text, and
  history keys and new diagnostic publications dismiss the old tooltip.
- Regression journeys exercise literal expected bytes and views, randomized
  command sequences followed by repeated full Undo/Redo, Unicode/CRLF, delayed
  acknowledgements, peers, restart, recovery and history rolling. The transaction
  and selection design follows established
  [CodeMirror history](https://github.com/codemirror/commands/blob/main/src/history.ts)
  and source-range deletion principles from
  [VS Code](https://github.com/microsoft/vscode/blob/main/src/vs/editor/common/cursor/cursorDeleteOperations.ts),
  not terminal display-rune reconstruction.

## Project search and replacement

Find in Files and Replace in Files share one retained workspace draft, result
owner, exact matcher (`textsearch`) and case/whole-word/regex controls. Selected
editor source seeds either command. Re-invocation focuses/selects the query;
mode changes preserve results and replacement text. Every exact occurrence is
separate, with source-byte ownership through planning and multiline end ranges.
Hits in one source line share its text through transport and preview. **Copy
matching lines** copies that line once, keeping equal text at distinct locations.
Selection and replacement still operate on individual occurrences.

Two fields limit the search: a folder and the names of files
(`tui/screens/findinfiles/scope.go`). They share the row below the query. A
phone opens them with its filter chip, which stays lit while
they limit the search. **Find in this folder…** in the menu of a folder fills
the first one, which also reads a pasted full path. Both stay with the draft.
Go to File has no such fields: its query searches in folders itself.

`fileio.ProjectSearchOptions` carries this scope through the search and
replacement planning. An empty `Folder` means the workspace;
otherwise it is a relative folder. The search checks each folder on the way
in. A missing folder, a link or a path outside the workspace never starts a
wider search. The normal hidden and dependency folder rules still apply.

`Files` is a comma-separated list. Spaces around masks and empty items are
ignored. A mask such as `*.go` or `Makefile` matches a name at any depth.
A slash anchors the mask at the workspace root, even with `Folder` set, and
`docs/` means everything in that folder.
`src/**/*.go` includes files directly in `src` and below it. A leading `!`
excludes matches: `*.go, !*_test.go` omits tests. With exclusions alone,
start with all files. Backslashes in the controls also mean slashes. File
name case follows the host, independent of the text case control.

Validate the complete mask list before reading contents. Skip impossible
branches and filter files before loading them. Replace plans use only the
listed source spans, never a new search. The core checks scope against the
real workspace-relative paths, not the labels returned by the shell.

Project discovery additionally uses fzf V2 (bounded V1 path for large inputs)
with fzf's extended-search term rule: whitespace separates terms, every term
must match, and each term must match inside one whitespace-delimited token. A
phrase therefore never assembles a hit from letters scattered across prose.
Literal substrings qualify directly. A scattered abbreviation must start at
a word boundary, pass the score threshold and show a compact spelling or
word initials. Filename suggestions use the same name and path matcher as
Files. An ancestor alone cannot qualify a file. Search orders
file groups by [depth](interaction-matrix.md#tree-search-order). Within a depth
and inside each file, exact hits rank before discovery suggestions. Reserve
result capacity for exact source spans before admitting suggestions. Visit
shallow files before deeper ones so an early subtree cannot exhaust the
1,000-result limit before a nearer file is checked.
Filename-only and fuzzy-only results are not replacement spans; regex/whole-word
modes do not introduce fuzzy content hits. The editor Find path never uses fzf.

Literal scans use `strcase`'s Unicode simple-fold search rather than a regexp
machine or a lowercased copy with changed byte offsets; explicit regex keeps
Go's regexp matcher. One immutable fuzzy query is prepared per project scan.
No persistent index or content cache is introduced: each query still reads the
current files, with the existing encoding, size, ignore and cancellation rules.
The result list reconciles on source-row changes only. Moving selection updates
the preview without reinstalling the list. Find in Files, Replace in Files and
Go to File load the complete selected text file on demand. Search results carry
locations, not repeated excerpts. A worker decodes the selected file and builds
its line, width, fold and highlight indexes. A visible unsaved buffer takes
precedence over disk. Another hit in the same file reuses the mounted view.
The initial landing is the selected occurrence or cited line and column. Scroll
away and double-click a source cell to open the normal editor at that location.
Changing files or closing the window cancels the read; stale results cannot
open tabs or replace the current preview.

Replacement plans are computed off Update from the canonical source, reject
stale/invalid spans, and deduplicate identical hits. Planning is bounded
to 16 MiB of source; the replacement **diff review** is bounded to 1 MiB.
These limits do not shorten the source shown in the search window. An immutable, Cancel-default
review shows exact changes, file/replacement counts and skipped discovery hits.
Apply requires a Local History safety snapshot, unchanged preimages and no
dirty/pending/shared-document conflict. The workspace-edit transaction is the
only commit owner; a conflict aborts the complete operation. Cancel writes
nothing. Accepted execution is exactly once, owner/generation fenced, and joined
at shutdown; recovery uses the recorded Local History safety snapshot. Results
refresh after success without dropping the query/replacement draft.

## Horizontal geometry

- Horizontal scrollbar extent is the whole document, never visible rows. The
  PieceTable revision and retained per-line width index rebuild once on open or
  width-profile change, update one line for ordinary edits, and reduce the max
  when the former widest line shrinks.
- Handle native `MouseWheelLeft`/`MouseWheelRight`; Shift+vertical-wheel is the
  compatibility fallback for terminals that encode horizontal trackpad motion
  that way. Alt+vertical-wheel does the same, because Windows Terminal keeps
  Shift+wheel for itself. Horizontal gestures must not change vertical offset.

## Dirty state, gutter and save authority

**Open File** (Ctrl+O) opens existing documents outside the workspace as
normal tabs. Ctrl+S uses the same revision and encoding checks as for a
project file. If the OS refuses a manual write, the local user can
[request access](elevation.md#protected-file-saves); it stays on in that
window, like a sudo timestamp, until it is not used for five minutes.

File-open errors distinguish the 16 MiB text limit from the workspace limit
of 128 documents. When another open needs room, the workspace can release
closed files that still match the saved text on disk. It keeps open views,
drafts, conflicts, pending saves and authored edit history. External disk
updates alone do not keep an unused file open. A reopened file gets a
new revision so a delayed edit cannot apply to different text.
Large text opens in a [paged tab](#large-files). For a file that cannot be edited as text,
the dialog offers **Reveal in Explorer**, **Reveal in Finder**, or **Show in
file manager**. This selects the file or opens its folder, never the file
itself. For a different host, **Copy path** avoids downloading the file.

- Dirty means byte identity, not revision identity. `Buffer` retains an immutable
  piece-span savepoint; normal edits, undo/redo and save acknowledgements use the
  same exact comparison. Never hash/export the whole file per keystroke or let
  a late acknowledgement mark identical newer text dirty.
- The gutter has one exact live HEAD-to-buffer projection. Immutable piece
  snapshots bound each changed line window, which is re-diffed through shared
  `textdiff` logic. Paint, deletion markers, inspection and navigation all use
  those hunks immediately; never reintroduce paint-only local claims. Same-HEAD
  async refreshes update blame without replacing the live projection.
- The HEAD baseline is Git's working-tree (checkout) form of the file
  (`git cat-file --filters`), and every gutter diff matches lines with
  `textdiff.ContentHunks`, which treats CRLF and LF terminators as one line
  ending while hunks keep exact bytes. A Windows CRLF checkout of an LF blob, or
  an LF file under `core.autocrlf`, is never "Not committed yet"; a pure
  terminator change is reported by Git status, not the gutter.
- `editor.Buffer` is the one live-text/savepoint authority shared by views.
  `workspace/docsave` owns checked disk commits. Its scheduler also serves
  connected shells: they own their deadlines, but ask the core to write bytes.
  Editor, PieceTable, watchers, and LSP must never write files or maintain
  competing dirty flags.
- An unnamed connected document has a core-owned identity and no disk path.
  Its edits, undo history and shared views use the ordinary document owner.
  Automatic saves do not schedule or write it. Its first manual Save asks for a
  folder, file name and encoding in the shared Settings-style Form. The floating
  Save File window has one title and one action row. A successful create retains the document identity and
  joins the ordinary named-file save and autosave paths. An existing target needs
  a Cancel-default Replace / Compare / Cancel confirmation, exact native preimage
  checks and a retained Local History copy. Compare opens the existing main-area
  comparison tab only on request; closing it returns to the same name, folder and
  encoding. Targets that cannot meet that review's safety
  bounds are refused without changing the draft or file.
- A tab follows its file's name. When the first Save or a rename gives an open
  document a new name, every view of it changes at once, as a fresh open would
  show it: syntax colors, editing rules (comments, brackets, indentation, folds),
  EditorConfig, language servers, problems and the Markdown views. The core
  opens the language view for the new name (none in a single-file window); the
  shell re-reads the problems for the new name and adds or removes the Markdown
  views in `retitleEditorWindowTab`, the one place a tab is re-keyed. Unsaved
  text, undo, caret and the tab stay. Nobody needs to close and reopen the tab.
- Empty-rail double click creates one unnamed file in that pane. **New File**
  in the palette and the empty-pane menu reach the same owner. The palette's
  **Add File to Project** names a file at a location in the tree instead. The tab rail's `+`
  still creates a session; ordinary tab clicks and drags keep their semantics.

### File language

The status bar shows the language of the focused document. Select it, use
**Language** in the tab or editor menu, or run **Change Language** from the
palette to open the language list. In Files, right-click a file and select
**Language** to set its choice without opening it. The list includes
**Automatic**, **Plain text**, **SVG**, **Jupyter Notebook**, and every bundled syntax highlighter. Search
matches names, aliases, extensions, and file names. The current choice is
checked and selected. Automatic shows the detected language. For an open file,
it can use source evidence to resolve a shared extension. An unopened file
shows the name-only result until the editor has the text.

A choice is a syntax ID, stored as an application preference keyed
by the file (`editor.file_languages`, see [settings](settings.md)). An unnamed
document keeps its choice while it is open and gives it to the file that its
first save creates. If the highlighter is not available, the file name
decides again. The choice selects highlighting and the associated
[catalog](code-intelligence-catalog.md) editing facts, when available.
The same choice changes the viewer immediately in all linked tabs, including
unnamed buffers. Markdown and Typst allow edits in Preview. SVG keeps the source visible when the new view would otherwise hide it. A blank notebook accepts a first cell without
changing the draft on selection. Automatic returns to the name-based viewer.
Language servers still follow the file name.

A choice with a linked [Tree-sitter grammar](native-syntax.md) uses it. The
core parses the file when the choice agrees with its detected grammar.
Otherwise the editor uses the chosen grammar or the bundled lexical
highlighter. A choice does not download tools or start a language server.

### File encoding

`textencoding` owns the strict byte/text boundary. Document text, editor offsets,
search matches, language-source leases and diffs use canonical UTF-8. Disk hashes,
preimages, receipts, Local History and Git mutations use exact encoded bytes.
Dirty state includes the saved encoding as well as text identity, without
exporting the file on each paint or keystroke.

Supported disk formats are UTF-8, UTF-8 BOM, UTF-16 LE and UTF-16 BE.
The compact BOM label stays readable in constrained Settings windows.
UTF-16 requires a BOM. No component guesses legacy codepages, replaces malformed
characters or changes line endings during conversion. UTF-32 is explicitly
refused, not mistaken for UTF-16. Streaming readers validate split codepoints and
surrogate pairs. An unreadable file does not abort search of other files.

The editor header shows the current encoding. It and **Change Encoding** in the
palette or editor menu open the standard native menu:

- **Save the file as** preserves text and author undo, uses the normal
  serialized editor queue and the existing reviewed writer's retained preimage.
  The current reviewed-replacement limits apply, including project containment
  and the 2 MiB safety bound. It does not format or show a second diff.
  When a first save creates a watched file, a subsequent encoding conversion
  waits for the core to deliver that create notification before it starts a
  review. The first save itself does not wait. A timeout does not authorize
  conversion. All file identity, byte, owner and project checks still run.
- **Reload from disk** writes nothing. A Cancel-default confirmation protects
  unsaved text; the replacement is an ordinary undo group. Autosave cannot write
  the draft while that decision or reload is pending. Failed reads retain it.
  Reload detects the saved bytes; it is not a legacy-encoding override.

**New file encoding** is one application/workspace preference, defaulting to
UTF-8. It applies when the core creates an unnamed file. Existing files keep
their encoding, and Save File can override the new-file default.

Text tools use the same codec with their ordinary arguments and preserve an
existing file's encoding. Tool read/edit results identify non-default encodings;
their displayed diffs contain decoded text. Project replacement/formatting and
Git hunk staging re-encode at the mutation boundary. Managed execution baselines
and integration/undo retain the encoded file image, including one-sided
encoding changes. Git comparison transport uses byte fields, including JSON's
base64 representation, rather than lossy JSON strings.

Encoding selection for BOM-less UTF-16 or legacy codepages is not implemented.
These limits are not evidence of VS Code or JetBrains parity.

### Gutter and automatic saves

- Git gutter state is structured HEAD-to-buffer hunks, never reparsed rendered
  patches. Paint derives current-line rails and exact deletion boundaries from
  those hunks; diagnostics, numbers, change rails, and source spacing keep
  independent stable lanes. A new file or a complete multiline rewrite has no
  full-height rail. Its blame, hunk inspection and navigation remain available.
  Git conflicts and deletion edges still show. Stale async hunks never attach to new revisions.
- **Blame options** is available in both the editor Git menu and the blame
  column. Ignore whitespace, follow moves or copies, or bypass the configured
  ignore list. Changes refresh attribution with the same revision checks.
  If Git cannot use its ignore list, the menu reports that it was skipped.
- **Git → Annotate with blame** and **Annotate with Git Blame** in the
  Command Palette use the same per-view switch. Linked views share the Git
  annotation but not the switch. The left lane (`tui/editor/blame.go`) is slim
  on purpose: a name of at most ten columns and a `ui.ShortAge` such as `3d`,
  `7mo` or `2y`. Never put a date in it. A label stands on the first visible
  row of each commit block, in muted ink; the commit of the caret line has
  full ink. A quiet tint joins the rows of a block and is a little stronger
  for newer commits. Below 88 columns and on phones the lane shows only the
  age, and below 40 columns it hides without changing the choice. Unsaved
  lines have no commit target. Wraps and folds use the source row index, not
  screen offsets.
- Hover over a commit to mark its visible lines and read the message, the
  author, the exact time and the hash. Click to open its read-only commit tab.
  Right-click to open the commit, copy its hash, show file history or hide
  blame. These actions keep the source selection. A clean file still offers
  Git and Local History; repository actions resolve the file's own worktree.
- The editor context menu has one section for each topic: the clipboard, find
  and go to, changes to the text, Crude, and history. Each section starts with
  its everyday commands and ends with the group of the others. The rows that
  people look for most have an icon.
- The gutter has its own explicit fill (`theme.Colors.Gutter`) on every body
  row, past the last line and beside the horizontal scrollbar, and the editor
  clears its whole surface before painting. No editor cell is transparent, so
  a window or any other mount never shows through it.
- Automatic saves are opt-in and text-only. They never format, reload, move the
  cursor, clear selection/undo, or emit synthetic text changes. Manual format
  runs on an immutable snapshot and applies as one revision-checked undo group.
  The formatter is the one the [catalog](code-intelligence-catalog.md) names
  for the file's language (`FormatDocument` in `workspace/livedoc/format.go`),
  run over standard input and output; a language without one keeps its exact
  bytes. **Format Document** (Shift+Alt+F, the editor menu and the palette)
  formats the current buffer without saving it; a connected editor sends its
  exact revision to the core formatter. **Format Project** formats saved files
  through the same catalog formatters and one transactional file owner. It
  skips open documents because their live text belongs to the editor, captures
  one Local History safety snapshot before writing and reports the changed and
  skipped counts. A project above the 200-file or 16 MiB review bound asks for
  individual formatting instead of applying a partial result.
- **Toggle comment uses the marks of the place, not of the file**
  (`tui/editor/comment_toggle.go`). Between two JSX tags the marks are
  `{/* */}`, because `//` is text there. In an attribute or in braces they are
  `//` again. A script in a page has the marks of JavaScript, a style those of
  CSS, and a Markdown code fence those of its language. The first selected text
  decides. The [syntax worker finds the
  places](native-syntax.md#places-with-other-comment-marks); the key press
  never parses. After an edit the known places move with the text. Before the
  first read of a file, the command waits for it. A second press or an edit
  cancels the wait.
  - Line marks go in at the smallest indentation of the lines, so nested code
    keeps its shape. When tabs and spaces differ, each line keeps its own.
  - A place without line marks gets one pair around all the lines. Comment
    marks inside get a backslash (`*/` becomes `*\/`), so they cannot end the
    new comment.
  - The second press gives back the exact source. A caret inside a longer
    comment removes that comment. Lines that each have a pair lose all pairs.
  - A language without comments, such as JSON, says so.
- Save acknowledgements identify an exact buffer revision. Newer text remains
  dirty. Exact watcher reconciliation replaces time-based self-event suppression;
  known external changes fail closed and preserve both local and disk content.
  A Save receipt and its identical ordered publication share one disk-baseline
  generation. Re-observation cannot cancel a pending workspace switch; a changed
  baseline still advances the generation, including change-and-return ABA.
- Every Crude-owned writer, file operation, and Local History restore shares
  `fileio`'s cancellable mutation lease. This prevents autosave, agent tools,
  rename/delete, workspace edits, and restore from racing each other.
- Retained document checkpoints outlive files and folders. A missing/inaccessible
  path or failed watch is resource-local, never a workspace storage failure that
  disables unrelated editors or file actions. Startup reconciles every retained
  document. Deleted paths keep their exact text, savepoint, identity and history
  as conflicted recovery evidence; opening a retained document with a missing
  parent never recreates it or authorizes a save. Directory removal/rename drops
  its stale watches and reconciles descendants; reopening a recreated directory
  registers a fresh watch. Invalid durable storage still fails closed.
   File-tree deletion verifies current disk bytes before checking saved/conflict
   state. A restored saved preimage clears its stale conflict. Missing descendant
   checkpoints do not veto deletion of their parent; their text, savepoint and
   undo history remain recoverable after deletion and restart. Existing files
   with unsaved work still stop deletion and the error names the file to open.
   Local History can restore a deleted saved file despite its removal conflict;
   unsaved text and active disk intents remain protected.
  Windows reports a directory rename to its parent. The core shares its
  recursive root watch with open documents, so it observes ancestors without
  holding subfolders open. External files retain directory watches. See
  [files on disk](file-sync.md).

## Format selection

**Format selection** (Alt+F8, editor context menu, Editor actions and
`editor.action` with `edit.formatSelection`) formats only nonempty selected
source ranges. It uses the existing document's synchronized language server and
its advertised standard `textDocument/rangeFormatting` capability. It does not
run the whole-file catalog formatter, start another producer or save the file.
Format Document and Format Project keep their existing catalog authority.

The request carries canonical source identity, private source-byte ranges and
effective indentation. The adapter converts exact bytes to UTF-16 positions;
returned edits use the strict shared LSP edit parser. The core rechecks source,
wire version, provider lifetime, settings and semantic context before returning
one bounded plan. Edits outside a requested range, overlap, invalid UTF-16/UTF-8,
invalid JSON or aggregate bounds fail the entire command. Select a complete block
if the server needs to format more text; Crude never silently widens the selection.
Empty/null results mean no changes; unsupported servers get an explicit notice.

The invoking editor remains responsive. Source, selection, file, tab, indentation
or workspace changes retire the request. A result arriving before its context
publication waits for that exact clock, not a timer or a speculative apply.
The native simultaneous-edit writer preserves private ranges and makes all ranges
one author Undo group. That mutation drains through normal document commands in
the same Update; it does not wait for a later tick to reach peer shells. Ordinary
save and recovery own persistence. Cancellation/shutdown uses joined client I/O.

Requests admit up to 256 ranges and use the established ten-second manual request
lifetime. Replacement and edit counts retain shared document/parser bounds.
Multiple selected ranges are requested against one immutable source, then applied
together; one failed response cannot leave partly formatted text. General
organize-imports/fix-on-save and EditorConfig whitespace cleanup are separate,
remaining workflows, not implied by range formatting.

## Language server transport

The Powernap transport closes the subprocess stream and joins JSON-RPC reader
disconnect instead of concurrently calling `Conn.Close`. The reader is the sole
owner of pending-call completion: an already-read response must settle before
EOF closes the other waiters. This prevents shutdown from sending a response
on a channel already closed by another goroutine.

LSP subprocess pipes must never block a caller goroutine. A synchronous,
context-unaware jsonrpc2 flush on a back-pressured server pipe once froze Bubble
Tea's update goroutine (the tab-close hang).

- `powernap` is vendored (`third_party/powernap`) with a `TransportWrap` hook in
  `ClientConfig`; `lspclient.LSPIntegration.Start` installs `lspPipeMonitor`
  (`lsp/lspclient/lsp_pipe.go`).
- `asyncPipeWriter.Write` only enqueues a copy; one dedicated writer goroutine
  performs pipe writes in FIFO order. The queue is byte-bounded
  (`lspWriteQueueCap`); a stalled server trips the cap and the jsonrpc2
  connection fails fast instead of blocking or corrupting framing. The bound
  applies to an empty queue too; short writes fail instead of replaying a frame.
  Writer Close shares one bounded join and reports an unjoined worker, never
  silent success after a timeout or a fresh detached waiter per caller.
- `lspPipeMonitor.Done()` closes when the connection dies for any reason (read
  EOF, write error, queue cap, graceful close). `langserver.Manager` observes
  `LSPClient.Done()`, marks that producer's retained diagnostics stale, marks it `LSPFailed` and
  stops the process. An unexpected exit then restarts that server with its open
  documents, at most four times in three minutes
  (`allowAutomaticRestartLocked`, `lspAutomaticRestarts`); a fifth exit stays
  Failed with "stopped unexpectedly 5 times in 3 minutes" until the user
  restarts it, which clears the count. Stop, pause and shutdown never restart.
  Test fakes return a nil `Done()` channel.
- `LSPClient.Stop() error` and the nested `Client.Kill() error` carry the exact
  joined retirement outcome. Concurrent stops join the same attempt. Failed
  startup with `ErrProcessCleanupUnverified` retains its reservation even when
  no usable client was returned. Unverified teardown keeps the exact client
  and server slot, rejects late diagnostics, and remains visible as Failed
  after Stop/disable instead of admitting a replacement or retry-spinning.
  When a timed-out exact process owner later completes, the manager checks its
  final joined result. A clean result releases that owner's process and managed
  tool leases; an admitted restart can continue if it is still wanted and allowed.
  A final cleanup failure keeps both leases. The original Stop result is unchanged.
  A reaped server's own nonzero exit is an operational failure, not an occupied
  process slot; genuine containment, wait, pipe-close or worker-join failures
  remain failures.
- Managed executables acquire a store-owned exact-identity lease before client
  construction, outside the manager lock. Only that client's verified joined
  retirement releases it; failed or uncertain teardown keeps the tool pinned
  across restart and shutdown. The same store mutex gates lease acquisition and
  removal, so a stale assembly snapshot cannot race deletion into a new process.
  Successful launches record workspace use under their current-launch gate.
  See [tool-store lifetimes](tool-store.md#executable-lifetimes).
- Workspace Trust and one core-wide process governor gate every installed LSP
  producer, including headless agent probes. Static only is the default.
  Native-root checks run off actor/Update locks; the final transport admission
  callback fences the exact launch epoch immediately before construction.
  Already-admitted starts remain owned across revocation and are cancelled and
  joined. Queued work cannot occupy an orphaned slot after its last wanted
  document closes, becomes oversized, or loses Trust. Only verified retirement
  releases a begun lease; unverified teardown retains global capacity.
  See [workspace Trust and limits](settings.md#workspace-analysis-trust).
- Unix group signaling occurs before leader reap and never targets a settled
  identity; unsupported/failed exit observation is unproven cleanup. Windows
  starts suspended, assigns the retained Job before resume, joins the leader
  and checks Job membership reaches zero. See the exact
  [fork lifetime limits](../../third_party/powernap/CRUDE.md): groups are not
  a sandbox and cannot prove absence of deliberately escaped descendants.
  Native Windows/macOS acceptance remains open.
- A start that fails because the executable is missing reports "`<cmd>` is not
  installed or not on PATH. Install it, then choose Retry." instead of the
  transport's wrapped errors. Language settings offer **Retry** while failed or
  stopped and **Restart** / **Stop** while running. Problems puts check status
  in the bottom-left footer and keeps the repair action in its header or menu.
  Retry requests the exact server through `ControlServers`, which re-resolves
  the command on the next start, so installing the server and choosing Retry
  is enough. A stopped server's Start label uses the program's short name;
  the request still carries the exact server identity.
- Problems and Notices send exact server restart requests through
  `ControlServers` off Update and show the core's refusal or confirmation that
  a request was accepted. An uncertain prior shutdown cannot be reported as a
  successful restart, and one refused target does not prevent other failed
  servers from being requested. Late replies cannot affect another workspace.
- `LSPIntegration.WithServerEnv` supplies explicit launch choices over one
  positive OS/toolchain inheritance policy in `lsp/lspclient/lsp_environment.go`.
  Arbitrary ambient variables, including unknown provider credentials, agent
  sockets, loader options and tool-execution flags, are not
  inherited. The manager adds the workspace's
  [proxy](network.md#one-route-for-each-workspace) as an explicit choice; the
  person's own values for a server win. Ambient PATH keeps only absolute directories outside the lexical
  workspace, with stable deduplication; symlink identity is not inferred.
  Explicit PATH must pass strict native validation. Environment maps and
  command arguments detach during preparation. Invalid environment data fails
  before Trust admission; the existing transport owner resolves the executable
  immediately before construction from that complete table, never ambient PATH.
  Missing executables retain Retry guidance. The
  [fork environment contract](../../third_party/powernap/CRUDE.md#complete-analyzer-environment)
  defines bounds, native search and Windows SystemRoot requirements.
  Explicit human choices can intentionally contain sensitive values; no raw
  environment or environment fingerprint is published. This is minimization,
  not a sandbox: trusted tools can still read home/configuration files and use
  native network access. Neither Trust nor a successful launch proves complete
  project context or credential isolation.
- Inventory and startup share `lspclient` program resolution and Powernap's
  `ProcessEnvironment.ResolveExecutable`; inventory does not have its own
  PATHEXT rules. On Windows, an npm catalog program can resolve through the
  installed package's `package.json` bin map or literal catalog `node:` entry.
  The adapter uses npm's global prefix or local `node_modules/.bin` layout,
  selects native `node.exe`, and passes the script followed by the original
  arguments. CMD/BAT files are neither parsed nor executed. Native executable
  candidates keep precedence; non-Node npm bins need explicit interpreter
  settings. No package manager or project code runs during resolution.
  A missing runtime, broken package or unsupported script reads **Cannot start**
  with its cause, not **Not installed** or server-install advice. Script paths
  remain distinct tool identities even when several servers share Node.
- `LSPServerSpec.ConfigurationScopes` carries complete effective module settings
  through the workspace runtime to one immutable, root-bound transport table.
  `workspace/configuration` respects each item's `scopeUri`, selects its longest
  directory match and preserves order, missing sections and null results. Module
  values never implicitly merge with another configuration. Unscoped requests
  use global settings; invalid or outside-root scope URIs return null.
  Preparation detaches caller maps and refuses invalid/ambiguous bindings before
  launch admission. URI matching is lexical, not native filesystem identity or
  permission. The [fork contract](../../third_party/powernap/CRUDE.md#launch-bound-configuration)
  defines encoded request/table/response bounds. Selecting and populating these
  bindings from a retained project model remains open.
  The initial [retained artifact owner](project-context.md) now supplies bounded,
  generation-qualified explicit observations and core-owned invalidation, but
  does not yet populate provider scope tables or grant complete context.
- The client advertises `window.workDoneProgress`, answers
  `window/workDoneProgress/create` and tracks `$/progress` tokens.
  `AwaitDiagnostics` waits until the server's work settles (no active progress
  and a quiet interval) under the caller's deadline. This is observed quiescence,
  not proof of complete indexing, exact publication revision or whole-project
  coverage. Diagnostics carry `source` and `code`.
- `langserver.Manager` documents have holders: the editor view flag and a refcount of
  agent probes (`workspace/langserver/probe.go`). A document closes on the server only
  when no holder remains. Probes are allowed when the session's agent code
  intelligence is on and workspace execution Trust permits them even if editor
  LSP is off; a user-paused server refuses both. Probe results are plain data
  (`insight.LSPProbeView`), never editor state.
  Probe readiness is published only after the transport has installed the exact
  captured document revision. An edit during the send remains pending; replaced
  document/server/client owners cannot publish a stale ready state. Releasing the
  last holder during an in-flight didOpen still closes that exact server view
  before a replacement at the same path opens.
  Probes borrow an immutable source lease from the shared document authority,
  including retained unsaved text after the last editor closes or disk disappears.
  They never read disk first and thereby hide retained work. Disk-only leases use
  bounded UTF-8 reads with exact handle/path checks; missing files, symlinks and
  replaced sources are not analyzed empty files. Final validation rejects changed
  canonical revisions (including equal-text undo), disk replacements and a new
  canonical view that appeared during a disk request. Rejected results expose no
  stale payload. A probe lease is not an editor view or execution permission.
  Canonical mutations enqueue their latest producer intent instead of waiting
  under the document lock for an in-flight server send.
  Probes return the same qualified diagnostic batch identity as connected
  editors and Problems. Complete project context and non-diagnostic semantic
  fact ownership remain [planned work](../plans/autonomous-code-intelligence.md),
  not a guarantee supplied by source leases or a quiet server alone.
- Language settings, resource limits and lifecycle are specified in
  [settings](settings.md#lsp); merely constructing a manager launches no server.
- Workspace shutdown publishes terminal admission and server retirement under
  the manager's same lock, then joins the worker. A worker must never observe
  `closed` before its owned servers are marked for shutdown: that gap can let the
  worker exit while an actual language-server process remains alive.

### Qualified location navigation

The editor's **Code** menu and contextual keys use one navigation family:
**Alt+.** definition, **Alt+T** type definition, **Alt+M** implementation and
**Alt+;** references (including declarations). The mouse uses the same family:
holding **Ctrl** over a symbol underlines it in the accent color (a code link,
`tui/editor/code_link.go`); **Ctrl+click** goes to its definition and
**Ctrl+Alt+click** to its implementations. The click places the caret on the
symbol, and the editor only emits `NavigateAtMsg`; the shell asks the language
server and opens the result in the clicked view's pane. A click opens no
chooser for one destination, the shared chooser for several, and a status-line
notice ("No definition found.") for none. Ctrl+click on the declaration itself
shows its references. Definition settings gate the three
definition-family operations; References remains separate. Agent `lsp` probes
use the same raw-response normalization and provenance, including while editor
LSP is disabled under the existing session and workspace Trust policy.

Opening a file outside the workspace through navigation does not register its
folder as a project. Crude reuses a workspace server with the same launch
configuration, including one rooted in a nested project. If there is none,
Crude starts it at the workspace root. In-workspace files still use their
resolved project roots.

One invocation binds acknowledged canonical text, private caret/selection, the
actual synchronized provider and the original semantic context. Unsaved
acknowledged text is valid; pending edits, shared conflicts and stale lifetimes
are not. Source changes, equal-text Undo, close/reopen, focus departure, workspace
switch and newer contexts retire the invocation. All answers, including literal
null, empty array and statically unsupported, cross the original pushed-context
barrier. Provider/protocol failures stay failures, never successful absence.

`lspnav` consumes original standard JSON, preserving homogeneous Location or
LocationLink targets, full target/selection ranges, optional origin and order.
Malformed, mixed, duplicate-member, noncanonical-coordinate and unsupported
shapes are refused atomically. Its bounds are 1 MiB raw JSON, 1,024 targets,
4,096 UTF-8 bytes per URI and 64 JSON container levels. Queried and selected
source have a 2 MiB navigation consumer limit. The existing shared-source lease
can read or clone up to its 16 MiB document limit before that selected-source
check. These are consumer bounds, not bounds on initial acquisition allocations,
the JSON-RPC library's initial frame allocation or native heap/RSS.

A single supported in-project definition-family target can jump directly.
Multiple targets, all references and external destinations use the native
caret-anchored popover, sized to its rows. Each row shows its file name and
one-based line/column, with its folder in muted native List detail. The title
shows the result count. There is no Close-only footer or title-bar close button;
Escape and an outside click dismiss it.
Enter or a click opens the selected location directly, without a metadata page or a
second Open confirmation. Outside-project and unavailable locations say so in
the row. Listing never eagerly reads a private or dependency file. Empty
answers and failures use plain text; protocol evidence remains in the request
and tests, not a dump in the chooser.

Manual navigation and code-action requests share a two-minute total limit for
startup, synchronization and the answer. The manager waits on lifecycle
broadcasts rather than polling or retrying the RPC. Stopped, missing, failed
and changed-source cases terminate promptly. A result waits for both its
original context and exact connected producer in the shell replica, including
after **Restart Language Servers**.

The selected-target command alone observes current canonical unsaved text or
one bounded regular-file source off Update. Strict UTF-16 range checks reject
surrogate halves and invalid line/column boundaries. Opening reuses the existing
async core-document owner and verifies the observed hash/lifetime against the
actually opened snapshot before installing a target tab or moving the cursor.
Unresolved private target recovery or a failed recovery read refuses navigation
before tab installation; ordinary file-open remains its explicit recovery path.
During landing, the shell fences the original source producer's exact live
instance in the published server health, not the aggregate active-file status.
Opening a target can start a different server without retiring the source;
stopping, replacing or revoking the source producer still retires the landing.
Late source/focus results cannot open a tab. Neither the hash nor an exact
selection supplies a missing target version: standard LSP locations are
**unversioned targets**, and semantic destination freshness remains unverified.
The visible landing is non-editing and does not select text for replacement.

Agent listings preserve the same distinctions and unversioned warning, expose
at most 50 rows with an explicit omitted count, and never read destination files.
This manual navigation slice does not implement navigation history, hierarchy,
dynamic capability registration or complete semantic/project coverage.

### Semantic token colors

Connected editable views request source-qualified semantic tokens from their
existing language server. Crude negotiates full, range and full/delta requests and
uses only a form the server advertises. A full result ID belongs to the provider
and the exact private view; it may be used for the next source revision only if
the provider and legend still match. A rejected delta gets one full request.
Range-only answers must overlap the requested source range. Empty, null,
unsupported, invalid or retired answers never edit source or become a clean-project
claim; syntax colors remain the fallback.

The core validates raw JSON, the provider legend, UTF-16 coordinates, token order,
overlap and delta edits against an immutable source off the UI thread. It fences
the producer, document lifetime, wire version and context before returning UTF-8
spans. The shell waits for this file's exact synchronized source and context
publication before requesting; it waits for the answer's context before painting.
An unrelated starting server can delay that synchronization, but no automatic
semantic RPC occupies a core job while the source is known to be unsynchronized.
Semantic colors follow VS Code's sparse token store
(`tui/editor/semantic.go`, ported from `SparseTokensStore` and
`SparseMultilineTokens` with their tests). Every source edit adjusts the stored
tokens, so typing, a pending receipt or a later syntax publication never repaints
unrelated identifiers with lexical ink; a newer full result replaces them and a
range result replaces only its lines. A pending request is retired on edits
without dropping the adjusted colors. Views clear them on close, workspace switch,
server loss or a whole-source replacement that has no edit mapping. Each view checks its own file's connected producer;
an unrelated pane or shell's active-file status cannot remove its colors. Producer
replacement retires old answers before requesting new ones. No token changes
selection, Undo or disk.

Semantic token types overlay the same lexical source-to-grapheme/tab and theme
projection. Unknown types fall back to lexical ink. Modifiers are retained as
provider evidence but do not yet apply distinct styling. Theme and syntax-palette
changes reproject without a new LSP request. A definite busy refusal retries with
bounded cooldown while its view and source stay current. An unconfirmed or failed
request is not replayed: lexical ink stays until source or context changes. Dynamic registrations
and server-initiated semantic refresh are not advertised or implemented.

The consumer bounds raw replies to 4 MiB and 250,000 integers (50,000 tokens),
legends to 256 types and 31 modifiers, and result IDs to 4 KiB. The core bounds
active requests, retained view sequences and delta bases; cancellation does not
free a running slot until its provider call actually ends. These are consumer
bounds, not a guarantee on the initial RPC frame or provider process memory.

### Occurrences of the symbol at the caret

When the caret rests (250 ms) in the focused editor, Crude asks the file's
language server for `textDocument/documentHighlight` at the exact acknowledged
canonical source and UTF-16 caret. The client advertises the capability without
dynamic registration; only a static `documentHighlightProvider` is queried.
Occurrences are part of Find references and follow that preference, so there is
no separate switch.

The core parses the original JSON with the navigation parser's closed-object
rules (`lspnav.ParseHighlights`): null, an empty list and occurrences stay
distinct, an unknown kind or member refuses the answer, and every range must fit
the exact source. It fences the producer, wire version, preference and context
like navigation. The shell waits for the answer's context publication before
painting, and clears its marks when the source, provider, context, focus or
preference changes. The answer is presentation only. It never selects, moves the
caret, edits or saves.

The editor converts ranges to visual columns once and paints them with
`OccurrenceFill`: a quiet blend of the foreground into the background, a little
stronger for a write. Find matches and selection paint over it. Marks show only
while the caret is inside or at the end of one of them and the source is
unchanged; any edit hides them at once. A single mark (the symbol alone) is not
shown. Moving within a marked symbol sends no new request, and a caret resting
where there is nothing to mark asks once. Unsupported providers, empty answers
and failures paint nothing and say nothing. Workspace switch and shutdown cancel
the pending question. One request per focused editor is in flight; multiple
carets suspend occurrences.

### Read-only inlay hints

Code Intelligence's **Hints in the code** feature defaults **Off**. When explicitly
enabled under the existing master and workspace Trust gates, visible connected
editors request debounced, acknowledged-source line ranges with a small row
margin. **Show Inlay Hints**, **Hide Inlay Hints** and **Refresh Inlay Hints**
are palette actions; the editor View menu also exposes Show/Hide and inspection.
Show does not change settings or Trust. Hide retires only that private editor
view's request and labels, not another pane, shell or shared language server.
Source edits remain immediate; only read requests are debounced.

**Alt+J** opens the native read-only list. Enter inspects the selected original
row, never edits source, opens a label location or executes an adjunct command.
The list shows each hint with its one-based line and kind. The copyable detail
shows the selected label and available top-level or label-part tooltips. It does
not show internal identities, protocol coordinates or raw provider JSON. Provider
text is literal: terminal and bidirectional controls are escaped, and links are
not executed. Failure details are logged off the UI thread. The content-sized
window uses the native scrollbar when the detail overflows. Detail
defaults to **Close**. **Load details** is explicit and appears only when
advertised; only top-level and label-part tooltip enrichment is accepted.
**Back** or Escape from detail cancels the selected reader before returning to
the original list; Escape from the list closes it. An old reader cannot reopen
detail after Back or replace a newer selected row. The App joins each started
inspection during shutdown; a cancelled or timed-out answer cannot be installed.

The core retains one original set per exact owner/view/monotonic sequence.
All answers, including null, empty array and statically unsupported, use the
same canonical source, synchronization, provider, settings and context fences.
Disable/re-enable has a separate feature epoch; it revokes old evidence without
restarting the producer or restamping diagnostics. Source changes, equal-text
Undo, close/reopen, detach, provider/context replacement, expiry, hide and workspace
boundaries retire the appropriate evidence. Each view follows its own file's
connected producer and synchronized source, not the selected status of another
pane or shell. The shell waits for the exact replicated context cursor before
painting or reporting a negative result. A definite capacity refusal retries with
bounded backoff while the same view, source and context stay current; an uncertain
or failed request is not replayed.
Standard inlay responses carry **no document version**; the wire value records
the synchronized request source, not provider-reported semantic freshness.

One shared per-line insertion projection maps source bytes to cells for paint,
caret, pointer hits, vertical desired columns and horizontal extent. Labels and
padding never become source, selection, copy, search, diagnostic spans, edits,
Undo/Redo or savepoint content. A label press is a zero-length source anchor,
including a backward drag; source presses retain their full source-unit rule.
Tabs remain source-column-based and graphemes clip as whole cells. Terminal
controls in labels are displayed as escapes. Surrogate halves, mismatched
byte/UTF-16 positions and unrenderable inside-grapheme placements fail closed
without clamping a label onto a different source anchor. Warm paint reuses the
projection; focus, presentation and idle ticks are not invalidations.

`lspinlay` passively consumes original JSON with a 1 MiB raw-response bound,
1,024 hints, 32 label parts, 4 KiB per label, 64 KiB combined labels and 64
container levels. Source is bounded to 2 MiB. Hint anchors include the requested
end, permitting zero-length and final empty-line EOF requests. The coordinator
permits 16 active views, separately bounded 128 sequence/tombstone records and
16 MiB of retained original-object bytes, with a five-minute lifetime. The
editor additionally bounds combined projection runs to 131,072; the inspector
caps complete displayed text at 256 KiB and reports any truncation. These are
consumer/accounting bounds, not initial RPC-frame, native heap/RSS or complete
project-context guarantees. Dynamic registration, global refresh notifications,
hint command/edit/location execution and broader IDE workflow acceptance are
outside this slice.

### Ask Crude save and send

**Ask Crude** attaches the code to the draft in the
[chat beside the editor](main-view-panes.md#ask-crude-opens-the-chat-beside-the-code).
The chip keeps the lines the user saw. Crude starts a save for a modified,
writable file, but does not wait for it before attaching the chip.

**Explain this code**, **Fix this problem** and **Finish this change** wait for
the save before sending a prepared prompt for a modified, writable file.
Crude checks that the saved text matches the requested buffer or differs from
the saved text at the time of the request. **Finish this change** sends the
user's recent edits, not edits by an agent or the disk.
Recent edit history can group adjacent typing or deletion into one edit. A
following insertion at the same point can turn a deletion into one replacement.

If the editor closes or detects a disk conflict, Crude does not send the
prompt. Crude also stops waiting if the save fails, no save is in progress,
or the 30-second wait expires without a qualifying save. It shows:

> Crude did not send the request because *name* could not be saved.
> Save the file, then try again.

### Review comment cards

A plan file shows the session's review comments (see
[plan review](session-commands.md#plan-review)). The shell passes them with
`Editor.SetReviewComments`; the editor owns their resolution and rows.

- **Resolution.** Each anchor resolves with `crude/text/anchor` against the
  current text, once per buffer revision and comment set, never per frame.
  Documents over 1 MiB show no cards. A quote that changed or vanished keeps
  its card at the clamped position hint, with **The commented text changed.**
  after the caller's status (for example **Sent**).
- **Rows.** A card is display-only rows below the last text row of the source
  line holding the range's last character, after wrapped rows and multi-line
  prediction rows. Cards on one line stack in anchor order; a folded line
  hides its cards. Card rows keep a blank gutter, fill the text area with the
  sub-pane background, start with a `▎` accent rail (muted for sent or closed
  comments), wrap the body by the shared width profile, stop at eight rows
  with `…`, and show the status muted on the last row when it fits. Source
  row metrics stay cached apart from the sparse card rows, so a card change
  marks only the lines it leaves and enters.
- **Range.** Every found range has a subtle tint below search and selection.
- **Input.** Card rows are never caret positions: Up, Down and paging skip
  them, and a drag over them maps to source text. A left press on a card
  returns `ReviewCommentActivatedMsg` without moving the caret.
  `NextReviewComment` wraps, reveals a folded target and scrolls its card into
  view; `ReviewCommentAtCaret` finds the comment whose range holds the caret;
  `SelectionOffsets` gives the primary selection as byte offsets of `Value()`,
  which new anchors capture.

### Inline prediction projection

Suggestions are **Off** from the first frame unless the workspace has an
enabled mode. See [workspace prediction consent](settings.md#workspace-prediction-consent).
Press `Alt+\` with one caret and no selection in a writable editor to ask in
either enabled mode. **As I type** also asks after a short pause in typing.

The editor retains one private suggestion at an exact local revision and byte
range. Completion uses `SetGhostTextFor` for single-line inserts. Errand uses
`SetSuggestion` for multiline inserts, nearby replacements and a marker for
the next place to edit. The first line shares the inlay source-to-cell
projection. Extra faded rows are display only. A replacement strikes the
text it would remove. The preview does not change the code.

- **Tab** applies a shown change. At a next-place marker, the first Tab moves
  the caret to the change without editing. The next Tab applies the change.
- **Ctrl+Right** accepts one word of an insertion. **Alt+End** accepts its
  next line. The rest stays at the caret. Typing the exact insertion also
  keeps only the remaining text. The editor reports acceptance, partial
  acceptance, full typing and a jump through `SetOnGhostOutcome`.
- **Esc** dismisses the shown change without closing the file. Crude remembers
  the original and proposed lines, whether it showed an insertion, a nearby
  replacement or a marker. It does not show that change again automatically
  while those source lines match. An explicit `Alt+\` request clears the
  remembered dismissal.

An Errand answer waits while a completion row is chosen or completion shows
its own inline text. With an unselected list, only an insertion that continues
the sole row may show. A waiting answer can show when the list closes if
the editor, source and caret still match. The completion key rules apply first.

After a full acceptance, a remaining change from the same answer can show once
the core acknowledges the edit. In **When I ask**, this follow-up never calls
the model. **As I type** can ask the model again if no follow-up is available.
Without a suggestion, ordinary editor keys keep their normal behavior.

On each update, the shell reconciles the request with its editor, revision,
caret and input focus. Moving to another editor or opening a popup that takes
input cancels the request, as does a source or caret change. The shell
releases its view in the core. Dismissal or loss of the shown change without
acceptance also releases the view and drops the remaining changes.

The workspace service uses the resolved Suggestions account and model. Chat
can use recent edits by author, current diagnostics, visible completion
candidates and related snippets in addition to the code near the caret.
Fill-in-the-middle sends the code before and after the caret. When checking
model changes, the service skips lines that recent edit history attributes to
an agent or the disk in the last 10 seconds, and lines next to them.

The core checks source, sequence and policy before returning a result. It
keeps a bounded cache and a durable hourly token ledger. Local cancellation
does not prove remote inference or billing stopped. Missing or incomplete
usage retains the conservative reservation. The
[performance dashboard](performance-baselines.md#errand-suggestions-2026-11-18)
separates core request time from shell presentation.

The workspace text index builds a new set of files in the background, then
swaps it in at once. Nested `.gitignore` rules apply from the root down.
Deeper rules win, including rules that start with `!`. An ignore-file change,
a full change queue or a recovered file watch schedules a rebuild. Rebuild
requests coalesce. Related snippets return nothing while the index reports
incomplete coverage. Find in Files still walks the disk. Both read files with
Windows delete sharing (`fileio.ReadFileSharedDelete`), so a save that writes
a temporary file and renames it never fails because Crude is reading it.

The index uses a 64 MiB budget for text and estimated file, chunk, term and
posting memory. Files that do not fit keep their paths. The budget is not
a process memory limit. `Start` and `Close` are idempotent. `Close` cancels
and joins the worker, including a build in progress.

### Parameter information

**Alt+I** (or Ctrl+Shift+Space when delivered by the terminal) and the editor's
**Code > Parameter information** context action issue one explicit standard
signature-help request through the same retained server. The initialized provider
must advertise support; unsupported, failed and supported-but-empty answers stay
distinct. There is no language-name branch, new server or inferred call parser.

Native edits that match the current file server's advertised signature trigger
characters request parameter information (often `(` and `,`). While that
assistance is active, native argument typing, deletion, line breaks and
indentation replace it with one request for the newest source and caret. Arrow
keys and snippet-field Tab refresh the argument position without changing source.
One shell-local intent waits for the exact typed source and caret to be acknowledged,
then uses the same server/request/context boundary as explicit inspection.
A character typed before the file's server publishes its capabilities waits in
that same intent. When they arrive, it requests parameter information only if
that server advertises the character; otherwise it is discarded without a query.
The request carries the standard trigger kind, actual trigger character and
retrigger flag. An active retrigger preserves the exact bounded server result,
including original parameter offsets and markup, instead of reconstructing it
from display text. Retrigger-only characters apply only while help is active.
Input queued behind Undo triggers only when the original key actually executes.
An accepted suggestion that leaves the caret, or its selected first field,
directly after an advertised signature trigger requests it too, as after a
function suggestion. The selected default of a snippet field is not a user
selection and does not block the request.
Paste, API edits, peer publications and reopening a tab are not trigger input.
Unrelated edits, user selection, API caret changes, focus/lifetime/workspace
departure or a five-second acknowledgement deadline retire the intent without
querying older source. New native argument input replaces the old intent rather
than queueing every key. A ready-provider/source publication can lead the initial semantic-context
cursor; the same intent waits for that cursor rather than being dropped or
querying unobserved context. Automatic missing/unsupported/empty/failed answers
and timeouts stay quiet; they do not create loading toasts while typing.

The automatic WindowFrame/TextArea card is passive and source-anchored, with
native Unicode, tabs, inlays, scroll and nested-pane coordinates. It never
captures the next typed key. Completion suggestions and parameter information
coexist. The shared placement owner keeps their frames disjoint, preferring
space adjacent to the caret and using the next free interval when needed.
Old parameter text closes as soon as its source changes; only a current
acknowledged answer can replace it.
On short grids, the reader shrinks to the larger space above/below the caret and
retains native scrolling, rather than centering or covering the source caret.
Escape dismisses the suggestion list, then the parameter intent/card, before
closing the editor.
**Alt+I** explicitly requests the complete focusable reader. That reader and
Alt+K symbol documentation also open at the caret instead of the screen center.

The native read-only WindowFrame/TextReader shows the selected signature,
active parameter and its documentation, and the other overload labels. Source,
provider and context identities stay in the retained result, not in the card.
The reader grows to fit, within the editor-help limits, and shows a scrollbar
when the text still overflows. It supports normal reading/selection/copy,
resize, Escape and outside-click dismissal.
It never inserts text, chooses an overload on the server or edits an argument.
Advertised signature characters and an accepted suggestion that opens an
argument list start automatic assistance. An accepted argument suggestion also
refreshes existing assistance. Supported empty answers end it, including after
the final snippet field leaves the call. Dynamic capability registration,
language-specific call parsing and full semantic-feature acceptance remain
outside this slice; see the
[editor parity plan](../plans/editor-parity.md).

Requests require acknowledged canonical text: optimistic edits, pending history,
conflicts and standalone raw buffers cannot query an older canonical source.
The common editor source gate is shared with diagnostic projection. One invocation
owns its five-second request/result lifetime. A later invocation, caret/source
change, equal-text close/reopen, focus departure, workspace boundary or Stop
cancels it. A backend ignoring cancellation still cannot reopen its reader.
The coordinator stamps exact source/provider/context provenance. The shell waits
for the corresponding pushed semantic-context cursor if its replica trails the
result, and discards it on a newer/replacement context; progress/diagnostic status
updates alone do not invent a new context.
Supported empty/null evidence passes the same source/context publication barrier
before reporting absence. The loading toast belongs to the exact invocation and
is dismissed on publication or retirement without clearing unrelated feedback.
Docked terminals and nonmodal session panels are input owners too; their focus
retires a pending request rather than allowing its late reader to steal input.

Connected semantic reads use the common cancellable command exchange. It retains
the original request identity and waiter after the UI retires, issues exact
job cancellation only after confirmed actor enqueue, and joins/ACKs both outcomes.
Cleanup is client-owned and bounded to five seconds after cancellation; the
shared provider is not stopped. An uncooperative provider, failed carrier or
saturated command table can leave retirement/ACK cleanup unconfirmed. That is
reported with the original identity, never repaired by replaying a request under
a new attachment, dropping unknown retained work or raising the command limits.
This cooperative boundary is not native CPU/RSS containment.

The consumer admits at most 64 KiB of encoded signature JSON, 32 signatures and
64 parameters per signature. It preserves omitted versus explicit-zero active
parameter overrides and applies the protocol's invalid-index defaults. String
labels and UTF-16 offset pairs become detached parameter text, not editor ranges
or terminal columns. Invalid/split-surrogate offsets and unsupported null-active
extensions are refused rather than guessed. Markdown documentation is a basic
plain-text projection, not a complete Markdown layout engine. These are
consumer-data/work bounds, separate from transport framing or native heap/RSS
containment. All protocol and text preparation runs off Update.

### Reviewed symbol rename

F2 on a connected, saved and acknowledged editor opens the native symbol-name
prompt. Enter requests an immutable **Review rename** from the core, not a shell
read or a reconstructed `WorkspaceEdit`. The shared review shows relative file
paths, line numbers and the actual removed/added lines before any action.
Control characters, mixed line endings and missing final newlines remain visible.
File hashes, source/provider boundaries and action provenance stay in the
immutable retained evidence, not the ordinary dialog text. Cancel is initially
selected. Enter on Cancel or Escape changes no source. Left/Right and Enter select
an explicit action; the read-only body supports pointer scrolling and keyboard
line/page movement.

The core binds the invoking canonical document lifetime/revision, attachment
epoch, actual provider instance, synchronized wire versions and semantic context.
Equal-text Undo, peer edits, close/reopen, detach and configuration/provider/context
replacement invalidate approval. Every target must be a clean reconciled regular
workspace file. Native file, parent and mode preimages are retained from review
and rechecked through the single staged FileOps commit/rollback writer. A foreign
same-bytes replacement is not the transaction's rollback authority.

`lspedit` is the passive strict UTF-16 transform and original-JSON edit normalizer.
It preserves numeric zero, explicit null and missing version tokens separately.
`documentChanges` takes precedence when both representations are supplied, but
both declarations must be supported and within aggregate bounds. Exact numeric
versions require that provider's synchronized canonical source; explicit null
cannot be rebound to an open or retained canonical target. Missing versions,
resource create/rename/delete, annotations, snippets, ambiguous equal-start or
overlapping edits and malformed ranges are refused atomically.

Bounds are 1 MiB original provider JSON, 200 targets, 1,024 edits, 64 KiB per
consumed string and 1 MiB aggregate replacement text. Reviewed source and result
are each at most 2 MiB per file, 16 MiB combined across the operation. Exact
preview text and its audit evidence together are at most 64 KiB,
at most four pending previews are retained,
and a pending preview expires after five minutes. These adapter bounds do not
bound the external JSON-RPC library's initial frame allocation.

Apply carries only the original opaque review ID/digest. A durable non-agent
intent precedes an atomic retained Local History safety reference for the exact
reviewed preimages. Supplied-byte selected capture does not walk or retain
unrelated project content. Native and owner/provider/context checks precede
commits; successful canonical publication carries the reviewed sparse edits and
savepoint, preserving peer-private anchors instead of replacing the whole document.
Recovery is through Local History, not another author's Ctrl+Z group.

Refusal, committed and unconfirmed outcomes are distinct. Unknown transport,
rollback, publication or persistence results never offer a second Apply.
**Check result** observes the original operation, including after a replacement
attachment for the same client; it never renews mutation authority. Close retains
committed/ambiguous safety references, with unresolved review/safety identities
recorded in Notices. No automatic age-based disposition of those references is
implemented. A success message requires a nonempty verified safety identity.

Local History's **Review safety references** reader administers these references
independently of the original rename dialog. It preserves original outcomes,
offers human-confirmed release only with exact settled evidence, and permits
re-protection only while the original snapshot still verifies. Ambiguous,
unattributed or corrupt evidence stays protected. This is retention metadata
administration, not another Apply or undo path; see
[safety protection](local-history.md#reviewed-edit-safety-protection).

This is a bounded manual text-only rename workflow, not general refactoring or
dynamic registration.

### Manual code actions

The editor's **Code actions** context item and semantic `CodeActionsChord`
(**Alt+Enter** on legacy Unix terminals, **Ctrl+Enter** when modified Enter is
delivered or the host reserves Alt+Enter) request one explicit list for the saved,
acknowledged
canonical source and exact caret/selection. A strict editor query maps display
endpoints to UTF-8 source bytes, then the canonical coordinator maps them to
UTF-16. Split, ambiguous, reversed or out-of-source endpoints are refused, never
clamped or widened. The query does not mutate source, view state or history.

The compact caret-anchored native list shows action titles in plain text.
Available actions come first, with recommended actions first within that group.
If every action is unavailable, a single header explains the state instead of
repeating a warning on every row. Enter or a click on an available action
requests its changes directly, including lazy resolution when
the static provider supports it. There is no intermediate inspection page.
Unavailable rows remain visible and explain the reason when selected.

An edit action produces the shared **Review code action** read-only,
Cancel-default review, Apply/Release/Check-result state machine and selected Local
History safety used by rename. Ordinary edits may target several workspace files,
and a create-file operation is shown as a new file in the same review. The
transactional file owner creates and edits the complete set or refuses it; the
review remains the only mutation path. Successful source effects arrive through
canonical document topics, not a shell reload or private result. Other shells
retain their private cursors and drafts.

A command action executes one command that the initialized server advertised.
Crude advertises `workspace/executeCommand`, `workspace/applyEdit` and create-file
workspace-edit support. A server `workspace/applyEdit` during the command is
answered with `applied: false` and retained as original evidence, never applied
inside the transport. That evidence then enters the same immutable review. A
command whose result is a URL or whose `window/showDocument` names a browser
destination closes the list, shows its message and opens the page through the
existing bounded browser launcher. Informational results without an edit show a
notice instead of an empty review.

Accepted edits are bounded `WorkspaceEdit.changes` maps or ordered
`documentChanges`: ordinary `TextDocumentEdit` targets and `create` operations.
A versioned existing target must carry a nonnull int32 version exactly equal to
the original synchronized provider wire clock; a new file may carry version zero
or null. Rename/delete resource operations, annotations, notebooks, mixed
`changes`/`documentChanges` representations, edit-plus-command actions and no-op
edits remain visibly unsupported. Crude never drops an unsupported part and
applies the remainder. Resolved objects may add only `edit`; changing or removing
original attributes, opaque data or numeric token spelling is refused. This is a
deliberate bounded protocol subset, not general provider interoperability or a
complete quick-fix/refactoring claim.

Original diagnostic JSON belongs to the transport's publication adjunct, never
reconstruction from display DTOs. Only exact versioned, nonlimited, strictly
validated source ranges matching the requested range are forwarded. Absent,
unversioned, stale, malformed or overbound evidence is omitted with a reason;
the request still carries `diagnostics: []`. The pinned
[`jsonrpc2` request decoder](../../third_party/jsonrpc2/CRUDE.md) preserves raw
params before notification dispatch rather than erasing duplicate/invalid-string
evidence or opaque number spelling. Consumer bounds do not limit its initial
frame allocation or establish native CPU/RSS containment.

The core retains at most four action sets, each for five minutes and bound to the
exact attachment epoch, canonical lifetime/revision, synchronized wire source,
provider and semantic context. Only set ID/digest/index cross back in a Preview
request; raw actions, original diagnostic objects and caller-authored edits do not.
Release, expiry, peer edits/equal-text Undo, document close/detach, provider/context
replacement and shutdown revoke pending preparation and Apply. Closing a chooser
cancels its request; a late result cannot reopen it and releases its retained set.
An action list transfers its lifetime to the shared review until that review
closes; explicit Cancel awaits both its pending review and related list release.
These are pending capability releases, not release of retained recovery
snapshots or automatic settlement of uncertain mutations.

Lists admit at most 1 MiB of original JSON, 64 items, 64 KiB per item, 64 nested
levels and 64 KiB of display evidence. Titles are at most 4 KiB and kinds 256 bytes.
Source/result, exact-preview and retained-review bounds are the rename bounds
above. Supported null/empty lists pass the same source/context replica barrier
as positive results. They mean only **No code actions available here**, never
that the file or project is clean. Selection comparison during
Update is constant-time; source-byte conversion runs once per explicit request,
not once per tick or painted frame.

### Completion documentation and original insertion

Ctrl+Space and automatic suggestions share one canonical completion
invocation. Suggestions are low-profile, as in JetBrains IDEs and VS Code:

- The list is a **passive** caret-anchored WindowFrame without a title or key
  hints. The editor keeps keyboard focus and its caret. Automatic suggestions
  choose no row and read no documentation until the user asks; Ctrl+Space
  chooses the first row and shows its documentation.
- The list shows at most eight rows with clipped label and detail columns.
  Documentation takes space only for a chosen row that has detail,
  documentation or a status. Wide frames put it beside the list; narrow frames
  stack it below. Measurement is reused until content or constraints change.
- Ranking is a display projection of exact original rows. A row whose
  insertion only repeats the typed text is dropped; repeated rows with the same
  complete insertion appear once. Different imports or snippet fields remain
  distinct choices;
  rows that start with the typed text (exact case first) rank before other
  fuzzy matches; the server's sortText decides among equals. For typed
  suggestions, a row whose edit does not cover the identifier before the caret
  must still match that identifier (after `strings.To`, a keyword row is not
  offered).
- Inline text appears only for an obvious row: the best row that continues the
  typed text exactly, when the name of every other such row starts with its
  name (`print` before `println`, `ToUpper` before `ToUpperSpecial`). A real
  choice (`ToUpper`, `ToLower`), or the same name with different edits, shows
  only the list. Inline text must not guess an import source or overload.
- The obvious row of an automatic result is shown as faded inline text at the
  caret when its edit ends at the caret on the same line and its text continues
  the typed prefix. For a plain row, Tab inserts that text and Ctrl+Right one
  word. A row with snippet fields or other edits (an import) is only previewed:
  Tab accepts the row itself, so its fields and edits apply. Escape dismisses
  the inline text. A single plain suggestion opens no list.
- With no chosen row, Down chooses the first row. Tab accepts visible inline
  text or one sole visible supported row; otherwise it indents. Enter starts a
  line and Up moves the caret. After a choice, Up/Down, paging, Home/End, Enter/Tab
  acceptance and Ctrl+PgUp/PgDn documentation paging act on the list. A click
  focuses the list for pointer selection and copy.
- Typing that continues the same word keeps the list on screen as a read-only
  view of the previous result until the next result replaces it in place, so
  the list does not blink. It cannot be accepted from in that state. Other
  keys, a non-word character or Escape close it.

The passive list stays reachable through semantic control. Ctrl+Space on an
active numeric choice field still opens **Snippet choices** first.

Native typing intent is emitted after the final caret and edit group. The same
observer handles linked views and deferred history input; paste, accepted
completions, API edits and peer publications do not create typing intent.
The initialized server's capabilities are published for each open path through
the existing LSP snapshot. Completion and signature hints read that file's
capabilities, never a different shell's globally focused server status. Restart,
Stop, close and workspace replacement remove old capability observations.
Explicit Ctrl+Space and parameter-information actions do not depend on arrival
of that advisory snapshot. The existing asynchronous core request waits for the
exact source/server and reports its result; a late capability topic cannot
discard a user action. Automatic typing waits for advertised capabilities.
Typing during initialization keeps one bounded input intent. When capabilities
arrive, identifier input or an actually advertised character can request the
current source; unsupported punctuation is discarded without querying. Once an
intent observes a server instance, it cannot transfer to a replacement.
Automatic non-identifier triggers come from the server advertisement, not a
hardcoded dot. Requests carry Invoked, TriggerCharacter or incomplete-list
refresh context. Continued typing after an incomplete list sends the standard
refresh reason; a subsequent complete list ends that refresh mode.
One cancellable debounce waits for both the configured delay and canonical
acknowledgement. A timer firing first never discards the request. Source lifetime,
revision, caret, focus, feature generation, server instance, workspace changes and Escape retire
pending intent. Ghost-text candidates of other producers retain their keys;
completion's own inline text does not. An active snippet does not block
suggestions: typing in a field requests them like any other typing. In a field,
Tab accepts visible inline text, a chosen row or the sole visible supported
suggestion. With none of these, Tab moves to the next field. Accepting a plain suggestion inside the active field is an ordinary
edit of that field and keeps the snippet. A suggestion with its own fields
replaces the snippet.
The Code Intelligence **Suggestions** settings control automatic requests, delay
(200 ms by default; zero is immediate), and acceptance by Tab, Enter or both.
With automatic requests off, Ctrl+Space remains available. Other keys retain
normal indentation/newline behavior, and suggestions never write the file to disk.

A sole visible suggestion accepts Tab without Down first, including a fuzzy
match, a snippet and an import-bearing row. This selects the exact original ID
and uses the normal validated insertion, never the display label. Multiple
non-inline choices remain passive; Enter remains a newline until a row is chosen.
The Enter-only preference still leaves Tab to the editor. Stale rows cannot accept.

**Commit characters.** The client advertises `commitCharactersSupport`. Each row
keeps the initial item's `commitCharacters` when present, even an empty list;
otherwise it uses the provider's static `allCommitCharacters`. Each entry must be
one printable character; a malformed list refuses the result. Resolve cannot
change them. Typing a commit character accepts the chosen row, or the sole visible
supported row when Tab could accept it, and then types the character after the
insertion. The sole row is not committed when the typed word is itself a
suggestion. In every other case the key is ordinary typing. If the acceptance
fails, is refused or is cancelled, the character is still typed, once.

The core retains the original array or CompletionList item, original index and
opaque row ID, not a label-keyed reconstruction. Equal labels remain independent
rows. Null, empty, unsupported static capability, unsupported insertions and
provider failures remain distinct internally. Incomplete results ask the user
to keep typing; unsupported suggestions are described in plain words.
Completion supports document selectors from dynamic registrations and the five standard list defaults. Item-level values win.
The core derives each row's typed prefix from its validated primary range.
The display uses the shared fzf matcher with the provider's `filterText` (or label)
and orders matches by `sortText` (or label). Filtering preserves original row IDs,
insertion ranges and resolve objects. Continued typing queries the current source,
including for incomplete results, instead of rebasing an old insertion.

Initial documentation retains string versus MarkupContent, plaintext versus
markdown, absence versus an explicitly empty value, and optional detail. The
reader shows the actual documentation or "No documentation available.", not
protocol format names or normal loading-completion states. Markdown,
links, terminal control bytes and commands are displayed literally, never
interpreted or executed. If the original provider advertises resolve, selecting a
row requests `completionItem/resolve` passively with its exact retained original
object. Only detail, documentation and previously absent additional edits may be supplied. Missing or changed original
fields, new insertion fields, changed opaque data/numeric tokens, sort/filter
changes, replacement edits and commands are refused atomically. Deferred imports are checked against the original source and primary range before acceptance. Revisiting a resolved row uses only
that invocation's display cache; a late former-row answer cannot replace the
selected reader.

Every request, including negative evidence, carries the acknowledged canonical
source, exact synchronized wire version, actual producer instance and original
context. Standard completion results do not report a source version; unknown
context inputs remain partial. These qualifications stay in the retained result,
not in the completion caption or documentation. The shell waits
for the original pushed context cursor before presenting semantic evidence.
Source/caret/selection, tab, focus, workspace, provider, settings and expiry
boundaries retire old callbacks. A dedicated feature generation prevents an
off/on settings cycle from reviving old evidence without restarting the server.
Automatic absence/failure stays quiet; explicit requests give bounded feedback.

Enter/Tab, a commit character or row activation inspects the exact retained set and row. Missing additional edits are resolved when the server offers resolution. The core validates all original
primary/additional edits against the still-current canonical source. The shell
then rechecks its original editor and applies the primary and checked additional edits through
the existing editor transaction. Semantic activation reports local admission while
that ordinary canonical edit is pending; a successful documentation read is not a
text/save receipt.

**Acceptance is a guarded edit, not optimistic typing.** The preflight is not
authority at the later commit: another shell can change the document after the
core validated the row and before this shell's insertion arrives. From the
acceptance key, the document projection holds later input (`HoldDocumentInput`)
in the ordinary deferred-input queue, so keys keep their order. The insertion
commits only at the canonical revision it described. It is never rebased: a
refused receipt, or newer canonical text that arrives before capture, removes it
from every view of the document, cancels its snippet and restores the caret from
before the acceptance. The user sees "The file changed before the suggestion was
inserted. Request suggestions again." Held keys then replay once, at that caret.
A failed, cancelled or Escaped acceptance releases the hold the same way. Ordinary
typing, paste and inline literal text stay optimistic and rebase as before. Like
Undo, held input waits for one core round trip. Queued keys keep the active
snippet field until they replay, so Tab reaches its next stop after the receipt.
An invalid peer delta cannot retire the held insertion.
An omitted insertion may use its label; an explicitly empty insertion never does.
The shared `lspcompletion.PrimaryEdit` chooses the strict UTF-16 range or backward
Unicode identifier prefix, so validation and application cannot derive different
prefix edits. No request or documentation observation changes source, saved
bytes, author history or the private composer.

The completion client advertises literal `asIs` as its default and supports the
standard `adjustIndentation` item mode. Literal mode preserves the provider's
insertion whitespace and line endings. Adjusted mode uses the exact source indentation before the current caret,
the file's tab/space policy and its first line ending for inserted continuation
lines. Leading literal indentation, including a placeholder's initial whitespace,
is normalized. A repeated stop that also occurs outside continuation indentation
keeps its original value everywhere, so linked fields cannot diverge. Additional
edits remain literal. For numeric snippets the initial syntax and expanded plan
must still match before the editor adjusts and reparses them, retaining nested
stops, mirrors and choices.
An oversized or inconsistent adjustment refuses the entire insertion. No mode
turns a documentation resolve into authority to change the original edit.

Bounds are 2 MiB source, 1 MiB encoded result, 256 original items, 64 KiB consumed
strings, 32 JSON container levels, 64 additional edits per item and 1 MiB
accounted normalized output. Malformed or over-bound evidence is refused, not
truncated. Per-document-service retention is at most 16 live views, 128 sequence
records and 16 MiB accounted original/display payload with a five-minute lifetime.
Closing a chooser cancels its reads and releases its exact private sequence;
late old releases cannot retire newer invocations. Close/detach/shutdown revoke
the corresponding source views. These are consumer/retention bounds, not decoder
allocation ceilings or native CPU/RSS containment.

### Local snippets and abbreviations

Tab tries a matching local snippet prefix after a chosen completion or an
active snippet field. If no local snippet matches, a supported markup or
stylesheet profile can expand an Emmet abbreviation. A compiled language and
prefix index lets ordinary Tab take effect immediately when there is no
possible expansion. The index is generated as Go source, so a running
language server can see it when generation adds it to the package. If a
key or paste arrives before a lookup finishes,
the editor applies plain Tab first at its original caret. Escape, an outside
click, or an editor change cancels the lookup. A late result cannot edit newer
text. Use **Insert snippet**, **Expand abbreviation**, and
**Wrap with abbreviation** from Editor actions. These actions need no model or
language server. Local snippets read the clipboard only when the chosen snippet
uses the clipboard variable.

The editor uses the same checked insertion, fields, derived replacements,
and author Undo for local and server snippets. Emmet runs in a private worker
using an embedded bundle and a stylesheet index prepared by upstream Emmet
at build time. Crude ships the compiled local template data with
the application. Neither feature installs Node or downloads packages at run
time. `make editor-assets-check` verifies the embedded assets offline. The
release verification workflow also rebuilds them from pinned upstream inputs
with `tools/editorbundle/check.sh` and checks that unsupported templates fail
the import. All release builds run the embedded asset tests, including instant
builds. Both release archives carry the Emmet, template, pair-rule and tag-rule
licenses.

On Windows, the installed `b3e72001` candidate passed all 55 native installer
checks and saved the expected HTML, CSS, local snippet and wrap output through
Windows Terminal at 80×24 and 160×40. A tag edit stayed unsaved on disk, returned
after a clean core restart, and saved the exact recovered text. Connected
tests also verify private recovery, author Undo and linked views. See
[constrained editor timings](performance-baselines.md#bundled-editor-automation-2026-12-11)
for the separate responsiveness measurements.

The editor uses the imported language rules to surround a selection with a
pair. For the supported native markup grammars, `>` closes an unmatched start
tag, `/` after `<` completes the enclosing end tag, and editing one name in a
matched pair updates the other. The grammar must prove the tag and source
revision. Comparisons, comments, void tags, and already matched tags do not
produce a duplicate close. A combined edit uses one Undo step.

### Numeric completion snippets

Standard completion items may carry a bounded numeric snippet plan through the
same retained provider and typed connected completion result. `text/snippet/` is a
passive, language-independent parser. It expands `$1`, `${1:default}`, nested
defaults, repeated/forward numeric mirrors and escaped literal choices. Variables,
transforms and provider commands are refused without reading environment values
or inserting raw snippet syntax as a fallback. Additional completion edits remain
literal UTF-16 source edits, never another snippet source. A primary TextEdit or
InsertReplaceEdit replacement takes precedence over InsertText and the label;
an explicitly empty expansion never inserts the label.

The initial transport plan uses source-preorder byte spans relative to only the
expanded primary insertion, with exact parent indices. Its SHA-256 pairs that plan
with its expanded text; it is a consistency check, not permission or source
authority. Validation rejects invalid UTF-8, crossed/overlapping siblings, cycles,
inconsistent mirror values/subtrees and children inside literal choices. Parser
bounds are 64 KiB source and expanded text, 256 occurrences, 64 alternatives per
choice, 64 KiB aggregate copied choice bytes, 16 containment edges, 2,048 parsed
nodes and stop IDs through 1,000,000. The canonical completion consumer keeps at most 256
items, 64 additional edits per item, 64 KiB per consumed string and 1 MiB aggregate
input/accounted output. A list with more items keeps the 256 that rank first by the
server's sort text, in server order, and is marked incomplete so that the next typed
character asks the server again, as rust-analyzer's `completion.limit` does. gopls
sends about 300 items at an empty prefix in a large package. Any other oversized or
malformed result is refused atomically, never silently truncated or advertised
complete. These limits bound consumer work after native
protocol decoding, not transport allocations or native RSS.

Accepting a completion by Tab/Enter or pointer commits the primary and additional
edits as one existing editor transaction. The exact-byte recorder commits one sparse
original-coordinate vector. Imports before the primary insertion
shift its private placeholder anchors, not the server's original ranges. Every
range and initial plan is checked before bytes, selection or history change;
unrepresentable joined-grapheme endpoints are refused. Empty or byte-identical
snippets can still install navigation without creating an edit. Accepting Tab does
not also advance the newly installed interaction.

Positive stop IDs are visited once in ascending numeric order with Tab. Shift+Tab
visits the previous stop; at the first it consumes without wrapping or outdenting.
The first surviving zero occurrence in source preorder supplies the final landing
at its end; if an outer replacement removed every zero, the transformed primary
end remains the fallback. Repeated/nested zero occurrences are not extra stops.
Reaching the final landing retires interaction; later Tab/Shift+Tab resumes ordinary
indentation. Escape first retires snippet navigation/selection without closing the
editor or changing accepted bytes.

Defaults use the normal source selection. Typing, paste, Enter and deletion use
the ordinary editor commands, including replacing a selected default when typing
a pair opener. Pair rules use the original syntax at the start of the field
and the character after its end. Replacement and pairing are one edit, not
a deletion followed by an insertion against invalidated syntax.
A passive notification in the one PieceTable mutation dispatcher
only transforms anchors. The outer transaction finalizer then derives disjoint
mirrored splices and records them in the same logical edit group before the
canonical group and content notification close. The same PieceTable batch owner
handles ordinary Insert/Delete and multi-splice commands: it checks the whole
vector before mutation, advances source/geometry once and publishes every sparse
observation in reverse sequential coordinates after the complete source commits.
It does not rebuild the document cache or invalidate all line widths per mirror.
Multiple substitutions do not pretend to be one inline syntax mapping. It never
mutates recursively inside the PieceTable observer or takes over the canonical observer slot. Editing
a nested field updates its enclosing mirrors too. Replacing an outer default
retires touched copied descendants while preserving independent surviving fields.
Arbitrary user text is allowed in a choice field; initial choices are not a
validation rule for subsequent typing.

Ctrl+Space on a stop with alternatives opens **Snippet choices**, a native
WindowFrame/List with ordinary keys, pointer and scrolling. Enter/Tab or a row
activation applies the exact current alternative as one editor command. Empty
choices have an explicit label. Escape/outside dismisses only the picker; another
editor, source revision, selection, interaction or invocation cannot reuse an old
choice callback. Suggestions work inside a field (see
[completion](#completion-documentation-and-original-insertion)); they take Tab
only while inline text or a chosen row is visible.

The core remains the only connected text and author-history owner. Private
snippet navigation is neither replicated nor persisted. Exact own receipts and
savepoint-only publications retain it. Canonical peer batches prepare private
anchor transforms as part of the same all-or-nothing publication; they use
simultaneous original coordinates, unlike local primitive observations. Strictly
disjoint edits can preserve navigation. Touching/intersecting peer edits retire
it and never initiate local mirrors. Failed publication preparation changes
neither text nor interaction. Undo/Redo intent, reset/recovery, source/buffer
replacement and true input-owner departure retire interaction without discarding
accepted work; Redo restores bytes, not an old private session. Terminal docks,
session decks, unrelated overlays, tab/workspace changes and terminal blur are
ownership boundaries too.

The [completion owner](#completion-documentation-and-original-insertion) now
retains row identity, applies shared list defaults and can resolve documentation,
detail and previously absent edits such as imports. Provider commands and snippet
variables/transforms remain unsupported. Full
connected, native and whole-plan acceptance retain their own evidence and are
not established by parser tests or this contract.

An explicit shortcut received during a pending edit uses the same single intent
as automatic completion. The edit receipt, not a second keypress, releases it.
Escape, changed caret or selection, producer replacement and workspace changes
cancel it. Project-input changes advance only the affected producer roots.
The wire adapter uses UTF-16 ranged changes when requested and whole text for
full-sync servers. A server that declines changes is not queried on unsent text.

### Shared diagnostic facts

`livedoc.Service.Insight` owns the bounded published diagnostic store in
`insight/facts`. `langserver.Manager` remains the sole server/transport lifetime owner,
not another raw diagnostic cache. A batch identifies the workspace generation,
canonical document ID/path/revision and runtime lifetime, context generation,
actual producer instance, launch-configuration identity, publication sequence,
actual synchronized LSP wire version and optional server-reported version.
Canonical revision, send intent and wire version are separate clocks.
Runtime analysis identities travel with shared document publications but are
not persisted or reused across core restart.

Transport callbacks preserve immutable source provenance and optional versions.
Callbacks arriving before the manager records a send receipt occupy one pending
envelope for that exact send. Source range checks run against immutable sent text
off authority locks; final publication checks canonical source then producer under
the document-to-manager lock order. Old versions, equal-text undo, replaced
owners, malformed output and invalid UTF-16 endpoints cannot become a new current
answer. A nil reported version remains unversioned, including delayed URI-only
notifications that LSP cannot attribute to an earlier open lifetime.

The store retains one batch per observed document, including original stale
warnings and observed empty batches. Its initial bounds are 4,096 documents,
32,768 diagnostics and 16 MiB of accounted retained payload/metadata with bounded
status reasons. Capacity refusal is visible, never eviction or a truncated
clean answer. Closing a file outside the workspace releases its retained
result. There is no persisted semantic cache. Read snapshots detach nested
slices/pointers. Status summaries are derived once per fact generation and
display policy; unchanged reads do not export all
diagnostics. Shells inspect generation/version cursors before copying changes.

Source edits, observed project inputs, settings/runtime replacement, producer
failure and view release conservatively invalidate the root-scoped context.
This initial context explicitly lacks a complete dependency/build graph,
inherited environment and verified executable digest. An exact wire-version
publication therefore remains **partial** even when empty. Observed units are
not the denominator of a complete project check. Neither quiescence nor zero
visible diagnostics certifies a clean project. Stop/restart keeps stale evidence.
Invalidating an already inactive boundary is idempotent: later asynchronous
teardown cannot restamp its first stale reason between shell snapshots. Only
observing a new active boundary admits another invalidation or publication.
Severity and editor/tree visibility filters are view policy, not mutations of
the published batch.

Diagnostics for files outside the workspace are local to the open file.
If the server reports them, the editor can show them until the file closes.
They do not appear in Problems, project counts, or automatic setup reports.
This keeps browsing a dependency separate from checking the project. Errors
in workspace files still count, including errors about how they use a dependency.
An explicit agent request for a file's diagnostics can still inspect that file.

A nonempty Problems filter shows shallower file groups first, with the usual
severity order within a depth. Clearing the filter restores severity order.
Each inspection retains the panel order at capture, even across filter changes.

The Problems button counts the same project findings as the list and the tree.
The Problems footer and Language Tools count the same connected server
instances; a pending start is not yet a running server. Diagnostic publications
update only loaded ancestors. They never load a directory to display a badge.
A progress notification alone does not advance the diagnostic fact cursor
or rebuild the Problems rows. A native file observation retires the old
disk finding before the ordered server notification can block on a busy server.
If a changed closed file still has stale findings after a native server's normal
report, the existing closed-file scheduler can verify that file without scanning
its clean neighbors. A skipped open-file workspace report is not a result-ID
base for the next pull.

Compact counts share `ui.DiagnosticCount`. Plain labels put the severity after
the number (`2E 1W 1I`); with Nerd Fonts the icon stands
before the number, as in every other label. Aggregate
counts group hints with information under the `i` icon. Problems can show
hints separately with a lightbulb (`H`).
Zero counts disappear. The gutter uses the severity glyph or a single letter.

Editor, shared Buffer, Problems/tree/footer and agent diagnostics use the same
opaque batch ID. Editor projection requires actual canonical source identity,
including runtime lifetime, and acknowledged local text without pending edits,
history or conflict. Future batches wait for their source. Unversioned/stale
batches remain discoverable in Problems but cannot authorize
current paint, hover or navigation. Previously accepted same-batch ink can map
provisionally through unchanged rows without becoming current semantic evidence.
An identical later batch from the same producer and document lifetime preserves
that already-mapped ink when source has advanced past the batch. It does not
project the later batch's ranges. Changed or empty answers retire the old ink;
an exact source match replaces it through the normal projection.

#### Freshness, pacing and delivery

Every reader sees one result per file and its freshness, decided once by the
language-server manager (`freshnessLocked`) and carried on the batch:

| Freshness | Meaning | Problems tag | Counted |
|---|---|---|---|
| `current` | Describes the current text, or the file on disk when no editor holds it | none | yes |
| `unverified` | Cannot be tied to the current text; not known to be old | **Not confirmed** | no |
| `rechecking` | Older result while its server checks the file again | **Rechecking** | no |
| `out_of_date` | Older result that nothing will check again without Refresh or a restart | **Out of date** | no |

A result can also be **setup** (`Diagnostics.Setup`, decided with freshness in
`setupResultLocked`): every error is one of the server's catalog
`setup_codes` (a header or module it cannot find, for example clangd
`pp_file_not_found`, Pyright `reportMissingImports`, TypeScript 2307), in a
file that Crude never saw clean or changed. The likely cause is the server's
project setup, such as a cgo file whose include path only the Go build passes.
Problems tags such rows **Setup**, lists them after the code's problems,
summarizes them as "N setup" and does not count them; they still open. Agents
read `setup: true` and must fix the configuration with the user's approval,
never the code. An edit of the file, or a change Crude sees in it, makes the
same error the code's.

`facts.Prefer` picks the entry when several name one path: an answer, then a
result that is not stale, then the most recent change. Problems, the tree, the
footer, the editor and agents use the same choice. The shell marks its own
edited file **Rechecking** on the frame of the edit, before the core hears of
it. An invalidated result leaves only a status on its file row. Its old
messages and positions do not appear in Problems, copy text, or diagnostic
inspection. It does not contribute to Problems, tree or footer counts, and its
file row is grey: the name, the file icon and the severity glyph. The core project summary
(status overview, `/lsp`, `diagnostics.workspace`) reads the same export and
counts the same way; server issues that ask Errand to investigate count only
results that are not stale, and only files that were never clean and did not
change while Crude watched them (`facts.ContextSummary.SetupSuspects`).

**Pacing.** The file the user edits (the active file) goes to its server
`activeUpdateDelay` (50 ms) after the last change, which joins key repeat,
pastes and the several edits of one completion. **Send changes after** (default
300 ms) paces changes made elsewhere (agents, other views). A change also moves
the context of the other open files under the same server; those are sent again
once typing pauses for that delay, not after every key. VS Code sends
incremental changes at once and Zed debounces its diagnostic pull by 50 ms;
the servers' own analysis pacing applies after this.

**Binding answers to text.** An answer is bound to the version it describes.
A pull answer and a versioned push name it. typescript-language-server, zls and
yaml-language-server can push without a version. The last sent version is
only a candidate (`arrival` binding): the ranges must fit, but the result is
not confirmed. Explicit answers for an older version are rejected.
An answer whose ranges do not fit the text that Crude sent shows that the
server's copy of the file differs from the editor's. Crude marks the result
out of date and opens the file again, once until the server reports again,
so the server gets the whole text. Crude also does not send a disk change of
an open file to its server: the editor owns that text. csharp-ls read such a
file from disk, applied the editor's change on top and reported
`missingissing`.

**Quiet servers.** Silence does not renew or clear a result. A file with an
invalidated report stays in Problems without the old messages or positions.
Adopting a continuously open server view with the same bytes and context
changes only its local owner: the wire version and the server's actual
report stay valid. A different input needs a new report.

**Closing a file.** Closing a saved file keeps its result as the file's
current result: it describes the file on disk. A closed file with unsaved
changes, or one that changes on disk, is checked again by its server or the
closed-file check.

**Refresh** (`Manager.Recheck`) keeps working servers and their indexes. It
requests new pull reports. If a server uses versioned pushes and has no pull
provider for the file, Refresh reopens the server view without closing the
editor. If a request holds that view, Refresh waits for the request to release
it. An unversioned close is not a clean check.
Every closed file whose result shows problems stops counting and turns grey
at once. Up to 256 of them per server are named to their push server as
changed, and Crude's own closed-file results and failed attempts are checked
again. Only failed servers restart. Results read
as rechecking until replaced; the closed-file check verifies any that a server
leaves unanswered. Refresh is the user's request to check now: its closed-file
pass skips the battery and system-load waits, as **Always** does, until it has
gone through every file. Typing, agent probes and capacity limits still come
first, and the next passes wait for an idle computer again.

**Delivery.** The manager exports results through one path log
(`facts.PathLog`): a revision per file and removal tombstones. The LSP state
topic carries only the log cursor. A shell replica that is behind reads the
changed files with `lsp.diagnostic_changes` into its mirrored log, and the App
reads that mirror with its own cursor and updates only those files' Problems
rows on the same frame. A cursor of another log, or one older than the
forgotten removals, receives one complete reset.

Early manager-level measurements with installed servers (Linux, small
two-file projects; edit to new finding). This is not a full-workspace or
presented-frame latency measurement:

| Server | Before | After |
|---|---|---|
| gopls 0.24.0 | 305 ms | 59 ms |
| pyright | 324 ms | 68 ms |
| csharp-ls | 393 ms | 109 ms |
| clangd | 373 ms | 110 ms |
| vscode-json-language-server | 303 ms | 56 ms |
| zls 0.15.1 | never current (no version) | 52 ms |
| typescript-language-server (TS, Bun, Node) | never current (no version) | 660–710 ms (server debounce) |

Before these changes, closing an editor left its errors out of date for
open-file servers, files under clangd stayed rechecking after an edit
elsewhere, Refresh restarted every server, and the CSS and HTML servers never
reported a problem (see below). The journey matrix also exercises cases
where starting a recheck does not guarantee a response. Server behavior the
journeys show:

- rust-analyzer reports syntax errors while typing and unresolved names only
  from its check on save. A loaded small crate and a cold workspace with
  Cargo dependencies have different check times.
- clangd reads included headers from disk: an unsaved header change reaches
  the files that include it when the header is saved (about 70 ms).
- vscode-css-language-server and vscode-html-language-server stop validating
  when `workspace/configuration` answers null for their sections. The catalog
  gives them empty sections, as VS Code gives its defaults; errors then appear
  in about 60 ms.
- vscode-json-language-server rejects null settings and stops validating with
  an empty object. The catalog defaults `json.validate.enable` to `true`.
  An explicit setting still wins.

#### Project producers and unopened files

`langserver.Manager.SetProjectProducers` takes project-scoped servers (a root and a
launch spec). A project producer starts without an open document, through the
same trust, master switch, start policy, pause, `MaxServers` and governor
admission as document servers, and shares a process with documents that resolve
to the same root and launch configuration. It is exempt from idle retirement
while it is wanted. It never causes `didOpen` for a file the user did not open.
The assembly service (below) is its caller.

The transport routes unversioned `publishDiagnostics` for files the client has
not opened to `OnUnopenedDiagnostics`. A versioned publication for an unopened
file is dropped, because the version names a text the client never sent. The
manager publishes such a report as a `disk` fact with document ID
`unopened:<path>`, bound to the producer instance and its context key, not to a
text revision. `InsightDiagnostics.FromProjectCheck` identifies these facts.
Only reports inside both the workspace root and the producer root are accepted.
For a discovered file, the same resolved root and launch own the closed file
and its editor. An enclosing root cannot overwrite the nested project's report,
even with an earlier empty result.

- An open document owns its file: opening it removes the project fact, and
  unopened reports for it are ignored until it closes.
- Editor context changes do not make project facts stale. The server
  republishes the files an edit affects.
- Stopping, retiring or removing the producer removes its facts and releases
  their store capacity.
- Problems lists a project fact with the reason "This file is not open. The
  project check found these problems." Workspace health counts it. Go to
  diagnostic opens the file and applies the location unless the buffer has
  unsaved changes.

#### Pull and push diagnostics

Crude uses the diagnostic model each server offers; the user does not choose
one. The design follows the LSP 3.17 pull diagnostics specification and VS
Code's language client (`vscode-languageserver-node`,
`client/src/common/diagnostic.ts`). `lsp/lspclient/lsp_pull.go` owns it.

- **Announcement.** Initialize announces `textDocument.diagnostic` with dynamic
  registration (related documents and markup off) and
  `workspace.diagnostics.refreshSupport`. Several servers stop pushing when a
  client announces pull (the vscode JSON, CSS and HTML servers, pyright), so
  the announcement and the pulls are one contract.
- **Providers.** The static `diagnosticProvider` and each
  `client/registerCapability` registration of `textDocument/diagnostic` are
  providers of the launch, matched to open documents by their document
  selector (language, file scheme, LSP glob through doublestar). Dynamic completion
  uses the same selector. Crude also accepts configuration-change registrations:
  settings are immutable until a new launch, so there are no later changes to
  dispatch on the old connection. Other methods are not advertised for dynamic
  registration. `client/unregisterCapability` removes a
  provider and its part.
- **Document pull.** A document is pulled after `didOpen`, after each admitted
  `didChange` (paced as described in [freshness](#freshness-pacing-and-delivery)), after save and on
  `workspace/diagnostic/refresh`. One request per document and provider is in
  flight; a new reason cancels it with `$/cancelRequest` and pulls again.
  `unchanged` repeats the kept full report of its result ID. `ServerCancelled`
  pulls again unless `retriggerRequest` is false. With inter-file dependencies,
  an edit's pull is followed by the provider's other open documents, one at a
  time, 500 ms apart.
- **Document pulls normally require an open file.** Some servers answer an
  unopened file with an empty report. Crude sends pulls directly to disk
  only for a catalog-declared provider and language that support them, and
  only when the running server offers that request.
  Closed files get pull answers through a disk view of the project check or
  from workspace pull.
- **Parts.** Push and each pull provider are separate parts of the document's
  one publication for the current version, each replaced only by its own
  source, as VS Code and Neovim keep separate collections. A pull report is
  exact for the version it was asked for, so code actions receive its original
  items. A push-only document keeps the server's own notification as code-action
  evidence.
- **Silence.** A pull has a 20-second deadline. Overlapping requests can time
  out together during one slow analysis. They count as one timeout, not one
  per file. A successful document or disk report resets the count for the
  matching provider. Three consecutive independent timeouts pause its pulls;
  pushes remain. Problems **Refresh** retries paused providers without restarting
  the server. Server-initiated refreshes do not reset the limit.
  An empty push cannot clear a finding while analysis is pending or timed out.
  A server that declines a pull for that file can still clear it by push.
- **Exact answers.** `AwaitDiagnostics` settles on a pull answer after the usual
  short quiet period. The project check and agent `lsp` checks of pull servers
  therefore get an answer for each file instead of "did not report in time".
- **Workspace pull.** A provider with `workspaceDiagnostics` makes the server a
  project reporter (`reportsProjectLocked`): coverage says "Checks the whole
  project" and the project check skips its files. `workspace/langserver/workspace_pull.go`
  keeps one `workspace/diagnostic` request per server with `previousResultIds`
  and a partial result token. If the provider registers while the project check
  is borrowing files for the same server and root, Crude ends that fallback pass
  and sends its pending `didClose` notifications before the first workspace
  request. The cancelled checks do not mark files unchecked. This keeps an
  initial project report from being mistaken for an open-file report. After
  registration, another background check does not evict this server before
  its first workspace request ends. Reports
  for files that no document holds enter `receiveUnopenedDiagnostics`, so an
  empty full report clears a file; reports
  for open documents give way to their own pulls. A closed file that the
  previous complete report named and the next one leaves out is cleared:
  csharp-ls reports only the files that have problems, and a file fixed
  through a file it uses kept its error as current. When the server ends the
  request, Crude asks again after 2 seconds; after six errors in a row the
  project check covers the server. **Check unopened files** governs it: Off starts
  no request, When idle starts and repeats it only when the project check's gate
  allows, Always whenever the server runs. A running request is not cancelled
  for typing. Refresh, Stop and settings changes cancel it.

#### Closed files, disk views and restarts

These rules are generic. No rule names a language or server.

- **A disk view is free for other files.** An agent probe or the project check
  that borrows a file which no editor holds, and whose text is the file on disk,
  does not advance the editor context. The server sees nothing new, so open
  files are not sent again and keep their current results. Only a view with text
  that differs from disk (an unsaved buffer) advances the context.
- **A closed disk view keeps its result.** When the last holder releases it, its
  current result becomes the file's project result, bound to the same server
  instance: `unopened:<path>` when the server reports closed files itself
  (declared project push for this root, or negotiated workspace pull),
  otherwise `checked:<path>`. A watched change of the file marks a `checked:`
  result out of date; the server maintains `unopened:` results. A `checked:`
  result describes the file on disk under one launch configuration, so it stays
  current when its server stops (eviction at `lsp.max_servers`, idle retirement
  or a crash). Only a change of the file, a new launch command or analysis
  boundary, Refresh, an explicit Restart of that server or an unreliable file
  watch makes it out of date. Before this rule, every stop marked the results
  out of date, the next pass started the server again and evicted another, and
  servers rotated without end.
- **A change checks its users again.** A server that Crude asks file by file
  (or package by package, for disk pulls) does not report the closed files
  that a changed header, module or type breaks. When a batch of watched
  changes has gone to the servers, Crude reads the first 16 KiB of that
  server's closed files with a result, the files that show problems first, and
  checks again those that name the changed file or a directory it is in (an
  include, an import of a module or package). Each file is read once and split
  into words; the names are looked up in a table, with no pattern per name. A
  directory name that most of the files contain (`src`) does not count alone;
  the file's own name always does. Changes that arrive during a scan go to the
  next one, so a branch switch is a few scans and no timer decides where a
  batch ends; more than 256 names in one server check all its files again.
  Problems in the users of a changed file stop counting at once, turn grey and
  are checked before anything else, urgent like a written file: Crude's own
  disk check is invalidated, and so is a push where the server can also be
  asked file by file (a disk pull), because a server reports a file again only
  when its problems change. The pull or the server's next report confirms or
  clears them. A repaired rename once kept 517 cleared gopls errors counted
  while the scan matched one regular expression per name against every file:
  one scan of 1,024 files took 88 seconds, and now takes 43 ms. The audit renamed a
  field in a closed C header and a TypeScript type in another workspace
  package; before this rule the files that used them kept their clean result.
- **One notification per batch.** Disk events already queued when Crude
  delivers them go to each server as one `workspace/didChangeWatchedFiles`
  notification, in order. Nothing waits for more events. An agent's edit of
  1,001 files once reached gopls as 873 notifications, and gopls needed 19
  seconds to report the result.
- **A newer push replaces an older pull.** A disk pull is fuller than a
  server's push for the same project, so a push cannot erase it. After any
  project input of that server changes, the server's next push about the file
  describes a newer project: it replaces the pull, and the file is pulled
  again for its analyzer findings. A rename that broke 165 closed callers was
  hidden by their clean pulls from before the rename.
- **A disk change is a save.** Some servers check only on a save:
  rust-analyzer runs cargo check, and its own analysis does not report a field
  error (E0609). After the document owner reconciles an external write and
  the editor holds those exact saved bytes, Crude syncs that revision and sends
  the save notice. A conflict or unsaved merge is not a save notice. A changed
  closed file's check sends the notice to the file's disk view.
- **A replacement server must answer.** Silence does not clear a prior result.
  Problems keeps the file name without the old finding until a fresh report or
  checked removal replaces it.

#### Project check of closed files

Assembly groups eligible files by the same root and launch configuration as the
editor. It resolves markers off the manager lock. A declared project producer
starts without opening a file. Crude also initializes a server of unknown scope
before giving it disk views. With spare process slots Crude negotiates other
roots before a slow fallback can delay native reporting. A server that offers
workspace diagnostics supplies its own project results. A report about one unopened file establishes a result for
that file, not project-wide coverage for its process or for other roots.

For providers that push a subset of the available diagnostics, the same
scheduler can ask for a complete document report without sending `didOpen`
or a copy of the text. Gopls, for example, pushes project type errors but does
not run all its analyzers for unopened packages; its Go-source pulls supply
those additional findings. The workspace checks the disk source and producer
before accepting the result. A later partial push cannot erase a fuller disk
report. A watched source or same-directory change invalidates that check. A
changed project manifest assigned to that launch invalidates checks in its root.
The result describes the provider's active build context, not every target or
set of build flags. A catalog platform restriction can leave a closed file to
native push or to the server's normal check when the file opens, instead of
asking for a report in a known incompatible target.

The scheduler (`workspace/langserver/project_check.go`) covers the eligible group, not
just files that happen to be closed when the pass starts:

- **Changed files first.** A closed file that changed on disk is where a new
  problem is most likely: an agent or a tool just wrote it. Each pass checks
  the changed files first, newest first and across all servers, then the users
  of those files (above), then sweeps the rest. A new change returns unprocessed
  files to the queue at the next batch, even in a set of written files.
  The sweep visits servers largest first;
  before this rule a small server (three Rust files behind TypeScript, JSON and
  C) waited more than a minute for a lurking error. A file that was just
  written does not wait for an idle computer or mains power: it is one file
  and the most likely place of a new problem. Users that show problems do
  not wait either: their rows are grey until they are checked, and they go
  ahead of the files of the batch itself. This includes other files in a
  package whose result a later write retires. Unrelated files wait for the
  sweep. A cancelled check or superseded reply keeps the file's priority.
- **Generated files are left alone.** A file whose first lines carry a
  generated marker from GitHub Linguist's `generated.rb` (`Generated by
  Cython`, `DO NOT EDIT`, `@generated`) in its first 1 KiB is not checked in
  the background: a tool writes it and only the build knows its flags. The
  catalog lists the markers as exact phrases, and Crude looks for each one in
  the file's first 1 KiB; vendored directories and lock files are compared
  path segment by segment. Its problems
  show when it is open.
- Current results count, including clean and open files. The editor owns open
  documents; Crude never replaces an unsaved buffer with text from disk.
  Ignore rules, vendored paths, tool availability and document limits still apply.
- Up to four disk views run in one workspace. After disk changes, independent
  roots can check one file each. Idle sweeps can use all four views in one root. The
  document-slot and publication limits reserve room for the editor. Clean disk
  answers keep only a path and launch receipt, not a full diagnostic payload in
  every shell snapshot. A watched change, removal, configuration change or
  explicit refresh invalidates the receipt. Silence is never a clean receipt.
  An empty reply to a completed disk check can clear an older finding even if
  the check borrowed a saved document from a closed tab. Closing the tab
  itself is not a new check.
- Before admitting each batch, wait for three seconds without typing or opening
  a file, foreground probes and server preparation. **When idle** also yields
  on battery, memory pressure and system load. Measure the idle interval after
  the batch, not the load caused by the batch itself. **Always** skips the
  system-load waits, not foreground priority or capacity limits. A file that
  times out under contention is retried later. On a quiet computer an
  unanswered file stays unchecked, but does not disqualify its neighbors.
  When idle project-only servers hold every slot, an admitted disk check can
  borrow one slot. It does not stop an editor's server, an active probe, or a
  server that reports indexing work. The governor still checks every launch.
- While Problems is open, the bottom-left footer shows a state that needs the
  user (for example **Restricted mode**, **Language servers are stopped** or
  **Waiting to start** when every server slot is in use). Otherwise it shows
  how many servers run (**3 language servers running**). Select it for the
  full reason, each server's checks and the repair action; agent reads get the
  full reason and each server's check counts. Work in progress has no label of
  its own: results change when a server answers, and a result that a server
  will replace does not count and is grey, so nothing has to explain the
  wait. Normal startup does not get a separate progress label.
  Problems reserves its rows for findings; its button and Files badges update
  even while the panel is closed. Incomplete checks say **No problems reported**
  rather than declaring the project clean. **Refresh** checks again without
  restarting working servers.
  Some push servers do not process outside edits until a refresh. Changed native
  results stay out of date until the server replaces them. Losing the root or
  its watcher never turns an old error into a clean answer.

**Check unopened files** is the existing When idle / Always / Off control. There
is no protocol preference. For the isolated forced-fallback load test, see
[validation](../guides/validation.md#project-analysis-under-load).

#### Assembly service and coverage

The assembly service (`workspace/langserver/assembly.go`) plans the project's code
intelligence from data. It runs no project code.

1. **Discovery.** A bounded listing of file names (`third_party/fastwalk`, two
   workers, at most 100,000 entries) counts files per language through the
   [catalog](code-intelligence-catalog.md) and custom languages. Hidden,
   dependency and build folders use the standard browser exclusions; symbolic
   links are not followed. Inherited worktree `.gitignore` rules apply before
   counting. Ignore inputs use bounded no-follow regular-file reads; links and
   special files supply no rules. Read/traversal errors fail discovery instead of
   claiming a complete plan. A larger project is marked limited, not complete.
2. **Resolution.** The batch validates the settings and indexes custom file
   extensions once. For each language, launch resolution picks the server. The
   program is looked up without starting it: an absolute path from settings,
   then the tool store, then the system path. Path folders inside the
   workspace are skipped for ambient lookup, so a project cannot supply its own
   server program implicitly. Explicit environment choices use the same launch
   policy as startup. A script counts as ready only when its full hosted launch,
   including the native interpreter, resolves.
3. **Plan.** One `insight.AssemblyPlan` per workspace: each language with its
   file count and an example file, server, program, source, status (ready, not
   installed, cannot start, off, no known server), checked scope and a plain reason. The manager
   publishes it in its snapshot (`Assembly()` on the shell port) and the control API's
   diagnostics `lsp` view lists it.
4. **Activation.** A ready server whose catalog scope is `project` becomes a
   project producer at its project root. A server found in the tool store
   launches from there. Background starts give priority to roots with more
   matching files; opening a file takes priority over background analysis.
   Crude does not allocate a process or admission ticket for every discovered
   root. A server that is not installed never launches: the status names the
   missing program, and editing stays usable.

The workspace starts the service when its analysis runtime starts. Settings
changes and **Start Language Servers** run it again; a newer run cancels an
older one and a stale result is dropped. Source create/delete/rename and ignore
changes immediately invalidate/cancel cached discovery, then debounce a fresh
scan (150 ms idle, at most one second hold). Root, settings and invalidation
generations fence timers and results. Watch recovery rescans even without active
producers. Close cancels timers and joins scans.

The retained core watches source changes, including files nobody opened. On
Windows it holds one root-recursive native watch and one parent-nonrecursive
directory-name watch filtered to the root name, with no persistent descendant
watch handles. Directory scans use delete-sharing handles and close each handle
before descending, so they do not prevent removal or rename of the directory
being read. Windows can still refuse to move an ancestor while a descendant is
being read; that handle is temporary, not a retained watch. Windows path
identity is case-insensitive; event/display spelling is preserved. Native
`OVERLAPPED` and buffers remain heap-owned and pinned through
completion/cancellation and joined Close. Overflow,
read/admission failures and root loss fence project coverage. Root replacement
does not restore reliability automatically: the watcher must restart. Unrelated
sibling subtree activity is outside the native observation scope.
For a still-identical root, transient admission or backend failures rebuild the
native watcher with bounded retry delays. The old backend and event generation
retire before the full directory scan; only successful observation restores
coverage and replaces project producers. A directory that disappears during
admission cannot permanently silence diagnostics. Shutdown cancels retries and
joins the observer. Lost or replaced roots remain fenced.

After a gap on a still-observed root, Crude compares tracked files with their
last known stamps and lists the project again when the watcher recovers.
An observation within two seconds of the filesystem change time also keeps
a content digest. Compare it on recovery even if the change clock has since
advanced: a same-tick rewrite can preserve file size, identity and mtime.
Older observations use metadata only.
Topology changes found by the comparison queue a discovery refresh for the
current root and settings. The refresh survives the comparison worker's exit.

Coverage is shown where the user looks for problems. Server rows show their
current state and declared scope as a capability, not proof of a complete
project check. **Project Languages** lists every language found, with the
installed server, its program and declared capability; installation alone does
not mean it is running. Each language includes an **Example file** so its
classification is inspectable. A missing installable tool offers **Set up tools**;
manual installation can be followed by **Check again**. The native setup owner
checks newly acquired sealed bytes at an independent inert root and joins the
exact process before publication, then admits usage and refreshes assembly.
Protocol initialization alone proves neither semantic features nor complete
project coverage. See [project setup](settings.md#project-tool-setup).

The language-server manager derives the active file's visible language status.
The editor header shows its live one-based cursor position and total buffer line
count, plus error and warning counts or that status label. The count follows the
focused file and includes the final empty line after a line terminator. The
Problems footer shows counts and marks restricted or stopped services as off,
and failures as errors. **Refresh** in the Problems header is `Recheck` (see
[freshness](#freshness-pacing-and-delivery)); it restarts only failed servers.
**Restart language servers** (palette and the Problems menu) restarts every
server and removes the results the stopped servers reported for files with no
live editor or agent-probe view: a new server need not report files that are
now clean. Live views keep their older evidence until replacement, without
changing unsaved text. Automatic restarts and Stop keep retained results
visible as rechecking or out of date until a server replaces them.
Workspace health shows counts or the manager's status
message and routes its next action to the existing trust, settings or server
controls. No result is a clean-project claim. Diagnostic provenance remains in
the structured result, not in diagnostic readers or Problems rows.

Agent source positions resolve against the immutable source leased for the
actual request, not an independent disk read. Diagnostic and same-source
location quotes use those captured bytes. Destination files lacking a separately
qualified source remain labelled raw UTF-16 positions without guessed disk
quotes. Automatic post-edit probes obey the same session, role-tool and read-policy
admission as explicit calls; a later revocation drops queued notices instead of
delivering or replaying them on the next model step.
The agent `lsp` tool writes one summary line per file, then each problem as
one-based `line:column`, severity, message and source line; navigation writes
one-based `path:line:column` locations. A qualification that changes how to read
the answer (out of date, unconfirmed file version, unsaved editor text, a column
counted in UTF-16 units) is written on that line. Fact identities, context
hashes and unknown-input lists stay in the structured result: printing them
cost four lines per file that no agent acted on.
Multi-file diagnostic requests and automatic post-edit checks use one manager-owned
batch. It acquires all source views before collecting results and releases them
after all reads join, so its own opens and closes cannot invalidate sibling
answers. Duplicate paths share a read while keeping input order; missing files
have per-file failures. Canonical edits, disk replacement, cancellation, settings
and producer changes still pass through the same source and context checks.
Root-bound workspace Trust and shared LSP process admission are implemented.
General destination qualification, completion/hover fact contracts,
project modeling, broader analysis work classes, pressure management and native
CPU/RSS containment remain open.

`insight/project` now provides passive compilation-database observations: a
bounded streaming parser retains exact artifact byte identity, multiple rows per
file, detached argv and opaque command-only spellings. It does not resolve paths,
tokenize shell commands, execute compiler drivers, authorize external reads or
prove freshness, artifact-set consistency, generated-input provenance or complete
project coverage. Retained discovery, configuration selection and provider binding
must supply those owners and preserve unknown inputs; parser success is not a
new current semantic fact.

`insight/project/cmake` adds passive CMake File API index, codemodel-v2 and
target observations over a caller-supplied bounded artifact set. It preserves
exact per-artifact identity and opaque compile fragments, validates references
and source/compile-group bindings, and returns detached observations for multiple
configurations. It performs no filesystem discovery, path resolution, CMake
execution or coverage attestation. A missing artifact or unsupported binding
cannot be an empty clean project. Retained discovery, freshness, configuration
selection and provider wiring remain separate work.

### Diagnostic readers

Transient editor aids share one compact WindowFrame popover style: no title-bar
close control, dragging or manual resize. Rename input, navigation, code-action
selection, completion, documentation, parameter help, outline, inlay and snippet
choices anchor to the invoking source, reflow with the editor, and close on an
outside click. The click continues to its intended destination. An offscreen source
does not cause a centered fallback. Content appears immediately, without an empty
opening animation. Passive help does not take typing focus; explicit input and
choosers do. Escape follows the native selection/Back/Close ladder.
Rename reuses the bound TextField and validation body, not the modal text-prompt
chrome. The later immutable edit review remains a separate modal with explicit
Apply/Cancel actions; changing popover presentation does not weaken approval.

The editor context menu's **Show diagnostics** replaces the centered label stack
with a native WindowFrame/TextReader. It inspects the clicked source point
without consuming an existing selection; a keyboard-invoked menu uses the mounted
caret. Pointer hover and explicit details share the same reader builder and exact
fact-publication owner, not separate wrapping or source-coordinate models.

The source point projects through the editor's existing tab, grapheme, inlay and
scroll geometry plus the actual mounted pane offset. Readers fit below or above
that point, shrink to the available side, and re-anchor on the first resized
frame. An off-viewport source is unavailable, not clamped into a fictitious visible
anchor. Resizing retains the original TextArea, text and selection.

The card leads with the complete diagnostic message. A single problem uses the
severity in the frame title; overlapping problems have a severity label beside
each message, with errors first. Color the severity label. Add the Problems icon only
with Nerd Fonts. Gutter and overlapping underline severity use the same
highest-priority reduction, independent of server order: error, warning,
information, then hint. Reported source and rule code remain as compact
attribution after the message, following
[VS Code's marker hover](https://github.com/microsoft/vscode/blob/main/src/vs/editor/contrib/hover/browser/markerHoverParticipant.ts).
Source previews, position labels, generic coverage commentary and Crude's internal
identities do not occupy the reading surface. Source validation is unchanged.
Error-navigation feedback names the destination line without copying the full
problem into a notice. With no target, it describes this file only; a warning is
still readable but is not an error-navigation target.

The card fits short messages and expands for longer messages, up to 90 columns
and 18 rows and the available space beside its source. Both hover and explicit
inspection use the same sizing. If text still overflows, the native scrollbar
shows the reading position and supports dragging. TextArea and the scrollbar
share one ScrollModel; there is no second offset, wrapping or interaction owner.
Provider control characters are escaped literally, never interpreted as terminal
commands. The retained fact store owns diagnostic resource limits. The reader
does not add a second message-size limit or truncate accepted messages.

Explicit details focus the native reader. Hover opens passively, accepts wheel
browsing without taking typing focus, and an explicit body click enables keyboard
reading. Page keys, selection and copy use the shared TextArea. Escape and the
outside-click actions retire inspection without closing the
editor or consuming its private draft. Pointer departure retires passive hover.
While the pointer moves within the same set of overlapping diagnostics, the
reader remains anchored at that span's first column rather than following the
pointer. Crossing a diagnostic boundary changes the reader; if the start is
horizontally offscreen, the first visible pointer position is the anchor.
With selected text, the first Escape clears that native selection; the next
Escape closes the reader. The shell does not bypass the shared text control's
selection/back handling.

A small publication cursor validates the original fact ID and eligible canonical
source without cloning a batch each tick. New publication, source/history/lifetime,
visibility, editor/selection, modal or workspace departure retires old inspection.
A context menu opened for an older fact cannot inspect its replacement. These are
source-bound partial observations, never proof of a clean or fully checked project.

### Symbol documentation

Resting the pointer on source text for 300 ms asks the file's server for
`textDocument/hover`. These are VS Code's defaults (`editor.hover.delay` 300,
`hidingDelay` 300). Pointer motion alone sends nothing: `Editor.PointerTarget`
records the identifier (or the single grapheme) under the pointer, and only a new
target starts a new delay. Whitespace, the gutter, inlay hints, scrollbars,
review rows, wrap continuation cells and space past the end of a line are not
targets. **Help on hover** (`lsp.hover`) turns the pointer path off;
**Alt+K** at the caret is an explicit question and always asks. A resting caret
never opens the card, as in VS Code and JetBrains.

`tui/viewmodel/lsp_hover.go` owns one question for the focused editor. It carries
the editor, source revision, workspace and LSP request generation, and a
cancellable context. Typing, scrolling, a click, a source change, a tab or
workspace switch, an LSP generation reset and another pointer target retire it,
and a stale reply is dropped. The parser in `lsp/lspclient/lsp_hover.go` accepts
every LSP 3.17 `Hover.contents` shape, keeps Markdown as Markdown, and rejects an
answer over 128 KiB, invalid UTF-8 or an unknown markup kind.

The answer is laid out off the UI goroutine with the chat's Markdown renderer at
the card's text width (`chatprojection.MarkdownReaderContent`) and shown in the
shared editor-help reader as text with style runs, so code blocks, emphasis and
lists keep their colours while selection and copy still use plain text. Plain
text stays literal. Control characters are shown as escapes.

An image embedded in the documentation as a `data:` URI (such as the MDN
Baseline icons of HTML and CSS servers) is shown as an image, never as its
address: on its own rows before the rest of its paragraph, with its
description beside it (`chatprojection.MarkdownReaderContent`). The worker
decodes PNG, JPEG, GIF, WebP, BMP and SVG (`imagepreview.PrepareInline`); SVG
supports static drawing primitives and simple `prefers-color-scheme` rules. Unsupported images keep their descriptions. A
small icon grows to two rows; a large image fits the card, at most six rows,
and at most four images show. The text area paints the image with native Kitty
or Sixel graphics when the terminal confirmed them and every row is visible,
otherwise as half-block cells; the frame that paints the placeholders
publishes the placement. Images by web or file address stay text: a hover card
never reads the network or a file. The card uses the
diagnostic reader's sizing and placement, anchored at the start of the symbol
(the server's returned range when it contains the pointer).

When the point also has problems, one card shows them first and then the
documentation, as VS Code's marker and Markdown hover participants do; the
problem card does not open over it, and republished problems close it. A pointer
card is passive: it stays while the pointer is inside the symbol or on the card,
and closes 300 ms after the pointer leaves both. Wheel over the card scrolls it
without taking focus; wheel elsewhere, typing and a click outside close it. A
click on the card focuses it for keyboard reading. Escape closes a passive card
and does nothing else. A server without hover support, an empty answer and a
failed request show nothing; only Alt+K reports **No symbol documentation** or
the failure.

### Diagnostic positions

Insight batches, manager/replica and shared Buffer retain UTF-16 wire coordinates.
`Editor.SetDiagnostics` accepts the qualified batch and projects each endpoint
only against its matching acknowledged source. Its `Diagnostics` and F8 results are visual positions and
must not be submitted as wire positions again. Project-first-error, status links,
definition/reference and queued connected opens use the strict wire-navigation
API. Both endpoints are checked before cursor or selection changes; a late
destination open cannot move the previously active editor or steal newer focus.

Multiline underlines use a line-indexed projection capped at 256 rows per range
and 4,096 extra rows per publication, plus each diagnostic's start row. Complete
endpoints remain available for current-revision hover/navigation. This avoids
expanding an untrusted range across an entire source on Update. Display clamping
of malformed diagnostic columns remains tolerant; strict navigation does not
permit reversed, out-of-source or split-surrogate wire endpoints.

## Source projections and comparisons

The [native syntax owner](native-syntax.md) schedules selected grammars from
canonical shared documents. Connected clean editors consume its independent
revision-fenced topic; private optimistic text stays provisional. Standalone
and preview editors use the same native syntax for selected grammars; Chroma
continues lexical coverage for other languages, Markdown and diff consumers.
Both feed one source-byte-to-grapheme/theme projection. Syntax coverage is
shown separately from LSP diagnostics and project-check correctness.

- Syntax comes from one complete immutable document revision, never a lexical
  restart above/below the viewport. Long Python triple-quoted strings/docstrings,
  raw strings and block comments retain their original delimiters regardless of
  scroll order or terminal size. A source edit invalidates downstream parse context
  even when visible bytes did not change. While that revision is prepared,
  retained visible decorations map through the bounded exact line-edit journal:
  unchanged rows keep their ink, inline source edits reproject graphemes/tabs,
  and inserted/deleted lines shift surviving rows. These provisional colours are
  presentation only, replaced atomically by the complete new parse (including
  offscreen delimiter changes); they are never a viewport-rooted lexer result.
  Missing edit history, whole-source replacement and changed lines without a
  bounded mapping paint plain text rather than reuse unrelated offsets.
  Diagnostic paint follows the same source-line mapping: unchanged rows keep
  their underlines while LSP analyses, touched rows drop old ranges. Provisional
  decorations never authorize diagnostic hover or navigation; those require an
  exact current source revision and resume with the next server publication.
  Undo/redo, disk/peer replacement, path/language and
  theme changes fence older completions. Terminal-width changes reproject cell
  maps without re-lexing source.
- Document lexing runs off Update/Paint on append-only piece snapshots, with two
  concurrent workers, cancellation, a five-second preparation budget and exact
  editor/buffer/revision/generation completion. The shell delivers to its owner,
  including hidden tabs and read-only overlay previews; close cancels immediately
  and shutdown joins pending work. Lexer failure retains usable plain text and
  reports the unavailable highlighting. Chroma regex matching itself is not
  preemptible mid-token; cancellation is checked between tokens. Compact byte
  spans are source-owned; cell colour maps are lazily retained for visible lines
  in a bounded cache. The explicit plain-text lexer uses one text span without
  regex matching and still builds the bracket index. Geometry/navigation never
  invokes the lexer.
- Source-code projections expand tabs at tab stops before width, wrapping,
  syntax coloring, and paint. Raw tab cells have no stable terminal geometry.
- Editor and comparison syntax share `rendering.SourceStyle`; never add a second
  token-to-theme map. Git/local diffs use one `screens/diffview` reader with
  source-aligned rows, native draggable split, one vertical scroll owner and
  exact source copy. Local comparisons are immutable, generation-fenced main
  tabs; Refresh is explicit and closing never consumes the source draft.
