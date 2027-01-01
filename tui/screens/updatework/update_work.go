// Package updatework shows the running work that an update restart waits
// for. Each row can open its work; the footer forces the restart or cancels
// it. The shell owns the restart; this screen only shows it and reports the
// person's choice.
package updatework

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Component IDs.
const (
	ScreenID  ui.ComponentID = "update-work"
	FilterID  ui.ComponentID = "update-work/filter"
	ListID    ui.ComponentID = "update-work/list"
	ActionsID ui.ComponentID = "update-work/actions"
)

// Actions reported in ActionMsg.
const (
	ActionForce   = "update-work.force"
	ActionCancel  = "update-work.cancel"
	ActionInspect = "update-work.inspect"
)

const (
	actionFocusList = "update-work.focus-list"
	inspectLabel    = "Inspect"
)

// Kinds of rows. The core's kinds name its own work; KindFile is unsaved
// text in this window.
const (
	KindAgent     = "agent"
	KindTerminal  = "terminal"
	KindWorkspace = "workspace"
	KindWindow    = "window"
	KindUpdate    = "update"
	KindFile      = "file"
	KindThis      = "this-window"
)

// Row is one piece of work. Group is the heading it appears under: a
// workspace name, or This window for the window's own work.
type Row struct {
	Key      string
	Kind     string
	Group    string
	Name     string
	Detail   string
	FilePath string
	// Inspect means the row can open its work.
	Inspect bool
}

// State is what the dialog shows.
type State struct {
	// Version is the release that the restart opens.
	Version string
	Rows    []Row
	// Checking means the core has not listed the work yet.
	Checking bool
	// Note is a status line above the buttons; Tone colors it.
	Note string
	Tone ui.SemanticColor
	// Forcing disables Force Update Now after the person chose it.
	Forcing bool
}

// ActionMsg is the person's choice. Row is set for ActionInspect.
type ActionMsg struct {
	Screen *Screen
	Action string
	Row    Row
}

var (
	iconAgent     = ui.ActionIcon{Text: "@", Nerd: ui.AgentIcon.Nerd}      // md-robot
	iconTerminal  = ui.ActionIcon{Text: "$", Nerd: "\U000f018d"}           // fa-terminal
	iconWorkspace = ui.ActionIcon{Text: "#", Nerd: ui.OpenFolderIcon.Nerd} // fa-folder_open
	iconWindow    = ui.ActionIcon{Text: "~", Nerd: "\uf2d0"}               // fa-window_maximize
	iconUpdate    = ui.ActionIcon{Text: "v", Nerd: "\uf019"}               // fa-download
	iconThis      = ui.ActionIcon{Text: "!", Nerd: "\uf071"}               // fa-warning
)

// Screen is the dialog body.
type Screen struct {
	ui.Base
	tokens  *ui.TokenSet
	state   State
	filter  *ui.FilterField
	list    *workList
	scroll  *ui.ScrollbarControl
	actions *ui.ActionBar
	focus   func(ui.ComponentID)
	focused func() ui.ComponentID
	// Painted header geometry, parent-local.
	question, detail []string
	noteY            int
}

// New builds the dialog body.
func New(th *theme.Theme, state State) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: tokens}
	s.filter = ui.NewFilterField(FilterID, tokens)
	s.filter.SetPlaceholder("Search running work")
	s.filter.SetSubmitAction(actionFocusList)
	s.filter.OnChanged(func(string) { s.rebuild(false) })
	s.list = &workList{List: ui.NewList(ListID, tokens), owner: s}
	s.list.SetActivateAction(ActionInspect)
	s.list.SetFlushRows(true)
	s.list.SetRowPainter(s.paintRow)
	s.scroll = ui.NewScrollbarControl("update-work/scroll", s.list.Scroll(), tokens)
	s.scroll.SetSurfaceBackground(ui.ColorPopupBg)
	s.scroll.SetPointerTargetSize(1)
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.actions.SetCancelAction(ActionCancel)
	s.actions.SetBubbleTab(true)
	s.actions.SetWrap(true)
	s.SetState(state)
	s.actions.FocusLast()
	return s
}

