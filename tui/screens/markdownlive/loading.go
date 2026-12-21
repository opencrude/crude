package markdownlive

import (
	"strings"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// waitingPicture estimates the footprint until the decoder knows the aspect
// ratio. It has no pixels and is never published as a terminal resource.
func waitingPicture(kind pictureKind, source string, room, height int) *ui.Picture {
	w, h := min(255, max(1, room)), max(1, height)
	switch kind {
	case kindImage:
		w = min(w, 48)
		h = min(h, max(2, w/4))
	case kindMermaid:
		w = min(w, 88)
		h = min(h, max(5, min(18, 4+strings.Count(source, "\n")*2)))
	default:
		w = min(w, max(8, min(48, len(source)+2)))
		h = min(h, 3+min(4, strings.Count(source, "\n")))
	}
	return ui.NewPicture(w, h, nil, nil)
}

// Keep inline content readable at first paint, even if an engine is cold.
// The block still tracks the request; it needs no animation to receive it.
func (in *inliner) waitingInline(n *mdsyntax.Node, st style) {
	st.fg = in.c.pal.muted
	if n.Kind == mdsyntax.InlineMath {
		in.source(n.Content.Start, n.Content.End, st)
		return
	}
	in.source(n.Start, n.End, st)
}

// All rows of a block share a crest. The reversible tide is a pure function
// of the shell clock and the object's width: no layout or timers per frame.
func (v *View) paintTide(buf *surface.CellBuffer, x, y, width int, bg cell.Color) {
	v.loading = true
	paintTide(buf, x, y, width, bg, v.tokens, v.frame)
}

func paintTide(buf *surface.CellBuffer, x, y, width int, bg cell.Color, tokens *ui.TokenSet, frame int) {
	var motion ui.TextTideMotion
	center := motion.Advance(frame, width, false)
	ink := tokens.Color(ui.ColorBorder).Blend(tokens.Color(ui.ColorMuted), 0.2)
	for col := range width {
		fg, attr := ui.TextTide(ink, 0, tokens, center, col)
		buf.Set(x+col, y, cell.NewCell('▒', fg, bg, attr))
	}
}
