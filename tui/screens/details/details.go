// Package details presents one subject as a column of grouped facts and actions.
package details

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	// ScreenID names the panel in every presentation.
	ScreenID ui.ComponentID = "details"
	// ListID is the keyboard owner of the column.
	ListID ui.ComponentID = "details/list"
	// CloseID is the desktop close control.
	CloseID ui.ComponentID = "details/close"
	// ActionClose asks the shell to close this panel.
	ActionClose = "details.close"
	// ActionOpen addresses the chosen row by its stable ID.
	ActionOpen = "details.open"
	// ActionMenu asks for the selected row's copy menu.
	ActionMenu = "details.menu"
)

// Data holds display values, never a resource or a callback.
type Data struct {
	Subject, Title, Subtitle, Icon string
	Problem                        bool
	Groups                         []Group
}

// Group is a set of facts with an optional heading.
type Group struct {
	Title string
	Rows  []Row
}

// Line is a comparable presentation value from a shared tree row painter.
type Line interface {
	PaintDetail(*surface.CellBuffer, int, int, int, cell.Color, cell.Color, cell.Color, *ui.TokenSet, bool)
}

// Row pairs a label with a full value. A command has a label and no value.
type Row struct {
	ID, Label, Value, Icon string
	Action, Path           bool
	// A compact row has one line of text, with an optional icon and end marks.
	Compact, Current bool
	Depth            int
	FilePath, End    string
	EndRole          ui.SemanticColor
	Added, Removed   int
	Meter            int
	MeterRole        ui.SemanticColor
	Line             Line
}

// Text returns the unabridged facts without commands or decorations.
func (d Data) Text() string {
	lines := []string{d.Title}
	if d.Subtitle != "" {
		lines = append(lines, d.Subtitle)
	}
	for _, g := range d.Groups {
		for _, r := range g.Rows {
			if r.Value == "" {
				continue
			}
			label := r.Label
			if r.Compact {
				label = g.Title
			}
			lines = append(lines, label+": "+r.Value)
		}
	}
	return strings.Join(lines, "\n")
}

// Screen keeps the selection and scroll with its shared list across layouts.
type Screen struct {
	ui.Base
	list    *column
	bar     *ui.ScrollbarControl
	close   *ui.IconButton
	tokens  *ui.TokenSet
	data    Data
	title   []string
	width   int
	profile uint64
	phone   bool
	bg      ui.SemanticColor
}

type column struct {
	*ui.VirtualList
	hover string
}

// New builds a column with a shared scrollbar and close button.
func New(t *ui.TokenSet) *Screen {
	s := &Screen{Base: ui.NewBase(ScreenID), list: &column{VirtualList: ui.NewVirtualList(ListID, t)}}
	s.list.SetOpaqueRowFill(false)
	s.list.SetSelectionAnchorsScroll(false)
	s.list.Scroll().SetAutoScroll(false)
	s.list.SetActivateAction(ActionOpen)
	s.list.SetRowPainter(s.paintRow)
	s.close = ui.NewIconButton(CloseID, "", "Close", ActionClose, t)
	s.bar = ui.NewScrollbarControl("details/scroll", s.list.Scroll(), t)
	s.SetAppearance(t, false)
	return s
}

// SetAppearance applies the current surface and font without replacing controls.
func (s *Screen) SetAppearance(t *ui.TokenSet, popup bool) {
	bg := ui.ColorBg
	if popup {
		bg = ui.ColorPopupBg
	}
	if s.tokens == t && s.bg == bg {
		return
	}
	s.tokens, s.bg, s.width = t, bg, 0
	s.list.SetTokens(t)
	s.list.SetRoundRows(bg)
	s.bar.SetTokens(t)
	s.bar.SetSurfaceBackground(bg)
	s.close.SetTokens(t)
	s.close.SetGlyph(ui.CloseIcon.ForFont(t.NerdFont()))
}

