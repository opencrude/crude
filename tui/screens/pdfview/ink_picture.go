package pdfview

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// A terminal with pictures shows the ink palette as one drawing: round bars,
// line icons and wax crayons instead of glyphs. The drawing is a function of
// inkLook. A worker makes it, and a look that was drawn before is ready at
// once. Until the first one is ready, only the background shows.

// inkLook is everything that the drawing shows.
type inkLook struct {
	dock         inkDock
	cellW, cellH int
	protocol     tea.ImageProtocol

	tool, shape inkTool
	color, size int
	open        inkPart
	undo, redo  bool
	// hovered and focused are indexes of controls, or -1.
	hovered, focused int

	behind, box, edge, ink, muted, lit, accent cell.Color
	inks                                       [theme.InkCount]cell.Color
}

// inkPictures keeps the drawings of the palette. shown is the one on screen.
type inkPictures struct {
	drawn            map[inkLook]*tilePixels
	shown            *tilePixels
	shownDock        inkDock
	drawing, failed  bool
	hovered, focused int // control index plus one, or 0
}

// maxInkPictures are the looks to keep. The pointer over the bar makes one for
// each control.
const maxInkPictures = 48

type inkPictureResult struct {
	look   inkLook
	pixels *tilePixels
}

// notePointer remembers the control under the pointer and the one with the
// keys, for the next drawing.
func (s *Screen) notePointer(c *inkControl, ctx ui.PaintContext) {
	p := &s.ink.pictures
	for i, other := range s.ink.controls {
		if other != c {
			continue
		}
		for _, at := range []struct {
			index *int
			on    bool
		}{{&p.hovered, ctx.Hovered && !c.disabled}, {&p.focused, ctx.Focused}} {
			if at.on {
				*at.index = i + 1
			} else if *at.index == i+1 {
				*at.index = 0
			}
		}
	}
}

func (s *Screen) inkLook() inkLook {
	k, color := &s.ink, s.tokens.Color
	look := inkLook{dock: k.dock, cellW: s.cellWidth, cellH: s.cellHeight, protocol: s.graphics,
		tool: k.tool, shape: k.shape, color: k.color, size: k.size, open: k.open,
		undo: s.notes != nil && len(s.notes.undo) > 0, redo: s.notes != nil && len(s.notes.redo) > 0,
		hovered: k.pictures.hovered - 1, focused: k.pictures.focused - 1,
		behind: color(ui.ColorBg), box: color(ui.ColorPopupBg), edge: color(ui.ColorBorder), ink: color(ui.ColorFg),
		muted: color(ui.ColorMuted), lit: color(ui.ColorHover), accent: color(ui.ColorAccent)}
	for i := range look.inks {
		look.inks[i] = s.inkColor(i)
	}
	return look
}

// paintInkPicture paints the part of the palette's drawing in part. It is
// false when the terminal shows no pictures, so that the glyphs show.
func (s *Screen) paintInkPicture(buf *surface.CellBuffer, ox, oy int, part ui.Rect) bool {
	p := &s.ink.pictures
	if !s.native() || p.failed || s.renderer == nil {
		return false
	}
	look := s.inkLook()
	if ready := p.drawn[look]; ready != nil {
		p.shown, p.shownDock = ready, look.dock
	} else if !p.drawing {
		p.drawing = true
		svg, ctx, post, doc := s.inkSVG(look), s.renderer.ctx, s.post, s.doc
		go func() { post(Msg{owner: s, doc: doc, palette: drawInkPicture(ctx, look, svg)}) }()
	}
	if p.shown == nil || p.shownDock != look.dock {
		return true // the first drawing at this place is on its way
	}
	at := part
	at.X, at.Y = part.X-look.dock.rect.X, part.Y-look.dock.rect.Y
	pagePicture{placement: s.placement(p.shown), markers: p.shown.markers, at: image.Pt(part.X, part.Y),
		source: image.Rect(at.X, at.Y, at.X+at.W, at.Y+at.H)}.paint(buf, ox, oy, look.behind)
	return true
}

