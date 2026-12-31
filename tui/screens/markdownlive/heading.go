package markdownlive

import (
	"context"
	"fmt"
	"image"
	"image/color"
	imagedraw "image/draw"
	"slices"
	"strings"
	"sync"

	"github.com/go-fonts/dejavu/dejavusansmonobold"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"crude/assets"
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

// A heading uses two physical rows but only one line of selectable text.
// Both halves share the same logical cells and the same bidi map.
type headingLine struct {
	pic, reverse *ui.Picture
	missing      []headingGlyph
	scale        int // hundredths of the ordinary column advance
	lower        bool
	size         uint8 // OSC 66 fraction of two rows, in fifteenths; zero for images
}

// A terminal may know a grapheme (e.g. CJK or emoji) that the bundled
// faces lack. Keep that glyph as text without shrinking the whole heading.
type headingGlyph struct {
	col, width int
	text       string
}

// SetHeadings resolves the preference against this shell's measured OSC 66
// support. Explicit choices never silently switch to another scaling method.
func (v *View) SetHeadings(choice string, sized bool) {
	choice = headingMode(choice, sized)
	if v.headings != choice {
		v.headings = choice
		// Only Markdown headings use this setting.
		if v.syntax != Markdown {
			return
		}
		v.dropLayouts()
		v.RevealCaret()
	}
}

func headingMode(choice string, sized bool) string {
	switch choice {
	case setting.MarkdownHeadingsText, setting.MarkdownHeadingsGraphics:
	case setting.MarkdownHeadingsTerminal:
		if !sized {
			choice = setting.MarkdownHeadingsText
		}
	default:
		choice = setting.MarkdownHeadingsGraphics
		if sized {
			choice = setting.MarkdownHeadingsTerminal
		}
	}
	return choice
}

// headingRows lays out a heading. align ("center" or "right") places each
// row before its glyphs are drawn, so a large heading moves as one picture.
// source tells that the row shows the heading's own marks.
func (c *layoutCtx) headingRows(items []item, spec wrapSpec, level int, ink cell.Color, align string, source bool) []row {
	if c.typst || level < 1 || level > 6 || len(items) == 0 {
		return wrap(items, spec)
	}
	sized := c.headings == setting.MarkdownHeadingsTerminal
	if c.headings == setting.MarkdownHeadingsText || !sized && (!c.graphics || ink.Type != cell.ColorTrueColor) {
		// Every heading has the size of the text here, so its Markdown marks
		// show the level.
		if mark := strings.Repeat("#", level) + " "; !source && cellsWidth(spec.first)+len(mark) < spec.width/2 {
			spec.first = decor(slices.Clone(spec.first), mark, style{fg: c.pal.muted})
			spec.cont = pad(slices.Clone(spec.cont), len(mark), cellsBg(spec.cont))
		}
		return wrap(items, spec)
	}
	if c.height < 2 {
		return wrap(items, spec)
	}
	for _, it := range items {
		if it.c.pic != nil || it.c.loading {
			return wrap(items, spec)
		}
	}
	scale := [...]int{200, 175, 155, 140, 125, 110}[level-1]
	columns := min(c.width, 297) * 100 / scale
	if sized {
		// Fractions change glyph size, not the terminal's two-cell advance.
		columns = c.width / 2
	}
	if columns < max(cellsWidth(spec.first), cellsWidth(spec.cont))+4 {
		return wrap(items, spec)
	}
	spec.width = columns
	spec.pixels = true
	rows := wrap(items, spec)
	alignRows(rows, cellsWidth(spec.cont), align, columns)
	out := make([]row, 0, 2*len(rows))
	for _, r := range rows {
		if sized {
			size := [...]uint8{15, 14, 13, 12, 10, 9}[level-1]
			r.heading = &headingLine{size: size, scale: 200}
			out = append(out, r)
			r.heading = &headingLine{size: size, scale: 200, lower: true}
			r.stops = false
			out = append(out, r)
			continue
		}
		var glyphs strings.Builder
		if len(r.segs) == 0 {
			for _, ch := range r.cells {
				glyphs.WriteString(ch.text)
			}
		} else {
			// Use exactly the same visual order, joins and mirrors as cell paint.
			for _, b := range r.segs[0].line.Blocks() {
				switch {
				case b.Unit < 0:
					glyphs.WriteByte(' ')
				case b.Display != "":
					glyphs.WriteString(b.Display)
				default:
					glyphs.WriteString(b.Source)
				}
			}
		}
		text := strings.TrimRight(glyphs.String(), " ")
		cols := (rendering.VisibleWidth(text)*scale + 99) / 100
		if cols == 0 || cols > c.width {
			out = append(out, r)
			continue
		}
		got := c.picture(pictureRequest{kind: kindHeading, source: text, maxCols: cols, maxRows: 2, scale: scale, ink: ink, paper: c.pal.bg, cursor: c.pal.cursor, display: c.reader != nil})
		if !got.pending && got.picture == nil {
			out = append(out, r)
			continue
		}
		// Reserve height before the worker returns so the following paragraphs
		// never move under a click as the font loads.
		r.heading = &headingLine{pic: got.picture, reverse: got.reverse, missing: got.missing, scale: scale}
		out = append(out, r)
		r.heading = &headingLine{pic: got.picture, reverse: got.reverse, missing: got.missing, scale: scale, lower: true}
		r.stops = false
		out = append(out, r)
	}
	return out
}

// paintSizedText leaves real graphemes and their reserved cells in the
// composed surface. The writer can check both rows after clipping and
// overlays, and never needs to interpret escape sequences in document text.
func (v *View) paintSizedText(buf *surface.CellBuffer, x, y int, r *row, base, lo, hi int32) {
	paint := func(c vcell, col int, text string) {
		w := int(c.width)
		if w == 0 || col < 0 || 2*(col+w) > v.width {
			return
		}
		left := x + 2*col
		fg, bg := c.fg, v.pal.bg
		if match, found := v.matchFill(base, &c); found {
			fg, bg = cell.ContrastInk(match), match
		} else if c.stop() && base+c.src < hi && base+c.end > lo {
			fg, bg = v.pal.selFg, v.pal.selBg
		}
		start := 0
		if !r.heading.lower {
			g := cell.NewClusterCell(bidi.TerminalText(text), w, fg, bg, c.attr)
			g.TextSize = r.heading.size
			if c.link != "" {
				g.Link = v.cellLink(c.link)
			}
			buf.Set(left, y, g)
			start = w
		}
		fill := cell.BlankCell(bg)
		fill.TextSize = cell.TextFill
		for i := start; i < 2*w; i++ {
			buf.Set(left+i, y, fill)
		}
	}
	if len(r.segs) > 0 {
		for _, b := range r.segs[0].line.Blocks() {
			if b.Unit < 0 {
				continue
			}
			text := b.Display
			if text == "" {
				text = b.Source
			}
			paint(r.cells[b.Unit], b.Visual, text)
		}
		return
	}
	col := 0
	for _, ch := range r.cells {
		paint(ch, col, ch.text)
		col += int(ch.width)
	}
}

var headingFonts = sync.OnceValues(func() (*opentype.Font, *opentype.Font) {
	data, _ := assets.Desktop.ReadFile("fonts/CrudeRTL-Bold.ttf")
	primary, _ := opentype.Parse(data)
	fallback, _ := opentype.Parse(dejavusansmonobold.TTF)
	return primary, fallback
})

// HeadingCache shares native heading glyphs across files, cells and replies.
type HeadingCache struct {
	entries *imagepreview.Cache[pictureResult]
}

// NewHeadingCache starts an empty, workspace-local heading cache.
func NewHeadingCache() *HeadingCache {
	return &HeadingCache{imagepreview.NewCache(8<<20, pictureBytes)}
}

// Close drops the glyphs and cancels pending requests.
func (c *HeadingCache) Close() { c.entries.Close() }

func (c *HeadingCache) heading(ctx context.Context, g ui.ImageGraphics, r pictureRequest) pictureResult {
	key := fmt.Sprintf("%d/%d/%d/", g.Protocol, g.CellWidth, g.CellHeight) + r.key()
	result, _ := c.entries.Load(ctx, key, func(ctx context.Context) (pictureResult, error) {
		return drawHeading(ctx, g, r), ctx.Err()
	})
	return result
}

// drawHeading runs only on a picture worker. Faces have mutable glyph caches
// so workers share the parsed font but never a face.
func drawHeading(ctx context.Context, g ui.ImageGraphics, req pictureRequest) pictureResult {
	w, h := req.maxCols*g.CellWidth, 2*g.CellHeight
	if w <= 0 || h <= 0 || w > 4096 || h > 512 || ctx.Err() != nil {
		return pictureResult{}
	}
	primary, fallback := headingFonts()
	if primary == nil || fallback == nil {
		return pictureResult{}
	}
	advance := float64(g.CellWidth*req.scale) / 100
	opts := &opentype.FaceOptions{DPI: 72, Size: min(advance/0.602, float64(h)*0.84)}
	face, err := opentype.NewFace(primary, opts)
	if err != nil {
		return pictureResult{}
	}
	defer face.Close()
	alt, err := opentype.NewFace(fallback, opts)
	if err != nil {
		return pictureResult{}
	}
	defer alt.Close()
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	ink := req.ink
	d := font.Drawer{Dst: canvas, Src: image.NewUniform(color.NRGBA{R: ink.R, G: ink.G, B: ink.B, A: 255})}
	m := alt.Metrics()
	baseline := (fixed.I(h) + m.Ascent - m.Descent) / 2
	var missing []headingGlyph
	col := 0
clusters:
	for text := req.source; text != ""; {
		cluster, width := rendering.FirstGrapheme(text)
		if len(cluster) == 0 || ctx.Err() != nil {
			return pictureResult{}
		}
		text = text[len(cluster):]
		cluster = bidi.TerminalText(cluster)
		d.Face = face
		for _, ch := range cluster {
			if _, ok := face.GlyphAdvance(ch); !ok {
				if _, ok = alt.GlyphAdvance(ch); !ok {
					missing = append(missing, headingGlyph{col: col * req.scale / 100, width: width, text: cluster})
					col += width
					continue clusters
				}
				d.Face = alt
			}
		}
		// Align every cluster to the same boundaries as hit testing, without
		// accumulating rounding error on fractional heading scales.
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(float64(col) * advance * 64), Y: baseline}
		d.DrawString(cluster)
		col += width
	}
	resource, _ := imagepreview.TerminalResource(canvas, g.Protocol)
	pic := ui.NewPicture(req.maxCols, 2, canvas, resource)
	if !g.Native(pic) {
		return pictureResult{}
	}
	if req.display {
		return pictureResult{picture: pic, missing: missing}
	}
	// Native placeholders encode the image ID in the foreground. Prepare
	// the reverse-video atlas once, not a new bitmap per move or blink.
	uniform := func(c cell.Color) image.Image {
		return image.NewUniform(color.NRGBA{R: c.R, G: c.G, B: c.B, A: 255})
	}
	inverse := image.NewNRGBA(canvas.Bounds())
	imagedraw.Draw(inverse, inverse.Bounds(), uniform(req.cursor), image.Point{}, imagedraw.Src)
	imagedraw.DrawMask(inverse, inverse.Bounds(), uniform(req.paper), image.Point{}, canvas, image.Point{}, imagedraw.Over)
	res, _ := imagepreview.TerminalResource(inverse, g.Protocol)
	return pictureResult{picture: pic, reverse: ui.NewPicture(req.maxCols, 2, inverse, res), missing: missing}
}

