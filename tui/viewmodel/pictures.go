package viewmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/screens/markdownview"
	"crude/tui/theme"
	"crude/tui/ui"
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
type picturesReadyMsg struct{ generation uint64 }

// pictureState is the shared picture cache and the sources built on it. A
// new generation (workspace, theme or terminal graphics) gives every surface
// new sources, so each draws its pictures again.
type pictureState struct {
	cache      *imagepreview.Cache[cachedPicture]
	ctx        context.Context
	cancel     context.CancelFunc
	generation uint64
	drawn      pictureLook
	chat       *chatPictures
	previews   map[pictureFolder]*documentPictures
}

// pictureLook is what changes how a picture looks.
type pictureLook struct {
	theme    *theme.Theme
	graphics ui.ImageGraphics
}

type pictureFolder struct {
	base     string
	external bool
}

// cachedPicture is a picture with the memory it keeps: its pixels, the PNG
// a Kitty terminal draws, and its cell preview and placeholders.
type cachedPicture struct {
	markdownview.Drawing
	bytes int64
}

func cachedPictureBytes(c cachedPicture) int64 { return c.bytes }

// resetPictures starts a new cache for the workspace: work for the old one
// stops and its pictures are dropped.
func (m *App) resetPictures() {
	p := &m.images.pictures
	if p.chat != nil {
		p.chat.requests.Close()
	}
	if p.cache != nil {
		p.cache.Close()
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.cache = imagepreview.NewCache[cachedPicture](pictureCacheBytes, cachedPictureBytes)
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.drawn = pictureLook{}
	m.refreshPictures()
}

// stopPictures ends all picture work at shutdown.
func (m *App) stopPictures() {
	p := &m.images.pictures
	if p.chat != nil {
		p.chat.requests.Close()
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
	look := pictureLook{theme: m.Theme, graphics: m.terminalGraphics()}
	if p.cache == nil || p.chat != nil && look == p.drawn {
		return
	}
	if p.chat != nil {
		p.chat.requests.Close()
	}
	p.drawn = look
	p.generation++
	p.previews = nil
	generation, bus := p.generation, m.eventBus
	p.chat = &chatPictures{cache: p.cache, requests: imagepreview.NewCache[string](512<<10, func(key string) int64 { return int64(len(key)) }),
		options: m.pictureOptions(chatPictureRows), files: m.pictureFiles("", false),
		ready: func() {
			if bus != nil {
				bus.Send(picturesReadyMsg{generation: generation})
			}
		}}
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
	if msg.generation != m.images.pictures.generation {
		return
	}
	changed := m.subPaneProjections != nil && m.subPaneProjections.PicturesReady()
	if completion := m.lsp.completion; completion != nil && completion.screen != nil && completion.screen.PicturesReady() {
		m.markCompletionDirty(completion)
	}
	if changed {
		m.forceFrame()
	}
}

// terminalGraphics is how the terminal draws pictures now.
func (m *App) terminalGraphics() ui.ImageGraphics {
	state := m.terminals.images
	return ui.ImageGraphics{Protocol: state.protocol(), CellWidth: state.cellWidth, CellHeight: state.cellHeight}
}

// pictureOptions fits pictures to the terminal and the theme, at most rows
// rows tall. A dark background selects an SVG's dark color scheme, and its
// currentColor is the text color.
func (m *App) pictureOptions(rows int) imagepreview.FitOptions {
	graphics := m.terminalGraphics()
	options := imagepreview.FitOptions{MaxRows: rows, Protocol: graphics.Protocol, CellWidth: graphics.CellWidth, CellHeight: graphics.CellHeight}
	if th := m.Theme; th != nil {
		if th.Colors.Bg != nil {
			r, g, b, _ := th.Colors.Bg.RGBA()
			options.Dark = 299*r+587*g+114*b < 1000*0x8000
		}
		options.Ink = th.Colors.Fg
	}
	return options
}

// pictureFiles is the reading policy for one document: base is its folder,
// where relative paths start; external lets it read images under base when
// the document is outside the workspace.
func (m *App) pictureFiles(base string, external bool) pictureFiles {
	files, _ := m.ws.(shellport.ClientFiles)
	return pictureFiles{files: files, root: m.ws.RootPath(), base: base, external: external}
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
	files    shellport.ClientFiles // nil reads this computer's files
	root     string                // the workspace: its images are always readable
	base     string                // the document's folder; relative paths start here
	external bool                  // the document is outside the workspace: also read under base
}

var errPictureOutside = errors.New("the image is outside the workspace")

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
	switch {
	case clientPathWithinRoot(f.root, file):
		return readPaneImage(ctx, f.files, file, false)
	case f.external && f.base != "" && clientPathWithinRoot(f.base, file):
		return readPaneImage(ctx, f.files, file, true)
	}
	return nil, errPictureOutside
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
	// The cell preview keeps two colors per cell; placeholders one string.
	derived := int64(fitted.Cols*fitted.Rows) * 64
	return cachedPicture{Drawing: markdownview.Drawing{Picture: ui.NewPicture(fitted.Cols, fitted.Rows, fitted.Pixels, fitted.Resource),
		Width: fitted.Width, Height: fitted.Height, Missing: fitted.Missing}, bytes: fitted.Bytes() + derived}, nil
}

// loadPicture prepares the rendering keyed on decoded source identity and
// fit geometry, independent of how each surface obtained those bytes.
func loadPicture(ctx context.Context, cache *imagepreview.Cache[cachedPicture], data []byte, options imagepreview.FitOptions) (string, cachedPicture, error) {
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:]) + "|" + options.Key()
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
	options := d.options
	options.MaxCols, options.MaxRows, options.Fill, options.Partial = maxCols, maxRows, true, true
	_, fitted, err := loadPicture(d.ctx, d.cache, source, options)
	return fitted.Drawing, err
}

// chatPictures prepares pictures for surfaces that render on the UI
// goroutine: the chat and completion documentation. A missing picture starts
// on a worker and is pending; ready asks the owner to render again. A file
// is keyed by its path, so the chat shows it as it was when first shown.
type chatPictures struct {
	cache    *imagepreview.Cache[cachedPicture]
	requests *imagepreview.Cache[string]
	options  imagepreview.FitOptions
	files    pictureFiles
	ready    func()
}

var _ chatprojection.PictureSource = (*chatPictures)(nil)

func (c *chatPictures) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	kind, target := imagepreview.Classify(image.Destination)
	var identity string
	switch kind {
	case imagepreview.SourceEmbedded:
		sum := sha256.Sum256([]byte(target))
		identity = "embedded:" + hex.EncodeToString(sum[:])
	case imagepreview.SourceFile:
		identity = "file:" + c.files.resolve(target)
	default:
		return nil, false
	}
	options := c.options
	options.MaxCols = maxCols
	key := identity + "|" + options.Key()
	if contentKey, ok, err := c.requests.Lookup(key); ok {
		if err != nil {
			return nil, false
		}
		if cached, ready, _ := c.cache.Lookup(contentKey); ready {
			return cached.Picture, false
		}
		// The fitted picture was evicted. Resolve its source again.
		c.requests.Forget(key)
	}
	files, destination := c.files, image.Destination
	c.requests.Start(key, func(ctx context.Context) (string, error) {
		data, err := files.imageData(ctx, destination)
		if err != nil {
			return "", err
		}
		contentKey, _, err := loadPicture(ctx, c.cache, data, options)
		return contentKey, err
	}, c.ready)
	return nil, true
}