// applyInkPicture keeps a drawing. The next paint shows it, or asks for
// another one when the palette changed in the meantime.
func (s *Screen) applyInkPicture(r *inkPictureResult) {
	p := &s.ink.pictures
	p.drawing = false
	switch {
	case r.pixels == nil:
		p.failed = true
	case len(p.drawn) >= maxInkPictures || p.drawn == nil:
		p.drawn = map[inkLook]*tilePixels{r.look: r.pixels}
	default:
		p.drawn[r.look] = r.pixels
	}
}

// inkPlacement is the drawing that the last paint used, or false.
func (s *Screen) inkPlacement() (tea.ImagePlacement, bool) {
	p := &s.ink.pictures
	if s.ink.dock.rect.Empty() || p.shown == nil || p.shownDock != s.ink.dock {
		return tea.ImagePlacement{}, false
	}
	return s.placement(p.shown), true
}

func drawInkPicture(ctx context.Context, look inkLook, svg string) *inkPictureResult {
	out := &inkPictureResult{look: look}
	cells := image.Pt(look.dock.rect.W, look.dock.rect.H)
	size := image.Pt(cells.X*look.cellW, cells.Y*look.cellH)
	art := imagepreview.Artwork{SVG: svg, W: float64(size.X), H: float64(size.Y)}
	drawn, err := art.Draw(ctx, size, image.Rectangle{Max: size})
	if err != nil {
		return out
	}
	resource, _ := imagepreview.TerminalResource(drawn, look.protocol)
	if resource == nil {
		return out
	}
	out.pixels = &tilePixels{image: resource, pixels: &image.RGBA{Rect: image.Rectangle{Max: size}}, stride: cells.X, markers: rendering.NewImagePlaceholders(resource.ID(), cells.X, cells.Y)}
	return out
}

// inkIcons are line drawings on a grid of 24 units.
var inkIcons = map[string]string{
	"pen":     `<g transform="rotate(45 12 12)"><path d="M9.2 3.6a1.6 1.6 0 0 1 1.6-1.6h2.4a1.6 1.6 0 0 1 1.6 1.6V17L12 22.4 9.2 17z"/><path d="M9.2 6.6h5.6"/></g>`,
	"marker":  `<g transform="rotate(45 12 12)"><path d="M8 3.4A1.4 1.4 0 0 1 9.4 2h5.2A1.4 1.4 0 0 1 16 3.4V12l-2 3.2h-4L8 12z"/><path d="M8 9h8"/><path d="M10 15.2V20l4-2.2v-2.6"/></g>`,
	"line":    `<path d="M5 19L19 5"/>`,
	"arrow":   `<path d="M5.5 18.5L18 6M9.5 5.5h9v9"/>`,
	"box":     `<rect x="4" y="5.5" width="16" height="13" rx="2"/>`,
	"ellipse": `<ellipse cx="12" cy="12" rx="8.5" ry="7"/>`,
	"eraser":  `<g transform="rotate(45 12 11)"><rect x="7.5" y="2.5" width="9" height="16.5" rx="2"/><path d="M7.5 12.5h9"/></g><path d="M11 21h9"/>`,
	"undo":    `<path d="M8 4.5L3.5 9 8 13.5M3.5 9h11a5.25 5.25 0 0 1 0 10.5H9"/>`,
	"redo":    `<path d="M16 4.5L20.5 9 16 13.5M20.5 9h-11a5.25 5.25 0 0 0 0 10.5H15"/>`,
	"ask":     `<path d="M5.5 4h13A2.5 2.5 0 0 1 21 6.5v7.5a2.5 2.5 0 0 1-2.5 2.5H12L7 20.5v-4H5.5A2.5 2.5 0 0 1 3 14V6.5A2.5 2.5 0 0 1 5.5 4z"/><path d="M8 8.5h8M8 12h5"/>`,
	"close":   `<path d="M6 6l12 12M18 6L6 18"/>`,
}

var (
	inkToolIcons    = [inkTools]string{inkPen: "pen", inkMarker: "marker", inkLine: "line", inkArrow: "arrow", inkBox: "box", inkEllipse: "ellipse", inkEraser: "eraser"}
	inkCommandIcons = [...]string{inkUndo: "undo", inkRedo: "redo", inkAsk: "ask", inkClose: "close"}
)

