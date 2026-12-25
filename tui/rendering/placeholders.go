package rendering

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi/kitty"
)

// ImagePlaceholders has the texts of all cells of a picture. They lie in one
// string for each row, not in one for each cell: a page of a document has
// thousands of cells.
type ImagePlaceholders struct {
	rows  []string
	ends  []uint32 // where the text of each column ends, without the row's part
	extra []uint8  // the bytes that the row adds to every cell
}

// NewImagePlaceholders returns the texts for cols by rows cells of picture id.
func NewImagePlaceholders(id uint32, cols, rows int) ImagePlaceholders {
	p := ImagePlaceholders{rows: make([]string, rows), ends: make([]uint32, cols), extra: make([]uint8, rows)}
	high := string(kitty.Diacritic(int(id >> 24)))
	fixed := utf8.RuneLen(kitty.Placeholder) + len(high)
	end := 0
	for col := range cols {
		end += fixed + utf8.RuneLen(kitty.Diacritic(col))
		p.ends[col] = uint32(end)
	}
	var text strings.Builder
	for row := range rows {
		down := string(kitty.Diacritic(row))
		p.extra[row] = uint8(len(down))
		text.Reset()
		text.Grow(end + cols*len(down))
		for col := range cols {
			text.WriteRune(kitty.Placeholder)
			text.WriteString(down)
			text.WriteRune(kitty.Diacritic(col))
			text.WriteString(high)
		}
		p.rows[row] = text.String()
	}
	return p
}

// At is the text of a cell, as ImagePlaceholder returns it.
func (p ImagePlaceholders) At(row, col int) string {
	extra, start := int(p.extra[row]), 0
	if col > 0 {
		start = int(p.ends[col-1]) + col*extra
	}
	return p.rows[row][start : int(p.ends[col])+(col+1)*extra]
}

// Empty reports a picture without cells.
func (p ImagePlaceholders) Empty() bool { return len(p.rows) == 0 }

// Bytes is what the texts keep in memory.
func (p ImagePlaceholders) Bytes() int {
	n := cap(p.ends)*4 + cap(p.extra)
	for _, row := range p.rows {
		n += len(row) + 16
	}
	return n
}
