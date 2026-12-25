package pdfview

import (
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// The ink palette is a bar of tools, crayons and widths under the page. It
// takes rows of its own, so it never covers the page. A wide pane shows
// everything. A narrow one, such as a phone, shows the tools, and the shapes,
// crayons and widths open in a bar above it (inkState.open).
//
// A terminal with pictures draws the bar as one (ink_picture.go). Another one
// gets the glyphs of Paint. The controls are the same: they own the places,
// the pointer, the keys and the meaning.

const (
	inkAction   = "pdfview.ink"
	inkToolID   = inkAction + ".tool."
	inkColorID  = inkAction + ".color."
	inkSizeID   = inkAction + ".size."
	inkUndoID   = inkAction + ".undo"
	inkRedoID   = inkAction + ".redo"
	inkAskID    = inkAction + ".ask"
	inkShapesID = inkAction + ".shapes"
	inkColorsID = inkAction + ".colors"
	inkSizesID  = inkAction + ".sizes"

	inkRows = 3  // of a bar; a short view gives it one
	inkTall = 14 // rows of a view that can give the bar all its rows
	inkGap  = 2  // columns between two groups
)

var inkToolSpecs = [inkTools]struct{ name, key, nerd, plain string }{
	inkPen:     {"Pen", "P", "\U000f03eb", "P"},
	inkMarker:  {"Marker", "H", "\U000f0652", "H"},
	inkLine:    {"Line", "L", "╱", "/"},
	inkArrow:   {"Arrow", "A", "↗", "A"},
	inkBox:     {"Box", "R", "□", "R"},
	inkEllipse: {"Ellipse", "O", "○", "O"},
	inkEraser:  {"Eraser", "E", "\U000f01fe", "E"},
}

var inkSizeNames = [3]string{"Thin", "Medium", "Thick"}

type inkPart uint8

const (
	partNone inkPart = iota
	partTool
	partColor
	partSize
	partCommand
	// A narrow bar has one button for each of these groups. It shows the
	// choice and opens the group.
	partShapes
	partColors
	partSizes
)

// The commands, by their index.
const (
	inkUndo = iota
	inkRedo
	inkAsk
	inkClose
)

// inkControl is one tool, crayon or command. Paint gives it its look; the
// button gives it the pointer, keys, focus and meaning.
type inkControl struct {
	*ui.Button
	s           *Screen
	part        inkPart
	index       int
	name, key   string
	nerd, plain string
	selected    bool
	disabled    bool
}

// inkDock is where the palette stands. rect has the rows that it takes, bar
// the tools and options an open group. standing is false for bars of one row.
type inkDock struct {
	rect, bar, options ui.Rect
	cell               int // columns of each control
	standing           bool
}

func (s *Screen) initInk() {
	s.ink.size = 1
	s.ink.color = 1
	s.ink.shape = inkArrow
	add := func(part inkPart, index int, id, name, key, nerd, plain string) {
		c := &inkControl{Button: ui.NewButton(ui.NewID(s.ID(), strings.ReplaceAll(strings.TrimPrefix(id, "pdfview."), ".", "-")), name, id),
			s: s, part: part, index: index, name: name, key: key, nerd: nerd, plain: plain}
		s.ink.controls = append(s.ink.controls, c)
	}
	for i, spec := range inkToolSpecs {
		add(partTool, i, inkToolID+strconv.Itoa(i), spec.name, spec.key, spec.nerd, spec.plain)
	}
	for i, ink := range theme.Inks {
		add(partColor, i, inkColorID+strconv.Itoa(i), ink.Name, strconv.Itoa(i+1), "", "")
	}
	for i, name := range inkSizeNames {
		add(partSize, i, inkSizeID+strconv.Itoa(i), name, "S", "", "")
	}
	add(partCommand, inkUndo, inkUndoID, "Undo", "Ctrl+Z", "\uf0e2", "<")
	add(partCommand, inkRedo, inkRedoID, "Redo", "Ctrl+Shift+Z", "\uf01e", ">")
	add(partCommand, inkAsk, inkAskID, "Ask about the drawing", ui.FormatShortcut(ui.AskCrudeKey), "\uf075", "Q")
	add(partCommand, inkClose, inkAction, "Close the palette", "Esc", "\uf00d", "×")
	add(partShapes, 0, inkShapesID, "Shapes", "L, A, R, O", "", "")
	add(partColors, 0, inkColorsID, "Colors", "1-7", "", "")
	add(partSizes, 0, inkSizesID, "Widths", "S", "", "")
}

func (k *inkState) part(part inkPart) (out []*inkControl) {
	for _, c := range k.controls {
		if c.part == part {
			out = append(out, c)
		}
	}
	return out
}

func inkShape(tool inkTool) bool { return tool >= inkLine && tool <= inkEllipse }

// shapes are the tools that a narrow bar keeps behind one button.
func (k *inkState) shapes() []*inkControl {
	return slices.DeleteFunc(k.part(partTool), func(c *inkControl) bool { return !inkShape(inkTool(c.index)) })
}

// opened has the controls of the group that is open above a narrow bar.
func (k *inkState) opened() []*inkControl {
	switch k.open {
	case partShapes:
		return k.shapes()
	case partColors:
		return k.part(partColor)
	case partSizes:
		return k.part(partSize)
	}
	return nil
}

// layoutInk takes the palette's rows from the foot of the page view.
func (s *Screen) layoutInk(ctx ui.LayoutContext) {
	k := &s.ink
	k.dock = inkDock{}
	for _, c := range k.controls {
		c.Layout(ctx, ui.Rect{})
	}
	v := &s.viewport
	if !k.on || v.W < 8 || v.H < 5 {
		return
	}
	area := ui.Rect{X: v.X, W: s.body.X + s.body.W - v.X, H: 1}
	d := inkDock{cell: 3, standing: v.H >= inkTall}
	if ctx.Touch {
		d.cell = 4
	}
	if d.standing {
		area.H = inkRows
	}
	width := func(groups [][]*inkControl) int {
		w := (len(groups) - 1) * inkGap
		for _, group := range groups {
			w += len(group) * d.cell
		}
		return w
	}
	// place centers a bar on row y with a column of air at its ends.
	place := func(groups [][]*inkControl, y int) ui.Rect {
		w := width(groups)
		x := area.X + max(0, (area.W-w)/2)
		bar := ui.Rect{X: max(area.X, x-1), Y: y, H: area.H}
		bar.W = min(area.X+area.W, x+w+1) - bar.X
		for _, group := range groups {
			for _, c := range group {
				if x+d.cell <= area.X+area.W {
					c.Layout(ctx, ui.Rect{X: x, Y: y, W: d.cell, H: area.H})
				}
				x += d.cell
			}
			x += inkGap
		}
		return bar
	}
	tools, commands := k.part(partTool), k.part(partCommand)
	groups := [][]*inkControl{tools, k.part(partColor), k.part(partSize), commands}
	y := v.Y + v.H - area.H
	if width(groups)+2 > area.W {
		choices := slices.Concat(k.part(partColors), k.part(partSizes))
		groups = [][]*inkControl{{tools[inkPen], tools[inkMarker], k.part(partShapes)[0], tools[inkEraser]}, choices, commands}
		if width(groups)+2 > area.W { // one row of controls, without gaps
			groups = [][]*inkControl{slices.Concat(groups...)}
		}
		// What a narrower view leaves out has a key, or a place in the menu.
		for _, c := range []*inkControl{commands[inkAsk], commands[inkRedo], choices[1], k.part(partShapes)[0]} {
			if width(groups) > area.W {
				groups[0] = slices.DeleteFunc(groups[0], func(other *inkControl) bool { return other == c })
			}
		}
		if options := k.opened(); len(options) > 0 && len(options)*d.cell <= area.W && v.H >= 3*area.H {
			d.options = place([][]*inkControl{options}, y-area.H)
		}
	} else {
		k.open = partNone
	}
	d.bar = place(groups, y)
	d.rect = ui.Rect{X: area.X, Y: y - d.options.H, W: area.W, H: area.H + d.options.H}
	k.dock = d
	v.H -= d.rect.H
}

// updateInk keeps each control in step with the drawing state.
func (s *Screen) updateInk() {
	k := &s.ink
	for _, c := range k.controls {
		c.SetTokens(s.tokens)
		switch c.part {
		case partTool:
			c.selected = int(k.tool) == c.index
		case partColor:
			c.selected = k.color == c.index
		case partSize:
			c.selected = k.size == c.index
		case partShapes:
			c.selected = inkShape(k.tool)
			spec := inkToolSpecs[k.shape]
			c.nerd, c.plain = spec.nerd, spec.plain
		case partCommand:
			switch c.index {
			case inkUndo:
				c.disabled = s.notes == nil || len(s.notes.undo) == 0
			case inkRedo:
				c.disabled = s.notes == nil || len(s.notes.redo) == 0
			}
		}
		c.SetSelected(c.selected)
		c.SetDisabled(c.disabled)
	}
}

func (s *Screen) inkCommand(id string) ui.EventResult {
	k := &s.ink
	number := func(prefix string, count int) (int, bool) {
		text, ok := strings.CutPrefix(id, prefix)
		n, err := strconv.Atoi(text)
		return n, ok && err == nil && n >= 0 && n < count
	}
	open := partNone // a choice closes its group
	if n, ok := number(inkToolID, int(inkTools)); ok {
		k.tool = inkTool(n)
		if inkShape(k.tool) {
			k.shape = k.tool
		}
	} else if n, ok := number(inkColorID, theme.InkCount); ok {
		k.color = n
		if k.tool == inkEraser {
			k.tool = inkPen // a crayon in the hand draws
		}
	} else if n, ok := number(inkSizeID, len(inkWidths)); ok {
		k.size = n
	} else {
		switch id {
		case inkAction:
			return s.toggleInk()
		case inkUndoID:
			return s.annotationAction("ctrl+z")
		case inkRedoID:
			return s.annotationAction("ctrl+shift+z")
		case inkAskID:
			return s.askInk(AskChat)
		case inkShapesID:
			k.tool, open = k.shape, partShapes
		case inkColorsID:
			open = partColors
		case inkSizesID:
			open = partSizes
		default:
			return ui.EventResult{}
		}
		if k.open == open {
			open = partNone
		}
	}
	s.updateInk()
	if k.open != open {
		k.open = open
		return noteLayoutResult()
	}
	return painted
}

// inkKey takes the palette's own keys. Every other key keeps its meaning in
// the view, so scrolling, zoom and pages work while the palette is open.
func (s *Screen) inkKey(key string) (ui.EventResult, bool) {
	switch key {
	case "esc", "d":
		return s.toggleInk(), true
	case ui.AskCrudeKey:
		return s.askInk(AskChat), true
	case "s":
		return s.inkCommand(inkSizeID + strconv.Itoa((s.ink.size+1)%len(inkWidths))), true
	}
	if len(key) == 1 && key[0] >= '1' && int(key[0]-'1') < theme.InkCount {
		return s.inkCommand(inkColorID + strconv.Itoa(int(key[0]-'1'))), true
	}
	for i, spec := range inkToolSpecs {
		if strings.EqualFold(spec.key, key) {
			return s.inkCommand(inkToolID + strconv.Itoa(i)), true
		}
	}
	return ui.EventResult{}, false
}

// inkColor is a crayon as the page shows its ink: a dark page turns black
// ink light and softens the others.
func (s *Screen) inkColor(i int) cell.Color {
	ink := theme.Inks[min(max(0, i), theme.InkCount-1)].Color
	if page := s.colors().page; page.Dark() {
		dot := image.NewNRGBA(image.Rect(0, 0, 1, 1))
		dot.SetNRGBA(0, 0, color.NRGBA(ink))
		page.Filter().NRGBA(dot, dot.Rect)
		ink = color.RGBA(dot.NRGBAAt(0, 0))
	}
	return theme.CellInk(ink)
}

// paintInk paints the bars that the controls stand in.
func (s *Screen) paintInk(buf *surface.CellBuffer, ox, oy int) {
	d := s.ink.dock
	if d.rect.Empty() {
		return
	}
	bg, box := s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, d.rect, cell.BlankCell(bg))
	if s.paintInkPicture(buf, ox, oy, d.rect) {
		return
	}
	for _, bar := range []ui.Rect{d.options, d.bar} {
		if bar.Empty() {
			continue
		}
		ui.FillRect(buf, ox, oy, bar, cell.BlankCell(box))
		if d.standing {
			// Half a row of air above the box lets the raised crayon stand out.
			for x := range bar.W {
				buf.Set(ox+bar.X+x, oy+bar.Y, cell.NewCell('▄', box, bg, 0))
			}
		}
	}
}

