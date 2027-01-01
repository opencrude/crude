package viewmodel

import (
	"context"
	"crude/assets"
	"crude/tui/screens/launcher"
	_ "embed"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/imagepreview"
	"crude/tui/recolor"
	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/pdfview"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// Every surface that shows text shows the images it names through one
// pipeline (imagepreview), one reading policy and one cache: the chat, the
// Markdown and SVG previews and the editor's documentation readers. An image
// is embedded in the document or a local file; Crude never fetches a remote
// image to show it. See docs/reference/rich-content.md.

const (
	pictureCacheBytes = 64 << 20
	// Editor popovers keep room for their text: at most four pictures of
	// at most six rows each.
	readerPictureRows  = 6
	readerPictureCount = 4
	chatPictureRows    = 24
	previewPictureRows = 32
)

// picturesReadyMsg reports pictures that a worker finished preparing for
// surfaces that render on the UI goroutine.
type picturesReadyMsg struct {
	posted     *atomic.Bool
	generation uint64
	graph      bool
	bands      bool
	corners    bool
	emptyPane  bool
}

// pictureState is the shared picture cache and the sources built on it. A
// new generation (workspace, theme or terminal graphics) gives every surface
// new sources, so each draws its pictures again.
type pictureState struct {
	sources      *imagepreview.Sources
	headings     *markdownlive.HeadingCache
	files        *picturePaths
	pdfs         *pdfview.Library
	cache        *imagepreview.Cache[cachedPicture]
	ctx          context.Context
	cancel       context.CancelFunc
	generation   uint64
	drawn        pictureLook
	chat         *chatPictures
	stopNotices  context.CancelFunc
	previews     map[pictureFolder]*documentPictures
	live         map[pictureFolder]*livePictures
	graphReady   func()
	bandsReady   func()
	graphKeys    map[gitpanel.GraphRow]string
	cornersReady func()
	cornerKeys   map[cornerImage]string
	emptyKey     string
	brandKey     string
	emptyReady   func()
}

// pictureLook also tracks whether document previews may resolve imports.
type pictureLook struct {
	headings  string
	documents string // setting.DocumentColors
	sized     bool
	trusted   bool
	theme     *theme.Theme
	graphics  ui.ImageGraphics
}

type pictureFolder struct {
	base     string
	external bool
	imports  bool
}

// cachedPicture is a picture with the memory it keeps: its pixels, the PNG
// a Kitty terminal draws, and its cell preview and placeholders.
type cachedPicture struct {
	markdownview.Drawing
	bytes    int64
	baseline int // a formula's baseline row
}

func cachedPictureBytes(c cachedPicture) int64 { return c.bytes }

// resetPictures starts a new cache for the workspace: work for the old one
// stops and its pictures are dropped.
func (m *App) resetPictures() {
	m.stopPictures()
	p := &m.images.pictures
	p.pdfs = pdfview.NewLibrary()
	p.sources = imagepreview.NewSources()
	if write := p.sources.RenderWriter(); write != nil {
		m.runDetachedAsyncCmd(func() tea.Msg { write(); return nil })
	}
	p.headings = markdownlive.NewHeadingCache()
	p.cache = imagepreview.NewCache(pictureCacheBytes, cachedPictureBytes)
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.drawn = pictureLook{}
	m.refreshPictures()
}

// stopPictures ends all picture work at shutdown.
func (m *App) stopPictures() {
	p := &m.images.pictures
	if p.sources != nil {
		p.sources.Close()
	}
	if p.headings != nil {
		p.headings.Close()
	}
	if p.pdfs != nil {
		p.pdfs.Close()
	}
	if p.chat != nil {
		p.stopNotices()
		p.chat.markdown.Close()
	}
	if p.cache != nil {
		p.cache.Close()
	}
	if p.cancel != nil {
		p.cancel()
	}
}

// refreshPictures gives every surface new sources when the theme or the
// terminal's graphics changed how pictures look.
func (m *App) refreshPictures() {
	p := &m.images.pictures
	look := pictureLook{theme: m.Theme, graphics: m.terminalGraphics(), headings: m.editor.settings.MarkdownHeadingsOrDefault(),
		documents: m.editor.settings.DocumentColorsOrDefault(), sized: m.terminals.textSizing}
	look.trusted = m.ws != nil && m.ws.AnalysisSettings().Trusted()
	if p.cache == nil || p.chat != nil && look == p.drawn {
		return
	}
	if p.chat != nil {
		p.stopNotices()
		p.chat.markdown.Close()
	}
	// Heading choice and OSC 66 support affect text layout, not the
	// document's image, math or diagram provider. In particular a late
	// sizing reply must not invalidate an already rendered hidden tab.
	old := p.drawn
	old.headings, old.sized = look.headings, look.sized
	if old != look || p.files == nil {
		p.previews, p.live = nil, nil
		p.files = &picturePaths{paths: make(map[string]bool)}
	}
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	p.drawn = look
	p.generation++
	generation, bus := p.generation, m.eventBus
	ctx, cancel := context.WithCancel(p.ctx)
	p.stopNotices = cancel
	// One unconsumed wake per surface and generation. Results themselves
	// stay in their caches. Rearm before consuming, not after rendering.
	notice := func(msg picturesReadyMsg) func() {
		msg.posted = new(atomic.Bool)
		msg.generation = generation
		return func() {
			if bus != nil && msg.posted.CompareAndSwap(false, true) && !bus.SendContext(ctx, msg) {
				msg.posted.Store(false)
			}
		}
	}
	p.emptyKey, p.brandKey = "", ""
	p.emptyReady = notice(picturesReadyMsg{emptyPane: true})
	p.graphKeys = nil
	if m.git.panel != nil {
		var graphs gitpanel.GraphPictures = p
		if m.terminals.images.fewColors {
			graphs = nil // a picture has colors that the text beside it has not
		}
		m.git.panel.SetGraphPictures(graphs)
	}
	p.graphReady = notice(picturesReadyMsg{graph: true})
	p.bandsReady = notice(picturesReadyMsg{bands: true})
	p.cornersReady = notice(picturesReadyMsg{corners: true})
	source := m.newLivePictures(m.pictureOptions(chatPictureRows), m.pictureFiles("", false))
	p.chat = &chatPictures{markdown: markdownlive.NewReadPictures(source, look.headings, look.sized, notice(picturesReadyMsg{}))}
	for _, page := range m.settings.pages {
		switch page.Model().Page() {
		case settingsui.PageSkills, settingsui.PageMCP:
			page.SetCatalogPictures(p.chat)
		}
	}
	if m.subPaneProjections != nil {
		m.subPaneProjections.SetPictures(p.chat)
	}
	if completion := m.lsp.completion; completion != nil && completion.screen != nil {
		completion.screen.SetPictures(p.chat)
		m.markCompletionDirty(completion)
	}
	m.forceFrame()
}

// applyPicturesReady renders again what waited for pictures.
func (m *App) applyPicturesReady(msg picturesReadyMsg) {
	if msg.posted != nil {
		msg.posted.Store(false)
	}
	if msg.generation != m.images.pictures.generation {
		return
	}
	if msg.emptyPane {
		if m.launcher.screen != nil {
			m.rootHost.MarkComponentPaint(m.launcher.screen.ID())
		}
		if layout := m.panes.layout; layout != nil {
			for _, g := range layout.groups {
				m.rootHost.MarkComponentPaint(g.empty.ID())
			}
		}
		return
	}
	if msg.bands {
		if m.panes.layout == nil {
			return
		}
		for group := range m.panes.layout.groups {
			tab := m.Win.GroupActiveTab(group)
			if tab == nil {
				continue
			}
			view := m.git.reviews[tab.ID]
			if view == nil {
				continue
			}
			id := view.screen.DocumentID()
			if host := m.hostOf(id); host != nil {
				host.MarkComponentPaint(id)
			}
		}
		return
	}
	if msg.graph {
		if m.gitLogVisible() {
			if host := m.hostOf(gitpanel.HistoryID); host != nil {
				host.MarkComponentPaint(gitpanel.HistoryID)
			}
		}
		return
	}
	if msg.corners {
		if m.rootHost != nil && m.activity.bar != nil {
			m.rootHost.MarkComponentPaint(m.activity.bar.ID())
		}
		return
	}
	repaint := m.images.pictures.chat != nil && m.images.pictures.chat.markdown.TakeRepaint()
	for _, page := range m.settings.pages {
		if page.CatalogPicturesReady() {
			m.markSettingsChanged(page)
		}
	}
	changed := m.subPaneProjections != nil && m.subPaneProjections.PicturesReady()
	if completion := m.lsp.completion; completion != nil && completion.screen != nil && (completion.screen.PicturesReady() || repaint) {
		m.markCompletionDirty(completion)
	}
	if (changed || repaint) && m.rootHost != nil {
		m.rootHost.MarkPaint()
	}
}

//go:embed puzzled_agent.svg
var puzzledAgentSVG []byte

const emptyPictureRows = 4

// The illustration is decoration, never a cell preview. Prepare it only for
// a visible split with spare room and a confirmed native graphics protocol.
func (m *App) emptyPanePicture(body ui.Rect) *ui.Picture {
	if body.W < 12 || body.H < 2*emptyPictureRows+6 {
		return nil
	}
	return m.artPicture(&m.images.pictures.emptyKey, "empty-pane", puzzledAgentSVG, emptyPictureRows)
}

// brandPicture is the application icon beside its name on the start page.
func (m *App) brandPicture() *ui.Picture {
	return m.artPicture(&m.images.pictures.brandKey, "brand", assets.IconSVG, launcher.BrandRows)
}

// brandRoom is the width of the icon in cells, or 0 in a terminal without
// pictures: the drawing is as wide as it is high.
func (m *App) brandRoom() int {
	graphics := m.images.pictures.drawn.graphics
	if graphics.Protocol == tea.ImageNone || graphics.CellWidth <= 0 {
		return 0
	}
	return (launcher.BrandRows*graphics.CellHeight + graphics.CellWidth - 1) / graphics.CellWidth
}

// artPicture is a drawing of Crude itself in the height of rows, or nil while a
// worker draws it and in a terminal that shows no pictures. key keeps the name
// of the drawing for the current theme and terminal.
func (m *App) artPicture(key *string, name string, svg []byte, rows int) *ui.Picture {
	p := &m.images.pictures
	if p.cache == nil || p.drawn.graphics.Protocol == tea.ImageNone {
		return nil
	}
	if *key != "" {
		if entry, ok, _ := p.cache.Lookup(*key); ok {
			return entry.Picture
		}
	}
	options := m.pictureOptions(rows)
	options.MaxCols, options.Fill = 3*rows, true
	// The bundled drawing has the colors of the theme or its own.
	options.Ink, options.Page = m.Theme.Colors.Accent, recolor.Theme{}
	*key = name + ":" + options.Key()
	p.cache.Start(*key, func(ctx context.Context) (cachedPicture, error) {
		return fitPicture(ctx, svg, options)
	}, p.emptyReady)
	return nil
}

// BandPicture prepares a viewport strip through the same bounded
// workers and workspace cache as history graphs and document illustrations.
func (p *pictureState) BandPicture(strip gitdiff.BandStrip, prefetch bool) *ui.Picture {
	if p.cache == nil {
		return nil
	}
	if entry, ok, _ := p.cache.Lookup(strip.Key()); ok {
		return entry.Picture
	}
	notify := p.bandsReady
	if prefetch {
		notify = nil
	}
	p.cache.Start(strip.Key(), func(ctx context.Context) (cachedPicture, error) {
		canvas, err := strip.Draw(ctx)
		if err != nil {
			return cachedPicture{}, err
		}
		// Supply a ready-to-draw tile. Publishing a new, unquantized
		// image first would blank the gutter for a frame on Sixel.
		var resource *tea.TerminalImage
		var encoded int
		if strip.Graphics.Protocol == tea.ImageSixel {
			resource, err = tea.NewSixelTile(ctx, canvas)
			if err != nil {
				return cachedPicture{}, err
			}
			encoded = canvas.Rect.Dx()*canvas.Rect.Dy() + 4*256
		} else {
			resource, encoded = imagepreview.TerminalResource(canvas, strip.Graphics.Protocol)
		}
		return cachedPicture{Picture: ui.NewPicture(strip.Cols, strip.Rows, canvas, resource), bytes: int64(cap(canvas.Pix) + encoded + strip.Cols*strip.Rows*64)}, nil
	}, notify)
	// A speculative draw can finish between Lookup and Start, before it
	// acquires a visible consumer to wake.
	if !prefetch {
		if entry, ok, _ := p.cache.Lookup(strip.Key()); ok {
			return entry.Picture
		}
	}
	return nil
}

// GraphPicture shares the document cache and its bounded worker queue.
// Cache keys describe geometry and palette, never repository data or selection.
func (p *pictureState) GraphPicture(row gitpanel.GraphRow) *ui.Picture {
	if p.cache == nil {
		return nil
	}
	key := p.graphKeys[row]
	if key == "" {
		if p.graphKeys == nil || len(p.graphKeys) >= 256 {
			p.graphKeys = make(map[gitpanel.GraphRow]string)
		}
		key = fmt.Sprintf("graph:%#v", row)
		p.graphKeys[row] = key
	}
	if entry, ok, _ := p.cache.Lookup(key); ok {
		return entry.Picture
	}
	p.cache.Start(key, func(ctx context.Context) (cachedPicture, error) {
		canvas, err := row.Draw(ctx)
		if err != nil {
			return cachedPicture{}, err
		}
		resource, encoded := imagepreview.TerminalResource(canvas, row.Graphics.Protocol)
		cols := 2 * len(row.Paths)
		drawing := markdownview.Drawing{Picture: ui.NewPicture(cols, 1, canvas, resource)}
		return cachedPicture{Drawing: drawing, bytes: int64(cap(canvas.Pix) + encoded + cols*64)}, nil
	}, p.graphReady)
	return nil
}

// CornerPicture returns one round corner of the shell's panels, or nil while
// it is not ready and in a terminal without pictures.
func (p *pictureState) CornerPicture(spec cornerImage) *ui.Picture {
	if p.cache == nil || spec.graphics.Protocol == tea.ImageNone {
		return nil
	}
	key := p.cornerKeys[spec]
	if key == "" {
		if p.cornerKeys == nil || len(p.cornerKeys) >= 64 {
			p.cornerKeys = make(map[cornerImage]string)
		}
		key = fmt.Sprintf("corner:%v", spec)
		p.cornerKeys[spec] = key
	}
	if entry, ok, _ := p.cache.Lookup(key); ok {
		return entry.Picture
	}
	p.cache.Start(key, func(context.Context) (cachedPicture, error) {
		canvas, err := spec.draw()
		if err != nil {
			return cachedPicture{}, err
		}
		resource, encoded := imagepreview.TerminalResource(canvas, spec.graphics.Protocol)
		return cachedPicture{Picture: ui.NewPicture(1, 1, canvas, resource), bytes: int64(cap(canvas.Pix) + encoded + 64)}, nil
	}, p.cornersReady)
	return nil
}

// terminalGraphics is how the terminal draws pictures now.
func (m *App) terminalGraphics() ui.ImageGraphics {
	state := m.terminals.images
	return ui.ImageGraphics{Protocol: state.protocol(), CellWidth: state.cellWidth, CellHeight: state.cellHeight}
}

// pictureOptions fits pictures to the terminal and the theme, at most rows
// rows tall. A dark background selects an SVG's dark color scheme, and its
// currentColor is the text color. Unless the user keeps document colors,
// pictures made for white paper adapt to the theme's page.
func (m *App) pictureOptions(rows int) imagepreview.FitOptions {
	graphics := m.terminalGraphics()
	options := imagepreview.FitOptions{Sources: m.images.pictures.sources, MaxRows: rows, Protocol: graphics.Protocol, CellWidth: graphics.CellWidth, CellHeight: graphics.CellHeight}
	if th := m.Theme; th != nil {
		if th.Colors.Bg != nil {
			r, g, b, _ := th.Colors.Bg.RGBA()
			options.Dark = 299*r+587*g+114*b < 1000*0x8000
		}
		options.Ink = th.Colors.Fg
		if m.editor.settings.DocumentColorsOrDefault() == setting.DocumentColorsTheme {
			options.Page = recolor.NewTheme(th.Colors.Bg, th.Colors.Fg)
		}
	}
	return options
}

// pictureFiles is the reading policy for one document: base is its folder,
// where relative paths start; external lets it read images under base when
// the document is outside the workspace.
func (m *App) pictureFiles(base string, external bool) pictureFiles {
	files, _ := m.ws.(shellport.ClientFiles)
	return pictureFiles{tracked: m.images.pictures.files, files: files, root: m.ws.RootPath(), base: base, external: external}
}

// readerPictures prepares the pictures of one editor popover on the worker
// that renders it.
func (m *App) readerPictures(ctx context.Context) *documentPictures {
	p := &m.images.pictures
	if p.cache == nil {
		return nil
	}
	return &documentPictures{ctx: ctx, cache: p.cache, options: m.pictureOptions(readerPictureRows), files: m.pictureFiles("", false), limit: readerPictureCount}
}

// previewPictures prepares the pictures of a Markdown or SVG preview. It
// returns the same source until pictures change, so the preview renders
// again only then.
func (m *App) previewPictures(file string) markdownview.Pictures {
	p := &m.images.pictures
	if p.cache == nil || m.ws == nil {
		return nil
	}
	self := strings.ReplaceAll(file, `\`, "/")
	folder := pictureFolder{base: path.Dir(self), external: !clientPathWithinRoot(m.ws.RootPath(), self)}
	if source := p.previews[folder]; source != nil {
		return source
	}
	if p.previews == nil {
		p.previews = make(map[pictureFolder]*documentPictures)
	}
	source := &documentPictures{ctx: p.ctx, cache: p.cache, options: m.pictureOptions(previewPictureRows), files: m.pictureFiles(folder.base, folder.external)}
	p.previews[folder] = source
	return source
}

// pictureFiles reads the image files a document names.
type pictureFiles struct {
	tracked  *picturePaths
	files    shellport.ClientFiles // nil reads this computer's files
	root     string                // the workspace: its images are always readable
	base     string                // the document's folder; relative paths start here
	external bool                  // the document is outside the workspace: also read under base
}

var errPictureOutside = errors.New("the image is outside the workspace")

// openRenderedImage uses the same source policy as the thumbnail, then the
// ordinary file window, including its image snapshot, zoom and phone layout.
func (m *App) openRenderedImage(link ui.ImageLink) tea.Cmd {
	if m.Win == nil || m.ws == nil {
		return nil
	}
	kind, target := imagepreview.Classify(link.Destination)
	options := paneFileOptions{picture: true}
	switch kind {
	case imagepreview.SourceFile:
		base := ""
		if link.Document != "" {
			base = path.Dir(link.Document)
		}
		files := m.pictureFiles(base, base != "" && !clientPathWithinRoot(m.ws.RootPath(), link.Document))
		target = files.resolve(target)
		if !files.allows(target) {
			m.Feedback.NotifyFailure("Cannot open this image", errPictureOutside)
			return nil
		}
		if tab := m.attachmentTab(target, m.Win.ActiveGroup()); tab != 0 && isImageTab(m.Win.TabByID(tab)) {
			m.focusAttachmentTab(tab, nil)
			return nil
		}
	case imagepreview.SourceEmbedded:
		options.embedded, target = target, "Embedded image"
	default:
		return nil
	}
	return m.openPaneWindow(target, options)
}

func (f pictureFiles) allows(file string) bool {
	return clientPathWithinRoot(f.root, file) || f.external && f.base != "" && clientPathWithinRoot(f.base, file)
}

// resolve makes a path absolute, against the document's folder or the
// workspace.
func (f pictureFiles) resolve(target string) string {
	slash := strings.ReplaceAll(target, `\`, "/")
	drive := len(slash) > 2 && slash[1] == ':' && slash[2] == '/'
	if !drive && !strings.HasPrefix(slash, "/") {
		start := f.base
		if start == "" {
			start = f.root
		}
		slash = path.Join(strings.ReplaceAll(start, `\`, "/"), slash)
	}
	if f.files != nil {
		return f.files.CanonicalClientPath(slash)
	}
	return filepath.Clean(filepath.FromSlash(slash))
}

func (f pictureFiles) read(ctx context.Context, target string) ([]byte, error) {
	file := f.resolve(target)
	if t := f.tracked; t != nil {
		// Register before opening, including misses: creation after a
		// failed read must also invalidate the destination-to-bytes map.
		t.mu.Lock()
		if len(t.paths) < 1024 {
			t.paths[file] = true
		} else {
			t.full = true
		}
		t.mu.Unlock()
	}
	if !f.allows(file) {
		return nil, errPictureOutside
	}
	return readPaneImage(ctx, f.files, file, !clientPathWithinRoot(f.root, file))
}

type picturePaths struct {
	mu    sync.Mutex
	paths map[string]bool
	full  bool
}

// Invalidate source lookups, including in-flight results, not immutable
// rasters. An unchanged rewrite will find the old content on the next read.
func (m *App) refreshPictureFiles(changed func(string) bool) {
	p := &m.images.pictures
	t := p.files
	if t == nil {
		return
	}
	t.mu.Lock()
	hit := t.full
	for file := range t.paths {
		if changed(file) {
			hit = true
			break
		}
	}
	t.mu.Unlock()
	if hit {
		p.drawn = pictureLook{}
		m.refreshPictures()
		if m.rootHost != nil {
			m.rootHost.MarkLayout()
		}
	}
}

// imageData returns the bytes of an embedded or local image.
func (f pictureFiles) imageData(ctx context.Context, destination string) ([]byte, error) {
	kind, target := imagepreview.Classify(destination)
	switch kind {
	case imagepreview.SourceEmbedded:
		data, _, err := imagepreview.DataURI(target)
		return data, err
	case imagepreview.SourceFile:
		return f.read(ctx, target)
	}
	return nil, errors.New("remote images are not downloaded")
}

func fitPicture(ctx context.Context, data []byte, options imagepreview.FitOptions) (cachedPicture, error) {
	fitted, err := imagepreview.Fit(ctx, data, options)
	if err != nil {
		return cachedPicture{}, err
	}
	return fittedPicture(fitted), nil
}

func fittedPicture(fitted imagepreview.Fitted) cachedPicture {
	// The cell preview keeps two colors per cell; placeholders one string.
	derived := int64(fitted.Cols*fitted.Rows) * 64
	drawing := markdownview.Drawing{Picture: ui.NewPicture(fitted.Cols, fitted.Rows, fitted.Pixels, fitted.Resource),
		Width: fitted.Width, Height: fitted.Height, Missing: fitted.Missing}
	return cachedPicture{Drawing: drawing, bytes: fitted.Bytes() + derived}
}

// pictureKey binds the source bytes and the complete rendering options.
func pictureKey(data []byte, options imagepreview.FitOptions) string {
	return "image:" + imagepreview.ContentKey(data) + "|" + options.Key()
}

func loadPicture(ctx context.Context, cache *imagepreview.Cache[cachedPicture], data []byte, options imagepreview.FitOptions) (string, cachedPicture, error) {
	key := pictureKey(data, options)
	picture, err := cache.Load(ctx, key, func(ctx context.Context) (cachedPicture, error) {
		return fitPicture(ctx, data, options)
	})
	return key, picture, err
}

// documentPictures prepares pictures before it returns: it runs on the
// worker that renders a preview or a popover, never on Update. The cache
// keys an image by its bytes, so an embedded image and a file with the same
// bytes share one picture, and an edited file is drawn again.
type documentPictures struct {
	ctx     context.Context
	cache   *imagepreview.Cache[cachedPicture]
	options imagepreview.FitOptions
	files   pictureFiles
	// limit, when positive, bounds the pictures one document shows.
	limit int
	shown atomic.Int32
}

var _ markdownview.Pictures = (*documentPictures)(nil)

func (d *documentPictures) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	if d == nil || d.limit > 0 && int(d.shown.Load()) >= d.limit {
		return nil, false
	}
	data, err := d.files.imageData(d.ctx, image.Destination)
	if err != nil {
		return nil, false
	}
	options := d.options
	options.MaxCols = maxCols
	_, cached, err := loadPicture(d.ctx, d.cache, data, options)
	if err != nil || cached.Picture == nil {
		return nil, false
	}
	if d.limit > 0 && int(d.shown.Add(1)) > d.limit {
		return nil, false
	}
	return cached.Picture, false
}

// Draw draws a whole SVG document for its file's preview. It draws what it
// can and names the rest.
func (d *documentPictures) Draw(source []byte, maxCols, maxRows int) (markdownview.Drawing, error) {
	_, fitted, err := loadPicture(d.ctx, d.cache, source, d.drawingOptions(maxCols, maxRows))
	if err != nil {
		return markdownview.Drawing{}, err
	}
	// Each zoomable viewport needs an independent placement ID. The pixels
	// and Kitty payload can be shared, but never the placement geometry.
	p := fitted.Picture
	fitted.Picture = ui.NewPicture(p.Cols, p.Rows, p.Pixels, p.Resource.NewPlacementResource())
	return fitted.Drawing, nil
}

func (d *documentPictures) drawingOptions(cols, rows int) imagepreview.FitOptions {
	options := d.options
	options.MaxCols, options.MaxRows, options.Fill, options.Partial = 2*cols, 2*rows, true, true
	return options
}

// QuickDrawing provides an initial whole-document view during a large
// rasterization. A warm full-size picture always wins, without a flash.
func (d *documentPictures) QuickDrawing(source []byte, cols, rows int) (markdownview.Drawing, bool) {
	options := d.drawingOptions(cols, rows)
	if _, ok, _ := d.cache.Lookup(pictureKey(source, options)); ok {
		return markdownview.Drawing{}, false
	}
	w, h := options.CellWidth, options.CellHeight
	if w <= 0 || h <= 0 {
		w, h = 8, 16
	}
	if cols*w <= 384 && rows*h <= 384 {
		return markdownview.Drawing{}, false
	}
	options.MaxCols, options.MaxRows = min(cols, max(1, 320/w)), min(rows, max(1, 320/h))
	quick, err := fitPicture(d.ctx, source, options)
	return quick.Drawing, err == nil
}

// chatPictures shares the document reader with block-based Markdown.
// A fitted image need not stay in two LRUs until every sibling finishes.
type chatPictures struct {
	markdown *markdownlive.ReadPictures
}

// MarkdownPictures returns the shared picture generation for reply layout.
func (c *chatPictures) MarkdownPictures() *markdownlive.ReadPictures { return c.markdown }

var _ chatprojection.PictureSource = (*chatPictures)(nil)

func (c *chatPictures) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	return c.PictureWithLayout(image, maxCols, nil)
}

func (c *chatPictures) PictureWithLayout(image rendering.MarkdownImage, maxCols int, layout *markdownlive.ReadLayout) (*ui.Picture, bool) {
	kind, _ := imagepreview.Classify(image.Destination)
	if kind != imagepreview.SourceEmbedded && kind != imagepreview.SourceFile {
		return nil, false
	}
	return c.markdown.Image(image.Destination, maxCols, chatPictureRows, layout)
}
