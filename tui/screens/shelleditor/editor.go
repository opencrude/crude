// Package shelleditor provides the native DocumentEditor shell surface.
// PieceTable and core document ops stay in tui/editor; this package owns
// Host layout/paint of visual chrome (gutter, diagnostics, search,
// ScrollbarControl) into a dedicated compositor surface.
package shelleditor

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID ui.ComponentID = "shelleditor"
	AreaID   ui.ComponentID = "shelleditor/area"
)

// Screen paints an editor.Editor into a Host surface via the cell-buffer
// Render path (not ANSI View). Status/actions live in the top shell header.
type Screen struct {
	ui.Base
	th        *theme.Theme
	tokens    *ui.TokenSet
	ed        *editor.Editor
	padLR     int
	width     int
	height    int
	paintSurf *surface.Surface
}

// New creates a DocumentEditor shell screen.
func New(th *theme.Theme) *Screen {
	return NewWithID(th, ScreenID)
}

// NewWithID gives a retained document viewport its own shell identity.
func NewWithID(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &Screen{
		Base:   ui.NewBase(id),
		th:     th,
		tokens: ui.NewTokenSet(th),
	}
}

// Bind attaches the live editor for the next layout/paint pass.
func (s *Screen) Bind(ed *editor.Editor) {
	if s.ed != ed && s.ed != nil {
		s.ed.CancelPointerCapture()
	}
	s.ed = ed
	if ed != nil {
		ed.SetTokens(s.tokens)
		ed.SetStatusChrome(false)
	}
}

func (s *Screen) SyntaxEditor() *editor.Editor { return s.ed }

// HasActiveSelection reports whether the mounted editor has selected text.
func (s *Screen) HasActiveSelection() bool { return s.ed != nil && s.ed.HasSelection() }

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.ed != nil {
		s.ed.SetTokens(tokens)
	}
}

// SetTheme replaces the active theme.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.tokens = ui.NewTokenSet(th)
	if s.ed != nil {
		s.ed.SetTokens(s.tokens)
	}
}

// Tooltip exposes the hovered commit through the shared shell popover.
func (s *Screen) Tooltip() (string, ui.Rect, bool) {
	if s.ed != nil {
		if b, rect := s.ed.BlameHover(); b.Hash != "" {
			rect.X += s.padLR
			return b.Tooltip(), rect, true
		}
	}
	return "", ui.Rect{}, false
}

