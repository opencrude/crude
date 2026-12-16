# Rich content: links, pictures and readers

> Status: Current reference

Every surface that shows text Crude composes follows one contract. A link
looks the same, is found the same way and opens through the same owner.
Images that a document names come through one pipeline. Documents are read
in one reader. Surfaces still differ in size and lifetime: a hover card is
small and passive, the chat streams, a preview fills a pane. They never
disagree about what a link or an image does.

The editor owns the source bytes, caret and undo. Ctrl+click uses the same
web link finder and confirmation (see [editor](editor.md)). An embedded
terminal owns the grid its program paints (see [in-app terminals](in-app-terminals.md)).

## Surfaces

| Surface | Content | Reader | Links | Pictures |
|---|---|---|---|---|
| Chat messages (assistant, user, agent messages, assignments) | Markdown | `shellchat.Screen` | Markdown links and file references | Yes, prepared on workers |
| Reasoning | Markdown | `shellchat.Screen` reasoning pane | Yes | No: images stay links |
| Tool output in the chat | ANSI text | `shellchat.Screen` | OSC 8 links | No |
| Markdown and Typst file Preview and large files | Markdown or Typst, edited in place; source code with line numbers in large files | `markdownlive.View` | Relative to the file; Ctrl+click opens | Yes, beside the file too; math, Mermaid and Typst too |
| SVG file preview | SVG | `imageviewer.Screen` plus document status rows | — | Zoom and pan the whole drawing |
| 3D model file (OBJ, STL, PLY, OFF, glTF, GLB) | Meshes, lines and points | `sceneview.Screen` | — | One frame of the view, drawn by `scene3d` on a worker |
| Symbol documentation | Markdown or plain text, after problems | `viewmodel.richReader` | Yes | Yes |
| Parameter information | Signature, then Markdown or plain documentation | `viewmodel.richReader` | Yes | Yes |
| Problem readers (hover and **Show diagnostics**) | Plain text | `viewmodel.richReader` | Yes | — |
| Completion documentation | Markdown or plain text | `shellchat.Screen` in document mode | Yes | Yes, prepared on workers |
| Read-only prose: operation issues, tool setup, tooltips, connection details, Board, Memory, capability catalog, code actions, navigation, inlay hints, Local History safety, remote status | Plain text | `ui.TextArea` with `SetLinks(true)` (`ui.TextReader` by default) | Yes | — |
| Code, diff and path views (Git review, Local History preview, replace and reviewed-edit previews, draft recovery, file picker folder name) | Source | `ui.TextArea` or `gitdiff` | No | — |

Reasoning keeps images as links because it streams on a worker under a time
budget, and it shows a trace, not a document.

## Links

- **Display only.** `rendering.ProjectPaths` compares host paths lexically.
  Project files use the path from the workspace root. Outside files keep
  their absolute paths. Renderers format file names before wrapping and use
  `ui.FileLabels` for the optional file icon. Wrap the icon with the start
  of the displayed path. If a link or image caption
  repeats the destination, format that caption too, including in tables
  and after the picture loads. Keep custom descriptions. Navigation keeps
  the original target, line, column and producing checkout. Never rewrite a command,
  terminal output, source code, permission target or stored document.

- **One finder.** `rendering.TextLinks` finds the links of plain text: web
  addresses (`rendering.WebLinks`, which the editor also uses) and file
  references as rendered Markdown finds them in prose. A reference may carry
  `:line`, `:line:column`, `#Lline` or `#LlineCcolumn`. Brackets around a
  reference that belong to the prose, as in `(see main.go:12)`, are not part of
  it; brackets inside a name, as in `app/(auth)/page.tsx`, are. For an
  extensionless path, require an explicit path prefix, source coordinates
  or a known basename such as `Makefile`. Capitalization alone is not
  evidence. Exclude command assignments and domain-prefixed web paths.
  Explicit Markdown destinations do not need this evidence. Only HTTP,
  HTTPS and mail addresses become web links (`cell.NewLink`).