// paintRasterCursor replaces exactly the cells of the current glyph in both
// rows. Missing glyphs and end-of-line blanks use the ordinary text cursor.
func (v *View) paintRasterCursor(buf *surface.CellBuffer, x, y int, r *row, col int) bool {
	h := r.heading
	if h == nil || !v.graphics.Native(h.pic.Visible()) {
		return false
	}
	reverse := h.reverse.Visible()
	if !v.graphics.Native(reverse) {
		return false
	}
	left := r.visualCol(col)
	for _, missing := range h.missing {
		if missing.col == left {
			return false
		}
	}
	start := 0
	for _, c := range r.cells {
		if start == col && c.stop() {
			right := (r.unscaledCol(col) + int(c.width)) * h.scale / 100

			for dy := range 2 {
				for j := left; j < min(right, h.pic.Cols); j++ {
					cur := buf.Get(x+j-left, y+dy)
					reverse.PaintCell(buf, x+j-left, y+dy, j, dy, cur.BG, cur.Link)
				}
			}
			v.placed = append(v.placed, reverse)
			return true
		}
		start += int(c.width)
	}
	return false
}

// Selections and links keep the original image coordinates.
func (v *View) paintHeading(buf *surface.CellBuffer, x, y int, r *row, pic *ui.Picture, base, lo, hi int32) {
	h := r.heading
	k := 0
	if h.lower {
		k = 1
	}
	pic.PaintRow(buf, x, y, k, pic.Cols, true, v.pal.bg)
	if len(v.placed) == 0 || v.placed[len(v.placed)-1] != pic {
		v.placed = append(v.placed, pic)
	}
	col := 0
	for _, c := range r.cells {
		selected := c.stop() && base+c.src < hi && base+c.end > lo
		match, found := v.matchFill(base, &c)
		if found && cell.ContrastRatio(c.fg, match) < 3 {
			// The picture keeps its ink, which can be the accent itself.
			match = v.pal.selBg
		}
		if selected || found || c.link != "" {
			start := r.unscaledCol(col)
			left := start * h.scale / 100
			right := (start + int(c.width)) * h.scale / 100
			for j := left; j < min(right, h.pic.Cols); j++ {
				current := buf.Get(x+j, y)
				if found {
					current.BG = match
				} else if selected {
					current.BG = v.pal.selBg
				}
				if c.link != "" {
					current.Link = v.cellLink(c.link)
				}
				buf.Set(x+j, y, current)
			}
		}
		col += int(c.width)
	}
	if !h.lower {
		for _, glyph := range h.missing {
			old := buf.Get(x+glyph.col, y)
			g := cell.NewClusterCell(glyph.text, glyph.width, v.pal.fg, old.BG, cell.AttrBold)
			g.Link = old.Link
			buf.Set(x+glyph.col, y, g)
		}
	}
}