// SetFocusHandler connects the dialog's Host: focus moves keyboard focus,
// focused reads it.
func (s *Screen) SetFocusHandler(focus func(ui.ComponentID), focused func() ui.ComponentID) {
	s.focus, s.focused = focus, focused
}

// State returns what the dialog shows.
func (s *Screen) State() State { return s.state }

// SetState replaces the rows and status. The selection and the search stay.
func (s *Screen) SetState(state State) {
	s.state = state
	s.actions.SetButtons(
		ui.ActionBarButton{ID: ui.NewID(ActionsID, "force"), Label: "Force Update Now", Action: ActionForce, Variant: ui.VariantDanger, Enabled: !state.Forcing},
		ui.ActionBarButton{ID: ui.NewID(ActionsID, "cancel"), Label: "Cancel Update", Action: ActionCancel, Variant: ui.VariantSecondary, Enabled: true},
	)
	s.rebuild(true)
}

// SetTokens follows a theme change.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.filter.SetTokens(tokens)
	s.list.SetTokens(tokens)
	s.scroll.SetTokens(tokens)
	s.actions.SetTokens(tokens)
}

// rebuild filters the rows into the list under their group headings.
func (s *Screen) rebuild(stable bool) {
	match := textsearch.CompileFilter(strings.TrimSpace(s.filter.Value()))
	var items []ui.ListItem
	group := "\x00"
	for _, row := range s.state.Rows {
		if !match.MatchRow(row.Name, row.Detail, row.Group) {
			continue
		}
		if row.Group != group {
			group = row.Group
			if group != "" {
				items = append(items, ui.ListItem{ID: "group:" + group, Label: group, Header: true})
			}
		}
		items = append(items, ui.ListItem{ID: row.Key, Label: row.Name, Detail: row.Detail, SearchText: row.Group, Payload: row})
	}
	if len(items) == 0 {
		label := "Nothing is running now."
		switch {
		case s.state.Checking:
			label = "Checking for running work…"
		case len(s.state.Rows) > 0:
			label = "No running work matches the search."
		}
		items = []ui.ListItem{{ID: "empty", Label: label, Disabled: true}}
	}
	if stable {
		s.list.SetItemsStable(items)
	} else {
		s.list.SetItems(items)
	}
}

func (s *Screen) questionText() string {
	if s.state.Forcing {
		return "Crude restarts without waiting for this work."
	}
	return "This work is still running."
}

func (s *Screen) detailText() string {
	version := strings.TrimSpace(s.state.Version)
	if version == "" {
		version = "the new version"
	}
	if s.state.Forcing {
		return "Crude stops it and restarts to use " + version + ". You can continue stopped agents after the restart."
	}
	return "Crude restarts to use " + version + " when it stops. Force Update Now stops it now. You can continue stopped agents after the restart."
}

// FocusOrder is the search, the list, then the buttons.
func (s *Screen) FocusOrder() []ui.ComponentID { return []ui.ComponentID{FilterID, ListID, ActionsID} }

// Children are the search, the list with its scrollbar, and the buttons.
func (s *Screen) Children() []ui.Component {
	return []ui.Component{s.filter, s.list, s.scroll, s.actions}
}

