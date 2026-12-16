package markdownview

import (
	"crude/tui/chatprojection"
	"crude/tui/ui"
)

// Document is one immutable rendering of a source revision at one width.
type Document struct {
	// Drawing holds an SVG's immutable pixels, separate from its status rows.
	Drawing  *ui.Picture
	Refining bool // an initial drawing while full resolution is prepared
	Rows     []chatprojection.MessageRow
	Height   int // painted rows
	Revision uint64
	Width    int
}
