package viewmodel

import (
	"errors"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
)

// The desktop shell is a frame with islands on it. The header, the navigation
// rail and the footer share the fill of the frame. The sidebar, the main panes
// and the bottom panel stand on it, each with soft corners and a gap of the
// frame around it. A phone gives its whole screen to one page and has no frame.

// framed reports that the shell shows its panels as islands. A terminal with 16
// colors shows the frame and the page alike, so it keeps the lines.
func (m *App) framed() bool { return !m.phoneChrome() && !m.terminals.images.fewColors }

// frameGapWidth is the narrowest shell that spends a column on the gap at its
// right edge. Text needs the column more in a smaller one, and a terminal with a
// gutter has the gap already.
const frameGapWidth = 100

// frameGap is the column of the frame at the right edge of the window. The
// other gaps are the dividers and the rows of rules that a shell always has.
func (m *App) frameGap() int {
	if rail := m.agentRailWidth(); rail > 0 {
		return rail
	}
	if m.framed() && m.width >= frameGapWidth && m.Theme.Spacing.Gutter == 0 {
		return 1
	}
	return 0
}

// paintFrame gives the painted shell its frame. It works from the slots of the
// frame, so no panel knows where it stands, and it changes only the cells of
// the frame: the rules around the islands become their edges.
func (m *App) paintFrame(buf *surface.CellBuffer) {
	if !m.framed() || m.shell == nil {
		return
	}
	tokens := m.rootHost.Tokens()
	p := framePainter{buf: buf, page: tokens.Color(ui.ColorBg), frame: tokens.Color(ui.ColorFrameBg), accent: tokens.Color(ui.ColorAccent), rule: tokens.Color(ui.ColorBorder), steps: tokens.NerdFont()}
	slot := func(id shellSlotID) ui.Rect {
		if s := m.shell.slots[id]; s.active {
			return s.rect
		}
		return ui.Rect{}
	}
	m.images.frame = m.images.frame[:0]
	p.corners = func(corner frameCorner) *ui.Picture {
		return m.cornerPicture(cornerImage{corner: corner, page: p.page, frame: p.frame})
	}
	header, footer, rail := slot(shellHeaderSlot), slot(shellFooterSlot), slot(shellActivitySlot)
	side, main, dock := slot(shellSidebarSlot), slot(shellMainPanesSlot), slot(shellTermDockSlot)
	top, bottom := header.Y+header.H-1, footer.Y
	// The space that a person keeps around the shell is a part of the frame.
	below0 := footer.Y + footer.H
	p.fill(ui.Rect{W: buf.Width(), H: header.Y})
	p.fill(ui.Rect{Y: below0, W: buf.Width(), H: buf.Height() - below0})
	p.fill(ui.Rect{Y: header.Y, W: header.X, H: below0 - header.Y})
	p.fill(ui.Rect{X: header.X + header.W, Y: header.Y, W: buf.Width() - header.X - header.W, H: below0 - header.Y})
	p.fill(ui.Rect{X: header.X, Y: header.Y, W: header.W, H: header.H - 1})
	p.fill(ui.Rect{X: footer.X, Y: footer.Y + 1, W: footer.W, H: footer.H - 1})
	p.fill(rail)
	if !rail.Empty() {
		p.gap(rail.X+rail.W-1, rail.Y, rail.H)
	}
	if !side.Empty() {
		p.gap(side.X+side.W-1, side.Y, side.H)
		side.W--
	}
	if rail := slot(shellAgentRailSlot); !rail.Empty() {
		p.fill(rail)
	} else if m.frameGap() > 0 {
		p.gap(header.X+header.W-1, top+1, bottom-top-1)
	}
	// The rules above and below the panels, and the parts of them that an
	// island covers.
	p.rule0(header.X, top, header.W)
	p.rule0(footer.X, bottom, footer.W)
	islands := []ui.Rect{side, main}
	if panel := slot(shellDetailsSlot); !panel.Empty() && m.details.mount != nil && m.details.mount.form == detailsDock {
		p.gap(panel.X, panel.Y, panel.H)
		panel.X++
		panel.W--
		islands = append(islands, panel)
	}
	if !dock.Empty() {
		// The first row of the bottom panel is its divider: the gap to the
		// panes above it. Crude's own font draws a gap in the middle of the row,
		// so both panels keep some space. Else the panes have half of the row.
		islands[1].H = dock.Y + dock.H - main.Y
		if tokens.CrudeFont() {
			p.between(dock.X, dock.Y, dock.W)
		} else {
			p.edge(ui.Rect{X: dock.X, Y: dock.Y, W: dock.W}, dock.Y, below)
			p.corner(dock.X, dock.Y+1, '▟', insideLeft)
			p.corner(dock.X+dock.W-1, dock.Y+1, '▙', insideRight)
		}
	}
	for _, island := range islands {
		if !island.Empty() {
			p.edge(island, top, above)
			p.edge(island, bottom, below)
		}
	}
}

