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
| 3D model file (OBJ, STL, PLY, OFF, glTF, GLB, 3MF, PCD, LAS, XYZ, PTS) | Meshes, lines and points | `sceneview.Screen` | — | One frame of the view, drawn by `scene3d` on a worker |
| Symbol documentation | Markdown or plain text, after problems | `viewmodel.richReader` | Yes | Yes |
| Parameter information | Signature, then Markdown or plain documentation | `viewmodel.richReader` | Yes | Yes |
| Problem readers (hover and **Show diagnostics**) | Plain text | `viewmodel.richReader` | Yes | — |
| Skills and MCP overview, skill instructions and Markdown files | Publisher or installed Markdown | `shellchat.Screen` in document mode | Web links only in publisher documents | Embedded pictures from the reader or catalog |
| Completion documentation | Markdown or plain text | `shellchat.Screen` in document mode | Yes | Yes, prepared on workers |
| Read-only prose: operation issues, tool setup, tooltips, connection details, Board, Memory, code actions, navigation, inlay hints, Local History safety, remote status | Plain text | `ui.TextArea` with `SetLinks(true)` (`ui.TextReader` by default) | Yes | — |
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
  extensionless path, require an explicit relative prefix (`./` or `../`),
  source coordinates or a known basename such as `Makefile` or `LICENSE`.
  A drive or root prefix alone is not file evidence: `/mnt/c` and `C:\work`
  stay text. This is a lexical check, not a local or remote disk lookup.
  Exclude command assignments and domain-prefixed web paths.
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

- **Compilation.** The desktop shell starts PDFium and SVG/KaTeX compilation
  during attachment, without a document. `internal/wasmcompile` admits at
  most two module builds per process, with bounded parallel function compilation.
  Concurrent requests for the same module share a slot; cancellation does
  not permanently disable it. With a private cache, the shell then prepares
  Typst and Mermaid code one at a time. A live request that joins a build
  takes the compiled runtime directly. Otherwise the shell releases it.
  A build-specific hint skips repeated speculative work. It never authorizes
  a cache hit: wazero checks the module, version, platform and CPU. An unsafe
  cache disables disk reuse and speculative compilation, not rendering.
  Compilation never grants guest imports or shares a drawing's memory.
  An exclusively held SVG, Mermaid or Typst instance retains its own
  exported function handles. A lookup allocates a Wasm call stack. Do not
  allocate another stack for each file of a package or share a handle
  across instances. Each invocation still uses the current time budget.
  The pinned [wazero interrupt change](https://github.com/wazero/wazero/pull/2533)
  keeps cancellation checks in compiled loops and at function entry.
  Wazero reads the required version, not the replacement, from Go build
  information. `internal/wasmcompile` therefore namespaces executable
  caches by the actual compiler module and version as well. Never load a
  previous compiler's code after changing the pin.
- **Sources.** An embedded `data:` image, or a local file: inside the
  workspace, or beside a document that is outside it. Relative paths start
  at the document's folder (a preview) or the workspace (the chat and
  editor popovers). Crude never downloads an image to show it; a remote image
  stays a link.
