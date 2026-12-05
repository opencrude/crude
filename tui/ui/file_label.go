package ui

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// FileIcon resolves the icon for a known file, not a quoted path or prose.
// The shell's token set retains only a bounded working set of basenames.
func (ts *TokenSet) FileIcon(path string) (string, cell.Color) {
	if ts == nil || !ts.showFileIcons || path == "" {
		return "", cell.NoColor
	}
	name := fileicons.Base(path)
	if name == "" {
		return "", cell.NoColor
	}
	glyph, ok := ts.fileIcons[name]
	if !ok {
		glyph = fileicons.Glyph(name)
		const capacity = 512
		if ts.fileIcons == nil {
			ts.fileIcons = make(map[string]string)
		} else if len(ts.fileIcons) == capacity {
			clear(ts.fileIcons)
		}
		ts.fileIcons[strings.Clone(name)] = glyph
	}
	return glyph, ts.fileIconInk
}

// PaintFileIcon paints a whole icon and its gap. It leaves space for at least
// one label cell and returns the number of cells used. On selected fills the
// caller can supply contrast ink instead of the default icon color.
func (ts *TokenSet) PaintFileIcon(buf *surface.CellBuffer, x, y, width int, path string, ink, bg cell.Color) int {
	glyph, iconInk := ts.FileIcon(path)
	if glyph == "" {
		return 0
	}
	advance := rendering.VisibleWidth(glyph) + 1
	if advance >= width {
		return 0
	}
	if ink.IsDefault() {
		ink = iconInk
	}
	buf.WriteString(x, y, glyph, ink, bg, 0)
	return advance
}