func (c *inkControl) SetSelected(v bool) { c.selected = v; c.Button.SetSelected(v) }
func (c *inkControl) SetDisabled(v bool) { c.disabled = v; c.Button.SetDisabled(v) }

// PointerFocusTarget returns keys to the page after a click.
func (c *inkControl) PointerFocusTarget() ui.ComponentID { return c.s.ID() }

// Tooltip names the control and its key.
func (c *inkControl) Tooltip() (string, ui.Rect, bool) {
	r := c.Bounds()
	return c.name + " (" + c.key + ")", ui.Rect{W: r.W, H: r.H}, !r.Empty()
}

// Semantics keeps the name independent of the look.
func (c *inkControl) Semantics() ui.Semantics {
	sem := c.Button.Semantics()
	sem.Label, sem.Description = c.name, c.name+" ("+c.key+")"
	return sem
}

// Handle keeps the view's keys working while a control has focus.
func (c *inkControl) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code != tea.KeyEnter && evt.Key.Code != tea.KeySpace {
		if evt.Key.Code == tea.KeyTab {
			return c.s.inkTab(c, evt.Key.Mod.Contains(tea.ModShift))
		}
		return c.s.Handle(ctx, evt)
	}
	return c.Button.Handle(ctx, evt)
}

// inkTab moves along the palette, then back to the page.
func (s *Screen) inkTab(from *inkControl, backward bool) ui.EventResult {
	var shown []ui.ComponentID
	at := -1
	for _, c := range s.ink.controls {
		if !c.Bounds().Empty() && !c.disabled {
			if c == from {
				at = len(shown)
			}
			shown = append(shown, c.ID())
		}
	}
	next := s.ID()
	switch {
	case backward && at < 0 && len(shown) > 0:
		next = shown[len(shown)-1]
	case backward && at > 0:
		next = shown[at-1]
	case !backward && at+1 < len(shown):
		next = shown[at+1]
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: next}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

// Paint draws the control for its part of the palette.
func (c *inkControl) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := c.Bounds()
	if r.Empty() {
		return
	}
	s, d := c.s, c.s.ink.dock
	if s.notePointer(c, ctx); s.paintInkPicture(buf, ox, oy, r) {
		return
	}
	bg, box, ink := s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorPopupBg), s.inkColor(s.ink.color)
	x, y := ox+r.X, oy+r.Y+r.H/2
	if c.part == partColor && d.standing {
		c.paintCrayon(buf, x+(r.W-2)/2, oy+r.Y, bg, box, ctx)
		return
	}
	fg, back, attr := s.tokens.Color(ui.ColorFg), box, cell.Attrs(0)
	glyph := c.plain
	if s.tokens.NerdFont() {
		glyph = c.nerd
	}
	switch c.part {
	case partTool, partShapes:
		if c.selected {
			back, attr = ink, cell.AttrBold
			if inkTool(c.index) == inkEraser {
				back = s.tokens.Color(ui.ColorFg)
			}
			fg = cell.ContrastColor(back)
		}
	case partSize, partSizes:
		size := c.index
		if c.part == partSizes {
			size = s.ink.size
		}
		glyph = [3]string{"▁▁", "▂▂", "▄▄"}[size] // strokes that get thicker
		if fg = s.tokens.Color(ui.ColorMuted); c.selected || c.part == partSizes {
			fg, attr = ink, cell.AttrBold
		}
	case partColor:
		glyph, fg = "█", s.inkColor(c.index)
	case partColors:
		glyph, fg = "██", ink
	}
	switch {
	case c.disabled:
		fg = s.tokens.Color(ui.ColorMuted)
	case ctx.Focused:
		back = s.tokens.Color(ui.ColorAccent)
		fg, attr = cell.ContrastColor(back), cell.AttrBold
	case ctx.Hovered && !c.selected:
		back = s.tokens.Color(ui.ColorHover)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(back))
	buf.WriteString(x+(r.W-rendering.VisibleWidth(glyph))/2, y, glyph, fg, back, attr)
}

// paintCrayon stands a crayon in the box: its tip, its body and the paper
// around its foot. The one in use is a row higher.
func (c *inkControl) paintCrayon(buf *surface.CellBuffer, x, y int, bg, box cell.Color, ctx ui.PaintContext) {
	body := c.s.inkColor(c.index)
	paper := body.Blend(box, .35)
	tip := 1
	if c.selected {
		tip = 0
	}
	behind := box
	if tip == 0 {
		behind = bg
	}
	if ctx.Focused || ctx.Hovered && !c.selected {
		// A bright foot answers the pointer without moving the crayon.
		paper = c.s.tokens.Color(ui.ColorFg)
	}
	buf.WriteString(x, y+tip, "▟▙", body, behind, 0)
	if tip == 0 {
		buf.WriteString(x, y+1, "██", body, box, 0)
	}
	buf.WriteString(x, y+2, "██", paper, box, 0)
}