- **Paths with spaces.** `![Map](my map.png)`, `![Map](<my map.png>)`,
  `![Map](my%20map.png)` and `<img src="my map.png">` name the same file, with
  or without a title, in links as in images. CommonMark leaves the first form
  as text. `mdsyntax.SpacedPath` reads it, only where the standard finds no
  link and the text names a file: it has an extension, no web address and no
  character that file names cannot hold. The live editor and Goldmark share
  this one rule. A reference definition (`[map]: <my map.png>`) still needs
  the brackets. `TestPicturePathsWithSpaces` opens every form in the shell.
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
  that Crude checks. Tiles share viewport-aligned strips of the page, not
  a decode of the next page beneath the viewport. Superseded decodes are
  cancelled. Find and selection tint the clean displayed pixels, without
  another PDFium render or color analysis. Loose glyph boxes join in either
  direction on a line, not across a column gutter. Overlaps always read the
  same original pixel. On Kitty and Sixel, short highlights use one patch.
  Longer highlights use disjoint two-row bands within a tile. The worker
  reuses unchanged bands and their terminal identities. Clearing a selection
  restores the underlying tile without waiting for a worker.
  Fully read, password-free PDFs up to 8 MiB share snapshots after a fresh
  authorized read and a byte comparison. Larger or password-protected opens
  have private identities. Paths, timestamps and partial hashes never establish
  equality. Workspace budgets are 32 MiB for snapshots, 16 MiB for page text
  and boxes, 24 MiB for sheets up to two megapixels and 64 MiB for tiles.
  Larger sheets render as clipped tiles only. Page, scale, clip, placement
  geometry and background distinguish pixels. Highlights never change the
  clean raster. Private PDF highlights use the same patches, with a separate
  page index and lazy scale projection. Text mode uses flat rune style runs.
  A drawing (`imagepreview.Artwork`) is a normalized SVG. Each tile draws only
  its own part at the current scale, before the page takes the theme's colors.
  `TypesetArtwork` compiles Typst once, when the drawing is made.
  The private profile stores versioned JSON in `document_notes_v1` with an
  attachment check and revision comparison. The writer coalesces pending edits
  and joins the shell I/O lifetime. Only committed annotations enter this store.
  Each pane retains up to 96 recent tiles with a 48 MiB target, twice that for
  a touch viewer. PDF tabs that are not on the screen share 64 MiB: the ones
  hidden last keep their pictures, the others only their document, place, zoom
  and selection (`pdfResidency`), and draw again when they show.
  Only compiled code, never documents, enters the private `pdf-cache`.
- **Cache.** The workspace keeps a 64 MiB fitted picture cache with two
  general slots and one reserved for inline formulas. A full queue of
  images still admits an inline request. The reservation carries through
  the reader and vector caches. These requests share the same keys, byte
  limits and cancellation as other work. `imagepreview.ContentKey` and `TextKey` hash all bytes
  with two independent process-local `maphash` seeds. These are transient
  lookup keys, never file-integrity or access checks. Fit keys include the
  protocol, cell geometry, bounds, color and layout choices. The intermediate
  caches retain photo decodes (24 MiB), Mermaid and Typst vector output
  (16 MiB), unpacked Typst packages (32 MiB), and heading glyphs (8 MiB).
  Resizing reuses the compiler output
  if the effective input is unchanged. For example, Typst display width and
  the document preamble matter; a Mermaid pane's width does not. A watcher
  event for a referenced file, including a previous miss, invalidates the
  destination lookup and old work, not the immutable content cache.
  Workspace switches drop these caches. Reply layout retains a parse across
  widths only while the exact text remains unchanged.
- **Reader lifetime.** A read-only layout retains the measured dimensions,
  baseline and source of each drawing, not its pixels. The 32 MiB reader
  cache can evict a picture without reopening layout. Visible rows resolve
  the drawing and pin it through placement collection. Scrolling back to an
  evicted drawing asks only for those pixels. Preparation includes completion
  delivery in its worker budget. A generation change cancels pending sends.
  The shell coalesces ready notices per surface through the existing frame
  scheduler. A cache miss at paint does not invalidate the reply's text.
- **Live previews.** Each unfinished Markdown block keeps the measurements
  already delivered. Visible drawings pin their pixels. Reuse is bounded by
  32 MiB and 512 entries; a single larger result can stay until consumed.
  Inline, diagram and general jobs include delivery in their queue budgets.
  The SVG preview holds one worker through delivery and keeps only the
  newest waiting edit. Replacing the drawing generation or closing the tab
  retires stale deliveries.
- **Notebook outputs.** A notebook admits two media jobs through delivery,
  including HTML and Plotly. The screen tracks pending work separately from
  reusable results. Picture rows, including standalone MIME formulas,
  preserve geometry after eviction. Notebook image reuse follows the same
  32 MiB drawing budget as live previews, across all widths, with at most
  256 entries. Only visible drawings pin pixels, and only visible figures
  mount interactive scenes.
  Closing the screen cancels delivery even when the shell is busy.
