package compositor

import (
	"slices"
	"unicode/utf8"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/surface"

	uv "github.com/charmbracelet/ultraviolet"
)

// PresentSurface finalizes the frame without constructing ANSI. The drawable
// borrows the completed grid until the next BeginFrame/Resize; Bubble Tea
// snapshots it synchronously before allowing another Update. CurrentSurface
// reuses that same frame during presentation coalescing.
func (c *Compositor) PresentSurface() uv.Surface {
	c.finishFrame()
	return c.CurrentSurface()
}

// CurrentBuffer has the cells of CurrentSurface. Read only.
func (c *Compositor) CurrentBuffer() *surface.CellBuffer { return c.front }

func (c *Compositor) CurrentSurface() uv.Surface {
	if cap(c.direct.row) < c.width {
		c.direct.row = make([]uv.Cell, c.width)
	}
	return cellSurface{buffer: c.front, previous: c.back, base: c.direct.base,
		row: c.direct.row[:c.width], token: uv.SnapshotToken{Owner: &c.direct.owner, Generation: c.direct.generation}}
}

type directCells struct {
	row        []uv.Cell
	owner      uv.SnapshotOwner
	generation uint64
	// base names the generation whose cells the back buffer still holds, or
	// zero once BeginFrame or Resize changed them.
	base uint64
}

type cellSurface struct {
	buffer *surface.CellBuffer
	// previous holds generation base, the publication before token.
	previous *surface.CellBuffer
	base     uint64
	row      []uv.Cell
	token    uv.SnapshotToken
}

func (s cellSurface) SnapshotToken() uv.SnapshotToken { return s.token }

// Only producer snapshots opt into complete-row writes. A general uv.Screen
// may track per-cell damage, so exposing Line/Buffer is not enough to opt in.
type cellRowScreen interface {
	SetCellRow(y int, row []uv.Cell)
}

func (s cellSurface) Bounds() uv.Rectangle {
	return uv.Rect(0, 0, s.buffer.Width(), s.buffer.Height())
}

// Draw preserves the producer's measured width rather than asking a parser to
// infer it again. UV creates continuation cells atomically from the primary.
func (s cellSurface) Draw(dst uv.Screen, area uv.Rectangle) {
	clip := area.Intersect(dst.Bounds())
	rows, rowOK := dst.(cellRowScreen)
	rowOK = rowOK && area.Min.X == 0 && clip.Min.X == 0 &&
		clip.Max.X == s.buffer.Width() && clip.Max.X == dst.Bounds().Max.X &&
		len(s.row) == s.buffer.Width()
	var conv directConverter
	var out uv.Cell
	for y := clip.Min.Y; y < clip.Max.Y && y-area.Min.Y < s.buffer.Height(); y++ {
		row := s.buffer.Row(y - area.Min.Y)
		// A complete, well-formed row can replace old graphemes atomically.
		// Malformed or cropped rows retain UV's individual SetCell semantics.
		if rowOK && completeCellRow(row) {
			conv.row(s.row, row)
			rows.SetCellRow(y, s.row)
			continue
		}
		for x := clip.Min.X; x < clip.Max.X && x-area.Min.X < len(row); x++ {
			c := inkedCell(row, x-area.Min.X)
			if c.Width == 0 {
				continue
			}
			out = uv.Cell{Content: terminalText(&c), Width: int(c.Width), Style: conv.style(c), Link: directLink(c.Link)}
			dst.SetCell(x, y, &out)
		}
	}
}

// DrawSince converts only rows that differ from the previous publication.
// The renderer names the generation it holds; anything other than exactly
// this surface's base, a full-width row screen or complete changed rows is
// refused so the renderer redraws the whole snapshot.
func (s cellSurface) DrawSince(dst uv.Screen, area uv.Rectangle, held uv.SnapshotToken) bool {
	if s.previous == nil || s.base == 0 || held.Owner != s.token.Owner || held.Generation != s.base {
		return false
	}
	rows, ok := dst.(cellRowScreen)
	w, h := s.buffer.Width(), s.buffer.Height()
	if !ok || area != uv.Rect(0, 0, w, h) || dst.Bounds() != area || len(s.row) != w ||
		s.previous.Width() != w || s.previous.Height() != h {
		return false
	}
	var conv directConverter
	for y := range h {
		row := s.buffer.Row(y)
		if slices.Equal(row, s.previous.Row(y)) {
			continue
		}
		if !completeCellRow(row) {
			return false
		}
		conv.row(s.row, row)
		rows.SetCellRow(y, s.row)
	}
	return true
}

// directConverter turns producer cells into UV cells, reusing the last style
// conversion across runs of equal colors and attributes.
type directConverter struct {
	previous  cell.Cell
	converted uv.Style
	valid     bool
}