// Measure is the height of the text, all the work and the buttons.
func (s *Screen) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	width := max(1, cs.MaxW)
	h := len(rendering.WordWrap(s.questionText(), width)) + len(rendering.WordWrap(s.detailText(), width))
	h += 3 + s.list.ContentSize(cs, len(s.state.Rows)+1).H + 1 + s.actions.HeightAt(ctx, width, cs.MaxH)
	if s.state.Note != "" {
		h++
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

// Layout stacks the text, the search, the list, the note and the buttons.
// A short dialog drops the explanation before it drops the list.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	actionsH := min(r.H, s.actions.HeightAt(ctx, r.W, r.H))
	s.actions.Layout(ctx, ui.Rect{Y: r.H - actionsH, W: r.W, H: actionsH})
	bottom := r.H - actionsH
	s.noteY = -1
	if s.state.Note != "" && bottom > 4 {
		bottom--
		s.noteY = bottom
	}
	if bottom > 6 {
		bottom-- // a quiet gap above the note or the buttons
	}
	s.question = rendering.WordWrap(s.questionText(), max(1, r.W))
	s.detail = rendering.WordWrap(s.detailText(), max(1, r.W))
	// Keep at least three list rows when the dialog is short.
	room := max(0, bottom-2-3)
	s.question = s.question[:min(len(s.question), max(1, room))]
	room -= len(s.question)
	if room < len(s.detail)+1 {
		s.detail = nil
	}
	y := len(s.question)
	if len(s.detail) > 0 {
		y += len(s.detail)
	}
	if y > 0 && bottom-y > 6 {
		y++
	}
	s.filter.Layout(ctx, ui.Rect{Y: min(y, bottom), W: r.W, H: min(1, max(0, bottom-y))})
	y++
	if bottom-y > 5 {
		y++
	}
	list := ui.Rect{Y: min(y, bottom), W: r.W, H: max(0, bottom-y)}
	barW := 0
	if s.scroll.NeededForViewport(list.H) {
		barW = min(ui.ScrollbarWidth+1, list.W)
	}
	s.list.Layout(ctx, ui.Rect{X: list.X, Y: list.Y, W: max(0, list.W-barW), H: list.H})
	s.scroll.Layout(ctx, ui.Rect{X: list.X + list.W - min(ui.ScrollbarWidth, barW), Y: list.Y, W: min(ui.ScrollbarWidth, barW), H: list.H})
}

// Paint draws the question, the explanation and the note; children paint
// the rest.
func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() || s.tokens == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	x, y := originX+r.X, originY+r.Y
	row := 0
	for _, line := range s.question {
		buf.WriteString(x, y+row, line, s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		row++
	}
	for _, line := range s.detail {
		buf.WriteString(x, y+row, line, s.tokens.Color(ui.ColorMuted), bg, 0)
		row++
	}
	if s.noteY >= 0 {
		tone := s.state.Tone
		if tone == 0 {
			tone = ui.ColorMuted
		}
		buf.WriteString(x, y+s.noteY, rendering.TruncateVisual(s.state.Note, r.W, "…"), s.tokens.Color(tone), bg, 0)
	}
}

// paintRow draws one piece of work: icon, name, what it does, and Inspect.
func (s *Screen) paintRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	row, ok := item.Payload.(Row)
	if !ok {
		_, bg := tokens.ListRowColors(state)
		if state == ui.StateDefault || state == ui.StateDisabled {
			bg = tokens.Color(ui.ColorPopupBg)
		}
		buf.WriteString(x+2, y, rendering.TruncateVisual(item.Label, max(0, width-2), "…"), tokens.Color(ui.ColorMuted), bg, 0)
		return
	}
	fg, bg := tokens.ListRowColors(state)
	if state == ui.StateDefault || state == ui.StateDisabled {
		bg = tokens.Color(ui.ColorPopupBg)
	}
	fg, muted := tokens.MenuInk(state, fg)
	left := x + 2
	available := max(0, width-2)
	if button := rowButton(row, width); button.W > 0 {
		buttonState := ui.StateDefault
		if state == ui.StateFocused {
			buttonState = ui.StateFocused
		}
		button.Paint(buf, x, y, tokens, bg, buttonState)
		available = max(0, button.X-3)
	}
	nerd := tokens.NerdFont()
	if row.FilePath != "" {
		if w := tokens.PaintFileIcon(buf, left, y, available, row.FilePath, cell.NoColor, bg); w > 0 {
			left, available = left+w, available-w
		}
	} else if icon, tone := rowIcon(row.Kind); available > 2 {
		glyph := icon.ForFont(nerd && icon.Nerd != "")
		ink := tokens.Color(tone)
		if state == ui.StateFocused {
			ink = fg
		}
		buf.WriteString(left, y, glyph, ink, bg, 0)
		w := rendering.VisibleWidth(glyph) + 1
		left, available = left+w, available-w
	}
	name := rendering.TruncateVisual(row.Name, available, "…")
	buf.WriteString(left, y, name, fg, bg, cell.AttrBold)
	used := rendering.VisibleWidth(name)
	if rest := available - used - 2; rest > 3 && row.Detail != "" {
		buf.WriteString(left+used+2, y, rendering.TruncateVisual(row.Detail, rest, "…"), muted, bg, 0)
	}
}