- **Finished renders on disk.** The shell's private `render-cache` holds fitted
  PNG pixels, their dimensions and the inline baseline, not document source.
  A hash binds each picture to all input bytes, compiler build, theme, cell
  size and fit options. Workers verify the entry before decoding it. A cache
  miss, collision or damaged entry redraws normally. Two fixed slot sets
  bound retained files to 384 MiB; pictures larger than 4 MiB stay in memory.
  A successful part with no ink is a result too: cache the outcome without a PNG.
  A clock-dependent result is valid only for the intersection of the day intervals
  actually observed by `datetime.today(offset:)` and the same local UTC offset.
  Project files, downloaded packages and fallback-preamble results are not published to disk. A warm
  entry cannot stand in for an authorization or dependency lookup.
  A workspace writer can queue 64 portable results of up to 64 KiB each
  in pixels and encoded PNG data. Larger pictures and overflow stay on
  the drawing worker. No disk write runs on the input or paint path.
- **Layout.** A picture takes its own rows before the text of its block,
  with its description beside it. A reader keeps the link around a badge
  or opens the image's file. In live Preview, a plain click on a rendered
  image opens the original through the standard image window. A press
  reserves the painted hit, including rows below the baseline. Release
  must still hit that image without a drag or revision change. An embedded
  picture opens from its original data on the image worker; its address is
  never a terminal hyperlink, file name, tab title or saved path. An image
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
  together on a transparent four-column, three-row canvas. Subpixel coverage
  smooths the edges. Transparent pixels show the actual rail background.
  The cache key includes the protocol, pixel geometry, theme inks, percentage
  and activity phase. The mounted action publishes the picture it painted.
  Windows Terminal reports a virtual 10×20 Sixel grid. The same font
  probe that identifies the active face measures the unrounded line-to-cell
  ratio and the ink centers of the folder and gear. The ring shares their
  axis even when patched icons extend beyond their advance. This changes
  only pixel drawing, not cell widths, tab layout or hit targets.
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
  the same cache and draw through Kitty or Sixel. A formula or diagram that
  fails, or takes longer than one minute, shows its source and the error.
- **Nothing is ever a gap.** One decision, `terminalGraphics`, says what the
  terminal can draw, and every screen follows it. It believes only an answer
  from the terminal that draws, not from tmux in between. A drawing that is
  mostly text needs real pixels, so without native pictures it stays written:
  headings keep their Markdown marks (`##`), math becomes Unicode text
  (`tui/mathtext`), and Mermaid and Typst show their source. Photos use
  half-block cells. An image that cannot be shown keeps its description.
  A loading block holds the place of a drawing for three seconds at most;
  then its text shows until the picture is done.
  `TestEveryDrawingHasReadableText` holds each kind to this rule.
- **Agent replies** use the document layout in read-only mode. Completed
  stream lines, final replies, restored sessions and notebook Markdown share
  `markdownlive.Reader.ReadRows` and the same projection to paint rows.
  The transcript retains source ranges, links, search, selection and scroll.
  A large heading takes two rows and is one line of text. The second row has
  the pointer hits, selection, links and find marks of the first
  (`chatprojection.TextLine`).
  The heading preference and measured terminal capabilities apply in both
  surfaces. Thinking retains its separate budgeted projection.
- **First drawing.** Mermaid draws through the bundled engine only. It
  renders at measured cell resolution, up to 120 × 24 cells on graphics
  terminals. There is no intermediate character diagram. Only visible block
  placeholders request the shell's tide animation. Inline math and Typst
  show readable text until the drawing arrives. An inline image keeps its
  description. The view tracks this work separately from animation.
  A completion invalidates only live blocks waiting for that key. The
  owner paints on the normal frame schedule. A visible caret stays in view.
  Inline formulas reuse their natural fit across widths and request a
  narrower fit only on overflow. Display equations still use the line width.
  An edit never swaps a drawing for a loading block: while a block formula,
  diagram, Typst part or image changes, the view shows the last drawing of
  the same place, found by the bytes before or after it, so typing inside
  or above a part keeps it. Workers draw only the newest source of a place;
  a queued job that a newer request at its place replaced is skipped. A
  failure of a drawing the caret is in waits 700 ms, for a pause in typing,
  before it replaces the last drawing.
