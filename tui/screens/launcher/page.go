package launcher

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// current is the control that has the keyboard.
func (s *Screen) current() ui.ComponentID {
	if s.host != nil {
		if id := s.host.Focused(); id != ScreenID && s.OwnsFocus(id) {
			return id
		}
	}
	return s.focused
}

// syncFocus puts the keyboard on the page's last control, or on the first one
// when that is not there.
func (s *Screen) syncFocus() {
	if at := slices.IndexFunc(s.stops(), func(stop stop) bool { return stop.id == s.focused }); at < 0 {
		s.focused = NewSessionID
	}
	s.focusID(s.focused)
}

func (s *Screen) activateFilter() {
	s.filterOn = true
	s.focusID(SearchID)
}
func (s *Screen) deactivateFilter() {
	s.filterOn = false
	s.search.field.SetValue("")
	s.rebuildItems()
	s.focusID(WorkspaceListID)
}
func (s *Screen) applyFilter() {
	s.rebuildItems()
	if len(s.filtered) > 0 {
		s.list.rows.SelectIndex(0)
	}
}

func (s *Screen) activate(msg ActivateMsg) ui.EventResult {
	msg.Screen = s
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
}

// start begins a new chat with the text of the prompt. A session that is still
// opening is not asked for twice.
func (s *Screen) start() ui.EventResult {
	if s.starting {
		return ui.EventResult{Handled: true}
	}
	msg := ActivateMsg{Kind: ItemNewSession}
	if !s.phone {
		msg.Prompt = s.Prompt()
	}
	return s.activate(msg)
}

// activateWorkspace opens the workspace under the cursor.
func (s *Screen) activateWorkspace() ui.EventResult {
	if path := s.SelectedWorkspacePath(); path != "" && len(s.filtered) > 0 {
		return s.activate(ActivateMsg{Kind: ItemWorkspace, WorkspacePath: path})
	}
	return ui.EventResult{Handled: true}
}

// WorkspaceItemAt is the workspace whose row is at a point of the list.
func (s *Screen) WorkspaceItemAt(x, y int) *WorkspaceEntry {
	if b := s.list.Bounds(); x < 0 || x >= b.W || y < 0 || y >= b.H {
		return nil
	}
	item, ok := s.list.rows.ItemAtRow(y)
	if !ok || !item.Selectable() {
		return nil
	}
	entry := s.entry(item.Payload.(int))
	return &entry
}

// ActionRows resolves checked workspaces by path against the current catalog.
func (s *Screen) ActionRows(path string) ([]WorkspaceEntry, []ui.ContextMenuItem) {
	var entries []WorkspaceEntry
	for _, row := range s.list.rows.ActionRows(path) {
		if row.Selectable() {
			entries = append(entries, s.entry(row.Payload.(int)))
		}
	}
	return entries, s.list.rows.SelectionItems(path)
}

// Children are the controls of the page that is laid out.
func (s *Screen) Children() []ui.Component {
	children := s.home.children()
	if s.phone {
		children = s.phoneChildren()
	}
	children = append(children, s.placeTitle, s.search, s.openWorkspace)
	if s.loadError != "" {
		children = append(children, s.retry)
	}
	if len(s.list.rows.Items()) == 0 {
		return append(children, s.empty)
	}
	return append(children, s.list, s.scrollbar)
}

// Measure takes the whole pane.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout gives a finger the phone page and a mouse the desktop page, at every
// size.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if ctx.Touch != s.phone {
		s.phone = ctx.Touch
		s.search.style()
		if !s.phone {
			s.list.rows.SetPhoneWidth(0)
		}
		s.rebuildItems()
		s.home.sync()
	}
	for _, c := range s.Children() {
		c.Layout(ctx, ui.Rect{})
	}
	s.list.Layout(ctx, ui.Rect{})
	s.scrollbar.Layout(ctx, ui.Rect{})
	s.empty.Layout(ctx, ui.Rect{})
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	s.home.layout(ctx, r)
}

