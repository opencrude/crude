package viewmodel

import (
	"context"
	"image/color"
	"path"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/imagepreview"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// livePictures draws the images, formulas, diagrams and Typst parts of a
// live Markdown or Typst view. It runs on the view's workers and shares the
// picture cache with every other surface. One value serves one folder and
// one look: a new theme or new terminal graphics makes a new value, so the
// view draws its pictures again.
type livePictures struct {
	headings              *markdownlive.HeadingCache
	cache                 *imagepreview.Cache[cachedPicture]
	options               imagepreview.FitOptions
	files                 pictureFiles
	graphics              ui.ImageGraphics
	mermaid               imagepreview.MermaidTheme
	imports               *imagepreview.TypstImports
	look                  string // the diagram colors, in cache keys
	background, selection color.Color
}

var _ markdownlive.Pictures = (*livePictures)(nil)

// livePictures returns the picture source of a live Markdown view of file.
// It returns the same value until pictures change.
func (m *App) livePictures(file string) markdownlive.Pictures {
	return m.documentPicturesFor(file, true)
}

// Files, replies and notebooks share drawing policy, but only a trusted
// file provider can add import authority.
func (m *App) newLivePictures(options imagepreview.FitOptions, files pictureFiles) *livePictures {
	p := &m.images.pictures
	source := &livePictures{cache: p.cache, headings: p.headings, options: options, files: files,
		graphics: m.terminalGraphics(), mermaid: m.mermaidTheme(options.Dark)}
	source.look = source.mermaid.Key()
	if m.Theme != nil {
		source.background, source.selection = m.Theme.Colors.Bg, m.Theme.Colors.TextSelection
	}
	return source
}

func (m *App) documentPicturesFor(file string, allowImports bool) markdownlive.Pictures {
	p := &m.images.pictures
	if p.cache == nil || m.ws == nil {
		return nil
	}
	self := strings.ReplaceAll(file, `\`, "/")
	folder := pictureFolder{base: path.Dir(self), external: !clientPathWithinRoot(m.ws.RootPath(), self)}
	folder.imports = allowImports && !folder.external && p.drawn.trusted
	if source := p.live[folder]; source != nil {
		return source
	}
	if p.live == nil {
		p.live = make(map[pictureFolder]*livePictures)
	}
	source := m.newLivePictures(m.pictureOptions(previewPictureRows), m.pictureFiles(folder.base, folder.external))
	root := m.ws.RootPath()
	if folder.external {
		root = folder.base
	}
	source.imports = &imagepreview.TypstImports{
		Scope:  strconv.FormatUint(p.generation, 10) + ":" + strconv.FormatBool(folder.imports) + ":" + folder.base,
		Folder: folderBelow(root, folder.base), PicturesOnly: !folder.imports,
		File: func(ctx context.Context, name string) ([]byte, error) {
			return source.files.read(ctx, path.Join(strings.ReplaceAll(root, `\`, "/"), name))
		},
	}
	if folder.imports {
		if host, ok := m.ws.(interface {
			ReadTypstPackage(context.Context, string) ([]byte, error)
		}); ok {
			source.imports.Package = host.ReadTypstPackage
		}
	}
	p.live[folder] = source
	return source
}

// folderBelow is the path of folder from root, with forward slashes. It is
// empty for the root itself. The caller knows that folder is inside root.
func folderBelow(root, folder string) string {
	root = strings.TrimSuffix(strings.ReplaceAll(root, `\`, "/"), "/")
	folder = path.Clean(strings.ReplaceAll(folder, `\`, "/"))
	if len(folder) <= len(root) {
		return ""
	}
	return strings.Trim(folder[len(root):], "/")
}

// mermaidTheme colors diagrams with the theme: nodes on quiet surfaces,
// labels in the text color and series in the accents.
func (m *App) mermaidTheme(dark bool) imagepreview.MermaidTheme {
	th := m.Theme
	if th == nil {
		return imagepreview.MermaidTheme{Dark: dark}
	}
	c := th.Colors
	accents := []color.Color{c.Accent, c.Accent2, c.Success, c.Warning, c.Error, c.Code.Keyword, c.Code.String, c.Code.Function, c.Code.Type}
	return imagepreview.MermaidTheme{Dark: dark, Text: c.Fg, Line: c.Muted, Primary: c.PopupSubtleBg, Secondary: c.SubPaneBg,
		Tertiary: c.Selection, Background: c.Code.Bg, Accents: slicesNonNil(accents)}
}

func slicesNonNil(colors []color.Color) []color.Color {
	out := colors[:0]
	for _, c := range colors {
		if c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (l *livePictures) Graphics() ui.ImageGraphics { return l.graphics }

func (l *livePictures) HeadingCache() *markdownlive.HeadingCache { return l.headings }

func (l *livePictures) fit(maxCols, maxRows int) imagepreview.FitOptions {
	options := l.options
	options.MaxCols, options.MaxRows = max(1, maxCols), max(1, maxRows)
	return options
}

func (l *livePictures) Image(ctx context.Context, destination string, maxCols, maxRows int) (*ui.Picture, error) {
	data, err := l.files.imageData(ctx, destination)
	if err != nil {
		return nil, err
	}
	_, cached, err := loadPicture(ctx, l.cache, data, l.fit(maxCols, maxRows))
	return cached.Picture, err
}

// Finish small formulas before publishing the cells that replace their text.
// The persistent cache keeps only the original transparent picture.
func (l *livePictures) formula(ctx context.Context, fitted imagepreview.FittedMath, display bool) (cachedPicture, error) {
	var charge int64
	if !display && l.graphics.Protocol == tea.ImageSixel {
		var err error
		fitted.Resource, charge, err = fitted.Resource.WithSixelBackgrounds(ctx, l.background, l.selection)
		if err != nil {
			return cachedPicture{}, err
		}
	}
	picture := fittedPicture(fitted.Fitted)
	picture.bytes += charge
	picture.baseline = fitted.Baseline
	return picture, nil
}

func (l *livePictures) Math(ctx context.Context, tex string, display bool, maxCols, maxRows int) (*ui.Picture, int, error) {
	options := l.fit(maxCols, maxRows)
	kind := "inline"
	load := l.cache.LoadInline
	if display {
		kind = "display"
		load = l.cache.Load
	}
	cached, err := load(ctx, sourceKey("math:"+kind, tex, options), func(ctx context.Context) (cachedPicture, error) {
		fitted, err := imagepreview.FitMath(ctx, tex, imagepreview.MathOptions{Display: display}, options)
		if err != nil {
			return cachedPicture{}, err
		}
		return l.formula(ctx, fitted, display)
	})
	return cached.Picture, cached.baseline, err
}

func (l *livePictures) Typst(ctx context.Context, source, preamble string, display bool, maxCols, maxRows int) (*ui.Picture, int, error) {
	options := l.fit(maxCols, maxRows)
	kind := "typst:inline"
	load := l.cache.LoadInline
	if display {
		kind = "typst:display"
		load = l.cache.Load
	}
	// Scope both caches: a file lookup depends on the folder and watcher
	// generation. Isolated content must never inherit an authorized render.
	key := sourceKey(kind+l.imports.Key()+imagepreview.TextKey(preamble), source, options)
	cached, err := load(ctx, key, func(ctx context.Context) (cachedPicture, error) {
		fitted, err := imagepreview.FitTypst(ctx, source, imagepreview.TypstOptions{Display: display, Preamble: preamble, Imports: l.imports}, options)
		if err != nil || fitted.Pixels == nil {
			return cachedPicture{}, err
		}
		return l.formula(ctx, fitted, display)
	})
	if err != nil && l.imports != nil {
		l.cache.Forget(key)
	}
	return cached.Picture, cached.baseline, err
}

func (l *livePictures) Mermaid(ctx context.Context, source string, maxCols, maxRows int) (*ui.Picture, error) {
	options := l.fit(maxCols, maxRows)
	// Rasterize the vector paths at the display resolution. The diagram's
	// CSS pixels are not terminal pixels, especially on high-DPI displays.
	if l.graphics.CellWidth > 0 && l.graphics.CellHeight > 0 {
		options.Fill = true
		options.MaxCols = min(options.MaxCols, 120)
		options.MaxRows = min(options.MaxRows, 24)
	}
	cached, err := l.cache.Load(ctx, sourceKey("mermaid"+l.look, source, options), func(ctx context.Context) (cachedPicture, error) {
		fitted, err := imagepreview.FitMermaid(ctx, source, l.mermaid, options)
		if err != nil {
			return cachedPicture{}, err
		}
		return fittedPicture(fitted), nil
	})
	return cached.Picture, err
}

// sourceKey keys a picture drawn from text: its kind, which for a diagram
// names its colors, the text and the rendering options.
func sourceKey(kind, source string, options imagepreview.FitOptions) string {
	return kind + ":" + imagepreview.TextKey(source) + "|" + options.Key()
}