func (s *Screen) Children() []ui.Component { return nil }

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the editor and the bar of a touch selection.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	if s.Bounds() != r && s.ed != nil {
		s.ed.CancelPointerCapture()
	}
	s.SetBounds(r)
	s.width = r.W
	s.height = r.H
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	if inner < 10 || s.ed != nil && s.ed.Inline() {
		pad = 0 // Keep the editor's minimum usable width before taking padding.
	}
	if s.ed != nil {
		s.ed.SetPhone(ctx.Phone() && !s.ed.Inline())
		s.ed.SetWrapMarks(!ctx.Phone())
	}
	if ctx.Phone() {
		pad = 0 // the gutter is the left margin and the scroll position the right one
	}
	s.padLR = pad
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b := s.Bounds()
	if b.Empty() || buf == nil || s.ed == nil || !s.ed.IsOpen() {
		return
	}
	innerW := b.W - 2*s.padLR
	h := b.H
	if h < 4 && !s.ed.Inline() {
		return
	}

	bg := s.tokens.Color(ui.ColorBg)
	if s.padLR > 0 {
		ui.FillRect(buf, ox, oy, b, cell.BlankCell(bg))
	}

	if s.paintSurf == nil || s.paintSurf.Width() != innerW || s.paintSurf.Height() != h {
		s.paintSurf = surface.NewSurface("shelleditor-body", innerW, h, cell.TransparentBlank())
	}
	s.paintSurf.Buffer().Clear()
	s.ed.SetTokens(s.tokens)
	s.ed.SetStatusChrome(false)
	s.ed.SetPadding(s.padLR)
	s.ed.SetPointerHovered(ctx.Hovered)
	wctx := ui.PaintContext{Theme: s.th, Focused: ctx.Focused, Hovered: ctx.Hovered, Frame: ctx.Frame, CaretHidden: ctx.CaretHidden}
	s.ed.Render(s.paintSurf, wctx)
	surface.BlitOpaque(buf, ox+b.X+s.padLR, oy+b.Y, s.paintSurf.Buffer())
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.ed == nil || !s.ed.IsOpen() {
		return ui.EventResult{}
	}
	var msg tea.Msg
	switch evt.Kind {
	case ui.EventCustom:
		if _, ok := evt.Custom.(editor.PointerScrollMsg); !ok {
			return ui.EventResult{}
		}
		msg = evt.Custom
	case ui.EventKey:
		if !s.ed.ReadOnly() {
			return ui.EventResult{}
		}
		msg = evt.Key
	case ui.EventMouseClick:
		m := evt.MouseClick
		m.X, m.Y = ctx.LocalX-s.padLR, ctx.LocalY
		msg = m
	case ui.EventMouseMotion:
		m := evt.MouseMotion
		m.X, m.Y = ctx.LocalX-s.padLR, ctx.LocalY
		msg = m
	case ui.EventMouseRelease:
		m := evt.MouseRelease
		m.X, m.Y = ctx.LocalX-s.padLR, ctx.LocalY
		msg = m
	case ui.EventMouseWheel:
		m := evt.MouseWheel
		s.ed.SetWheelRows(evt.WheelRows())
		m.X, m.Y = ctx.LocalX-s.padLR, ctx.LocalY
		msg = m
	default:
		// Keyboard remains routed by viewmodel policy into DocumentEditor.
		return ui.EventResult{}
	}
	result := ui.EventResult{
		Handled:    true,
		Cmd:        s.ed.HandleEvent(msg),
		Invalidate: ui.InvalidatePaint,
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && (s.ed.IsMouseDragging() || s.ed.IsScrollbarDragging()) {
		result.Action = &ui.Action{ID: "ui.capture", Payload: s.ID()}
	}
	return result
}

// CancelPointerCapture ends an in-progress mouse selection drag (and
// scrollbar thumb drag) without copying text. Implements
// ui.PointerCaptureCanceller so Host.CancelPointerCapture clears editor
// drag state when capture is torn down.
func (s *Screen) CancelPointerCapture() {
	if s.ed != nil {
		s.ed.CancelPointerCapture()
	}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Editor"}
}

// AcceptsText reports an editable file: a tap in it asks a touch viewer
// for the keyboard.
func (s *Screen) AcceptsText() bool { return s.ed != nil && !s.ed.ReadOnly() }

// SoftKeyboard asks a touch viewer for the keys that code needs.
func (s *Screen) SoftKeyboard() ui.SoftKeyboard { return ui.KeyboardCode }

// PaintTestBuffer lays out and paints into a fresh buffer for tests.
func (s *Screen) PaintTestBuffer(w, h int, focused bool) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	s.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
	s.Paint(buf, 0, 0, ui.PaintContext{Focused: focused})
	return buf
}

// PlainRow extracts a plain-text row from a painted buffer for tests.
func PlainRow(buf *surface.CellBuffer, y, maxW int) string {
	if buf == nil {
		return ""
	}
	var b strings.Builder
	for x := 0; x < maxW && x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			b.WriteRune(c.Char)
		} else if !c.Transparent && c.Width > 0 {
			b.WriteRune(' ')
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// ScrollbarColumn returns the X index of the scrollbar within a painted row.
func ScrollbarColumn(buf *surface.CellBuffer, y int) int {
	if buf == nil {
		return -1
	}
	for x := buf.Width() - 1; x >= 0; x-- {
		c := buf.Get(x, y)
		if c.Char == '│' || c.Char == '┃' || c.Char == '█' {
			return x
		}
	}
	return -1
}
