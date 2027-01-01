package gitdiff

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// PaintPath writes a file as every list of changes shows it, from column x to
// column end: its icon, its name, then its folder in quiet ink. The folder
// gives way first, and keeps both of its ends. An iconInk replaces the color
// of the icon on a filled row.
func PaintPath(buf *surface.CellBuffer, x, y, end int, tokens *ui.TokenSet, path string, ink, iconInk, muted, fill cell.Color, attr cell.Attrs) {
	name, dir := SplitPath(path)
	x += tokens.PaintFileIcon(buf, x, y, end-x, name, iconInk, fill)
	x = buf.WriteString(x, y, rendering.TruncateVisual(name, max(0, end-x), "…"), ink, fill, attr) + 2
	if dir != "" && x < end {
		buf.WriteString(x, y, rendering.TruncateMiddleVisual(dir, end-x, "…"), muted, fill, 0)
	}
}
