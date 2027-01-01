# Main View Panes

> Status: Current reference. Main-view layout, interaction, and ownership contract.

Main views can share the content area in recursive tab groups. A new window
opens the files, agents and split layout that the project has open (see
[client view memory](#client-view-memory)). Workspace switching replaces the old
projections; the saved view is separate from session persistence. A file from a
floating window returns as a tab. Settings placements retain only their page address.

## Ownership and identity

| Owner | Responsibility |
|-------|----------------|
| `tui/window/window.go`, `tui/window/groups.go` | One resource-tab identity, group membership/order, selected tab per group, focused group, recursive `PaneNode` topology |
| `tui/agentnav/` | Shell-local agent selection and tab visibility over exact inventory nodes; no lifecycle or transcript state |
| `tui/viewmodel/main_panes.go` | Retained group controls and per-tab views, parent-local geometry, compact presentation, session-family chrome placement |
| `tui/viewmodel/main_pane_actions.go` | Input policy, group activation, split/move/merge/resize commands, open/move beside, drop targets and preview, owner-bound file picker |
| `tui/viewmodel/editor_views.go`, `tui/editor/linked_view.go` | File views: one document per path, any number of tabs showing it, linked editors that share one buffer |
| `tui/viewmodel/image_files.go`, `tui/viewmodel/image_residency.go`, `tui/screens/imageviewer/` | Read-only raster tabs, snapshot lifetimes, independent viewports and terminal placements |
| `tui/viewmodel/model_files.go`, `tui/screens/sceneview/`, `tui/scene3d/` | Read-only 3D model tabs, their scenes, frame workers and terminal placements |
| `tui/viewmodel/pdf_files.go`, `tui/screens/pdfview/`, `tui/pdfdoc/` | Read-only PDF tabs, the page view, its tile workers and the PDF engine |
| `tui/screens/markdownview/`, `tui/viewmodel/markdown_view.go` | Live Markdown and Typst views and SVG previews in ordinary file tabs. The editor owns source and save; [rich content](./rich-content.md) owns rendering and links. |
| `tui/screens/largeview/`, `tui/viewmodel/large_files.go` | Large file tabs: a text file over the editor limit, shown and edited in the live view from pages the core reads. See [large files](./editor.md#large-files). |
| `tui/placenav/`, `tui/viewmodel/navigation_history.go` | Go Back / Go Forward places; App restores them in the appropriate pane |
| `tui/viewstate/` | Private layout and pane record validation, with version-ordered writes |
| `tui/viewmodel/floating_panes.go` | Pane windows: one WM window per floating group, window/group focus agreement, host resolution for focus and geometry |
| `tui/viewmodel/settings_pages.go` | Exact Settings page owners, working tab, and sidebar projection |
| `tui/viewmodel/panel_placement.go` | Workspace surfaces (Git, Problems, Workspace, Performance) placed in the dock, a main tab or a pane window |
| `tui/ui/action_registry.go` | Shared shortcut and palette metadata |
| `ui.Host`, `ui.SplitModel`, `ui.SplitDivider`, `ui.Tabs` | Shared focus/capture, split sizing, divider manipulation, strip navigation/overflow and drag gestures |

Moving a tab moves the existing identity, never copies an agent or session
into a second tab. Files are different: a file may be shown by any number of
tabs (views), at most one per pane. Opening a file, from any route (tree,
palette, search, diagnostics, Go to Definition, Ctrl+click, Back/Forward),
lands in the pane that asked: that pane's view of the file is selected, or a
view is added there. A view in another pane is never pulled out of its pane.
Agents, sessions and other resources keep one tab: opening them selects it.

### File views

`EditorState.Tabs` keeps one entry per open document (by path, or by the
core's untitled identity before first save) whose editor is
the document's primary view; `EditorState.Views` maps every file tab to its
view. The first view uses the primary editor; each further view is
`editor.NewLinkedView` of it. Linked views share the piece table, buffer,
canonical document projection, undo history, Git baseline, disk watcher,
syntax parse and width model; each keeps its own caret, selection, scroll,
search, hover and snippet/ghost interaction. A mutation through any view
remaps the other views' anchors through the exact byte edits in the same call,
so all views paint the same text in the same frame with no round trip and no
second copy of the document. Remote edits arrive once, through the primary.
Undo and redo share document history, but restore a saved caret and viewport
only when the originating view invokes the operation. A gesture in another
pane never restores an old position into an inactive pane; current anchors
transform through the actual text edits instead.

When different open files have the same name, their tabs and pane-window
titles add the shortest directory suffix that distinguishes them, in one
form: `settings.txt (client/shared/)` (`ui.FileContextTitle`); never a `·`
separator. Linked
views of one file do not create a name conflict. The tab strip keeps room for
directory context as it gets narrower; the tooltip shows the workspace-relative path or the absolute path for an external file.

Closing a view of a file that another tab still shows closes only that view,
without a prompt: the text, unsaved changes and history stay. Closing the
primary view hands the primary editor to a sibling tab, which keeps its own
caret and scroll. Closing the last view uses the dirty-safe close path.
Bulk tab closes operate on views, so they never close a file another pane
still shows.
Each leaf retains its own selected tab. Selecting a tab focuses its group.
Selecting the current tab does not advance its selection history or change a
drag preview's source state.
Ordinary tab cycling stays within that group. Group cycling follows recursive
first-to-second visual order. Removing an empty group collapses its parent and
preserves the sibling subtree and sizing. Moving its last tab out also removes
the empty source group. Merge All keeps the focused group's identity and
selection and moves the other tabs into it without closing their resources.

### Image files

Opening a PNG, JPEG, GIF, WebP or BMP file uses the normal file-tab and pane
routes, but never creates a text document or sends image bytes to a language
server. SVG remains editable source. GIF shows its first frame. The image fits
the pane at first; the left strip’s zoom-out, zoom-in and fit icons and the
`-`, `+`/`=`, `0` keys change the view. Hover shows each icon's name and shortcut.
The mouse wheel zooms around the pointer. Arrows and dragging pan a zoomed
image; Shift+wheel and horizontal wheel pan sideways. The shell header shows pixel dimensions and zoom. The shell footer owns the
interaction hints. The whole area beside the strip belongs to the image.
A font preference change remeasures the toolbar, not the image viewport or zoom.
A palette-only change keeps the existing button widths and padding.
Clicking Zoom or Fit returns keys to the image. Only Fit is highlighted,
and only while the zoom matches Fit. Esc or Ctrl+W closes the tab.
Zoom steps are Fit times powers of √2 and stop where a step would no longer
change the picture: zoom in stops at 16 terminal pixels per image pixel (or at
Fit, when Fit already magnifies more) and zoom out stops at Fit (or at actual
size, for an image smaller than the pane). At either end the button is
disabled and the status says Maximum zoom or Actual size; further wheel or key
input changes neither the number nor the picture. The way back to Fit is as
many steps as the way in. A pane that is briefly too large for the chosen zoom
shows the nearest zoom it can and returns to the choice.
For large Sixel images, a rapid sequence of wheel or key steps uses the live
cell preview. Stop moving and Crude restores the native image at the final
zoom. A single step keeps native pixels.
Zoom and pan are private to each view. Splitting a pane opens a separate view,
and image tabs follow the normal move, window, close and remembered-pane paths.
On restart or workspace return an image opens at Fit; floating windows are not
restored.

The connected core reads project bytes and explicitly external paths through
their respective read authorities. The shell never interprets a remote path as
a local file or retries a denied project read with external authority.
Reads and bounded decoding run off Update, one image at a time across file
tabs. A raster has at most 33,554,432 decoded pixels. A file larger than
64 MiB streams through checked ranges into a private snapshot, mapped
read-only during decode. A mapped source never escapes in a terminal resource.
Unsupported images do not enter the text editor. An open accepts the original
compressed bytes into a private client temporary file. Selecting a tab whose
pixels are not in memory loads that exact snapshot, not the current project
file. A bad header prevents the tab from opening. A later decoding error
appears in the viewer and does not retry by reading a different source.
Close and open a tab again to see external changes. An explicit file-tree
rename retargets the tab; deleting the file through the tree closes its image
views. Close, workspace replacement, and shell shutdown release the private
copies, including unopened results with no remaining owner.

Pixels and native PNG bytes stay resident for selected docked panes and
pane windows. Background tabs keep their viewport and snapshot; the shell
keeps up to 64 MiB of decoded pixels and native PNG bytes for recent
visits. Within that budget the last closed file can reuse its pixels only
after a new read confirms the same content digest and compatible protocol.
This is a byte budget, not a limit on tabs. Hidden screens release
terminal placements; the focused visible image takes the next load slot.

The `TestImageWorkingSetManyTabs` workload opens 24 independent 2048×1024 PNG
files through the file-tree route. On Windows it retained eight decoded sources
(one visible) and added about 64.5 MiB of live Go heap after collection. Retaining
24 results from the same decoder alone used about 193.1 MiB with Kitty and
192.0 MiB with Sixel. These are shell-heap measurements, not terminal memory or
native presentation latency.

Kitty- or Sixel-capable terminals paint native pixels with measured cell geometry.
Kitty is preferred and requires true-colour placeholder identity; Sixel includes
Windows Terminal 1.22+ and uses a dithered 256-colour palette.
Without confirmed support or usable geometry, the same
viewport uses an alpha-composited half-block preview. At high zoom, native
graphics also fall back when the exact source crop or grid cannot be represented
without changing the image geometry. Each visible tab has its own immutable
terminal resource so simultaneous panes may use different zoom levels. Images
and attachment previews share terminal capability negotiation and the writer's
exact resource lifecycle. Sixel crops above 2,097,152 visible pixels also use the
fallback to bound staging memory. The single writer restores old image cells
after movement, close or occlusion; no raw image writes run from UI callbacks.

On a Kitty terminal that can pause rendering, the frame that first shows an
image can be composed before its graphics layers are visible. Crude then sends
one empty synchronized update pair after that frame. This makes the terminal
prepare the unchanged screen again; it never simulates input and does not repeat
for later images or placement changes.

### 3D model files

Opening an OBJ, STL, PLY, OFF, glTF (`.gltf`), GLB, 3MF, PCD, LAS, XYZ or PTS file uses the normal
file-tab and pane routes (tree, Go to File, Find in Files, links, Open to
the side, Open in window, drag to a pane), but never creates a text document
or sends the file to a language server. The catalog's `model3d` file preview
selects these extensions; the tab title is `model:` and the file path, and
the tab shows the file's icon and name. The tooltip follows the same path rule as text tabs. A
`.gltf` file keeps the JSON language for diffs and search, but it opens in
the model view.

A glTF 2.0 model shows the meshes of its default scene with all node
transforms (matrix, or translation, rotation and scale). Triangles,
triangle strips and fans, lines and points are drawn, with 8-bit, 16-bit or
32-bit indices, normals for smooth shading, the material's base color and
the per-vertex `COLOR_0` colors. Textures, skins, morph targets and
animations are not drawn; the shell header names them. A buffer comes from
the GLB binary chunk, from a base64 `data:` URI, or from a file in the
model's folder or a folder below it. Crude reads such a file with the same
file authority as the model. It never reads a buffer from
the network or from a path that leaves the model's folder. A model that
needs a required extension (for example Draco or meshopt compression) or a
sparse accessor opens no tab; the notice says that the model uses a feature
that Crude cannot show.

The model opens at a view that shows all of it, with axes. Drag turns the
view around the model. Right-drag, middle-drag or Shift+drag moves it, and a
right press on the view opens no context menu. The wheel zooms at the
pointer. The keys are in the [interaction matrix](interaction-matrix.md#3d-model-view).
The left strip has Reset view, Zoom out, Zoom in and Change style (solid,
solid with edges, wireframe). The shell header shows the model's name and
its triangle, point or line count, the style and the parts that the file
holds but Crude does not show. The shell footer shows the hints. Esc or
Ctrl+W closes the tab; Tab switching, the palette and other shell commands
work as in every tab.

The read uses the same file authorities and the same single work slot as
image files, off Update. Models and external glTF buffers larger than 64 MiB
use private disk-backed snapshots. Only decoded geometry survives loading.
An exact binary STL count can reject impossible geometry before staging.
Decoded budgets include 16,777,216 vertices, 8,388,608 triangles and
8,388,608 points. Embedded base64 buffers retain their 64 MiB limit. A file that is too large, that has no shapes
or that is not a valid model opens no tab; a notice says why.

The tab keeps the parsed scene, not a copy of the file. When the project's
file watcher reports a change to the model file or to one of its buffer
files, the tab waits 250 ms for more changes, then reads and parses the
model again off Update. The local file tree watcher and the core's file
watcher both trigger this; a core resync reloads every model tab. The new
model replaces the old one in the same view: the view keeps its camera, and
Reset goes to the first view of the new model. If the new file does not
open, the tab keeps the last model and a notice says why. Files outside the
project folder are not watched: close and open the tab again to see their
changes. An explicit file-tree rename retargets the tab; deleting the file
through the tree closes it. Each view keeps its own camera; splitting a
pane opens a separate view. Remembered panes reopen the model at its first
view.

Frames are drawn on the pane's worker, never on Update: Kitty or Sixel
pixels with measured cell geometry, or the half-block cell preview without
confirmed support. The pane follows the terminal's graphics as image tabs
do. Closing the tab, the workspace or the shell stops the worker, and later
frames are dropped. See [rich content](rich-content.md#pictures).

### PDF files

Opening a `.pdf` file uses the same file-tab and pane routes as a 3D model
(tree, Go to File, Find in Files, links, Open to the side, Open in window,
drag to a pane). It never creates a text document or sends the file to a
language server. The catalog's `pdf` file preview selects the extension; the
tab title is `pdf:` and the file path, and the tab shows the file's icon and
name.

The page view fits the width at first. The left tool strip has Find,
Contents, Ask Crude, Draw, Annotations, Bookmark page, Highlight selection, zoom, Drag to pan, Show original colors, Fit width, Fit page, Go to page, previous and next page,
text or image, Copy selection and Reload. Pan, theme colors and text show
what the next click does. Fit width and Fit page use distinct icons. The
first and last pages disable the corresponding arrow. Copy requires a selection.
See the [interaction matrix](interaction-matrix.md#pdf-view).

A file view keeps its pane for content and tools. This applies to PDF, 3D,
picture and large text tabs. Its status is at the right of the shell's header,
as the caret position of a text file is. For a PDF this is the page, its
printed label when available, and the zoom or text mode; click it to go to a
page. Results, instructions and failures are at the left of the footer
(`documentViewer` in `tui/viewmodel/status_overview.go`). The pane gives a row
to a search, a page number, a password or a note only while the user types in
it. The pages under that row do not move. A figure in a notebook keeps its
status row, because it is one of many.

Kitty and Sixel use full-resolution image tiles. The view moves the window of
visible placeholder cells, not the size of the image. The tiles in view are
never dropped to make room: prefetched rows around them use only what the
pane's 48 MiB budget leaves, nearest rows first, two ahead for each behind.
Eviction drops replaced highlights first, then the tiles farthest from the
view. A settled view draws and uploads nothing again, at any cell size or zoom. This keeps a partial
first or last tile at the same scale as its neighbors. The view snaps paint
and hit testing to the same cell grid. Short scrolls ease on Kitty. A direct
Windows Terminal with Sixel rectangle copying moves a row immediately and
keeps at most two rows of vertical easing. Other Sixel terminals and distant
jumps go directly to the target. On both protocols, the first tiles appear
progressively. Wide pages split into independently drawable columns. A
scan across the boundary can use the same bounded strip in both columns.
While a new viewport or zoom draws, the last complete drawing stays in place.
It cannot activate an unseen link. Replacing the document, cell geometry,
viewport size or theme drops it. A failed tile offers a retry. On a dark theme, pages
take the theme's colors (see [document colors](rich-content.md#document-colors)):
paper becomes the pane background and black ink the text color, while
photographs keep their colors. Press **I** to compare the original in this
pane without changing the saved preference. **P** switches to the hand tool
for panning over text. In selection mode, drag a margin or figure to pan.
The release position counts even on terminals that combine mouse motions.
On a text terminal,
selectable text wraps at the pane width. Press T to switch between the page
image and text. Pages with no text, including scans, keep their image, with a
half-block preview where native graphics are unavailable.

Annotations belong to the private client profile, workspace, file path and
range version. Crude never rewrites the PDF or its built-in contents. Split
views share saved marks, not zoom, selection or unfinished edits. Reopening
that version restores bookmarks, highlight rectangles, comments and text boxes.
Without a private profile or stable range version, the viewer says **This tab
only**. A replacement version starts with its own notes. The page view places
comments and boxes in PDF points. Use **Annotations** to revisit them in text
mode. See [PDF view](interaction-matrix.md#pdf-view) for the controls.

An agent can also annotate, with the
[reader commands](control-contract.md#reader-commands). Its drawings are SVG,
such as a sketch, or typeset Typst, such as a worked solution. They stay sharp
at each zoom and take the theme's colors as printed ink does. A drawing keeps
its Typst source, so an agent can correct it later. Click a drawing for its
menu, or drag over it to move the page. One drawing can use 2 MiB, and the
annotations of one PDF 12 MiB.

**Draw** opens the ink palette under the page (`ink_palette.go`): pen, marker,
line, arrow, box, ellipse and eraser, seven crayons, three widths, Undo, Redo
and Ask Crude. The crayon in use stands higher, and the tool in use has its
color. A wide pane has the palette in three rows, a narrow one stacks it, and a
short one keeps one row in which the color and the width step. The strokes of
one visit join one drawing for each page, so a word or a sketch moves, deletes
and answers as one thing, while Undo and the eraser take one stroke. A marker
that starts on words highlights exactly those words in its color. Crayon colors
are in `tui/theme/ink.go`. They adapt to a dark page as printed ink does. An
agent's illustration whose colors are its subject keeps its colors.

**An agent at work** is a guest in the document (`reader_guest.go`,
`pdfview/guest.go`). Thin corners frame the place, and a one-row note over the
top right of the page names the agent, its action and the page. When the
agent's own chat covers the document, the document opens beside that chat, one
time for each question and only where both have room. The chat keeps the
keyboard. When no pane shows the document, the same words are in the footer;
click them to go to the place. The pages follow the agent only while the user
rests: not in the five seconds after input, and not during a selection, a
search, a drawing or an open field. The note and the frame end with the
agent's turn.

Find searches the text layer in the background, starting at the current page.
It supports case, whole words and regular expressions. The image shows all
visible matches, with a different color for the current one. The text view
selects the current match. A search returns at most 10,000 matches per page and
100,000 per document. A scan without a text layer has no searchable words:
Crude does not perform OCR. Drag to select text, double-click a word or
triple-click a line. Ctrl+C keeps the selection. **Copy selection** in the
context menu clears it. Page-image links navigate within the file or use the
shell's web link policy. Contents opens beside the pages or covers a narrow
view. Go to page takes a number or a printed label. A protected file asks for
its password in a masked field. Passwords never enter cache keys or disk.

The reader uses PDFium in WebAssembly, with no host file mounts, network,
external executable or system font requirement. The module can reconstruct
some damaged cross-reference tables. A bad text layer does not prevent
rasterization. Limits are 200,000 pages and a file smaller than 4 GiB. Up to
three instances each have a 512 MiB memory ceiling and three document handles.
Idle instances retire after two minutes without an open document. Only compiled
code can enter the private `pdf-cache`, under the same rules as `svg-cache`.

The viewer reads the first eight bookmarks and checks for a ninth before
showing the pages. A long contents list finishes on an existing renderer
worker after the visible tiles arrive, or when the reader opens **Contents**.
The first entries remain usable. Completion keeps the current selection
and cannot replace the outline of a reloaded document. `pdfdoc.Open` still
returns the whole bounded outline to callers that need it at once.

Local and core-served files use version-checked 256 KiB blocks. A core without
range reads sends the whole file, up to 64 MiB. The reader measures the first
eight pages, then eight-page windows around the viewport. It uses page one for estimated
geometry until the exact dimensions arrive. A watched change reopens the file
at the same page fraction and zoom, without reusing stale selections or images.
A notice can also come for a file that did not change, for example when the
watch starts. `Screen.Refresh` reads the version first, and the open document
stays when it is the same.
Returning to an open PDF in the same profile restores its page and vertical
fraction only when its range version matches and the pane has geometry.
A tree rename retargets the tab; deleting the file closes it. Each pane has an
independent viewport. Close, workspace change and shutdown cancel reads and
retire results by owner and generation. See [picture caches](rich-content.md#pictures).

### Notebook files

A `.ipynb` file opens in an ordinary editor tab, by the same routes as every
text file. The catalog's `notebook` file preview selects the extension. The
editor owns the notebook text, its revision, Undo, Save and conflicts; the
notebook view (`tui/screens/notebookview`) shows that text as cells. Every
cell change becomes one small edit of the editor text: only the bytes that
changed, so Undo goes back one change and an unchanged notebook stays clean.
The view keeps the file's own JSON style (indent, key order and line ends).
Alt+V (the Markdown view key) shows the JSON source in the editor, and again
shows the cells. Save keeps its editor key in both views.

Ctrl+K attaches the selected cell source, or selected text inside the cell,
through Ask Crude. The menu also offers Ask Crude. The chip names the cell
number and cell-local lines. It opens the referenced cell by key, not the
same line of JSON. It never includes a kernel input draft.

The view has Jupyter's two modes. In command mode the keys move between
cells and change them; Enter edits the selected cell and Esc goes back to
command mode. The keys are in the
[interaction matrix](interaction-matrix.md#notebook-view). Outside edit mode
Esc and the shell chords work as in every tab. The shell footer shows the
hints of the mode. The left strip has Run, Run all, Interrupt, Restart, Clear
outputs, Commands and Kernel (pick the kernel); the first content row shows
the kernel and its state, with a message under it when there is one.

A code cell shows its count (`[3]`) before its first line. The count turns
into Run under the pointer, and into Stop while the cell runs
(`run_mark.go`). An output has no count of its own: it stands below its cell.

Commands (P), a right click and a long press open one menu for the selected
cell (`Menu`): the commands of the cell first, then Run more, Kernel and All
cells. The run commands add the cells to the same run queue as Run all. A
restart asks first in the shared dialog (`confirmKernelRestart`).

On a phone the cells start on the page's margin. The count stands on a row
above its cell, and Run ends that row on the other margin. Tools in the app
bar has the commands of the whole notebook (`PageMenu`). The kernel list is a
sheet, and an answer to the kernel has touch rows. A tap that opens a cell to
write in it brings up the keyboard; a long press selects and does not.

L shows or hides the line numbers of all code
cells, also in the editor. Both modes use the same pathless `tui/editor` projection and
`shelleditor` viewport for each visible source. The editor owns typing,
selection, wrapping, indentation, syntax jobs and line operations. Notebook
commands and kernel completions take precedence. Only the active cell takes
input; inactive cells paint a clipped slice. Offscreen editors retire while
the notebook keeps the cell bytes. The parent JSON document alone owns the
file, save, conflict handling and shared history. No cell opens a second file
or starts a language server. The connected or selected kernel takes precedence.
Otherwise Crude resolves the notebook language, Pygments lexer and file
extension through the editor language choices. Syntax needs no installed
kernel. Execution needs a matching installed or selected Jupyter kernel.
The picker refreshes the running inventory on an unattached view. A connected
kernel remains visible even if its installation entry disappears.
Shift+H hides the input of the selected cell: one
muted line stays, and editing the cell shows the input again.

The first run of a code cell starts the notebook's kernel in the core (see
[Kernels](#notebook-kernels)). Outputs come back as events and change the
editor text like any other edit, so they are saved with the notebook.
Stream previews show the end, and plain results and errors show the start
(up to 500 physical lines and 1,000 wrapped rows). A traceback has its own
window. Find searches the shown output range, including across soft wraps.
For laid-out outputs, the same rows supply the count and the highlighting.
Offscreen Find does not start image workers. Clearing or replacing outputs
retires their cached rows, including a deferred clear on the next output.
**Copy output** and **Open output as text** use the complete text of the
selected cell. If an output has no plain alternative, use its Markdown,
formula, HTML, compact JSON or SVG source as text. No code runs.
**Open output as text** opens a separate unnamed document for reading,
Find and Save As. Later kernel events cannot change that copy.
A picture output uses the [shared image codecs](rich-content.md#pictures); a Plotly figure with `mesh3d`, `surface`
or `scatter3d` traces is an interactive 3D figure in the cell. F focuses
the selected cell's figure, where the 3D view keys work, and Esc gives the
keys back to the notebook. Other MIME types show their text form, and the
view names the type that it does not draw. Saved HTML and JavaScript never
run.

An HTML output (`text/html`) shows as text when it has a table or other
structure, for example a pandas data frame; a short HTML output with a
`text/plain` form shows the plain form. The view reads the HTML and never
runs scripts or gets files or web pages. A table is a grid of aligned
columns with a line under its header rows. Numbers align at the right and
`colspan` and `rowspan` cells cover their columns and rows. A table that is
wider than the cell is cut at the right edge with a `›` mark, and a note
gives the count of the cut columns. Style sheets and scripts are removed.
Paragraphs, headings, lists, preformatted text, bold and slanted text also
show. A web link opens on click. An `img` with a `data:` image uses the
picture path; any other image shows its alternative text. A large HTML
output is read on a worker; its plain form shows until the worker is done.

Markdown cells and `text/markdown` outputs use the [document renderer](rich-content.md#pictures).
Kitty and Sixel draw inline and display TeX, single `text/latex` formulas
and `text/typst` outputs with bundled fonts. Only embedded images and cell
attachments (`attachment:name.png`) load. The notebook never fetches a
Markdown image from a file or website. Enter edits the original Markdown.

Text terminals and mixed prose in `text/latex` use Unicode math. Center
display formulas in Markdown and keep stacked fractions and limits together.
When a stack does not fit, use a linear expression with grouped denominators.
Keep prices and code literal. If a formula cannot render, show its source
or the kernel's plain output. Do not parse converted formula text as Markdown.

#### Notebook kernels

The core owns the kernels (`workspace/kernelruntime`), not the shell. It
finds the Jupyter kernel specs that are installed on the core machine
(`JUPYTER_PATH`, the user's and the system's Jupyter data folders) and starts
a kernel only when a cell runs. **Commands → Choose kernel** also offers:

- **Environment folder**: enter the full path of a virtual environment on
  the core. Crude reads its `share/jupyter/kernels` folder. A bare program
  name must resolve in that environment, not elsewhere on PATH.
- **Jupyter server**: paste the URL in the masked field. Choose a kernel under
  the server name. Crude sends code to that server only after the choice.
  The kernel runs in the server's environment, not in the local project folder.
  Crude does not upload project files. Use **Refresh** to check that location
  again or **Forget location** after shutting down its kernels. Connections
  live only in the workspace core's memory, not in the notebook or preferences.
  If the connection closes before the server confirms shutdown, the picker
  keeps **Shut down kernel** available after you reopen the notebook.
- **Set up with Errand**: confirm to ask the workspace agent to find, install
  if needed and test a local kernel. Use **Refresh kernels** after setup.
  A refresh never runs waiting cells. Start the cell again yourself.

Changing locations and executing code require folder trust. Automatic selection
matches only an installed spec for the notebook's kernel or language. It never
substitutes an unrelated language or infers a server from a file. Shut down
the running kernel before switching. A kernel is bound
to the notebook path. Closing the tab or losing the remote link leaves it
running; a shell that opens the notebook again attaches to it and reads only
the events that come after, so no cell runs again and no output shows twice.
When two shells show one notebook on one kernel, one shell writes each run's
outputs into the shared document: the shell that started the run, while it
is connected. The other shell shows the run and reads the outputs from the
document. When the first shell closes or loses its link, the other shell
takes over within 3 seconds and writes all of the run's outputs again.
`ii` interrupts the kernel and `00` restarts it after a confirmation. The
workspace closes its kernels on teardown and on a project switch. The calls
are the `notebook.kernel_*` methods of the
[shell port](shell-port.md#notebookkernels).

### Settings pages

By default the Settings gear opens the same sidebar navigation used by other rail
views. Choose a category to open or reveal its own tab. Change Application or
Workspace in the one sidebar switch; every open Settings page follows it,
except Accounts, which is always application-wide. At phone widths the
navigator and page alternate in the content column.

When the last Settings page closes, restore the previous sidebar and its
visibility unless the user already chose another tool. Client view memory
keeps the previous destination and visibility alongside the per-tool layout.

**Appearance → Layout → Open Settings in** offers **Tabs** and **Window**.
The next open uses the selected mode. Window groups the same page owners in
one modal frame. The category list and its scope switch sit beside the
selected form. The switch is below search, as in Tabs. Narrow windows
alternate between list and form.
Both panes start on the search row and end on the same row. A detail
shows Back, never Forward, in the window header. In tabs and windows, Back
goes to the parent and stops at the category root. Forward can reopen a
record with its selected subpage, not draft values or disclosure clicks.
Window history stays separate from the shell.
Closing the frame closes all its pages, asking about unfinished editors one
at a time. Restore uses the current preference and last page.

In tab mode, use the existing tab actions to move a page into a split or pane window. The
Settings tab menu also offers **Move to bottom panel**. The bottom panel uses
its shared actions to return the page to a tab or window. A move keeps the same
page and any active write or unfinished item editor. An exact link reveals an
existing page in its current placement.

The client remembers the scope, page addresses and placements. It does not
store field values or detail search text as layout data. Preferences apply as
you edit; closing asks for confirmation only if the page has an unfinished
item editor. Session Settings retains its own session deck and lifecycle.

## Details panel

**Details** follows the selected tab in this window. Open it from the first
button on the right rail, the header on narrower desktops, **Menu → Details**
on a phone, or **Details Panel** (Ctrl+Alt+I) in the palette. The **Details**
command on a chat, file or terminal tab shows that tab without selecting it.
The menu of one row in Chats or one file in Files can also show a preview
without opening the chat or file. Checking several rows does not choose a
preview. Selecting another tab returns the panel to that tab.

- A live chat shows its agent and connection, context, task, recorded changes,
  agents, jobs, usage and dates as available. **All usage** opens the Workspace
  report. A saved chat uses registry facts without loading its transcript.
- An open editor shows file facts, Problems, Git and the outline when available.
  **Encoding** and **Indentation** use the editor menus. **Line ends** reports
  the first line break; it does not convert the file. A file in Files uses the
  open view if there is one. Otherwise it shows file metadata. Pictures, PDFs
  and notebooks use their viewer facts, including dimensions or page count
  when known.
- A comparison names its two sides. In a review, open a folder in **Files**
  to see its changes. Choosing a file goes to that exact comparison. Staged
  and working changes of the same path remain separate.
- A terminal shows its folder, program, process, times, exit code and grid as
  available. **Shell** identifies an interactive shell. **Command** shows the
  program name without arguments. A folder in the project opens in Files.
- Without a supported tab, the panel shows the workspace and links to its
  settings. It is separate from the chat report in **Workspace → Chats**.

At 110 columns or more the panel docks if the main area can keep at least
60 columns. Drag the divider to set a width of 28–64 columns (default 36).
Otherwise the drawer covers part of the window without blocking clicks
outside it. A phone shows the same list as a page with **Back**. Esc returns
focus from the docked panel without closing it; it closes a drawer or page.
Use arrows and Enter or Space for actions. The row menu offers **Copy value**
and **Copy all details**.

The shell takes the initial facts from memory on a tab change. It checks the
same subject at most twice a second and retains the list when the facts match.
Switching or closing cancels pending reads. Late replies cannot replace the
current facts. The closed panel schedules no refreshes. The client's
[view memory](#client-view-memory) stores visibility and width, not previews.

## Composition and focus

The root shell mounts `mainPaneLayout` under its one `ui.Host` and paints into
the main shell surface. Each visible group mounts its own `shelltabs` strip and
selected editor/chat/empty body. Recursive branches use shared split models:
`ui.Horizontal` divides width (side by side); `ui.Vertical` divides height
(stacked). Splitting either leaf permits mixed, nested layouts.

Editor and main-agent rendering is retained independently per tab, not rebuilt
by mutating one global screen while visiting other groups. Each main-agent view
has an owner-scoped inline-subpane embedding registry; embedded thinking/child
geometry and scroll state must not overwrite another visible main chat's
projection. The viewmodel's focused-screen aliases exist for existing keyboard
and action consumers, not as a second selection or layout authority. Preparing
an unfocused pane must not activate its editor/session.

A root and its descendants share one composer and one retained session deck,
not duplicate drafts or decision panels. The focused eligible family member
owns the composer; otherwise the first eligible visible family member does.
Completed review agents do not acquire a composer. The deck prefers the focused
family member, otherwise the first visible family member. Switching focus
rebinds before pointer dispatch so a click cannot edit another pane's draft.
The global header reports the focused group's resource telemetry and adds
`Pane i/n` (and `compact` when applicable), clickable to select any group;
it is not a sum of neighboring
editor/chat facts. Workspace status remains workspace-owned.

## Pointer interaction

- A tab drag starts as a reorder. While the pointer stays on the tab's own
  strip, the strip owns the gesture (`ui.Tabs`, `tui/ui/tabs_reorder.go`): the
  pressed tab follows the pointer, the other tabs slide out of its way with a
  140 ms ease-out (the sortable-list model of dnd-kit/SortableJS: lay out at
  the target slot, paint the eased offset from the last shown position), and
  no pane placement preview appears. Release on the strip emits
  `tabs.reorder`; the host, which owns tab order, moves the tab with the same
  `Window.PlaceTab` operation as any strip drop. The strip never reorders its
  own items. Leaving the strip withdraws the reorder preview and starts the
  pane placement flow below (`TabDrag.InStrip` is false). Strips request
  frames only while dragging or settling.
- Off its strip the tab is shown by the shared drag ghost
  (`ui.DragGhost`, `tui/viewmodel/drag_ghost.go`): a small card with the
  tab's label and the drop it would make, below-right of the pointer, with a
  soft `ColorShadow` shadow. The shell derives it each frame from the live
  gesture and paints it on the composited frame (`Compositor.Composited`), so
  it lies above floating windows and disappears with the gesture. File-tree
  drags use the same ghost.
- Drag a tab into a body's left/right/top/bottom edge to split that target
  group and move the tab into the new leaf. The preview tints the exact
  resulting area with theme `ColorHover` and outlines it in the accent color,
  using shared split rounding and a reserved divider; the ghost names the
  split. It changes no topology or membership until release.
- A file dragged from the tree uses the same zones (`paneEdgeZone`): a strip
  or body middle opens it in that pane, an outer quarter opens it in a new
  split on that side; a pane too small to split takes the file itself. Release
  opens exactly the previewed destination.
- An [external file drop](text-input.md#desktop-file-drops) has different
  semantics: open in the receiving pane without splitting it, attach in
  its composer or copy into Files. The desktop source stays unchanged.
- The one-cell outer body rim selects a containing layout rather than only
  the leaf: left/right/bottom boundaries, and the first body row below that
  layout's tab strip for above. Where several scopes share a boundary, the
  outermost layout wins. The ghost names the scope. Interior edge zones
  still split just the pane; tab-strip drops always insert/reorder, even at
  the strip's outermost columns. **Arrange Tab…** (below) provides every exact
  subtree when a nested boundary is not independently reachable by pointer.
- Drop into the body center to move into the existing group. Drop onto
  another group's tab strip to insert before the hit tab, or append when no
  tab is hit. A center drop is a tab move, not Merge All.
- Drag a tab or a file row to the top header to open a separate window.
  Windows Terminal can also report a physical crossing: a tab released
  outside detaches, while a file row offers a desktop copy. **Alt+drag**
  offers the saved file from a file tab or Files in Windows Terminal or
  Kitty with OSC 72 drag support. The terminal must pass the gesture
  through. The desktop can never move the original.
- A saved local document or an agent without an unsent draft can open
  in a new local shell. A private, single-use request names the workspace
  and resource. It carries the selection, not the file contents. The
  receiving shell must activate that resource within 30 seconds. Only then
  can the source close the same unchanged tab through the normal close
  policy. A failed launch, late result, changed selection or new edit keeps
  the original. The tree does not close an existing view. Remote, hosted,
  unsaved and other shell-local views use the existing floating window
  instead. Desktop export never treats a remote path as a local one.
- Esc cancels the preview and captured drag. Release outside a valid drop
  target, or over a floating window, leaves membership/topology unchanged.
  A sole tab cannot edge-split its own group through a drag.
- A drag retains the pressed tab, original group, Window and workspace
  generation. Source moves/closes, topology replacement and terminal resize
  invalidate it. Release confirms the last preview's exact destination and
  rectangle; it never recomputes a different target just because another pane
  now occupies the released coordinates. Esc cancels root and pane-window
  Hosts, not merely the docked strip.
- Group dividers are `ui.SplitDivider` controls over the topology's
  `ui.SplitModel`, captured by the root Host. Motion/release remain owned when
  the pointer leaves the divider; there is no second divider-drag service.
- A main group reserves the right end of its tab bar for **+** and the
  adjacent menu arrow. Each target takes three columns of the label row.
  They stay put as tabs open, close or scroll. **+** starts an agent. The
  arrow opens all choices (`newTabMenu`): a new, incognito or restored agent, an
  agent with another role, an agent on each signed-in account, a terminal, a new
  file and Open File. Its search also finds open tabs and earlier agents, and
  its last row takes the words to **Go to File**; the menu at rest shows none of
  them (`ContextMenuSection.SearchOnly`). A bar of less than 40 columns has only
  **+**. The strip
  baseline continues below both; that row does not activate them.
- The desktop strip leaves two columns between tabs. Short tabs take only
  the width of their text, marks and close control. When they do not fit,
  use compact labels first. Then cap the widest tabs at a common width,
  down to 20 columns. Never widen a shorter tab to reach that limit. If the
  tabs still do not fit, scroll the strip to show the active tab.
- Double-clicking the empty label band before **+** opens an unnamed buffer in
  that pane. It does not change the **+** New Session action. The buffer has no
  disk path until the user saves it.

## Keyboard and palette routes

| Operation | Route |
|-----------|-------|
| Split focused group right / down | Ctrl+Alt+L / Ctrl+Alt+D (also `Ctrl+\` for right). A file is shown again in the new pane at the same caret and scroll; any other tab gets an empty pane |
| Arrow aliases for right / down split | Ctrl+Alt+Right / Ctrl+Alt+Down; the OS may intercept these, so letter chords are the displayed defaults |
| Split with a chat / with a file | Tab menu **Layout**: **Split right with chat** (the last chat, or a new chat in the new pane), **Split right with file** (the last file, or the file picker); palette also offers Down |
| Open a file in the pane on a side | **Open in pane to the right** (and left / above / below) under **Layout** in the tab menu, or in the palette: the pane's view of the file is selected or added; a new split is made when there is no pane on that side |
| Move a tab into the pane on a side | Tab menu **Move to pane**: **Move to pane to the right** (and left / above / below); when no pane is there, **Move to new pane to the right** (and the other sides). A file already shown there keeps that view |
| Go Back / Go Forward | Alt+Left / Alt+Right, the mouse back/forward buttons, and the ← → arrows after the header wordmark (muted when there is no place, so their place stays visible). A focused diff keeps Alt+Left/Right for its previous/next file |
| Previous / next group | Alt+[ / Alt+] |
| Previous / next tab in focused group | Ctrl+[ / Ctrl+] |
| Grow / shrink focused group's containing split | Ctrl+Alt+= / Ctrl+Alt+- |
| New chat in focused group | Ctrl+Alt+N; group **+** at the right end of the tab bar; Ctrl+T then N or + |
| New unnamed buffer | Double-click the empty part of the main tab rail |
| Empty pane actions | N new chat, O open file, R open a chat, C close pane; Tab/Shift+Tab or arrow keys chooses a row, Enter/Space activates |
| Close an empty group | **Close pane** action, Ctrl+W, or palette **Close Empty Pane**; never closes a populated group or workspace home |
| Split an empty pane or move a tab to a new left/right/upper/lower split | Command palette and tab context menu; moving is one preview-validated placement including sole-tab source collapse |
| Arrange tab beside any exact pane or mixed-axis subtree | Tab context menu **Move beside a pane** / palette **Move Tab Beside a Pane…** → layout scope → Left / Right / Above / Below; leaf scopes also offer **Move into this pane** |
| Split a containing subtree, initially empty | **Layout → Split containing layout** → this pane / containing layout / entire layout → edge |
| Move active tab to next/previous pane; Merge all panes | Command palette and tab context menu **Move to pane** or **Layout** |
| Close tabs in the clicked tab's pane | **Close this tab**, other, all, left and right tabs, all in the first level of the menu. |
| Reorder selected tab inside its group | Palette Move Tab Left/Right in Group |
| Open File | Ctrl+O, Ctrl+Alt+P → Open File, or the tab strip's context menu |
| Start or open a chat in a pane | Right-click a tab, the blank tab strip or an empty pane → **Chats**: **New chat**, **New incognito chat**, **New chat with** (search the agents that can lead a session, each with its account and model. The arrow of an agent opens the accounts and the agent programs, and the arrow of these opens their models. The choice applies only to the new chat. Settings do not change. Errand is never started twice) and **Open a chat** (search minimized and saved chats). The chat opens in the clicked pane. Incognito is on before the chat appears. The palette offers the same commands. |

While a session the user asked for is opening (including a request that
waits for the automatic Errand open), the launcher's New Session action shows
**Starting session** with an activity dot and "Please wait. The session opens
when it is ready." A phone shows **Starting session** on its New session card.
Another request in that time says that a session is already starting; it is
never dropped silently. Away from the launcher, a start that
takes more than a second shows one "Starting the session. Please wait." notice.
This holds however the user reached the launcher: first start, every agent
hidden, or a restarted shell.

An empty split shows **This pane is empty** with four inline rows: **New chat**, **Open file**, **Open a chat** and **Close pane**. Each row explains
its action and shows its key hint; the focused row carries the accent edge, and
the pane footer points to the right-click split and layout menu. Short panes
keep only the rows. A small puzzled robot sits above the title only if native
graphics are available and it fits without moving the actions.

**Open a chat** replaces the empty split's actions with the Chats sidebar
list, not a floating menu. Search, scrolling and saved family folds
belong to this pane. Click a row or press Enter to restore a minimized chat
or resume an earlier conversation here. Esc clears the search first. Back or
Esc with no search returns to the actions. A restore from the pane menu or
palette uses this same view in an empty split. A populated tab strip keeps its
submenu so the current document stays in place.

The final unsplit, tabless main area shows workspace home
without a Close pane action. Closing an empty split does not quit Crude.
Editor closes retain the dirty-safe Save/Discard/Cancel path.
Closing an agent tab preserves its work. Only an unused new agent can end
automatically. Explicit Terminate remains a separate action.

### Exact tab context ownership

Right-click targets the mounted strip under both pointer coordinates without
changing the selection or focusing another pane. This includes inactive docked
panes and pane windows. The WM's top visible focusable
window is authoritative; neither creation order, a retained group map nor the
focused-strip alias may select an underlying resource. Files, agents, workspace
surfaces, Git reviews and local comparisons share pane placement actions. Their
shared **Close this tab** action retains resource-specific lifecycle
policy (an agent minimizes, a surface returns to its dock, a comparison closes only its snapshot).
The empty strip and body share the File, Chats and Pane sections, including
Close pane, Split right, Split down and Layout. The focus edge spans the full
height of the selected action inside its fill.

Menu callbacks retain the clicked tab identity, its original group, Window and
workspace generation. Reordering tabs or changing focus does not retarget an
action. Closing/moving that tab or changing workspace invalidates the menu.
**Reveal in tree** opens the file explorer and selects the clicked file without
activating its tab. It cancels an active tree search and loads ancestor folders
through the connected workspace. Tree navigation or a newer reveal cancels an
outstanding request. Hidden entries are shown when needed.
The file tab's desktop reveal action uses the same file-manager path as the
file tree, targets the clicked file without activating it, and retains the
workspace and tab ownership checks. For a foreign core it opens a labelled
client-local preview, not a core path on the local desktop.
Scope follow-ups retain the exact `PaneNode` identity, not a path or split axis;
a collapsed/replaced scope safely does nothing. Native keyboard and pointer
activation close the old popup before invoking its action, so the scope→edge
follow-up remains open. Menus are clamped to shell bounds and use the shared
List's scrolling, keeping the final scope reachable in large layouts.

The **Tabs** section is shared by all tab types and the Chats list for an
agent with an open tab. Actions use that tab's position and close only
matching tabs in that pane. **File → Close saved files** closes unchanged files
and read-only images, 3D models and PDFs, not unnamed files, agents, comparisons or panels. Each
close uses the tab's normal resource policy: agents minimize, workspace
surfaces return to the dock, and comparisons release their snapshots. A dirty
file's last view asks **Save**, **Discard** or **Cancel** before any later tab
closes. **Cancel** stops the rest of the batch; it does not reopen tabs already
closed. A close that waits for a save cannot remove a view that another pane
opened in the meantime.

When the selected tab leaves a pane (moved, dragged to a split or closed), the
pane shows its most recently selected remaining tab, like an editor stack;
tabs that were never selected fall back to the neighbour before the removed
tab. `window.Window` owns this order; a dragged tab is selected and focused in
its new pane.

## Small grids and modal boundaries

Leaves require 24 columns and 7 rows; a new side-by-side split needs 49 columns,
and a stacked split needs 15 rows. Commands refuse an undersized split with an
actionable notice. If the terminal becomes too small for the existing recursive
minimums, the tree and selections remain intact while only the focused group
is shown. Alt+[ / Alt+] or the header's Pane menu visits the other groups; enlargement restores the
layout rather than rebuilding it.

Existing popup and actual-modal deck policy precedes pane input. Agent prompt
docks retain exact-family continuation blocking without trapping the shell:
deliberate pane/tab/sidebar/workspace-panel focus moves keys there, and minimizing
an agent hides but retains its answers and review. Ordinary composer Send remains
blocked until that request resolves. Settings
remains Ignore/consume outside clicks, not click-through to an underlying pane.
Terminal-owned keys remain PTY input. Pane commands do not bypass a modal
decision. Pane windows (below) are main content, not popups: `focusedPopup()`
excludes them, so they never take the `FocusFloatingWindow` route.

## Pane windows

Any tab (file, agent, workspace surface, Git review, local comparison) can live
in its own movable, resizable window. A pane window is a **floating group** of
`window.Window`: the same tab identity, editor, session and selection move into
it, and the same viewmodel policy drives it. There is no second editor, chat or
composer path.

- `Window.DetachTab` moves a tab into a new floating leaf; `DockGroup` merges a
  floating group back into `DockedGroup()` (the focused docked group, else the
  docked group focused before a window took focus). Floating leaves never join
  the split tree: they cannot be split, `GroupIDs()` stays the docked visual
  order, `AllGroupIDs()` appends windows, and Merge All merges only the docked
  layout. A window whose last tab closes disappears. Any number of windows
  can be open at once; a tab in a window holding several tabs offers **Open in
  New Window**.
- With every tab in windows the docked main area is empty (`mainAreaEmpty`: one
  docked group holding no tab) and shows the launcher, with no tab strip and no
  empty pane, exactly as when nothing is open. `syncPaneWindows` recreates the
  launcher screen if surfacing an agent into a window dropped it, and a click
  on the main area gives it keys (`launcherHostVisible`).
- Window chrome: the title row names the active tab; the tab strip appears only
  when the window holds more than one tab. Title buttons, right to left: **x**,
  **D** (move to the main tabs), **+** (the menu of the tab bar, for
  this window). A window that holds only a workspace surface
  shows **x**, **D** (dock to the bottom panel), **T** (move to the main tabs,
  the dock header's glyph for a main tab) and **+**; the buttons follow what
  the window holds (`paneWindowTitleActions`). The frame fills with the shell
  background (`WindowFrame.SetFill`), not popup chrome, so every element paints
  as it does in the main area.
- `syncPaneWindows` keeps one WM window per floating group and lays it out every
  frame before focused-view geometry is derived. The frame body mounts the
  group's `mainPaneGroup` through the same `configureGroup` docked groups use;
  group rects (`body`, `editor`, `chat`, `input`, `deck`) are screen
  coordinates, so popovers, hit policy and composer ownership need no special
  case. A component is mounted in exactly one host; `hostFor`, `mainHost` and
  `screenRectOf` resolve focus, key dispatch and geometry to the root host or
  the window's frame host. `syncRootFocus` keeps a control the user focused in
  a panel, review or comparison tab by reading the focus of that tab's own
  host; reading the shell host instead reset focus to the preferred control on
  every key, so Tab could not leave the first control of a panel in a window.
  A comparison whose rows still wait for the width profile lets Tab,
  Shift+Tab and Esc pass to its parent.
- Focus: `syncPaneWindowFocus` keeps Window's focused group and the WM's focused
  window in agreement. Code that focuses a window group raises its window; a
  user who raises a window moves the focused group into it; leaving every
  window (a click outside all windows) returns the focused group to the docked
  one. A popup opened from the window (find, completion, dirty prompt) keeps
  the group. A press inside window content activates the group like a click
  into a docked pane; drags captured by a window host follow the pointer until
  release.
- When the terminal shrinks, pane windows fit the available viewport. Opening
  an attachment in an existing floating tab also brings that window fully into
  view if it was dragged partly off-screen. It does not move the other windows.
- Dragging a tab out of a window's strip (a window with several tabs) onto the main area moves it there
  (edge, center or strip, as for docked drags); a drop inside any window is
  not a target. Window hosts report pointer geometry in window coordinates;
  `windowScreenAction` converts it before the shared drop logic runs.
- The title bar's **D** returns the tabs to the main area; a window holding only
  a workspace surface returns it to the bottom dock, and its **T** merges it into
  the main tab strip as an ordinary main tab (`moveWindowToMainTabs`). The tab
  menu's **Move to main area** moves one tab (`moveTabToMainTabs`). The window **x** closes
  its tabs, each under its own close policy (`closePaneWindowTabs`): an agent tab
  follows the same close rule, a workspace surface hides, and a file with unsaved edits still asks
  first; the window disappears with its last tab. Esc is never a window close
  for pane windows; it belongs to the editor or composer.
- Entry points: tab context menu **Open in window** (in a window: **Move to Main
  Area**), file tree **Open in window**, Chats sidebar **Open in window**, the
  **Open window** control on a sub-agent's transcript pane and the dock header
  **W**. Back to the main tabs: the window's **D**, a surface window's **T** and
  the tab menu's **Move to main area**. A core-backed document opens
  asynchronously; the window intent travels with the open request and the
  landed tab floats.
- Pane windows open without the popup reveal animation: their content geometry
  must be exact from the first frame. Windows are process-local like the split
  layout and are not restored on restart.

## Closing an agent tab

Close removes the tab from this window immediately. An agent with work
keeps running. Its conversation, draft, panes, projections and scroll offsets
stay available through **Chats**. **Minimize chat** and moving a tab to
another window never end the agent.

An unused new main agent ends instead of leaving an empty chat in **Chats**. The creating window checks that agent's own composer,
including unsent text, references, pending uploads and submissions. The core
refuses automatic close if another attachment could hold a private draft.
It checks the actual context and reserves idle admission before closing.
Any work, child, recovery, schedule, goal, review or collaboration record
protects the agent. So do an unknown owner and a failed check. The shell
never substitutes **End agent** for a refused close. Workspace Errand,
subagents, forks and resumed sessions do not qualify.

- `App.MinimizeAgent` / `RestoreAgent` change only that shell's exact-node
  visibility map; `AgentView.IsHidden()` also checks
  ancestors. An individual family minimize hides its subtree without
  overwriting archived child choices. Restoring it returns previously open
  children, while completed review children remain closed. Bulk tab closes
  minimize only the targeted agent tabs, even when their children are open.
  Explicitly opening a nested child reveals its family path but does not
  reopen ancestors independently minimized by a bulk tab close.
- `AgentTabViews()` filters effectively hidden nodes, so `syncAgentWindowTabs` cannot
  resurrect a minimized tab, and `purgeStaleAgentTabs` closes one that
  lingers.
- Initial tabs for each session put its main agent before visible descendants.
  Background sync preserves deliberate user order and group selections; new
  children belong with their parent rather than another focused empty pane.
  Resumed completed children are
  retained in the Chats sidebar as closed review surfaces, never mass-opened.
  The core publishes a restored parent and all of its children in one update
  for connected shells, as it does in a new shell's initial snapshot. A family
  starts folded when no descendant is running, unless the person opened it
  before (`TestOpenedAgentFamilyStaysOpenAfterRestart`). Disclosure and search
  can show the children for review without reopening their tabs.
- **`AgentMgr.Count()` vs `AgentView.VisibleCount()`**: shell gates choosing between
  launcher / chat / editor must use the latter, otherwise a workspace
  whose agents are all minimized shows an empty chat instead of the
  launcher. `Count()` stays the true total for the aggregate status report and
  the Chats rail badge. The footer remains a quiet system-level utility rail;
  provider waits and tool-specific lifecycle detail live in the active header
  and chat timeline.
- Chat tabs use the model logo. A state that needs the person replaces the
  logo in the same space. The title and close button do not move. The
  core publishes the state; a tab does not keep a creation-time copy.
- Restoring: choose the chat in **Chats** or **Open a chat**. `restoreAgent`
  and `switchToAgentView` bring its existing work back to the pane.
- The workspace Errand is permanent. Each attachment ensures exactly one after
  startup settles and a quiet period without user work; it arrives minimized
  and never takes the user's tab by itself. That automatic open is background
  work and never refuses or loses a user action: a New Session, open, fork or
  Ask Crude chat request made while its reply is outstanding is kept (the
  latest request wins) and starts when the reply arrives, and a workspace
  switch waits for the reply instead of failing. On a slow link that reply can
  take seconds (`tui/viewmodel/remote_lifecycle.go` `sessionLifecycleBusy`).
  It is not an ordinary chat row
  and does not count toward that sidebar badge or the Workspace panel's agent
  list. The Errand icon above Settings opens a menu. On phones, use Menu → Errand. **Open workspace Errand**
  opens its existing agent tab and composer. Workspace has no second Errand link.
  If the core has not returned the agent yet, the action opens the tab when it
  arrives; a failed start opens Errand's settings. Errand is permanent, so it has
  no Terminate action. Reopening the workspace resumes the saved identity even
  before its first task. Creation and resume use the configured permission
  policy. Attaching again does not change a live session's mode.
- Errand's questions and confirmations always use the modal agent prompt
  (`OverlayAgentPrompt`), also while its own tab is visible: it works in the
  background, so the modal is its channel to the user. Other agents keep the
  in-tab deck when their tab is visible. A visible family's deck appears
  without taking focus; floating prompts wait for the shell-wide input pause
  described in the [interaction matrix](interaction-matrix.md).

#### Crude asks Errand for help

The owner of a state raises its problems as StatusCenter issues on the core and
marks the ones that Errand may investigate (`IssueSnapshot.Investigate`). Today
these are the language-server issues in `workspace/lsp_issues.go`. The
dispatcher `core/attention.go` runs on the workspace actor after each status
change, attach and detach. It sends one runtime notice to the workspace Errand
through the collaboration journal (sender **Crude**, body
`prompt.AttentionNotice`) when all of these are true:

- the issue stayed the same for 30 seconds and is still open;
- Errand was not told about this cause (the journal's idempotency key is the
  issue and its detail; a new detail is a new cause);
- a shell is attached, Errand runs, has no turn and waits for no answer;
- **Look into tool problems** is on (`lsp.ask_errand`) and Errand is not quiet.

At most three notices go out at once. Crude never starts Errand for a notice; the
shell's Errand ensure stays the one start owner. Errand's contract makes it
investigate with Crude first and ask the user once before it changes anything.
- **End agent** in the tab or Chats menu stops the agent.
  Incognito removes the private conversation instead of saving it. The
  composer's **/clear** review also reserves the departing tab's pane for a
  fresh agent. Deleting a row or terminating from a menu does not replace it.
  For a saved
  main agent, the core joins its work, saves the final session metadata, and
  removes the live session. It appears under **Chats** in every
  connected shell as soon as the core publishes the change. Open it again to
  read the saved conversation without restarting the stopped turn. Terminating the only docked agent returns the
  main area to the workspace launcher, consistent with closing the last tab;
  terminating the last tab in a window closes that window.
- **After a power cut or a crash** the core never closed its sessions, so
  the registry still says that they are empty, and the agent lists leave out
  an agent without a prompt. When a workspace opens, the core reads each
  session that was not closed from its own database and completes its row
  (`recoverUnclosedSessions`, `TestAgentsOfAStoppedCoreStayListed`). A row is
  open from the moment its session opens until its final data is saved.
  Private sessions are left to their own cleanup.
- Guarded by `tui/viewmodel/agent_minimize_test.go` and
  `tui/viewmodel/remote_terminate_lifecycle_test.go`.

### Saved chat order

The workspace registry supplies one most-recently-used order to **Chats**,
**Workspace → Chats**, `--list-sessions`, and `--resume last`.
Crude uses the latest successful reopen, journaled human-started turn, or
admitted human steering to the root. Without that evidence it uses creation.
Creation and session ID break ties. The Workspace panel's Chats page shows
the same order.

In **Workspace → Chats**, click a row or press Enter to open **Details**. The row menu
(right-click, Shift+F10 or **…** on a phone) also offers **Details** and the
agent's actions. The menu for checked rows offers group actions. Returning
to the list keeps its cursor and checks.

**Rename chat…** on a root tab or row sets that conversation’s title.
**Rename agent…** on a child changes its name but keeps the family suffix.
Both target the clicked row, not the active tab. The name persists across
windows and reopen. Errand is reserved. Routing IDs, earlier messages and
reports do not change. **Copy title** copies the title, not a row decoration.

**Details** is one scrolling page. The agent's icon, name, state and model
lead into four totals: spend, tokens, messages and disk use. The current
activity or saved conversation facts follow, including the complete stored
first-prompt preview when available. Prompts, summaries, model identifiers
and tool names wrap instead of losing their ends. Preserve paragraph breaks.
Narrow panes stack labels over values and chart notes below headings.

Crude reads the conversation report and its subagents off the UI thread
(`workspace.agent-report`). The page pairs spend with context use, then
hourly and daily activity with events and disk use. Tools and models use
the full width. For an open agent, usage by scope follows the charts.
**Back** (also Esc), **Open chat** and **Delete** stay in the footer and
wrap onto more rows when needed.

The core records reopens off the shell UI thread. The registry reads the
workspace journal and metadata, not transcript files. Closing a session or
the core, background work, and changing a summary do not count as use.
Current tabs and expanded child families keep their existing order.

### Agent state icons

`tui/viewmodel/agent_state_icons.go` supplies the agent state. A chat tab
shows the model logo. A state that needs the person takes its place. A chat row keeps the title
short and puts a state mark at the end when needed. A folded family can show
the state of a child that needs more attention. The following states describe
the agent, not a second line of text in the sidebar.

| State | Icon (plain) | Word |
|---|---|---|
| Question, approval, needs attention | `nf-fa-question` (`?`), `nf-fa-shield` (`!`), `nf-fa-bell` (`!`), amber | question, approval, needs you |
| Failed | `nf-fa-close` (`x`), red | failed |
| Retrying, recovering | `nf-fa-refresh` (`~`) | retrying, recovering |
| Compacting, waiting for subagents | `nf-fa-compress` (`=`), `nf-fa-sitemap` (`>`) | compacting, subagents |
| Stopping | `nf-fa-stop` (`#`) | stopping |
| Running | `nf-fa-play` (`>`), green; a tab keeps the model logo | running |
| Background command | `nf-fa-tasks` (`$`), the icon of Background jobs | background |
| Paused, cancelled | `nf-fa-pause` (`\|\|`) | paused, cancelled |
| Finished | `nf-cod-check` (`+`), green | finished |
| Idle | the agent's own icon, muted | none |

Minimizing hides a tab. It does not stop the agent. **Active** groups work
that is active or needs attention. More urgent work comes first. The other
chats follow in order of last use under **Today**, **Yesterday**, **Last 7
days**, **Last 30 days** or **Older**. Headings do not open or close.

## Client view memory

A new window opens what the project has open. The core keeps one record of the
open files and agents (`types/openwork`), and **the latest action on a file or an
agent wins**, whichever window it came from. The core cannot know who sits at a
window: Windows Terminal, for example, gives each new tab a new identity.

- **Windows report actions, not state.** Opening, selecting or closing a file,
  editing it, and opening or closing an agent tab are actions. A window that only
  stays open reports nothing, so it can never bring back what somebody closed
  elsewhere. The tab that gets the selection because its neighbor closed is not
  an action either.
- **A running window is not disturbed.** Another window's actions change what the
  next window opens, never the tabs of this one. Using a file here opens it for
  the next window again; an edit does so in the core (`UseOpenFile`).
- **Arrangement.** Each terminal keeps its own split tree, tab order and
  selection, so windows that restart together, or a phone that loads its page
  again, come back to their own place. A terminal without its own memory looks
  like the window that was used last. A pane whose last file was closed
  elsewhere goes with it. Files that another window opened come last in the
  active pane.
- **Files that do not exist now** stay in the record and are left out of the
  answer. They open again when they are back, for example after a Git branch
  switch.
- **Each terminal also keeps** its folded and opened chat families, hidden-files toggle,
  sidebar, rail order, list positions, panel heights and Settings pages, in the
  private client profile (`clientstate`), fenced by its attachment epoch. A
  terminal without a profile takes these from the window that was used last. A
  phone does not hand its own to a desktop.
- **First start after the update.** While the core has no record, the terminal's
  own memory is used, and its first report fills the record.
- **Restore before inventory.** Startup reads both before the first frame; a
  workspace switch reads the destination's while the attachment is prepared, off
  Update. `installViewMemory` runs before the replica's first inventory, so an
  agent adopts its choice the first time it appears. A closed agent tab never
  opens by itself. Defaults (completed review children closed) never override a
  choice.
- **Editor work survives a switch.** `restoreViewPanes` rebuilds the split tree
  and queues one open per pane before the first frame. A path outside the
  workspace is dropped. Existing work always wins, and a deliberate open during
  restoration cancels the rest. Closing a file rejects older pending reads of
  that file, not unrelated files in the same batch.
- **One save trigger.** `noteViewMemoryChange` compares cheap marks once per
  Update, then saves 400 ms later off Update. `viewstate.Store` serializes
  writes, drops an older version, stores the terminal's own part and sends the
  report. The state after a report counts only when the core has it, so a lost
  link repeats the report when the connection is back. A workspace switch and
  `StopAsyncIO` flush the latest state.
- **Owner in the core.** `workspace.DB` orders the reports of all windows under
  one lock and stores the record in `workspace_metadata` (`workspace/open_work.go`).
  It holds 512 files and 2,048 agents; the oldest go first.
- **Settings stay explicit.** Changing **Show hidden files** in Settings
  replaces this client's quick toggle; other settings are not view memory.
- Guarded by `tui/viewstate/shared_test.go` (random histories of many windows
  against a simple truth), `tui/viewmodel/open_work_connected_test.go` (several
  shells on a real core), `client_view_memory_test.go` and
  `client_view_memory_panes_test.go`.

## New chats open a tab immediately

Sub-agents start without a tab: a child never opens a tab on its own. Its pane
in the parent transcript carries explicit right-aligned **Open tab** (main tab) and
**Open window** (pane window) controls on its header, live and on the collapsed
summary after it finishes (`agentPaneControls`; dropped only when the row is too
narrow to keep a readable title), and the Chats sidebar lists it with Open / Open
in window actions. The rest of this section concerns root agents and explicit opens.

Creating or restoring an ordinary agent **must add its window tab and make it the
painted main view even while editor tabs are open**. A stray early return
in `syncAgentWindowTabs` when `EditorState.ActiveView != ""` used to skip
`OpenTab` entirely: New Chat created the session in `AgentMgr`, but the
tab bar stayed on the editors until every editor tab was closed and the
next tick finally synced.

- `syncAgentWindowTabs` always creates/updates/purges **visible** agent
  tabs, including while an editor is showing. Minimized agents still get
  no tab (`AgentTabViews` filters `Hidden`).
- Tick and other background callers must not steal the editor: `OpenTab`
  activates the new tab, so when an editor is the painted view the sync
  restores that editor as the window's active tab **without**
  `handleTabSwitch` (which would clear `ActiveView`).
- Explicit user actions — New Chat / `launcherNewSession` /
  `AddOrchestrator` / restore / `switchToAgentView` — call
  `activateAgentWindowTab` after sync so the agent becomes the selected
  tab and `handleTabSwitch` clears `ActiveView`. Do not call that helper
  from the tick path.
- Guarded by `tui/viewmodel/agent_new_session_focus_test.go`.

## Ask Crude opens the chat beside the code

Ask Crude (`tui/viewmodel/ask_crude.go`) puts the editor's code into an agent
chat in a pane beside it. The chat is the ordinary agent tab; there is no
second chat surface. Each decision reads the current layout from
`window.Window`, so it cannot disagree with the pane owner, and nothing about
the layout is cached between asks.

- **Which chat.** A pane other than the editor's whose selected tab is a root
  agent with a composer (never the workspace Errand): the agent the user
  focused last, then the nearest neighbor (right, below, left, above), then
  the first in layout order. **Ask in a new chat**, or no visible chat, makes
  a new session. Prepared prompts (Explain, Fix) use only an idle chat, so
  they never steer a running turn.
- **Where a new chat goes**, when its tab reaches this shell: a pane that
  shows a chat; else the editor's right neighbor; else a split to the right
  when the editor's pane has at least 109 columns; else a split below when it
  has at least 29 rows; else any neighbor; else a tab in the editor's pane.
  Splits use `placeTabSplit`, the same preview, minimum sizes and focus as a
  dragged tab (`splitMainPane` reports the room problem for direct splits;
  Ask Crude falls through silently). A floating window's pane is never split.
- **Moving the new tab** uses `Window.MoveTabToGroup` / `PlaceTab`, which
  restore the previous selection of the pane the tab left, so the editor keeps
  showing the code.
- **Lifecycle.** Session creation, reference creation and the save run off
  Update; each result carries the workspace generation. A new chat on a
  connected core is placed when its agent arrives (`addOrchestrator` calls
  `finishAskChat`). Chips wait while the chat's saved draft is still loading,
  because a draft that changes first would discard its saved text
  (`flushAskChips` runs from `applyComposerDraft`).
- **PDF pages.** Ctrl+K takes the selected text. Without a selection the user
  marks a part with a drag or two clicks, or presses Enter for all that shows.
  Text goes to the chat as text with its place, a marked part as a picture in
  the printed colors. **Annotations** adds **Explain** and **Solve on the
  page**, which are prepared prompts. `reader.inspect` lists the parts that
  were asked about, so the agent can answer beside them.
- Guarded by `tui/viewmodel/ask_crude_test.go`, `ask_pdf_test.go` and
  `tui/screens/pdfview/ask_test.go`.

## Git and local comparisons

### Large files and Git LFS

The palette provides **Set Up Git LFS** (repository-local filters/hooks) and
**Download Git LFS Files** (current checkout). A file-tree Git menu provides
**Track file with Git LFS** for the exact literal filename; it changes
`.gitattributes`, which remains visible for review and commit. Git LFS must
be installed on the Git host. Setup never changes global Git configuration,
rewrites history or silently converts existing commits. Native Git continues
to own clean/smudge filters, commit hooks, checkout, fetch and push.

Comparisons batch Git's `filter` attribute lookup. LFS paths and files over
the 64 MiB review limit show a metadata note rather than pointer text, an
error, or expanded model/dataset bytes. The UI can Stage/Unstage the whole
file through Git; it never offers hunks or exact-byte discard for an unloaded
preimage. Annotation reads do not smudge LFS pointers. Git subprocess stdout
is bounded too, including custom smudge-filter expansion.

The Git **Changes** review (every changed file, or one commit, stacked in one
`gitdiff.Document`) and local comparison tabs move/split through the same main
groups as documents and agents. Git keeps its exact reviewed-byte stage/unstage
policy and its shown-set commit check.

A review of one file shows the whole file and starts at its first change; **W**
leaves only the changes. Side by side, each side then runs on without blank rows
(`gitdiff/sides.go`). A band between them joins the lines of a change. Where one
side has no lines, a thin line shows their place. The scroll position counts the
rows of the aligned comparison, and equal lines meet a third down the view. Paint,
pointer and selection all ask `rowOn` which line a side shows on a row. Several
files keep equal lines on one row, with the join in the empty number gutter.

The whole-file band uses prepared change ranges, not the combined context
blocks. The same ranges tell a staging check box which lines to act on.
The width depends on the file and available text space, never on the changes
currently in view. A shallow change needs only three columns in a read-only
review. Staging boxes have their own space on either side of the handle.
The resize rule crosses unchanged space and yields to the change bands.
Hover or drag to reveal the track. A tall review separates the toolbar from
source by one row. A narrow or combined layout follows the same source line.
A change of font or input mode restores the hunk controls when boxes no
longer fit. A patch excerpt has no continuous source and stays aligned.

On an image-capable output the shared picture workers draw both boundaries
as antialiased cubics, in one viewport strip. Only the relative geometry,
colors and measured terminal graphics identify a drawing. The workers
prepare nearby scroll positions after the visible one, at most 640,000
speculative pixels per position. Sixel tiles arrive quantized for the first
flush. Unsupported outputs, oversize grids and cache misses paint connected
cell bands at the current position. Never reuse a previous offset's drawing.

The Git executable is the one authority for Git's two content forms
(repository form in HEAD/index, working-tree form on disk, translated per path
by `core.autocrlf`, eol/text attributes and filters). Status for the panel, the
connected tree and the local tree is `workspace.ReadGitStatus`
(`git status --porcelain -z`), never go-git's raw-byte worktree status.
Working-tree comparisons read the index in checkout form; staging writes blobs
through Git's clean conversion (`hash-object --path`), unstaging writes
repository bytes unfiltered, discards write checkout bytes, and rewritten index
entries carry no stat data so Git re-checks content. Review hunks use
`textdiff.ReviewHunks`: line-ending-insensitive, except that a change consisting
only of terminators is shown exactly. go-git remains for in-process reads that
involve no conversion (refs, commits, trees, index entries). Without a Git
executable, source-control reads fail with `ErrGitNotInstalled` and the rest of
Crude is unaffected. Local **Compare With Disk** now opens a complete main-tab comparison,
not the floating one-hunk inspector. **Compare With Saved Version** compares the
accepted buffer savepoint against unsaved text. Both are available in the editor
context menu and palette; the small HEAD-relative gutter inspector remains a
separate, deliberately scoped operation.

Comparisons that can change a file resolve per change with one shared
interaction (`diffview.Screen.SetResolvable`): one bar above the panes holds the
state ("Change 2 of 3 · 1 to choose") in a stable column, **Keep** buttons named
after the versions the panes show (**Keep on disk** 1, **Keep your text** 2,
**Keep both** 3; Git: **Keep current** / **Keep incoming**), **Previous** p /
**Next** n when there are several changes, and the owner's one finishing button
(`SetCommit`: **Save** Ctrl+S for a local comparison, **Resolve file** Ctrl+S
for a Git conflict) that is enabled once every change has a choice. 0 reopens a
change; a `[x]`/`[ ]` box in each pane's gutter on the first row of every
change toggles one side; a dropped side reads as struck-through text. Narrow
bars drop key captions before the state, and the state before a decision.
Compare With Disk and Compare With Saved Version start every change as the
user's text; Save writes the result through `document.reload` with a
resolution, then saves. The Git conflict dialog uses the same reader with the
current side on the left and the incoming side on the right; each conflict
region is one change.

A local comparison page shows only what the tab and the editor cannot: the two
versions and the decisions between them. It has no path row (the tab names the
file; its tooltip gives the path, versions and open choices) and no generic
toolbar: Find (Ctrl+F), Save (Ctrl+S) and Close (Esc, the tab ×) keep their
editor keys, and the tab's menu holds **Find in comparison**, **Show unified /
side by side**, **Open the file** and **Copy path**. A read-only comparison has
one status row instead of the decision bar.

A comparison that can change a file follows its sources
(`syncLocalDiffFreshness`): newer text, a new saved version, or selecting a disk
comparison again starts one debounced (200 ms) background preparation, and
decisions stay with changes whose content is unchanged
(`diffview.Screen.Decisions` / `RestoreChoices`). Save waits while it prepares.
When nothing is left to choose (the user discarded or overwrote elsewhere, or
the file changed back), the comparison closes and the file's tab is selected;
when its file closes, it closes too. Its controls never act on a version the
user does not see.

`screens/diffview` is the shared reader: aligned old/new line numbers,
full-row themed addition/deletion bands, shared editor syntax palette, draggable
native split divider, one synchronized vertical scroll model and independent
horizontal scrollbars. Unified presentation preserves complete context; below
60 columns it replaces side-by-side temporarily without losing split preference
or ratio. Ctrl+F, Enter/F3/Shift+F3 and Alt+Up/Down find text and visit changes.
Search highlights exact grapheme-aligned occurrences and reveals horizontal
targets. Git and local comparisons share a cancellable background search
projection: query, source, folding and split changes invalidate old results.
Pending/error feedback is explicit; at most the first 10,000 matches are retained,
with a narrow-query notice at that limit. Selection/copy excludes painted line
numbers and absent alignment rows;
full-side copies retain source tabs, CRLF and missing final newline.

`local_diff.go` captures source bytes/savepoint on the UI owner and prepares the
comparison off Update. Tabs are keyed by exact buffer lifetime plus baseline,
and commands fence tab owner, request and workspace generations. Late results do
not steal focus. Source changes mark retained evidence stale; only **Refresh**
replaces it. Closing a source retains its read-only snapshot but cannot refresh
or silently bind it to a replacement editor. Closing a diff never closes/saves
the source. Disk reads are regular-file-only and each version is capped at 64 MiB
and 250,000 source lines. Two shared comparison workers check cancellation between
files, tokens and width scans; superseded and closed owners reject late results.
The bounded-depth line-diff library itself does not accept a context, so a running
call settles before releasing its worker. Sources above 256 KiB paint without
syntax instead of lexing unbounded content. Comparisons are process-local,
not persisted across restart. Local narrow chrome uses **More**, preserving all
actions rather than shrinking seven labels into unreadable fragments.

The reader does not provide writable merge, hunk staging or intraline
word-diff. Conflict resolution and remote operations live in the Git panel
(next section), not in the comparison reader.

See [interaction matrix](interaction-matrix.md),
[control usage](control-usage.md), and [surface catalog](surface-catalog.md).
Focused regression entry points include `tui/window/groups_test.go`,
`tui/window/topology_property_test.go` (independent recursive placement oracle,
31-leaf mixed-axis trees, eight deterministic randomized sequences),
`tui/ui/tabs_drag_test.go`, `tui/screens/shelltabs/tabs_new_test.go`, and
`tui/viewmodel/main_pane_journey_test.go` / `pane_topology_test.go` /
`pane_file_open_test.go`. The topology journeys drive real Update mouse/key
entry points through scope/edge menus, all resource kinds, stale menu/drop
fences, every edge of root/ancestor/unrelated scopes, dirty-file/agent safety,
floating overlap, preview geometry and compact restoration.
The document picker keeps Open File separate from attaching prompt files.
It starts beside the selected file or at the workspace root. Enter or a
double click opens a file. Mark, Space or Ctrl+click toggles a file in a
selection that survives browsing to another folder. A full path can open
a file or navigate to a folder. The host resolves the path. The file picker
never creates a missing file or changes the project. Each selection uses
the normal tab type, including notebooks, image files and models. Failed
items do not discard valid tabs. A batch reports failed paths together.
Its search uses the same [ranked tree](interaction-matrix.md#tree-search-order)
as Files and New Workspace. It shows each match once, under its folders,
from shallowest to deepest. Clearing the search restores the browsing cursor.
Preparation runs off Update; workspace,
group, manager and request identities fence installation. A newer live buffer
wins over prepared disk bytes. See the recorded measurements in
[performance baselines](performance-baselines.md).

## Rail, Git and Memory destinations

Workspaces in the rail, Home and the header switcher use the same saved
catalog and retained activity. Catalog order follows successful workspace access,
not background changes. Paths beneath the core host's home show `~`; the full
path still supplies search, navigation, copy and the row's hover detail. The
attached workspace keeps its own fill in the rail, independent of focus.
The header switcher keeps the Recent list and Workspaces commands in the same
popup. Search stays above the Recent list, and workspace commands stay below
it while Recent scrolls. The menu leaves room for the shell footer and does
not grow to fill the shell body. At very short heights all rows can scroll
so no command is lost. A short result list reduces
the height without moving the search field. The name and full-path match is
shared with Home and the rail, including extra spaces and common typos.
Catalog and badge refresh retain the query and scroll position.

Positive counts sit at the right of the workspace name. They report agents with
active work, open terminal sessions (including idle shells), and shared
documents with unsaved edits. They do not report running shell jobs, saved
changes, or a private draft. Narrow rows omit whole badges instead of clipping
them. Hover in the sidebar or Home shows full paths and exact counts. An
unavailable observation has no badge and does not establish that a workspace is
idle or saved.

Open the row menu in Workspaces or Home, or right-click a row in
the header switcher, including the current workspace. **Unsaved documents**,
**Open terminals** and **Running agents** list the work behind the badges.
Search by name or host path in the menu or within a group. **Open all
unsaved documents** and **Show all terminals** act on the listed set, not
on new items that appear later. Opening the list does not attach a workspace.
A choice in another workspace goes through the normal switch confirmation,
dirty editor and draft checks. The destination's initial agent selection and
remembered tabs do not override the chosen item.

The shell reads the core's retained actors at most once a second while a recent
workspace collection or the Workspace panel is visible. The panel uses the
current workspace's count for its **Unsaved documents (N)** link.
This read does not open a saved workspace or
read its database. Catalog refresh keeps its existing bounded worker. Activity
does not reorder or reset a list; results from a previous workspace attachment
cannot replace the current view. A read that does not complete (for example a
timeout while the core is busy) keeps the badges of the last completed read; it
is not an observation of zero activity. An actor that is busy with a long step
reports the last activity it sampled, so its badges do not blink off.

A catalog read that runs out of time shows "Loading took too long. Try again."
on Home and in the rail, never Go's deadline text. The catalog opens every saved
workspace database, so its cost grows with the number of saved workspaces.

- Rail destinations are Files, Chats, Workspaces and Remote; workspace
  switching stays below Chats and remains available without leaving a nested
  workflow. Skills and MCP management stay in Settings. Terminals and Git have no
  rail identity. Git is the `gitpanel` bottom-dock destination (footer pill,
  `Ctrl+Alt+G`); Changes and History share a tab when both lists fit. A click
  or Enter opens the chosen file or commit in a `gitreview` main tab.
  Working reviews share one prepared change set
  (`prepareGitChanges`, re-derived only while a Git view is visible). Each
  review is its own main tab (`gitReviews`, keyed by tab, per-instance
  component IDs); never return to a single replaced review screen. Commit
  messages are drafted by the Errand role via `Workspace.PrepareCommitMessageWriter`
  (configuration read on the update goroutine, streaming I/O in the background). Workspace Memory is a retained page of Workspace shared with
  `/memory`/palette, never a second floating overlay or session PanelDeck.
- Git comparisons are typed main tabs, prepared off the UI goroutine. Index
  mutations require reviewed bytes; sidebar context actions open review instead
  of bypassing it. Discard requires exact preview + mandatory Local History
  safety recovery and never deletes untracked data.
- Diff preparation has a separate pending/success/error lifecycle from repository
  status. The changes loader (`tui/viewmodel/git_changes_loader.go`) prepares
  the Changes list progressively: the selected file alone first, then the files
  on screen in the list and in reviews that follow the panel, then the rest in
  display order in batches that grow while they stay under 150 ms. Files not yet
  read show their header and **Loading changes…**. One batch runs at a time;
  scrolling or selecting only changes what the next batch picks, and a batch
  whose revisions are all outdated, or that nobody shows any more, is
  cancelled. Each `gitrepo.Change` carries a `Revision` from Git's reported
  modes and objects and the working file's size and time (a file written in the
  last two seconds never repeats its revision), so a status read reloads only
  the files whose bytes can differ and never keeps an outdated diff. Retained
  comparison bytes are bounded at 64 MiB; files out of view leave first and load
  again when shown. A batch updates the published list in place, so its cost on
  Update does not grow with the list (`BenchmarkGitChangesPublish20000`).
  Reviews get their own copy, at once for files in view and at most every
  500 ms for background batches of lists above 2,000 files.
  Syntax colours are lexed only for files in view, after the diff shows
  (`gitdiff.SyntaxJob`), for every Git diff document in reviews and Local History.
  Failures settle the dock status and every working review with a retry hint
  on the files still loading, and retry after two seconds or at the next status
  read that changes a revision. Explicit Refresh retries immediately even
  with unchanged files; empty results settle as clean, never as an outstanding calculation.
  Moving in History never loads a patch. Each commit tab fences its own requests.
  Shutdown cancels and joins owned comparison and search work; workspace
  switches invalidate it. Working-tree reads and writes share a cancellable
  repository lane; an explicit action cancels the running batch and batches
  wait for its status read. A pushed Git status refresh waits for that lane,
  then starts its read timeout.
  One comparison request reads the index once (reused while the index file is
  unchanged) and converts every blob through one `git cat-file --batch
  --filters` process. A single request loads up to 400 files and 64 MiB in total
  and returns an explicit per-file reason for every omitted path. Commit review
  has the same byte bound. A reviewed comparison binds the exact versions of
  its own path: staging another file does not make it stale.
  Paint streams visible graphemes without materializing entire minified lines;
  Git presentation indexes hunk/gap spans rather than copying every source row
  on install, fold or split. Source evidence and exact-byte mutation checks remain
  unchanged.
  Lines of at least 4 KiB retain sparse source-byte/display-column checkpoints
  at grapheme boundaries, spaced by roughly 512 bytes (a single grapheme can
  exceed that interval). Far-right paint, pointer landing and partial copy start
  at the nearest checkpoint, with tabs still anchored to the full line's columns.
  Terminal calibration prepares replacement geometry on the shared comparison
  workers, deduplicated by immutable source identity across dock/review readers.
  Update alone publishes it under source, calibration and workspace generations;
  closed/replaced sources and shutdown reject late results. Preparation completed
  under an earlier calibration schedules the same reflow without rereading Git or
  disk. While pending, readers show **Calibrating comparison geometry…** and do
  not paint or hit-test mismatched checkpoint columns; failure is explicit.
  Column-based selection is cleared, the Find query is retained and its matches
  are rebuilt after publication. A failed workspace switch restarts the cancelled
  geometry pass for its restored readers. Source bytes, diff hunks and syntax
  spans are not regenerated by width calibration.
- **Repositories** is the fourth Git tab. It lists every discovered worktree on one full-width row (name, branch, location) with a filter, **Open path…** and **Repository actions**. Enter opens the selected worktree on Changes; the status row then names it on every tab. When the workspace folder is not a repository, the panel opens the repository of the active editor's file or the folder's only repository; it never replaces a repository the user opened. The choice scopes only the Git panel; **Open as workspace** is the explicit way to move Files, terminals and agents. Discovery reads `.git` and `HEAD` files, follows `.gitmodules` at any depth and does not walk inside other repositories. Each row also shows its status (changes, commits to push and pull, an operation in progress) and last commit under aligned column titles; Crude reads these only for the rows on screen, four at a time off the UI, and again after a minute or when a file in that repository changes.
- With several worktrees, Changes opens on every repository: one collapsible
  group per worktree with changes, until the user picks a scope.
  Opening the Git dock folds the sidebar if it would leave fewer than 30
  columns. The rail can reopen it. A failed read retains the rows for
  reference, not for staging, discarding or committing.
  **Current repository** (or `Alt+A`) returns to the single-worktree list;
  **All repositories** comes back. Each group and file has a left checkbox;
  Space checks a row, a group's checkbox checks its files, Ctrl+A checks every
  unstaged file. **Stage N** and **Unstage N** act on the exact checked files
  of each worktree in one action; without checks **Stage all N** takes every file. D (or `d`) on a working change
  opens the same reviewed Discard for its own worktree. The commit message and
  **Commit N staged files in K repositories** commit what each worktree has
  staged, whatever is checked: Crude
  reads every staged index, shows the files per repository, asks once, checks
  each index again at use, and stops on failure without undoing completed
  commits. Enter or double-click a file to open its worktree at that change.
  Left folds a group or goes from a file to its group. Rows arrive in batches;
  file and Git metadata events and every finished action re-read only the
  affected worktrees; **Ctrl+R** checks all of them. The scope never changes
  the workspace. Repository actions keeps **Commit staged changes in
  repositories…** for choosing worktrees by hand.
- Status reads do not inspect files inside submodules. They still show staged
  and unstaged submodule commit pointers. In large superprojects, Crude checks
  unchanged pointers off the UI and uses a private copy of the index to skip
  their redundant native refresh. Git reads regular files and questionable
  pointers itself. Crude never writes the live index to read status.
- A shallow worktree offers **Fetch Full History** in Repository actions.
  It uses the configured upstream and leaves working files and the index alone.
- Git History draws colored lanes between loaded parents. The visible range
  determines lane space. The same geometry supplies the cell fallback and
  transparent Kitty and Sixel row tiles. The shared picture workers prepare
  a tile once per shape, palette and terminal grid, not once per commit.
  The default history includes both the current and fetched tips. Git's
  symmetric difference, not a row count, marks outgoing and incoming commits.
  Fetch refreshes the comparison. A missing upstream is not a synced branch.
- Git panel sync and merge: the status row offers Fetch, Pull (`--no-rebase`),
  ordinary Push (never forced; publishes an upstream when missing), and during a merge
  Resolve n / Abort / Complete. A branch row's menu offers Switch and Merge into
  current. Unmerged paths come from `git diff --diff-filter=U`; the
  `gitmerge` resolver dialog chooses ours/theirs/both per conflict (diff3 and
  CRLF aware) and writes through `Workspace.ResolveGitConflict` with a Local
  History safety snapshot. Remote commands run with `GIT_TERMINAL_PROMPT=0`;
  an authentication failure is reported, never prompted on the TTY. Fetch,
  Pull, Push, and Merge run until they finish or the user selects **Stop**.
  Push waits for the repository's hooks and reports a hook refusal as a push
  failure. Fetch and Push do not hold the repository lane during network work
  or hooks. A failed background status read leaves the last Git status visible
  and labels it as out of date in the panel, without opening a dialog. The
  next successful read clears the warning. Results carry their own sequence
  and are dropped when stale.
- Remote tracking stays current without a manual Fetch: each core workspace
  actor runs `GitService.StartAutoFetch` (10 s after open, then every 3 minutes,
  backing off to 30 minutes while the remote is unreachable). It fetches the
  checked-out branch’s upstream remote and up to 32 distinct upstreams per
  round for linked worktrees on other remotes. It takes a separate remote lane (a busy lane
  skips the round; status reads never wait for the network), disables every
  askpass helper, and pauses after a credential failure until a user-started
  remote operation succeeds. The moved `.git` refs reach the header and the Git
  panel through the core file watch. Both paint only non-zero `↑n`/`↓n` counts
  from the same snapshot.
- Changes has one thing in a row: the branch with Fetch, Pull and Push, the
  message, Commit with its helpers, then the actions of the list with **Review
  all** at the end. Blank rows part the groups and go first in a short dock.
  The list gives up columns (to 46) to keep the diff beside it. Without room
  for the diff, the list has the whole width.
- In Changes, check files individually or use the checkbox in a section header.
  Empty, partial, and full checks share the same column. **Select all** checks
  working changes and untracked files, including those in folded sections.
  **Stage N** stages those checks, and **Stage all N** every unstaged file
  while nothing is checked. The Staged section has a separate checked
  set for **Unstage N**. Both show only while they can act, in the row of
  Select all, which stays in place. Esc clears the checks. The row under the pointer or the cursor has
  its own **Stage** or **Unstage**, and a section title does it for all of its
  files, so one file never needs a check. Checking and folding never change the
  index. Resolve conflicts separately. A refresh drops checks for disappeared
  rows and does not check new rows; a repository switch clears all checks.
- **Commit** records the staged files plus the checked ones, and its label counts
  exactly those and names each step: **Commit 2 staged files**, **Stage and
  commit 2 files**, **Stage 2 and commit 4 files**. With nothing staged and
  nothing checked it says **Stage and commit all N files**. A narrow row shows
  the short form, **Commit N files**. A changelist that is shown alone limits
  what is listed, and the branch row says **Only** and its name. A moved file is one change: staging, unstaging or committing it always
  takes its old and its new name.
- Stage, Unstage and **Commit** send exact selected paths as literal
  NUL-delimited Git pathspecs on stdin. Large selections
  do not become an oversized Windows command line, and glob-like filenames cannot
  select neighboring files. Unstage preserves working bytes and unrelated index
  entries, including before the first commit. The 400-file comparison bound limits
  loaded review text only, not status rows or selected mutation paths.
  Explicit refresh, index/checkout mutations, remote actions and message requests
  cancel and fence obsolete working-diff preparation before entering the Git lane.
  Otherwise hundreds of tracked-file comparisons can consume an action's entire
  queue deadline. Immutable history readers keep their own lifetime.
- Commit-message generation that finds no remaining selected changes preserves the
  user's draft and refreshes repository evidence. It does not show a protocol
  `generation_failed` prefix or imply that an external commit failed.
- The commit message **Edit…** button opens a dialog with the full message
  (Save / Commit / Cancel) and the repository's commit conventions.
- The Changes/History split collapses either side with the divider's ◂ ▸
  controls or `[` / `]`; collapse is shared `ui.SplitModel` state.
- Workspace surfaces live in the bottom dock by default. The dock header's **T**
  promotes the visible surface to an ordinary main tab (split, moved and closed
  like a file; closing returns it to the dock) and **W** opens it in a pane
  window; **⌄** hides the dock. The footer pill reveals the surface wherever it
  is placed instead of opening a second copy. The Workspace pill opens the
  Notices page unless an action names another page. The counts beside Workspace open Notices, Jobs or Tools directly. The `@` count shows connected MCP servers. **Tools** lists these connections and loaded skills. Board and Memory are pages of the same movable panel. A surface is mounted in
  exactly one place.

## Navigation history

Go Back / Go Forward follows VS Code's editor navigation stack. A place is a
tab with a Settings record and subpage or a file caret and first visible line.
The shell records the previous place on tab or detail changes, on every caret jump of 10 or more lines in
one file, and before every code navigation (Go to Definition, references,
Ctrl+click), coalescing repeated visits to one place. Recording is an O(1)
comparison after each update; it never reads the document. Back and Forward
restore an open place synchronously (tab, caret, scroll), so they are
instant; a file closed since then reopens in the pane it was in. Places whose
tab no longer exists and have no file (a closed agent tab) are skipped.
Each stack keeps 64 places.

## Code links

Holding Ctrl over a symbol underlines it in the accent color; Ctrl+click goes
to its definition and Ctrl+Alt+click to its implementations. The click places
the caret on the symbol and the navigation opens in the clicked pane. No
chooser opens for a single destination; several destinations open the shared
chooser; none shows "No definition found." in the status line. Ctrl+click on a
declaration shows its references, as established editors do.