// Handle gets the keys that no control used.
func (s *Screen) Handle(_ ui.EventContext, event ui.Event) ui.EventResult {
	if !event.IsKey() {
		return ui.EventResult{}
	}
	key := event.Key
	if s.host != nil && s.host.Focused() == ScreenID {
		// The page has just appeared. Its first key is for the control that
		// gets the keyboard now, not lost on the way there.
		s.syncFocus()
		if !s.phone && s.focused == NewSessionID && key.Text != "" && key.Text != "/" {
			return s.home.prompt.Handle(ui.EventContext{Focused: true}, event)
		}
	}
	switch key.Code {
	case tea.KeyEnter: // no control has the keyboard
		return s.start()
	case tea.KeyTab:
		return s.cycleFocus(key.Mod.Contains(tea.ModShift))
	case tea.KeyUp:
		return s.step(0, -1)
	case tea.KeyDown:
		return s.step(0, 1)
	case tea.KeyLeft:
		return s.step(-1, 0)
	case tea.KeyRight:
		return s.step(1, 0)
	case tea.KeyHome:
		return s.moveTo(stop{id: NewSessionID}, 0)
	case tea.KeyEsc:
		if marks := s.list.rows.Marks(); marks.Count() > 0 {
			marks.Clear()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if s.filterOn {
			s.deactivateFilter()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		if !s.phone && s.current() != NewSessionID {
			return s.moveTo(stop{id: NewSessionID}, 0)
		}
		return ui.EventResult{}
	}
	if key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) || key.Text == "" {
		return ui.EventResult{}
	}
	if key.Text == "/" {
		s.activateFilter()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	}
	if s.phone {
		return ui.EventResult{}
	}
	// Words belong to the prompt, whatever has the keyboard.
	s.focusID(NewSessionID)
	result := s.home.prompt.Handle(ui.EventContext{Focused: true}, event)
	result.Invalidate |= ui.InvalidateFocus
	return result
}

// HandleAction turns the presses of the controls into intents.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case newSessionAction:
		s.focused = NewSessionID
		return s.start()
	case continueAction:
		s.focused = ContinueID
		return s.activate(ActivateMsg{Kind: ItemContinue, Chat: s.chat()})
	case openFolderAction:
		s.focused = NewWorkspaceID
		return s.activate(ActivateMsg{Kind: ItemOpenFolder})
	case rowMenuAction:
		row, _ := action.Payload.(ui.ListItem)
		return s.command(action.ID, row.ID)
	case retryAction, LeadAction, TerminalAction, GitAction, "skills.manage", "mcp.manage":
		return s.command(action.ID, "")
	}
	return ui.EventResult{Action: &action}
}

// stop is a control that the keyboard can go to, in the order of the page.
type stop struct {
	id   ui.ComponentID
	rect ui.Rect
	list *ui.List
}

func (s *Screen) stops() []stop {
	var all []stop
	add := func(c ui.Component, list *ui.List) {
		if r := c.Bounds(); !r.Empty() && (list == nil || len(list.Items()) > 0) {
			all = append(all, stop{id: c.ID(), rect: r, list: list})
		}
	}
	if s.phone {
		add(s.newSession, nil)
		add(s.resume, nil)
	} else {
		add(s.home.prompt, nil)
		add(s.home.lead, nil)
		add(s.openWorkspace, nil)
		add(s.home.terminal, nil)
		add(s.home.git, nil)
		add(s.home.chats, s.home.chats.rows.List)
	}
	add(s.search, nil)
	add(s.list, s.list.rows.List)
	if s.phone {
		add(s.openWorkspace, nil)
	}
	add(s.retry, nil)
	if !s.phone {
		add(s.home.skills, nil)
		add(s.home.mcp, nil)
	}
	return all
}

func (s *Screen) moveTo(to stop, row int) ui.EventResult {
	if n := 0; to.list != nil {
		n = len(to.list.Items())
		to.list.SelectIndex(max(0, min(n-1, row)))
	}
	s.filterOn = to.id == SearchID || s.Query() != ""
	s.focusID(to.id)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus | ui.InvalidateLayout}
}

// cycleFocus moves to the next control in the order of the page.
func (s *Screen) cycleFocus(backward bool) ui.EventResult {
	all := s.stops()
	if len(all) == 0 {
		return ui.EventResult{Handled: true}
	}
	at, delta := slices.IndexFunc(all, func(stop stop) bool { return stop.id == s.current() }), 1
	if backward {
		delta = -1
	}
	to := all[(max(0, at)+delta+len(all))%len(all)]
	row := 0
	if to.list != nil {
		row = max(0, to.list.SelectedIndex())
	}
	return s.moveTo(to, row)
}