// cornerPicture is the drawing of a corner for this frame, or nil when the
// terminal shows a step instead.
func (m *App) cornerPicture(spec cornerImage) *ui.Picture {
	spec.graphics = m.terminalGraphics()
	picture := m.images.pictures.CornerPicture(spec)
	if !spec.graphics.Native(picture) {
		return nil
	}
	m.images.frame = append(m.images.frame, spec.graphics.Placement(picture))
	return picture
}

// roundWindows takes the corners off the painted windows. What lies below a
// window shows there, so the corner keeps no color of its own.
func (m *App) roundWindows() {
	if !m.framed() || m.windowManager == nil || m.rootHost == nil || m.rootHost.Tokens().Lines() {
		return
	}
	windows := m.windowManager.StackedWindows()
	for id := range m.images.windowCorners {
		owner, _, box := strings.Cut(id, boxKeySep)
		if (!box || owner != "") && !slices.ContainsFunc(windows, func(w *wm.FloatingWindow) bool { return w.ID == owner }) {
			delete(m.images.windowCorners, id)
		}
	}
	for _, window := range windows {
		content := window.ContentSurface()
		if !window.Visible() || content == nil {
			continue
		}
		_, top := window.Position()
		m.roundEdge(content.Buffer(), window.ID, ui.Rect{W: content.Width(), H: content.Height()}, top, false)
		m.roundBoxes(windowContentHost(window), content.Buffer(), window.ID, top)
	}
}

// roundBoxes rounds the boxes that the components of host drew with the edge of
// a window. window is empty for the shell itself.
func (m *App) roundBoxes(host *ui.Host, buf *surface.CellBuffer, window string, top int) {
	if !m.framed() || host == nil || m.rootHost.Tokens().Lines() {
		return
	}
	boxes := host.RoundBoxes(m.images.boxes[:0])
	m.images.boxes = boxes
	for id := range m.images.windowCorners {
		if owner, control, box := strings.Cut(id, boxKeySep); box && owner == window && !slices.ContainsFunc(boxes, func(b ui.RoundBox) bool { return b.Key() == control }) {
			delete(m.images.windowCorners, id)
		}
	}
	for _, box := range boxes {
		m.roundEdge(buf, window+boxKeySep+box.Key(), box.Rect, top, true)
	}
}

// boxKeySep joins the window and the control of a box in windowCorners.
const boxKeySep = "|"

// roundEdge puts round corners on a box that ui.PaintEdge drew in buf. top is
// the row of the screen where buf starts. A window (box is false) shows what
// lies below it at its corners.
func (m *App) roundEdge(buf *surface.CellBuffer, id string, r ui.Rect, top int, box bool) {
	if r.W < 4 || r.H < 2 {
		return
	}
	if m.images.windowCorners == nil {
		m.images.windowCorners = make(map[string][4]cornerImage)
	}
	corners := m.images.windowCorners[id]
	right, bottom := r.X+r.W-1, r.Y+r.H-1
	for i, at := range [4]struct {
		x, y, next int
		corner     frameCorner
		step       rune
	}{{r.X, r.Y, r.X + 1, insideLeft, '▟'}, {right, r.Y, right - 1, insideRight, '▙'}, {r.X, bottom, r.X + 1, insideBottomLeft, '▜'}, {right, bottom, right - 1, insideBottomRight, '▛'}} {
		c := buf.Get(at.x, at.y)
		switch {
		case ui.IsWindowCorner(c) && !c.BG.IsDefault():
			corners[i] = cornerImage{corner: at.corner, page: c.BG, edge: c.FG, open: at.y == r.Y && buf.Get(at.next, r.Y).Char != ui.WindowEdgeTop}
			if outside := 2*at.x - at.next; box && outside >= 0 && outside < buf.Width() {
				corners[i].frame = buf.Get(outside, at.y).BG // a box stands on the fill of its page
			}
		case corners[i].page.IsDefault() || !c.BG.IsDefault() && !c.BG.Equal(corners[i].frame) || c.Char == 0:
			corners[i] = cornerImage{}
			continue // no window edge stands there
		}
		// A box that did not change keeps its corners, but each frame names the
		// pictures that it shows. A picture has no place in the last row of a
		// terminal: its last band can end below the screen.
		if top+at.y < m.height-1 {
			if picture := m.cornerPicture(corners[i]); picture != nil {
				picture.PaintRow(buf, at.x, at.y, 0, 1, true, cell.NoColor)
				continue
			}
		}
		if m.rootHost.Tokens().NerdFont() {
			buf.Set(at.x, at.y, cell.NewCell(at.step, corners[i].page, corners[i].frame, 0))
		}
	}
	m.images.windowCorners[id] = corners
}