func (d *directConverter) style(c cell.Cell) uv.Style {
	if !d.valid || c.FG != d.previous.FG || c.BG != d.previous.BG || c.Attr != d.previous.Attr || c.TextSize != d.previous.TextSize {
		d.converted = directStyle(c)
		d.previous, d.valid = c, true
	}
	return d.converted
}

// row converts one complete, well-formed source row into out.
func (d *directConverter) row(out []uv.Cell, row []cell.Cell) {
	for x := 0; x < len(row); {
		c := inkedCell(row, x)
		out[x] = uv.Cell{Content: terminalText(&c), Width: int(c.Width), Style: d.style(c), Link: directLink(c.Link)}
		if c.Width == 1 {
			// Filled backgrounds often occupy most of a row. Convert the
			// run once, then bulk-copy UV values rather than reconstructing
			// the same large cell at every column.
			end := x + 1
			for end < len(row) && row[end] == c {
				end++
			}
			for n := 1; n < end-x; n *= 2 {
				copy(out[x+n:end], out[x:x+n])
			}
			x = end
			continue
		}
		end := x + int(c.Width)
		for x++; x < end; x++ {
			out[x] = uv.Cell{}
		}
	}
}

// inkedCell is the cell at x with the ink a terminal needs for it. The font
// draws most icons into the blank cell after them, and a terminal paints that
// part in the color of the blank cell, dimmed as that cell is.
func inkedCell(row []cell.Cell, x int) cell.Cell {
	c := row[x]
	if x > 0 && (c.Content == "" || c.Content == " ") && (c.Char == ' ' || c.Char == 0) && isIconRune(row[x-1].Char) {
		c.FG = row[x-1].FG
		c.Attr = c.Attr&^cell.AttrDim | row[x-1].Attr&cell.AttrDim
	}
	return c
}

// isIconRune reports a glyph of the private areas, where the icon fonts are.
func isIconRune(r rune) bool { return r >= 0xe000 && r < 0xf900 || r >= 0xf0000 }

func completeCellRow(row []cell.Cell) bool {
	for x := 0; x < len(row); {
		width := int(row[x].Width)
		if width == 0 || x+width > len(row) {
			return false
		}
		end := x + width
		for x++; x < end; x++ {
			if row[x].Width != 0 {
				return false
			}
		}
	}
	return true
}

// terminalText is the text the terminal receives for a cell. A cell of an
// arranged right-to-left line already shows its joined glyph in visual
// order; its joining and direction controls stay in the cell for copying but
// never reach the terminal (bidi.TerminalText).
func terminalText(c *cell.Cell) string {
	if c.Content == "" {
		return runeText(c.Char)
	}
	if c.Bidi.Arranged() {
		return bidi.TerminalText(c.Content)
	}
	return c.Content
}

// Static ASCII strings avoid allocating on rune-only border/space cells.
const asciiCells = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"

func runeText(r rune) string {
	if r == 0 {
		return " "
	}
	if r >= ' ' && r <= '~' {
		return asciiCells[r-' ' : r-' '+1]
	}
	var buf [utf8.UTFMax]byte
	n := utf8.EncodeRune(buf[:], r)
	return string(buf[:n])
}

func directColor(c cell.Color) uv.Color {
	switch c.Type {
	case cell.ColorPalette:
		return uv.IndexedColor(c.Palette)
	case cell.ColorTrueColor:
		return uv.RGBColor(c.R, c.G, c.B)
	default:
		return 0
	}
}

func directStyle(c cell.Cell) uv.Style {
	s := uv.Style{Fg: directColor(c.FG), Bg: directColor(c.BG), TextSize: c.TextSize}
	// Terminal video changes every RGB cell, but usually has no attributes.
	// Do not walk the attribute mapping for every pixel in that common case.
	if c.Attr == 0 {
		return s
	}
	// These fixed bit positions are exhaustively checked against parsed ANSI
	// for all 512 source combinations. Keep the conversion scalar: it is run
	// for every newly colored terminal cell, not just styled text runs.
	a := c.Attr
	s.Attrs = uint8(a&cell.AttrBold) |
		uint8((a&(cell.AttrItalic|cell.AttrReverse))<<1) |
		uint8((a&cell.AttrDim)>>5) |
		uint8((a&cell.AttrBlink)>>2) |
		uint8((a&cell.AttrStrikethrough)<<4)
	if c.Attr&cell.AttrUnderline != 0 {
		s.Underline = uv.UnderlineSingle
	}
	if c.Attr&cell.AttrUndercurl != 0 {
		s.Underline = uv.UnderlineCurly
	}
	if c.Attr&cell.AttrUnderlineDotted != 0 {
		s.Underline = uv.UnderlineDotted
	}
	return s
}

func directLink(link *cell.Link) uv.Link {
	if link == nil || link.File() {
		return uv.Link{}
	}
	return uv.Link{URL: link.Target(), Params: link.Params()}
}
