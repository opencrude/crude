package fileicons

// The controls that Crude RTL draws, in the layout of BAR_BASE in
// scripts/build_rtl_font.py: scrollbar thumbs with round ends, a horizontal
// track in the middle of the thumb, the line of a meter, the gap between two panels,
// and the corners of a filled row.
const (
	crudeBar     rune = 0x10E000
	crudeBarLast      = crudeBar + 27
)

// ScrollTrack is the horizontal track.
const ScrollTrack = crudeBar + 16

// MeterCell is one half of the line of a meter below a logo. The line has round
// ends and the width of the logo.
func MeterCell(half int) rune { return crudeBar + 17 + rune(half) }

// ScrollThumb returns the glyph of cell pos in a thumb of length cells. A thick
// thumb is under the pointer.
func ScrollThumb(horizontal, thick bool, pos, length int) rune {
	part := rune(1) // the middle
	switch {
	case length == 1:
		part = 3
	case pos == 0:
		part = 0
	case pos == length-1:
		part = 2
	}
	if thick {
		part += 4
	}
	if horizontal {
		part += 8
	}
	return crudeBar + part
}

// The gap between two panels above each other, in the color of the frame on the
// fill of the panels. Its start and its end round the corners of both panels.
const (
	GapStart = crudeBar + 19 + iota
	GapMiddle
	GapEnd
)

// RowCorner is the glyph for an end of a filled row, in the color around it on its
// fill. It rounds the top corner, the bottom one, or both.
func RowCorner(right, top, bottom bool) rune {
	part := rune(0)
	switch {
	case !bottom:
		part = 1
	case !top:
		part = 2
	}
	if right {
		part += 3
	}
	return crudeBar + 22 + part
}