- **Typst.** A Typst file's equations and code draw with the Typst compiler
  (`tools/typstcodec`, `tui/imagepreview/typst.go`), a bundled WebAssembly
  module in the same sandbox, with its fonts built in. Each part compiles
  after the document's `#import`, `#set`, `#show` and `#let` rules, and an
  inline part sits on the text baseline. On a dark page a part draws as its
  author sees it, black ink on white paper, and the page filter of
  [document colors](#document-colors) then gives every color its dark
  counterpart: text and lines take the text color, white boxes and page
  fills the background, and red stays red. Images in a
  part follow the rule of Markdown images: a plot adapts with the page, and
  the filter leaves out the pixels that show a photograph
  (`tui/imagepreview/typst_images.go`), so text and lines around it adapt.
  Otherwise parts draw in the text color. Typst shares the cache, fitting and
  drawing with KaTeX.
- **Chat.** A message that names images renders block by block. While a
  picture is prepared the message keeps the link; when it is ready only the
  messages that waited render again. Live and hydrated messages render the
  same way.

### HTML in Markdown

Markdown documents and agent replies show HTML as GitHub shows it
(`tui/screens/markdownlive/html.go`, `html_block.go`). The same code serves
the Markdown editor, chat replies, notebook Markdown and the other readers.

- **Elements.** The elements that GitHub keeps take effect: `p`, `div`,
  `center`, `h1` to `h6` (with large headings), `br`, `hr`, `b`, `strong`,
  `i`, `em`, `u`, `s`, `del`, `code`, `kbd`, `mark`, `small`, `sub`, `sup`,
  `a`, `img`, `picture`, lists, `blockquote`, `pre`, `details` and `summary`
  (shown open), `dl`, and table rows as cell text with separators. `align`
  centers or right-aligns a block. Character references such as `&nbsp;`
  and `&amp;` show as their characters. White space collapses as in a
  browser, except in `pre`.
- **Safety.** Nothing runs and nothing is fetched. `script`, `style`,
  `iframe`, `svg`, `video` and similar elements show nothing; CSS and event
  attributes are ignored. An element that is not in the list, such as the
  `T` of `List<T>`, stays as written.
- **Images.** A local or `data:` image draws through the usual pictures,
  inside its line, and its `width` and `height` (pixels or a percentage)
  become cells at 8 × 16 pixels a cell. When the author gives both, the
  editor reserves that size while the picture loads, so the text below does
  not move. A remote image is never downloaded: it shows its `alt` text,
  linked to the enclosing `a` or to its own address.
- **Editing.** An HTML block shows its result until the caret is on one of
  its lines. Then each source line is a row at the margin: text keeps its
  styles, tags and comments show as quiet markup, and the arrows reach every
  line. A block that shows nothing, such as a comment, keeps its source as a
  quiet row in the editor, so the caret can reach it; readers leave it out.
  An inline tag inside a paragraph shows its markup on the line being edited,
  like `**`; an inline `img` opens only when the caret is on it.
- Typst documents keep their own meaning for `<label>` and comments; this
  applies only to Markdown.

### Document colors

Most documents are made for white paper. On a dark theme, **Settings →
Editor → Document colors** (`editor.document_colors`, **Match the theme** by
default) adapts them, so a page or figure never flashes white in a dark
pane. `tui/recolor` ports Dark Reader's algorithms
([darkreader/darkreader](https://github.com/darkreader/darkreader), MIT) and
anchors them to the theme; every surface uses it.

- **Filter.** Neutral paper and ink map to the theme's background and text
  colors. For colored ink, reflect HSL lightness by shifting all channels
  together. Lift dark, saturated strokes toward white along the same hue.
  A red or blue legend must not turn into its complementary color.
- **Analysis.** Dark Reader's image analysis samples at most 32 × 32 pixels
  without smoothing and finds dark, light, transparent and solid pictures.
  Crude adds two measures from the source pixels: how rarely colors repeat
  and how many changes across short spans are gradual shading. Drawings, plots and
  scans repeat flat colors and change in steps; photographs and renderings
  do neither.
- **Choice.** As Dark Reader does, a light opaque picture, a solid one and
  dark ink on transparency adapt; Crude also adapts transparent pictures with
  more dark ink than light content. A photograph keeps its colors, as Word
  and Chrome's automatic dark mode keep them. A photograph or rendering with a
  white edge keeps the subject. A bounded scan of connected regions adapts
  the backing paper and isolated labels. Enclosed white areas with gradual
  shading stay bright, even when large. Sharp-edged gaps can take the paper
  color. At antialiased edges only the white contribution is replaced.
  Pictures made for a dark background stay as they are.
- **PDF pages** adapt on the sheet worker before tile cropping.
  PDFium's page objects locate raster images, including images inside forms;
  the first unmarked strip that shows an image supplies its color sample.
  Tiles and zoom levels share that decision without rendering the page a
  second time. A strip boundary is not a picture edge. The theme is part
  of both sheet and tile identities. Press **I** to inspect the printed
  colors in one pane when color has a precise meaning.
- **Pictures in documents.** Markdown and notebook images, SVG images, Mermaid
  diagrams and Typst parts fit through `imagepreview`, and its cache keys
  include the page. A Mermaid diagram that picks its own light theme adapts
  as paper; in a diagram with the terminal theme, colors in `style`,
  `classDef` and `linkStyle` rules take Dark Reader's dynamic counterparts by
  role: fills become dark backgrounds, `color` light text and strokes borders.
  Math, headings, the empty-pane drawing and the Errand ring already use the
  theme. Image file tabs show the file's own colors.
- **Original** keeps every document's own colors. A light theme changes
  nothing.

### Typst imports

The compiler has no filesystem mount, network or host imports. It requests
missing dependencies by virtual path or exact package name. The preview
worker supplies checked bytes to that instance only. Typst resolves nested
imports and validates manifests. Each imported source is parsed once per
part, even if a nested import requires another pass. Nothing is extracted to disk.

Each preparation exclusively leases a Typst compiler. At most two idle
compilers survive, even when the reserved inline slot is in use.
Before a new part, the virtual filesystem starts empty. A bundled package can
reattach its already-parsed files only after the new input requests it and passes
its own literal-import, authority and size checks. Error, cancellation, external
files and clock reads disqualify an instance from retention. Idle instances
expire after 20 seconds; together they can retain at most 112 MiB of guest
linear memory, with no background compilation. Heading-only preference or
terminal-sizing changes do not replace file drawing providers.

- All previews can use [these exact package versions](../../tools/typstcodec/packages.sha256)
  offline. They include CeTZ, CeTZ Plot, Fletcher, Lilaq, Physica, MiTeX,
  Unify, Codly, Touying, Polylux, Showybox, Glossarium, charged-ieee and
  their dependencies. No import silently changes versions. Isolated previews
  share the unpacked bundled packages but never use a downloaded package.
  `datetime.today()` uses the workspace preview cache's date snapshot, with
  the local offset unless the document specifies one.
- `python3 tools/typstcodec/packages.py` (Python 3.11 or later) verifies pinned upstream archives,
  builds release notices and CeTZ sources, and ports two obsolete APIs in
  charged-ieee 0.1.0–0.1.2. Rebuild the
  compiler separately with `python3 tools/typstcodec/build.py`. Normal
  builds and installed copies require neither Python nor Rust.
- Only a trusted workspace file (`.typ` or a Markdown `typst` fence) can
  request other packages through the [core network policy](network.md#coverage).
  The exact quoted `@preview/name:version` must appear in the source or a
  supplied Typst module. Chat, notebook cells and external files never download.
- The project root for a part is the workspace, and relative paths start in
  the document's folder, so `../figures/plot.svg` finds the same file as on
  disk. A path from the root that is not in the workspace is also looked up in
  the document's folder, which is the Typst command line's default root. A part
  can use every nonhidden project file: pictures (PNG, JPEG, GIF, WebP, SVG,
  PDF), data (`csv`, `json`, `toml`, `yaml`, `xml`, `cbor`, `read`),
  bibliographies and Typst modules. Reads go through checked workspace reads.
  A missing file is named in the error, and the part draws when the file
  appears. A missing package file never falls back to the project. File events
  and trust changes invalidate the preview source; cache keys separate folder,
  generation and isolated output.
- Without trust, in notebook cells and for a document outside the workspace,
  a part can use pictures only, under the same rule as Markdown images. An outside document
  reads them from its own folder.
- A render accepts up to 256 dependency requests, 1,024 files and 24 MiB
  of imported data. Each archive is limited to 8 MiB compressed and
  24 MiB expanded. Links, duplicate files and unsafe paths are rejected.
  A failed standalone retry preserves the original import error.
- In a live Typst file a `#show` rule with a selector styles later parts.
  A selectorless `#show:` wraps the document, so its front matter draws once
  at the rule rather than around each equation. A transform with no visible
  output keeps its source. For oversized pages the worker trims transparent
  outer rows before fitting, without removing internal spacing or page fills.
  A Markdown fence compiles as one document, not a series of parts.

**Document context.** The live tab edits source and renders parts; it is not a
paginated proof. A fragment cannot see headings or labels in another fragment.
A reference or citation to one shows as its text, such as `@results`, and does
not stop the fragment from drawing (`imagepreview.TypstFragment`).
`mdsyntax.Tree` counts the figures and block equations of each block, so numbers
continue through the document (`Tree.Numbering`). It reads the source: a figure
that the document's own function makes is not counted, and numbers restart in
the window of a very large file. An outline can have no entries. Use a
whole-document Typst compilation to verify numbering, queries, placement and
pagination.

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

Catalog readers use the same picture generation as chat. Their image resolver
accepts embedded data only. Ordinary Markdown does not fetch remote images or
read a local path from a publisher. On explicit inspection of a public result,
the [catalog](capabilities.md) can supply publisher metadata and an embedded
image. Large descriptions are projected off the UI thread, with one active
layout per reader. Width, theme and item changes invalidate old results.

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
| Skills and MCP documentation | `tui/screens/settingspages/capability_document.go` |
| Completion documentation | `tui/screens/completion/documentation.go` |
| Markdown, Typst and SVG tab layout | `tui/screens/markdownview/` |
| Live Markdown view | `tui/screens/markdownlive/` |
| HTML in Markdown | `tui/screens/markdownlive/html.go`, `tui/screens/markdownlive/html_block.go` |
| Markdown, Typst and source-code parser and incremental tree | `text/mdsyntax/` |
| Large files | `tui/largetext/`, `tui/screens/largeview/`, `tui/viewmodel/large_files.go` |
| Text source shared by the editor and large files | `tui/textsource/` |
| Typst compiler | `tools/typstcodec/`, `tui/imagepreview/typst.go` |
| TeX math as Unicode text | `tui/mathtext/` |
| 3D scene files, camera and renderer | `tui/scene3d/` |
| 3D scene pane and frame worker | `tui/screens/sceneview/` |
| 3D model file tabs | `tui/viewmodel/model_files.go` |
| 3D model reload after file changes | `tui/viewmodel/model_reload.go` |
| Document colors on dark themes (Dark Reader port) | `tui/recolor/` |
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
- `TestCacheInlineAdmissionAndClose`, `TestInlineTypstPassesBusyVectorWorkers`
  and `TestRenderWriterPublishesOrCancelsWithWorkspace` (`tui/imagepreview`).
- `TestInlineWaitShowsReadableTextWithoutMotion`,
  `TestPictureArrivalOnlyReflowsItsParagraph`,
  `TestInlineRepeatedFormulaKeepsItsOwnLastDrawing`,
  `TestInlineReaderKeepsCopyLinkAndHighlight` (`tui/screens/markdownlive`),
  `TestInlinePreviewSelectionAndEdit` and `TestWorkspaceSwitchRetiresPictureWriters`
  (`tui/viewmodel`), `TestSixelInlineFirstFlushAndSelection`
  (`third_party/bubbletea`).
- `TestKittyPlacementsCoverEveryViewCellOnceAtAnyScroll`,
  `TestFindHighlightsEveryMatchAndSteps`, `TestSelectCopyAndWordClick`,
  `TestAnnotationsInTextAndImage`, `TestNotesSaveAcrossCloseAndSplit`,
  `TestMarksFollowTheirWordsIntoANewBuild`,
  `TestNativePageContinuity`, `TestNativeHighlightKeepsCleanPage`,
  `TestSixelScrollAndDragSelection`, `TestAgentReadsAnswersAndChecksThePage`,
  `TestAgentBatchIsAllOrNothing` and `TestAskMarksAPartWithADragOrTwoClicks`
  (`tui/screens/pdfview`), `TestConnectedAgentAnswersOnThePDFTheUserReads`,
  `TestReaderPicturesShowHowTextDocumentsDraw`, `TestPDFFileTreeJourneyOpensReadOnlyPageTab`,
  `TestPDFFileGraphicsFollowTheTerminal` (`tui/viewmodel`) and the engine,
  range source and fuzz tests in `tui/pdfdoc`.
- `TestFilterMapsPaperAndInkToTheTheme`, `TestAnalysisChoosesHowAPictureAdapts`,
  `TestBackdropKeepsWhiteInsideTheSubject` (`tui/recolor`),
  `TestFitAdaptsPicturesMadeForPaper`, `TestMermaidAdaptsAuthorColorsToADarkPage`,
  `TestTypstAdaptsToADarkPage` (`tui/imagepreview`),
  `TestSettledViewKeepsItsPicturesOnLargeCells` (`tui/screens/pdfview`),
  `TestTypingInADrawingKeepsItsLastPicture`, `TestFastTypingDrawsOnlyTheNewestSource`,
  `TestUnfinishedFormulaWaitsForAPauseBeforeItsError` (`tui/screens/markdownlive`).
- `TestNotebookTreeJourneyEditsCellsThroughTheEditor`,
  `TestNotebookRunsACellOnTheCoreKernel` (`tui/viewmodel`),
  `TestEventsBecomeOutputs` (`tui/screens/notebookview`).
- `TestHTMLBlocksShowWhatGitHubShows`, `TestCaretInAnHTMLBlockEditsEachLineInPlace`,
  `TestInlineHTMLMarkupShowsOnlyOnTheEditedLine`, `TestHTMLInRepliesReadsLikeTheDocument`,
  `TestHTMLImagesDrawCenteredAtTheirSize`, `TestHTMLFitsNarrowPanes` and
  `TestArrowsReachEveryLineOfAnHTMLBlock` (`tui/screens/markdownlive`).
- `TestLiveRightToLeft`, `TestLiveRightToLeftTable` (`tui/screens/markdownlive`),
  `TestMarkdownLiveFind`, `TestLargeMarkdownFileOpensEditsAndSaves`
  (`tui/viewmodel`), `TestLiveViewScrollsThroughALargeDocument`
  (`tui/largetext`).
- Product journeys in `tui/viewmodel/rich_content_test.go` and
  `TestSymbolDocumentationShowsEmbeddedImages`.
- Loader, camera and renderer tests in `tui/scene3d`; pane, input and frame
  tests in `tui/screens/sceneview`; model tab journeys in
  `tui/viewmodel/model_files_test.go` and `tui/viewmodel/model_reload_test.go`.