// framePainter paints the frame over the cells of the shell.
type framePainter struct {
	buf                       *surface.CellBuffer
	page, frame, accent, rule cell.Color
	corners                   func(frameCorner) *ui.Picture
	// steps: the font has quarter blocks. Without the icon font a terminal can
	// lack them, and the corners stay square.
	steps bool
}

// fill gives the plain cells of r the fill of the frame. A button that has its
// own fill keeps it.
func (p framePainter) fill(r ui.Rect) {
	for y := r.Y; y < r.Y+r.H; y++ {
		row := p.buf.Row(y)
		for x := max(0, r.X); x < min(r.X+r.W, len(row)); x++ {
			if row[x].BG.Equal(p.page) {
				row[x].BG = p.frame
			}
		}
	}
}

// gap turns the divider in column x into a gap. The pointer brings its line
// back, to show that it moves.
func (p framePainter) gap(x, y, h int) {
	for row := y; row < y+h; row++ {
		c := p.buf.Get(x, row)
		if c.Char != ' ' && c.FG.Equal(p.accent) {
			c.BG = p.frame
			p.buf.Set(x, row, c)
			continue
		}
		p.buf.Set(x, row, cell.BlankCell(p.frame))
	}
}

func (p framePainter) rule0(x, y, w int) {
	for i := range w {
		c := p.buf.Get(x+i, y)
		if ui.IsLineGlyph(c.Char) {
			// Work in progress glows in the gap below the panels.
			glow := p.frame
			if !c.FG.Equal(p.rule) {
				glow = p.frame.Blend(c.FG, .5)
			}
			p.buf.Set(x+i, y, cell.BlankCell(glow))
		}
	}
}

// between paints the gap between two islands above each other in one row, with
// the round corners of both.
func (p framePainter) between(x, y, w int) {
	for i := range w {
		if c := p.buf.Get(x+i, y); ui.IsLineGlyph(c.Char) && c.FG.Equal(p.accent) {
			continue // the pointer is on the divider
		}
		glyph := fileicons.GapMiddle
		switch i {
		case 0:
			glyph = fileicons.GapStart
		case w - 1:
			glyph = fileicons.GapEnd
		}
		p.buf.Set(x+i, y, cell.NewCell(glyph, p.frame, p.page, 0))
	}
}

// frameSide is the side of an island that an edge closes.
type frameSide uint8

const (
	above frameSide = iota
	below
)

// edge paints half a row of the island into the rule on row y and takes a
// quarter of a cell from its corners.
func (p framePainter) edge(island ui.Rect, y int, side frameSide) {
	half, left, right := '▄', '▗', '▖'
	corners := [2]frameCorner{topLeft, topRight}
	if side == below {
		left, right = '▝', '▘'
		corners = [2]frameCorner{bottomLeft, bottomRight}
	}
	for i := range island.W {
		glyph := half
		switch i {
		case 0:
			glyph = left
		case island.W - 1:
			glyph = right
		}
		c := p.buf.Get(island.X+i, y)
		if ui.IsLineGlyph(c.Char) {
			if c.FG.Equal(p.accent) {
				continue // the pointer is on the divider
			}
			c.BG = p.frame
		} else if side == below && c.Char == half {
			c.BG = c.FG // painted by an earlier frame, the colors swapped as below
		}
		if glyph != half && c.BG.Equal(p.frame) {
			corner := corners[0]
			if i > 0 {
				corner = corners[1]
			}
			if picture := p.corners(corner); picture != nil {
				picture.PaintRow(p.buf, island.X+i, y, 0, 1, true, p.frame)
				continue
			}
		}
		if !p.steps {
			glyph = half
		}
		fg, bg := p.page, c.BG
		if side == below && glyph == half {
			fg, bg = bg, fg // the lower half is the frame, the upper one the island
		}
		p.buf.Set(island.X+i, y, cell.NewCell(glyph, fg, bg, 0))
	}
}

// corner takes a quarter from a blank cell in the corner of an island. The
// cell has the fill of the frame when an earlier frame did so: a panel that did
// not change keeps its cells, but each frame names the pictures that it shows.
func (p framePainter) corner(x, y int, glyph rune, corner frameCorner) {
	if c := p.buf.Get(x, y); c.BG.Equal(p.frame) || c.BG.Equal(p.page) && (c.Char == ' ' || c.Char == 0) {
		if picture := p.corners(corner); picture != nil {
			picture.PaintRow(p.buf, x, y, 0, 1, true, p.frame)
			return
		}
		if p.steps {
			p.buf.Set(x, y, cell.NewCell(glyph, p.page, p.frame, 0))
		}
	}
}

