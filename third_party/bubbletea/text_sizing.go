package tea

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// OSC 66 makes a glyph occupy two rows. A write to the lower half would
// skip past the whole glyph. Retire changed glyphs from the top before UV
// writes either row, and restore only complete, unoccluded blocks afterwards.
type scaledRow struct {
	start, end int
	redraw     bool
}

func (s *cursedRenderer) prepareScaledText(enabled, reset bool) bool {
	b := s.cellbuf.RenderBuffer
	h, w := b.Height(), b.Width()
	if reset || len(s.textRows) != h {
		s.textRows = nil
	}
	if !enabled && len(s.textRows) == 0 {
		return false
	}
	if len(s.textRows) != h {
		s.textRows = make([]scaledRow, h)
		reset = true
	}
	touched := func(y int) bool {
		return reset || y >= len(b.Touched) || b.Touched[y] != nil && b.Touched[y].FirstCell >= 0
	}
	active := false
	for y := 0; y+1 < h; y++ {
		row := &s.textRows[y]
		row.redraw = false
		if enabled && !touched(y) && !touched(y+1) {
			active = active || row.end > 0
			continue
		}
		if row.end > 0 {
			left, right := min(w, row.start), min(w, row.end)
			if left < right {
				_, _ = s.scr.WriteString(ansi.SaveCursor + ansi.CursorPosition(left+1, y+1) + ansi.EraseCharacter(right-left) + ansi.RestoreCursor)
				s.scr.InvalidateArea(uv.Rect(left, y, right-left, 2))
				b.TouchLine(left, y, right-left)
				b.TouchLine(left, y+1, right-left)
			}
			*row = scaledRow{}
		}
		if !enabled {
			continue
		}
		for x, c := range b.Lines[y] {
			if c.Style.TextSize == 0 || c.Style.TextSize > 15 {
				continue
			}
			if row.end == 0 {
				row.start = x
			}
			row.end = x + 2*c.Width
			row.redraw = true
			active = true
		}
	}
	if !enabled {
		s.textRows = nil
	}
	return active
}

func (s *cursedRenderer) paintScaledText() {
	var out strings.Builder
	for y, row := range s.textRows {
		if !row.redraw {
			continue
		}
		line, below := s.cellbuf.Lines[y], s.cellbuf.Lines[y+1]
		for x := row.start; x < min(row.end, len(line)); x++ {
			c := line[x]
			n := c.Style.TextSize
			if n == 0 || n > 15 || !completeScaledGlyph(line, below, x, c) {
				continue
			}
			if out.Len() == 0 {
				out.WriteString(ansi.SaveCursor)
			}
			out.WriteString(ansi.CursorPosition(x+1, y+1))
			out.WriteString(ansi.ResetStyle)
			style := uv.ConvertStyle(c.Style, s.profile)
			out.WriteString(style.String())
			out.WriteString("\x1b]66;s=2:w=")
			out.WriteByte(byte('0' + c.Width))
			if n < 15 {
				out.WriteString(":v=2:h=2:d=15:n=")
				out.WriteString(strconv.Itoa(int(n)))
			}
			out.WriteByte(';')
			out.WriteString(c.Content)
			out.WriteByte('\a')
		}
	}
	if out.Len() != 0 {
		out.WriteString(ansi.RestoreCursor)
		_, _ = s.scr.WriteString(out.String())
	}
}

func completeScaledGlyph(line, below uv.Line, x int, c uv.Cell) bool {
	if c.Width < 1 || c.Width > 7 || x+2*c.Width > min(len(line), len(below)) || len(c.Content) == 0 || len(c.Content) > 4096 || !utf8.ValidString(c.Content) || strings.IndexFunc(c.Content, unicode.IsControl) >= 0 {
		return false
	}
	for j := x; j < x+2*c.Width; j++ {
		if below[j].Style.TextSize != 255 || j >= x+c.Width && line[j].Style.TextSize != 255 {
			return false
		}
	}
	return true
}