func rowIcon(kind string) (ui.ActionIcon, ui.SemanticColor) {
	switch kind {
	case KindAgent:
		return iconAgent, ui.ColorAccent
	case KindTerminal:
		return iconTerminal, ui.ColorAccent
	case KindWindow:
		return iconWindow, ui.ColorMuted
	case KindUpdate:
		return iconUpdate, ui.ColorAccent
	case KindThis:
		return iconThis, ui.ColorWarning
	}
	return iconWorkspace, ui.ColorMuted
}

// rowButton is the row's Inspect button, at the row's right edge.
func rowButton(row Row, width int) ui.RowButton {
	if !row.Inspect || width < 24 {
		return ui.RowButton{}
	}
	w := ui.ButtonWidth(inspectLabel)
	return ui.RowButton{X: width - 1 - w, W: w, H: 1, Label: inspectLabel, Action: ActionInspect, Variant: ui.VariantSecondary}
}

// Handle moves focus with Tab, and treats Esc as Cancel Update.
func (s *Screen) Handle(_ ui.EventContext, event ui.Event) ui.EventResult {
	if !event.IsKey() {
		return ui.EventResult{}
	}
	switch event.Key.Code {
	case tea.KeyEsc:
		return s.report(ActionCancel, Row{})
	case tea.KeyTab:
		s.moveFocus(event.Key.Mod.Contains(tea.ModShift))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	}
	return ui.EventResult{}
}

// moveFocus steps through FocusOrder from the focused component.
func (s *Screen) moveFocus(backward bool) {
	order := s.FocusOrder()
	current := len(order) - 1
	if s.focused != nil {
		for i, id := range order {
			if id == s.focused() {
				current = i
			}
		}
	}
	step := 1
	if backward {
		step = len(order) - 1
	}
	s.setFocus(order[(current+step)%len(order)])
}

func (s *Screen) setFocus(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

// HandleAction reports the buttons and Inspect, and moves from the search
// to the list on Enter.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case actionFocusList:
		s.setFocus(ListID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	case ActionForce:
		if s.state.Forcing {
			return ui.EventResult{Handled: true}
		}
		return s.report(ActionForce, Row{})
	case ActionCancel:
		return s.report(ActionCancel, Row{})
	case ActionInspect:
		item, ok := action.Payload.(ui.ListItem)
		if !ok {
			return ui.EventResult{Handled: true}
		}
		row, ok := item.Payload.(Row)
		if !ok || !row.Inspect {
			return ui.EventResult{Handled: true}
		}
		return s.report(ActionInspect, row)
	}
	return ui.EventResult{}
}

func (s *Screen) report(action string, row Row) ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: action, Row: row} }}
}

// Semantics names the dialog.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: "Running work blocks the update"}
}

// workList is the row list. A click on a row's Inspect button opens that
// row's work; a click elsewhere selects the row.
type workList struct {
	*ui.List
	owner *Screen
}

func (l *workList) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.Kind == ui.EventMouseClick && event.MouseClick.Button == tea.MouseLeft {
		if item, ok := l.ItemAtRow(ctx.LocalY); ok {
			if row, ok := item.Payload.(Row); ok && rowButton(row, l.Bounds().W).Contains(ctx.LocalX, 0) {
				return l.owner.report(ActionInspect, row)
			}
		}
	}
	return l.List.Handle(ctx, event)
}