// step moves the keyboard to the nearest control in one direction, and keeps
// it where it is when there is none.
func (s *Screen) step(dx, dy int) ui.EventResult {
	all := s.stops()
	at := slices.IndexFunc(all, func(stop stop) bool { return stop.id == s.current() })
	if at < 0 {
		s.syncFocus()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	}
	from, row := all[at].rect, 0
	if list := all[at].list; list != nil {
		row = list.SelectedIndex() - list.Scroll().Offset()
	}
	best, bestScore := -1, 0
	for i, to := range all {
		if i == at {
			continue
		}
		var gap, off int
		r := to.rect
		switch {
		case dy > 0:
			gap, off = r.Y-(from.Y+from.H), max(0, r.X-from.X, from.X-(r.X+r.W-1))
		case dy < 0:
			gap, off = from.Y-(r.Y+r.H), max(0, r.X-from.X, from.X-(r.X+r.W-1))
		case r.Y >= from.Y+from.H || from.Y >= r.Y+r.H:
			continue
		case dx > 0:
			gap = r.X - (from.X + from.W)
		default:
			gap = from.X - (r.X + r.W)
		}
		// A control in the same columns wins over a nearer one beside them.
		if score := gap*8 + off; gap >= 0 && (best < 0 || score < bestScore) {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return ui.EventResult{Handled: true}
	}
	to := all[best]
	if to.list != nil {
		switch first := to.list.Scroll().Offset(); {
		case dy > 0:
			row = first
		case dy < 0:
			row = first + to.rect.H - 1
		default:
			row += first
		}
	}
	return s.moveTo(to, row)
}

// leaveRows moves the keyboard off the rows at their edges.
func (s *Screen) leaveRows(list *ui.List, key tea.KeyPressMsg) (ui.EventResult, bool) {
	if key.Mod != 0 {
		return ui.EventResult{}, false
	}
	switch at := list.SelectedIndex(); {
	case key.Code == tea.KeyUp && at <= 0:
		return s.step(0, -1), true
	case key.Code == tea.KeyDown && at >= len(list.Items())-1:
		return s.step(0, 1), true
	case key.Code == tea.KeyLeft:
		return s.step(-1, 0), true
	case key.Code == tea.KeyRight:
		return s.step(1, 0), true
	}
	return ui.EventResult{}, false
}

// pageRows is a list of rows as one control of the page: the workspaces, or the
// chats to go on with.
type pageRows struct {
	ui.Base
	owner  *Screen
	rows   *WorkspaceRows
	label  string
	hoverY int
}

func (l *pageRows) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.rows.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (l *pageRows) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if l.Bounds().Empty() {
		return
	}
	idle := ui.StateDefault
	if l == l.owner.list && l.owner.filterOn && l.owner.current() == SearchID {
		idle = ui.StateFocused // the search above it has the keys
	}
	l.rows.SetIdleCursor(idle)
	l.rows.Paint(buf, ox+l.Bounds().X, oy+l.Bounds().Y, ctx)
}

func (l *pageRows) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	places := l == l.owner.list
	switch {
	case event.IsKey():
		if places && l.owner.filterOn && event.Key.Text != "" {
			return l.searchHandles(ctx, event)
		}
		if result, left := l.owner.leaveRows(l.rows.List, event.Key); left {
			return result
		}
	case event.Kind == ui.EventCustom && places && l.owner.filterOn:
		return l.searchHandles(ctx, event)
	case event.Kind == ui.EventMouseMotion:
		l.hoverY = ctx.LocalY
	}
	result := l.rows.Handle(ctx, event)
	if result.Action == nil {
		return result
	}
	switch result.Action.ID {
	case activateRowAction:
		return l.owner.activateWorkspace()
	case activateChatRow:
		row, _ := result.Action.Payload.(ui.ListItem)
		switch payload := row.Payload.(type) {
		case ui.ListItem:
			return l.owner.activate(ActivateMsg{Kind: ItemContinue, Chat: payload})
		case string: // a suggestion: the person can change it before Enter
			l.owner.SetPrompt(payload)
			return l.owner.moveTo(stop{id: NewSessionID}, 0)
		}
	}
	return result
}

// searchHandles gives typed text to the search, which stays on.
func (l *pageRows) searchHandles(ctx ui.EventContext, event ui.Event) ui.EventResult {
	l.owner.focusID(SearchID)
	ctx.Focused = true
	return l.owner.search.Handle(ctx, event)
}

func (l *pageRows) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleList, Label: l.label}
}

func (l *pageRows) Tooltip() (string, ui.Rect, bool) {
	if l != l.owner.list {
		row, ok := l.rows.ItemAtRow(l.hoverY)
		chat, _ := row.Payload.(ui.ListItem)
		return chat.Tooltip, ui.Rect{Y: l.hoverY, W: l.Bounds().W, H: 1}, ok && chat.Tooltip != ""
	}
	entry := l.owner.WorkspaceItemAt(0, l.hoverY)
	if entry == nil {
		return "", ui.Rect{}, false
	}
	return WorkspaceTooltip(cmp.Or(entry.DisplayPath, entry.Path), entry.activity), ui.Rect{Y: l.hoverY, W: l.Bounds().W, H: 1}, true
}