// SetData invalidates wrapping. A refresh of the same subject keeps its row.
func (s *Screen) SetData(d Data) bool {
	old := s.data
	if old.Subject != d.Subject {
		s.list.SetItems(nil)
		s.list.Scroll().SetAutoScroll(false)
		s.list.Scroll().ScrollTo(0)
		s.list.hover = ""
	} else if old.Title == d.Title && old.Icon == d.Icon && old.Subtitle == d.Subtitle && old.Problem == d.Problem && slices.EqualFunc(old.Groups, d.Groups, func(a, b Group) bool { return a.Title == b.Title && slices.Equal(a.Rows, b.Rows) }) {
		return false
	}
	s.data = d
	s.width = 0
	return true
}

// Data returns the current facts for copying.
func (s *Screen) Data() Data { return s.data }

// RowAt resolves a local row using the same geometry as the painter.
func (s *Screen) RowAt(y int) (Row, bool) {
	item, ok := s.list.ItemAtViewportRow(y - s.list.Bounds().Y)
	if !ok {
		return Row{}, false
	}
	line := item.Payload.(layoutRow)
	return line.fact, line.fact.ID != ""
}

// SelectFirst moves keyboard focus to the first actionable row.
func (s *Screen) SelectFirst() {
	s.list.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyHome}))
}

// Children implements ui.Parent.
func (s *Screen) Children() []ui.Component { return []ui.Component{s.list, s.bar, s.close} }

// Measure takes all the room that the shell gives.
func (s *Screen) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}

// Semantics names the panel and its subject.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Details", Value: s.data.Title}
}

// Layout wraps the rows again only after a new width, font or subject.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if r.Empty() {
		return
	}
	phone, profile := ctx.Phone(), rendering.WidthProfileGeneration()
	if s.width != r.W || s.phone != phone || s.profile != profile {
		s.width, s.phone, s.profile = r.W, phone, profile
		old, _ := s.list.Selected()
		items := s.rows(max(1, r.W-2))
		s.list.SetItems(items)
		for i, item := range items {
			if old.ID != "" && old.ID == item.ID && !item.Disabled {
				s.list.SelectIndex(i)
				break
			}
		}
	}
	top := 1
	if phone {
		top = 0
	}
	s.list.Layout(ctx, ui.Rect{X: 1, Y: top, W: max(0, r.W-2), H: max(0, r.H-top)})
	s.bar.LayoutRight(ctx, ui.Rect{W: r.W, H: r.H}, top)
	close := ui.Rect{}
	if !phone && r.W >= 5 {
		close = ui.Rect{X: r.W - 4, W: 3, H: 1}
	}
	s.close.Layout(ctx, close)
}

// Paint fills the panel and writes the title. The controls paint themselves.
func (s *Screen) Paint(b *surface.CellBuffer, x, y int, _ ui.PaintContext) {
	r := s.Bounds()
	ui.FillRect(b, x, y, r, cell.BlankCell(s.tokens.Color(s.bg)))
	if !s.phone && !r.Empty() {
		s.paintTitle(b, x+r.X, y+r.Y, r.W)
	}
}

// Handle gives keys and the wheel to the list.
func (s *Screen) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() || e.Kind == ui.EventMouseWheel {
		return s.list.Handle(ctx, e)
	}
	return ui.EventResult{}
}

func (c *column) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.Kind == ui.EventMouseMotion {
		item, _ := c.ItemAtViewportRow(ctx.LocalY)
		c.hover = item.ID
	}
	if e.IsKey() {
		if e.Key.Code == tea.KeyF10 && e.Key.Mod == tea.ModShift {
			item, ok := c.Selected()
			if ok && !item.Disabled {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionMenu, Payload: item}}
			}
		}
		if e.Key.Code == tea.KeySpace && e.Key.Mod == 0 {
			e = ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
	}
	res := c.VirtualList.Handle(ctx, e)
	if e.IsKey() && res.Handled {
		c.EnsureSelectedVisible()
		if e.Key.Code == tea.KeyHome {
			c.Scroll().ScrollTo(0)
			c.EnsureSelectedVisible()
		}
	}
	return res
}

// Only a row that has no action needs the Host's text-drag arbitration.
func (c *column) PointerTextSelectable(_ int, y int) bool {
	item, ok := c.ItemAtViewportRow(y)
	return ok && item.Disabled
}