// inkSVG draws a look for the places that the controls have now.
func (s *Screen) inkSVG(look inkLook) string {
	d, cw, ch := look.dock, float64(look.cellW), float64(look.cellH)
	w, h := float64(d.rect.W)*cw, float64(d.rect.H)*ch
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %g %g"><path fill="%s" d="M0 0h%gv%gH0z"/>`, w, h, hexColor(look.behind), w, h)
	for _, bar := range []ui.Rect{d.options, d.bar} {
		if bar.Empty() {
			continue
		}
		top, bottom := inkBar(bar.Y-d.rect.Y, bar.H, ch)
		fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="%s" stroke="%s"/>`,
			float64(bar.X-d.rect.X)*cw+.5, top+.5, float64(bar.W)*cw-1, bottom-top-1, min((bottom-top)/2, .75*ch), hexColor(look.box), hexColor(look.edge))
	}
	// The space between two groups has a line.
	last := ui.Rect{}
	for _, c := range s.ink.inOrder() {
		r := c.Bounds()
		if r.Y == last.Y && r.X > last.X+last.W {
			top, bottom := inkBar(r.Y-d.rect.Y, r.H, ch)
			fmt.Fprintf(&b, `<path d="M%.2f %.2fV%.2f" stroke="%s"/>`, (float64(last.X+last.W+r.X)/2-float64(d.rect.X))*cw,
				top+.28*(bottom-top), bottom-.28*(bottom-top), hexColor(look.edge))
		}
		last = r
	}
	for i, c := range s.ink.controls {
		if r := c.Bounds(); !r.Empty() {
			look.control(&b, c, i, r)
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

// inkBar is the first and last pixel row of a bar in h rows from row y. A tall
// bar leaves half a row above it for the crayon in use.
func inkBar(y, h int, ch float64) (top, bottom float64) {
	top, bottom = float64(y)*ch, float64(y+h)*ch
	if h > 1 {
		top += .5 * ch
		bottom -= .12 * ch
	}
	return top, bottom
}

// inOrder has the placed controls from left to right, bar by bar.
func (k *inkState) inOrder() (out []*inkControl) {
	for _, c := range k.controls {
		if !c.Bounds().Empty() {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *inkControl) int {
		p, q := a.Bounds(), b.Bounds()
		return cmp.Or(p.Y-q.Y, p.X-q.X)
	})
	return out
}

// control draws one control in its place r.
func (l *inkLook) control(b *strings.Builder, c *inkControl, index int, r ui.Rect) {
	cw, ch := float64(l.cellW), float64(l.cellH)
	x, w := float64(r.X-l.dock.rect.X)*cw, float64(r.W)*cw
	top, bottom := inkBar(r.Y-l.dock.rect.Y, r.H, ch)
	cx, cy := x+w/2, (top+bottom)/2
	size := min(.74*w, 1.4*ch)
	if r.H == 1 {
		size = min(.8*w, .84*ch)
	}
	// plate is the round field behind a control.
	plate := func(fill, line string) {
		pw, ph := min(w-.1*cw, size*1.55), min(bottom-top-.24*ch, size*1.42)
		if r.H == 1 {
			ph = bottom - top
		}
		fmt.Fprintf(b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f" fill="%s" stroke="%s" stroke-width="%.2f"/>`,
			cx-pw/2, cy-ph/2, pw, ph, .3*ph, fill, line, .1*ch)
	}
	icon := func(name string, color cell.Color) {
		fmt.Fprintf(b, `<g transform="translate(%.2f %.2f) scale(%.4f)" fill="none" stroke="%s" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">%s</g>`,
			cx-size/2, cy-size/2, size/24, hexColor(color), inkIcons[name])
	}
	color := l.inks[l.color]
	selected := c.part == partTool && c.index == int(l.tool) || c.part == partShapes && inkShape(l.tool)
	disabled := c.part == partCommand && (c.index == inkUndo && !l.undo || c.index == inkRedo && !l.redo)
	opened := l.open != partNone && c.part == l.open
	focus := "none"
	if index == l.focused {
		focus = hexColor(l.accent)
	}
	crayon := c.part == partColor && r.H > 1
	switch {
	case selected && l.tool == inkEraser:
		plate(hexColor(l.ink), focus)
		color = l.ink
	case selected:
		plate(hexColor(color), focus)
	case crayon && index != l.focused:
	case index == l.hovered || opened:
		plate(hexColor(l.lit), focus)
	case focus != "none":
		plate("none", focus)
	}
	tint := l.ink
	switch {
	case selected:
		tint = cell.ContrastColor(color)
	case disabled:
		tint = l.muted.Blend(l.box, .45)
	}
	switch c.part {
	case partTool:
		icon(inkToolIcons[c.index], tint)
	case partShapes:
		icon(inkToolIcons[l.shape], tint)
	case partCommand:
		icon(inkCommandIcons[c.index], tint)
	case partColors:
		l.dot(b, cx, cy, .36*size, color, true)
	case partColor:
		if !crayon {
			l.dot(b, cx, cy, .36*size, l.inks[c.index], c.index == l.color)
			return
		}
		tip := top + .62*ch
		switch {
		case c.index == l.color:
			tip = float64(r.Y-l.dock.rect.Y)*ch + .1*ch
		case index == l.hovered:
			tip = top + .2*ch
		}
		l.crayon(b, cx, tip, bottom-1, min(.56*w, .95*ch), l.inks[c.index])
	case partSize, partSizes:
		at := c.index
		if c.part == partSizes {
			at = l.size
		}
		if c.part == partSize && at != l.size {
			color = l.muted
		}
		// A short stroke of the pen in the hand, as thick as it writes.
		a := .42 * size
		fmt.Fprintf(b, `<path d="M%.2f %.2fc%.2f %.2f %.2f %.2f %.2f %.2f" fill="none" stroke="%s" stroke-width="%.2f" stroke-linecap="round"/>`,
			cx-a, cy+.3*a, .5*a, -1.7*a, 1.1*a, 1.5*a, 2*a, -.5*a, hexColor(color), [3]float64{.1, .2, .36}[at]*ch*min(1, size/ch))
	}
}