// frameCorner is a corner of an island: in half a row of a rule, or inside a
// whole row of the island.
type frameCorner uint8

const (
	topLeft frameCorner = iota
	topRight
	bottomLeft
	bottomRight
	insideLeft
	insideRight
	insideBottomLeft
	insideBottomRight
)

// cornerImage is what the drawing of a corner depends on. A cell can only take
// a square step out of a corner. A terminal that shows pictures gets a curve
// as large as that cell instead.
type cornerImage struct {
	graphics ui.ImageGraphics
	corner   frameCorner
	page     cell.Color
	frame    cell.Color // outside the corner; without a color it is transparent
	edge     cell.Color // the thin line on the rim of a window; none without a color
	open     bool       // the title row of a window has no line above it
}

func (c cornerImage) draw() (*image.NRGBA, error) {
	w, h := c.graphics.CellWidth, c.graphics.CellHeight
	if w <= 0 || h < 2 || w > 128 || h > 256 {
		return nil, errors.New("unsupported cell size")
	}
	page, frame := rendering.CellPixelColor(c.page), rendering.CellPixelColor(c.frame)
	upright, level := page, page
	if !c.edge.IsDefault() {
		a, b := ui.EdgeColors(c.edge, c.page)
		upright, level = rendering.CellPixelColor(a), rendering.CellPixelColor(b)
	}
	corner := c.corner
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	half := float64(h) / 2
	const samples = 8
	for y := range h {
		for x := range w {
			var sum [3]float64
			inside := 0
			for j := range samples {
				for i := range samples {
					px := (float64(x) + (float64(i)+.5)/samples) / float64(w)
					py := float64(y) + (float64(j)+.5)/samples
					if corner == topRight || corner == bottomRight || corner == insideRight || corner == insideBottomRight {
						px = 1 - px
					}
					switch corner {
					case topLeft, topRight:
						py -= half
					case bottomLeft, bottomRight:
						py = half - py
					case insideBottomLeft, insideBottomRight:
						py = float64(h) - py
					}
					// px and py now run from the corner into the island.
					py /= half
					if py < 0 || py < 1 && math.Hypot(1-px, 1-py) > 1 {
						continue
					}
					inside++
					sample := [3]float64{float64(page.R), float64(page.G), float64(page.B)}
					if share, line := c.line(px, py); line {
						for k, pair := range [3][2]uint8{{upright.R, level.R}, {upright.G, level.G}, {upright.B, level.B}} {
							sample[k] = float64(pair[0])*share + float64(pair[1])*(1-share)
						}
					}
					for k := range sum {
						sum[k] += sample[k]
					}
				}
			}
			all := float64(samples * samples)
			if c.frame.IsDefault() {
				if inside > 0 {
					n := float64(inside)
					canvas.SetNRGBA(x, y, color.NRGBA{R: uint8(sum[0] / n), G: uint8(sum[1] / n), B: uint8(sum[2] / n), A: uint8(255 * n / all)})
				}
				continue
			}
			mix := func(sum float64, outside uint8) uint8 {
				return uint8((sum + float64(outside)*(all-float64(inside))) / all)
			}
			canvas.SetNRGBA(x, y, color.NRGBA{R: mix(sum[0], frame.R), G: mix(sum[1], frame.G), B: mix(sum[2], frame.B), A: 255})
		}
	}
	return canvas, nil
}

// line reports that a point inside the corner belongs to the thin line on its
// rim, and how much of the upright side it has: the two sides of the edge have
// colors of their own (ui.EdgeColors). x and y are 1 at the ends of the curve.
func (c cornerImage) line(x, y float64) (upright float64, ok bool) {
	if c.edge.IsDefault() {
		return 0, false
	}
	// An eighth of the column and of the row, as the characters of the edge. The
	// curve ends at half a row.
	const wide, high = 1. / 8, 1. / 4
	if y >= 1 {
		return 1, x < wide
	}
	rise := 1 - high
	if c.open {
		rise = 1
	}
	if math.Hypot((1-x)/(1-wide), (1-y)/rise) <= 1 {
		return 0, false
	}
	a, b := (1-x)*(1-x), (1-y)*(1-y)
	return a / (a + b), true
}

// frameBackground is the color of the space that the terminal keeps around its
// grid. It belongs to the frame.
func (m *App) frameBackground() color.Color {
	if !m.framed() || m.Theme == nil {
		return nil
	}
	return m.Theme.Colors.FrameBg
}