- **One look.** A link is `ui.LinkRole` (the theme's second accent),
  underlined (`ui.LinkAttr`). Markdown links take the theme's link inks in
  every theme. The pointer over a link shows the hover background.
- **One route.** `ui.LinkAction` turns a link into `ui.FileLinkActionID` (open
  the file through the document owner at its line and column) or
  `ui.WebLinkActionID` (show the **Open Link** confirmation, see
  [chat activity](chat-activity.md#full-hyperlink-destinations)). The host
  never lets a container consume a link action, so the shell handles it from
  any surface, window or popover. A chat link that a managed checkout produced
  carries its checkout (`chatprojection.FileReference`).
- **One gesture.** A click without a drag opens a link. A drag selects text
  across it. Modified clicks and double clicks select. Web links keep their
  full destination as OSC 8 metadata for terminals that support it; file
  links never leave Crude.
- `ui.TextArea` finds links only for the lines it paints or a click reaches,
  once per content revision, so a long text costs only what is in view.
  Editable text never shows links. A field that is read-only only while it
  is busy keeps links off.

## Pictures

- **Sources.** An embedded `data:` image, or a local file: inside the
  workspace, or beside a document that is outside it. Relative paths start
  at the document's folder (a preview) or the workspace (the chat and
  editor popovers). Crude never downloads an image to show it; a remote image
  stays a link.
- **Formats.** `tui/imagepreview` decodes by content, never by name: PNG,
  JPEG, GIF, WebP, BMP, TIFF and SVG. With FFmpeg and ffprobe on the viewing
  host it also reads AVIF, HEIC/HEIF, JPEG XL, JPEG 2000, ICO, PSD, DDS,
  OpenEXR, Radiance HDR, QOI, PBM, PGM, PPM, PAM and PFM when the installed
  build supplies the codec. The reader selects a demuxer by signature and
  decodes one frame from bounded input. The decoder cannot fetch URLs or open
  referenced files. `Fit` draws an image into a grid of cells for
  text; `Prepare` keeps one for the zoomable viewer (image files and captured
  image attachments). Both run on workers and bound input bytes, decoded
  pixels and canvas size.
- **SVG.** The same resvg engine draws text, paths, gradients, patterns,
  clips, masks, markers, symbols, filters and embedded images for both readers.
  It uses packaged DejaVu fonts, not the terminal font. Unknown families fall
  back to a bundled face. Glyph coverage depends on those fonts. A dark theme
  selects dark media rules. `currentColor` inherits the surrounding text color
  unless the drawing sets its own. Scripts do not run. External images and
  HTML in `foreignObject` stay unsupported: inline images stay links and a
  file preview names the omissions. An SVG never opens a file or the network.
  The shell prepares the `tools/svgcodec` renderer on a worker during
  startup. Only compiled code, never documents, can enter the CLI's
  private `svg-cache`. An elevated process or an unsafe cache uses memory
  only. Each image gets a
  separate, cancellable WebAssembly instance with no host imports. Rebuild
  the checked-in module and its notices with `python tools/svgcodec/build.py`
  only when changing the codec. Normal builds do not need Rust.
  For large uncached files the projector presents a small rendering of
  the entire drawing while it prepares the detailed version. Both belong
  to the same request. The Sixel writer keeps that preview visible while
  preparing its replacement. Different drawings never inherit this hold.
  Cached pixels can serve several views with independent placement IDs.
  The file's single action strip owns view modes, zoom and Fit.
- **PDF.** A `.pdf` file opens in its own read-only tab
  ([PDF files](main-view-panes.md#pdf-files)). `tui/pdfdoc` runs PDFium,
  compiled to WebAssembly, in wazero with no folder mounts: PDFium reads the
  document only through a `pdfdoc.Source`, and its output is pixels and text
  that Crude checks. A page draws as tiles of whole cells; a tile with find
  matches or a selection is drawn again with the highlights multiplied into
  its pixels, so the text stays readable, while the clean tile stays shown.
  Drawn tiles up to 96 MiB of pixels are kept, and a view places at most 96.
  Kitty placements carry source offsets, so a tile cut by the pane edge needs
  no new image. Only compiled code, never documents, enters the private
  `pdf-cache`.
- **Cache.** One `imagepreview.Cache` per workspace keeps at most 64 MiB of
  prepared pictures, prepares at most two at a time, prepares each image once
  for the same source bytes and fit options, and remembers failures. Chat
  and completion also keep a bounded source lookup cache so they never read
  files on the UI goroutine. Workspace switches cancel those lookups. Theme
  and terminal graphics changes update the fit options.
- **Layout.** A picture takes its own rows before the text of its block,
  with its description beside it. A click on it opens the link around it
  (a badge) or the image's file; an embedded image opens nothing. An image
  that is not ready, too wide or not drawable stays in the text as a link.
  Editor popovers show at most four pictures of at most six rows; the chat
  at most 24 rows; a preview at most 32 rows.
- **Painting.** `ui.Picture` paints each cell as two half colors over the
  surface background, or, when the terminal draws images (Kitty or Sixel)
  and the picture fits the protocol limits, native placeholders. Scrolling
  clips the cells, not the source grid. Even a single visible row keeps
  its original row coordinate. The writer only paints surviving cells. Each component that paints placeholders
  publishes its placements (`ui.ImagePlacer`); the shell collects them from
  its component tree, every window and the session deck with the frame that
  paints them.
- **Empty split.** The puzzled agent is a bundled SVG in the theme accent.
  The shared picture worker fits it to at most 12 columns by four rows.
  Paint only native Kitty or Sixel cells above the heading when they fit.
  Never reserve space or paint a character preview for this decoration.
- **Errand ring.** A picture worker draws the star, track and remaining arc
  together at the measured size of three cells by one row. Subpixel coverage
  smooths the edges. Transparent pixels show the actual header background.
  The cache key includes the protocol, pixel geometry, theme inks, percentage
  and activity phase. The mounted action publishes the picture it painted.
  Windows Terminal reports a virtual 10×20 Sixel grid. The same font
  probe that identifies the active face estimates the display aspect from
  its nominal 12 pt metrics. Only the pixel drawing uses that estimate.
  Custom zoom or line spacing can still change its apparent shape.
  While a new picture is pending or unavailable it paints the current
  theme's font or Braille ring, never a previous reading or palette.
- **3D models.** A model file tab and other 3D content use `tui/scene3d`
  to read the file and draw the view, and `tui/screens/sceneview` to show
  it. The pane's own worker draws each frame off Update, at half pixel
  density while the view moves and again at full detail when the input
  stops. A frame is a `ui.Picture`: native Kitty or Sixel pixels when the
  terminal draws images, half-block cells otherwise. Each frame carries the
  screen's ID and a generation; the shell drops a frame of a closed tab, of
  another screen or of an older view. Moving Sixel frames larger than
  640,000 pixels use the cell preview until the input stops. Smaller Sixel
  motion frames share one pending request until the writer has had time
  to prepare the previous raster. A release bypasses this interval.
  A partly visible notebook figure keeps its camera and full projection;
  its visible rectangle clips paint and pointer input together. A model with
  normals (glTF) shades each triangle corner with its normal; other models
  shade each triangle flat. A reloaded model replaces the scene in the
  same screen and keeps its camera; the old frame stays until the first
  frame of the new model arrives.
- **Notebook outputs.** A notebook cell output uses the same pictures:
  PNG, JPEG, GIF and SVG outputs go through `imagepreview`, and a Plotly
  figure with 3D traces (`mesh3d`, `surface`, `scatter3d`) is read by
  `scene3d` and shown as an embedded `sceneview` in the cell, with its own
  worker and camera. A cell keeps at most 256 pictures and 64 figures; a
  figure that is out of view stops its worker. An `img` with a `data:`
  image in an HTML output, and an attached image of a Markdown cell
  (`attachment:name.png`), go through the same pictures. HTML tables
  show as aligned text. Markdown cells and outputs use the document reader,
  with image lookup confined to cell attachments and embedded data. Single
  LaTeX and Typst outputs use the same formula workers. See
  [notebook files](main-view-panes.md#notebook-files).
- **Math and Mermaid.** The document renderer draws TeX (`$…$`, `$$…$$`,
  `\(…\)`, `\[…\]` and `math`, `tex`, `latex` or `katex` fences) with
  KaTeX, `typst` fences with Typst and Mermaid blocks with the Mermaid
  engine. All three run in process as bundled WebAssembly with embedded fonts.
  They need no external renderer. The SVG engine’s sandbox allows no
  host imports, no network, and compiled code only in the private cache. KaTeX
  lays a formula out with its own fonts and reports the row of its baseline,
  so inline math sits on the text line. The Mermaid engine lays out every
  Mermaid diagram family with the dagre and Cytoscape layouts (not the
  EPL-licensed ELK layout) and outlines labels with DejaVu fonts. It takes the
  theme's colors unless the diagram picks its own theme. Pictures come through
  the same cache and draw through Kitty, Sixel or half-block cells. Without
  native pictures, math shows as Unicode text (`tui/mathtext`). A formula or
  diagram that fails to draw shows its source and the error.
- **Agent replies** use the document layout in read-only mode. Completed
  stream lines, final replies, restored sessions and notebook Markdown share
  `markdownlive.Reader.ReadRows` and the same projection to paint rows.
  The transcript retains source ranges, links, search, selection and scroll.
  The heading preference and measured terminal capabilities apply in both
  surfaces. Thinking retains its separate budgeted projection.
- **First drawing.** Mermaid draws through the bundled engine only. It
  renders at measured cell resolution, up to 120 × 24 cells on graphics
  terminals. There is no intermediate character diagram. Pending pictures reserve
  an estimated block or inline footprint. Only visible placeholders request
  the shell's tide animation. Animation repaints, not reflows. A completed
  picture can change the height; a visible caret stays in view.
- **Typst.** A Typst file's equations and code draw with the Typst compiler
  (`tools/typstcodec`, `tui/imagepreview/typst.go`), a bundled WebAssembly
  module in the same sandbox, with its fonts built in. Each part compiles
  after the document's `#set`, `#show` and `#let` rules, in the theme's text
  color, and an inline part sits on the text baseline. It shares the cache,
  the fitting and the drawing with KaTeX.
- **Chat.** A message that names images renders block by block. While a
  picture is prepared the message keeps the link; when it is ready only the
  messages that waited render again. Live and hydrated messages render the
  same way.

## Readers

Documents are read in one reader: `shellchat.Screen` in document mode. The
chat, the SVG preview, editor popovers and completion documentation all use
it, so they select, copy and scroll the same way. A Markdown file is not only
read: its Preview is the live editor (`markdownlive.View`, see
[editor](editor.md#markdown-typst-and-svg-files)), which has a caret and typing.

- Drag or Shift+arrow selects text. Ctrl+A selects the whole document.
  Ctrl+C copies the selection, and Esc clears it before closing a reader.
  Right-click a selection for **Copy selection**.
- Arrows, Page Up, Page Down, Home, End, Ctrl+Home, Ctrl+End and the wheel
  scroll. A reader has no caret and no typing.
- Copy returns the source text: Markdown copies as Markdown, plain text
  exactly, and a picture as nothing.
- Editor popovers lay out their rows on the request's worker, at the
  popover's width. If the frame becomes narrower, it wraps retained spans
  without dropping the link or copy ranges. Completion renders Markdown up to 16 KiB on
  the UI goroutine and longer documentation as plain text.

## Ownership

| Part | Code |
|---|---|
| Link actions and look | `tui/ui/link.go` |
| Link finder | `tui/rendering/text_links.go`, `tui/rendering/markdown_file_links.go` |
| Links in read-only text | `tui/ui/text_area_links.go` |
| Rows, picture rows, plain rows | `tui/chatprojection/rich_content.go` |
| Picture painter and placements | `tui/ui/picture.go` |
| Image pipeline and cache | `tui/imagepreview/` |
| Picture sources, policy and generations | `tui/viewmodel/pictures.go` |
| Editor popover reader | `tui/viewmodel/rich_reader.go` |
| Completion documentation | `tui/screens/completion/documentation.go` |
| Markdown, Typst and SVG tab layout | `tui/screens/markdownview/` |
| Live Markdown view | `tui/screens/markdownlive/` |
| Markdown, Typst and source-code parser and incremental tree | `text/mdsyntax/` |
| Large files | `tui/largetext/`, `tui/screens/largeview/`, `tui/viewmodel/large_files.go` |
| Text source shared by the editor and large files | `tui/textsource/` |
| Typst compiler | `tools/typstcodec/`, `tui/imagepreview/typst.go` |
| TeX math as Unicode text | `tui/mathtext/` |
| 3D scene files, camera and renderer | `tui/scene3d/` |
| 3D scene pane and frame worker | `tui/screens/sceneview/` |
| 3D model file tabs | `tui/viewmodel/model_files.go` |
| 3D model reload after file changes | `tui/viewmodel/model_reload.go` |
| PDF engine (PDFium in WebAssembly) | `tui/pdfdoc/` |
| PDF page view and tile workers | `tui/screens/pdfview/` |
| PDF file tabs and reload | `tui/viewmodel/pdf_files.go` |

## Tests

- `TestTextLinksFindAddressesAndFileReferencesInOrder`,
  `TestFileReferencesLeaveProseBracketsOut` (`tui/rendering`).
- `TestReadOnlyProseLinksLookAndOpenLikeEveryOtherSurface`,
  `TestDraggingOverALinkSelectsInsteadOfOpening`,
  `TestLinkDetectionCoversOnlyLinesInView`, `TestPicturePaintsHalfCellColors`,
  `TestNativePicturePaintsPlaceholdersAndPlacement` (`tui/ui`).
- `TestImagesBecomePictureRowsBeforeTheirBlock`,
  `TestPictureLinksFollowTheDocument`,
  `TestTextRowsLinkPlainTextAndCopyItExactly` (`tui/chatprojection`).
- Pipeline and cache tests in `tui/imagepreview`.
- `TestKittyPlacementsCoverEveryViewCellOnceAtAnyScroll`,
  `TestFindHighlightsEveryMatchAndSteps`, `TestSelectCopyAndWordClick`
  (`tui/screens/pdfview`), `TestPDFFileTreeJourneyOpensReadOnlyPageTab`,
  `TestPDFFileGraphicsFollowTheTerminal` (`tui/viewmodel`) and the engine,
  range source and fuzz tests in `tui/pdfdoc`.
- `TestNotebookTreeJourneyEditsCellsThroughTheEditor`,
  `TestNotebookRunsACellOnTheCoreKernel` (`tui/viewmodel`),
  `TestEventsBecomeOutputs` (`tui/screens/notebookview`).
- `TestLiveRightToLeft`, `TestLiveRightToLeftTable` (`tui/screens/markdownlive`),
  `TestMarkdownLiveFind`, `TestLargeMarkdownFileOpensEditsAndSaves`
  (`tui/viewmodel`), `TestLiveViewScrollsThroughALargeDocument`
  (`tui/largetext`).
- Product journeys in `tui/viewmodel/rich_content_test.go` and
  `TestSymbolDocumentationShowsEmbeddedImages`.
- Loader, camera and renderer tests in `tui/scene3d`; pane, input and frame
  tests in `tui/screens/sceneview`; model tab journeys in
  `tui/viewmodel/model_files_test.go` and `tui/viewmodel/model_reload_test.go`.