// dot is a color as a round spot, with a ring when it is the one in use.
func (l *inkLook) dot(b *strings.Builder, cx, cy, radius float64, color cell.Color, ring bool) {
	fmt.Fprintf(b, `<circle cx="%.2f" cy="%.2f" r="%.2f" fill="%s"/>`, cx, cy, radius, hexColor(color))
	if ring {
		fmt.Fprintf(b, `<circle cx="%.2f" cy="%.2f" r="%.2f" fill="none" stroke="%s" stroke-width="%.2f"/>`,
			cx, cy, 1.34*radius, hexColor(l.ink), max(1, .13*radius))
	}
}

// crayon is a wax crayon that stands in the bar: a round tip, shoulders and
// the paper around it with a band, lit from the left.
func (l *inkLook) crayon(b *strings.Builder, cx, top, bottom, w float64, color cell.Color) {
	left, right, neck, shoulder := cx-w/2, cx+w/2, top+.62*w, top+.86*w
	paper := color.Blend(l.box, .32)
	fmt.Fprintf(b, `<path fill="%s" d="M%.2f %.2fL%.2f %.2fQ%.2f %.2f %.2f %.2fL%.2f %.2fV%.2fH%.2fz"/>`, hexColor(color),
		left+.12*w, neck, cx-.17*w, top+.1*w, cx, top-.08*w, cx+.17*w, top+.1*w, right-.12*w, neck, shoulder+.2*w, left+.12*w)
	fmt.Fprintf(b, `<path fill="%s" d="M%.2f %.2fV%.2fa%.2f %.2f 0 0 1 %.2f %.2fH%.2fa%.2f %.2f 0 0 1 %.2f %.2fV%.2fz"/>`, hexColor(paper),
		left, bottom, shoulder+.1*w, .1*w, .1*w, .1*w, -.1*w, right-.1*w, .1*w, .1*w, .1*w, .1*w, bottom)
	if band := shoulder + .22*w; band+.2*w < bottom {
		fmt.Fprintf(b, `<path fill="%s" d="M%.2f %.2fh%.2fv%.2fh%.2fz"/>`, hexColor(color), left, band, w, max(1, .12*w), -w)
	}
	fmt.Fprintf(b, `<path fill="#fff" fill-opacity=".2" d="M%.2f %.2fh%.2fV%.2fh%.2fz"/>`, left+.12*w, shoulder+.02*w, max(1, .16*w), bottom, -max(1, .16*w))
}

func hexColor(c cell.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }
