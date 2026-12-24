package pdfview

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// The ink palette is a box of crayons under the page. The crayon in use
// stands higher, the tool in use wears its color, and the widths show in it.
// It takes rows of its own, so it never covers the page. A narrow pane
// stacks it, and a short one keeps one row.

const (
	inkAction   = "pdfview.ink"
	inkToolID   = inkAction + ".tool."
	inkColorID  = inkAction + ".color."
	inkSizeID   = inkAction + ".size."
	inkUndoID   = inkAction + ".undo"
	inkRedoID   = inkAction + ".redo"
	inkAskID    = inkAction + ".ask"
	inkCycleID  = inkAction + ".next-color"
	inkWeightID = inkAction + ".next-size"

	inkCell = 3 // columns of each control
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
	partTool inkPart = iota
	partColor
	partSize
	partCommand
	partCurrentColor
	partCurrentSize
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

// inkDock is where the palette stands. standing is false for one row.
type inkDock struct {
	rect     ui.Rect
	toolY    int
	crayonY  int // the row of a raised tip
	standing bool
}

func (s *Screen) initInk() {
	s.ink.size = 1
	s.ink.color = 1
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
	add(partCommand, 0, inkUndoID, "Undo", "Ctrl+Z", "\uf0e2", "<")
	add(partCommand, 1, inkRedoID, "Redo", "Ctrl+Shift+Z", "\uf01e", ">")
	add(partCommand, 2, inkAskID, "Ask about the drawing", ui.FormatShortcut(ui.AskCrudeKey), "\uf075", "Q")
	add(partCommand, 3, inkAction, "Close the palette", "Esc", "\uf00d", "×")
	add(partCurrentColor, 0, inkCycleID, "Next color", "1-7", "", "")
	add(partCurrentSize, 0, inkWeightID, "Next width", "S", "", "")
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
	area := ui.Rect{X: v.X, W: s.body.X + s.body.W - v.X}
	find := func(part inkPart) (out []*inkControl) {
		for _, c := range k.controls {
			if c.part == part {
				out = append(out, c)
			}
		}
		return out
	}
	place := func(controls []*inkControl, x, y, h int) int {
		for _, c := range controls {
			if x+inkCell <= area.X+area.W {
				c.Layout(ctx, ui.Rect{X: x, Y: y, W: inkCell, H: h})
			}
			x += inkCell
		}
		return x
	}
	center := func(width int) int { return area.X + max(0, (area.W-width)/2) }
	tools, colors, sizes, commands := find(partTool), find(partColor), find(partSize), find(partCommand)
	const gap = 2
	first := (len(tools) + len(sizes)) * inkCell
	second := (len(colors)+len(commands))*inkCell + gap
	switch wide := first + second + 2*gap; {
	case area.W >= wide+2 && v.H >= 14:
		area.Y, area.H = v.Y+v.H-3, 3
		k.dock = inkDock{area, area.Y + 1, area.Y, true}
		x := place(tools, center(wide), area.Y, 3) + gap
		x = place(colors, x, area.Y, 3) + gap
		x = place(sizes, x, area.Y, 3) + gap
		place(commands, x, area.Y, 3)
	case area.W >= second && v.H >= 16:
		area.Y, area.H = v.Y+v.H-5, 5
		k.dock = inkDock{area, area.Y + 1, area.Y + 2, true}
		x := place(tools, center(first+gap), area.Y, 2) + gap
		place(sizes, x, area.Y, 2)
		x = place(colors, center(second), area.Y+2, 3) + gap
		place(commands, x, area.Y+2, 3)
	default:
		area.Y, area.H = v.Y+v.H-1, 1
		k.dock = inkDock{area, area.Y, area.Y, false}
		x := place(tools, center((len(tools)+2+len(commands))*inkCell), area.Y, 1)
		x = place(find(partCurrentColor), x, area.Y, 1)
		x = place(find(partCurrentSize), x, area.Y, 1)
		place(commands, x, area.Y, 1)
	}
	v.H -= area.H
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
		case partCommand:
			switch c.index {
			case 0:
				c.disabled = s.notes == nil || len(s.notes.undo) == 0
			case 1:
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
	if n, ok := number(inkToolID, int(inkTools)); ok {
		k.tool = inkTool(n)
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
		case inkCycleID:
			k.color = (k.color + 1) % theme.InkCount
		case inkWeightID:
			k.size = (k.size + 1) % len(inkWidths)
		default:
			return ui.EventResult{}
		}
	}
	s.updateInk()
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
		return s.inkCommand(inkWeightID), true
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

// paintInk paints the box that the controls stand in.
func (s *Screen) paintInk(buf *surface.CellBuffer, ox, oy int) {
	d := s.ink.dock
	if d.rect.Empty() {
		return
	}
	bg, box := s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, ox, oy, d.rect, cell.BlankCell(box))
	if !d.standing {
		return
	}
	// Half a row of air above the box lets the raised crayon stand out.
	for x := range d.rect.W {
		buf.Set(ox+d.rect.X+x, oy+d.rect.Y, cell.NewCell('▄', box, bg, 0))
	}
	name := inkToolSpecs[s.ink.tool].name
	if s.ink.tool != inkEraser {
		name += " · " + theme.Inks[s.ink.color].Name
	}
	if d.crayonY == d.rect.Y {
		if first := s.ink.controls[0].Bounds(); !first.Empty() {
			buf.WriteString(ox+first.X+1, oy+d.toolY+1, name, s.tokens.Color(ui.ColorMuted), box, 0)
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
	bg, box, ink := s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorPopupBg), s.inkColor(s.ink.color)
	x := ox + r.X
	if c.part == partColor {
		c.paintCrayon(buf, x, oy+r.Y, bg, box, ctx)
		return
	}
	y := oy + d.toolY
	if c.part == partCommand && d.standing {
		y = oy + r.Y + 1
	}
	fg, back, attr := s.tokens.Color(ui.ColorFg), box, cell.Attrs(0)
	glyph := c.plain
	if s.tokens.NerdFont() {
		glyph = c.nerd
	}
	switch c.part {
	case partTool:
		if c.selected {
			back, attr = ink, cell.AttrBold
			if inkTool(c.index) == inkEraser {
				back = s.tokens.Color(ui.ColorFg)
			}
			fg = cell.ContrastColor(back)
		}
	case partSize, partCurrentSize:
		size := c.index
		if c.part == partCurrentSize {
			size = s.ink.size
		}
		glyph = [3]string{"▁▁", "▂▂", "▄▄"}[size] // strokes that get thicker
		if fg = s.tokens.Color(ui.ColorMuted); c.selected || c.part == partCurrentSize {
			fg, attr = ink, cell.AttrBold
		}
	case partCurrentColor:
		glyph, fg = "█", ink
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
