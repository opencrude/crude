package launcher

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// besideWidth is the width of a phone on its side, which puts the workspaces
// beside the cards.
const besideWidth = 72

// phonePage is workspace home for a finger: a new session and the last chat as
// cards on the side margins, the other workspaces as touch rows with a search,
// and New workspace as a quiet button on the bottom margin. It shows the
// catalog, search and focus of its Screen.
type phonePage struct {
	*Screen
	minute             int64 // of the times in the rows
	newSession, resume *Card
	openWorkspace      *ui.Button
	placeTitle         *sectionTitle
	list               *phoneList
	scrollbar          *ui.ScrollbarControl
	retry              *ui.ActionLink
}

func newPhonePage(s *Screen) *phonePage {
	p := &phonePage{Screen: s}
	p.newSession = NewCard(NewSessionID, s.tokens, newSessionAction)
	p.resume = NewCard(ContinueID, s.tokens, continueAction)
	p.openWorkspace = ui.NewButton(NewWorkspaceID, "New workspace", openFolderAction)
	p.placeTitle = &sectionTitle{Base: ui.NewBase("launcher/workspaces-title"), owner: p, text: "Other workspaces"}
	rows := NewWorkspaceRows(WorkspaceListID, s.tokens, activateRowAction)
	rows.SetRowActions(rowMenuAction)
	p.list = &phoneList{Base: ui.NewBase(WorkspaceListID), owner: p, rows: rows}
	p.scrollbar = ui.NewScrollbarControl(ScrollbarID, rows.Scroll(), s.tokens)
	p.retry = ui.NewActionLink(RetryID, "Try again", retryAction)
	return p
}

func (p *phonePage) setTokens(tokens *ui.TokenSet) {
	p.newSession.SetTokens(tokens)
	p.resume.SetTokens(tokens)
	p.openWorkspace.SetTokens(tokens)
	p.openWorkspace.SetVariant(ui.VariantSecondary)
	p.openWorkspace.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	p.list.rows.SetTokens(tokens)
	p.scrollbar.SetTokens(tokens)
	p.retry.SetTokens(tokens)
	p.syncCards()
}

func (p *phonePage) chat() ui.ListItem {
	if len(p.chats) == 0 {
		return ui.ListItem{}
	}
	return p.chats[0]
}
func (p *phonePage) hasChat() bool { return p.chat().ID != "" }

// current is the control that has the keyboard.
func (p *phonePage) current() ui.ComponentID {
	if p.host != nil {
		if id := p.host.Focused(); id != ScreenID && p.OwnsFocus(id) {
			return id
		}
	}
	return p.focused
}

// syncFocus puts the keyboard on the page's last control, or on New session
// when that one is not there.
func (p *phonePage) syncFocus() {
	if at := slices.IndexFunc(p.stops(), func(stop stop) bool { return stop.id == p.focused }); at < 0 {
		p.focused = NewSessionID
	}
	p.focusID(p.focused)
}

// setAnimation moves the clock of the page and reports what it changed: a
// card of a session that is starting, or the minute of the times in the rows.
func (p *phonePage) setAnimation(frame int) bool {
	p.frame = frame
	cards := p.syncCards()
	if minute := time.Now().Unix() / 60; minute != p.minute && len(p.infos) > 0 {
		p.syncList()
		return true
	}
	return cards
}

// syncCards writes the two cards and reports a change.
func (p *phonePage) syncCards() bool {
	text := CardText{Icon: ui.ActionIcon{Text: "+", Nerd: "\U000f06a9"}.ForFont(p.tokens.NerdFont()), Title: "New session", Detail: "Start a chat with an agent"}
	if p.starting {
		text = CardText{Icon: ui.ActivityDot(p.frame), Title: "Starting session", Detail: "The chat opens when it is ready"}
	}
	changed := p.newSession.Show(text, nil)
	chat := p.chat()
	text = CardText{Icon: ui.ActionIcon{Text: "»", Nerd: "\uf1da"}.ForFont(p.tokens.NerdFont()), Title: "Continue " + chat.Label, Detail: chat.LabelSuffix, Note: chat.Detail}
	switch {
	case text.Detail != "":
	case strings.Contains(chat.Label, " "): // the title of a chat, not a name
		text.Title, text.Detail = "Continue", chat.Label
	default:
		text.Detail = "Go back to this chat"
	}
	return p.resume.Show(text, chat) || changed
}

func (p *phonePage) syncList() {
	p.minute = time.Now().Unix() / 60
	p.list.rows.showRanked(p.infos, p.filtered, p.Query(), p.nerd)
}

// totalItems counts the choices of the page: its cards and the workspaces.
func (p *phonePage) totalItems() int { return 2 + min(1, len(p.chats)) + len(p.infos) }

// hasSearch reports whether the page shows its search field: a list too long
// to see at a glance has one.
func (p *phonePage) hasSearch() bool { return p.filterOn || len(p.infos) >= SearchFrom }

// selectedItem is what Enter opens now.
func (p *phonePage) selectedItem() *Item {
	switch p.current() {
	case ContinueID:
		return &Item{Kind: ItemContinue}
	case NewWorkspaceID:
		return &Item{Kind: ItemOpenFolder}
	case WorkspaceListID, SearchID:
		if index := p.list.rows.SelectedIndex(); index >= 0 && index < len(p.filtered) {
			entry := p.entry(p.filtered[index])
			return &Item{Kind: ItemWorkspace, Workspace: &entry}
		}
		return nil
	}
	return &Item{Kind: ItemNewSession}
}

func (p *phonePage) selectedPath() string {
	if item, ok := p.list.rows.Selected(); ok && !item.Disabled {
		return item.ID
	}
	return ""
}

func (p *phonePage) activateFilter() {
	p.filterOn = true
	p.focusID(SearchID)
}
func (p *phonePage) deactivateFilter() {
	p.filterOn = false
	p.search.field.SetValue("")
	p.rebuildItems()
	p.focusID(WorkspaceListID)
}
func (p *phonePage) applyFilter() {
	p.rebuildItems()
	if len(p.filtered) > 0 {
		p.list.rows.SelectIndex(0)
	}
}

func (p *phonePage) activate(msg ActivateMsg) ui.EventResult {
	msg.Screen = p.Screen
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
}

// start begins a new chat. A session that is still opening is not asked for
// twice.
func (p *phonePage) start() ui.EventResult {
	if p.starting {
		return ui.EventResult{Handled: true}
	}
	return p.activate(ActivateMsg{Kind: ItemNewSession})
}

// activateWorkspace opens the workspace under the cursor.
func (p *phonePage) activateWorkspace() ui.EventResult {
	if path := p.selectedPath(); path != "" && len(p.filtered) > 0 {
		return p.activate(ActivateMsg{Kind: ItemWorkspace, WorkspacePath: path})
	}
	return ui.EventResult{Handled: true}
}

// workspaceItemAt is the workspace whose row is at a point of the list.
func (p *phonePage) workspaceItemAt(x, y int) *WorkspaceEntry {
	if b := p.list.Bounds(); x < 0 || x >= b.W || y < 0 || y >= b.H {
		return nil
	}
	item, ok := p.list.rows.ItemAtRow(y)
	if !ok || !item.Selectable() {
		return nil
	}
	entry := p.entry(item.Payload.(int))
	return &entry
}

// actionRows resolves checked workspaces by path against the current catalog.
func (p *phonePage) actionRows(path string) ([]WorkspaceEntry, []ui.ContextMenuItem) {
	var entries []WorkspaceEntry
	for _, row := range p.list.rows.ActionRows(path) {
		if row.Selectable() {
			entries = append(entries, p.entry(row.Payload.(int)))
		}
	}
	return entries, p.list.rows.SelectionItems(path)
}

// handle gets the keys of a keyboard on a phone that no control used.
func (p *phonePage) handle(event ui.Event) ui.EventResult {
	if !event.IsKey() {
		return ui.EventResult{}
	}
	key := event.Key
	if p.host != nil && p.host.Focused() == ScreenID {
		// The page has just appeared. Its first key is for the control that
		// gets the keyboard now, not lost on the way there.
		p.syncFocus()
	}
	switch key.Code {
	case tea.KeyEnter: // no control has the keyboard
		return p.start()
	case tea.KeyTab:
		return p.cycleFocus(key.Mod.Contains(tea.ModShift))
	case tea.KeyUp:
		return p.step(0, -1)
	case tea.KeyDown:
		return p.step(0, 1)
	case tea.KeyLeft:
		return p.step(-1, 0)
	case tea.KeyRight:
		return p.step(1, 0)
	case tea.KeyEsc:
		if marks := p.list.rows.Marks(); marks.Count() > 0 {
			marks.Clear()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if p.filterOn {
			p.deactivateFilter()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
		}
		return ui.EventResult{}
	}
	if key.Text == "/" && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt) {
		p.activateFilter()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	}
	return ui.EventResult{}
}

func (p *phonePage) handleAction(action ui.Action) ui.EventResult {
	switch action.ID {
	case newSessionAction:
		p.focused = NewSessionID
		return p.start()
	case continueAction:
		p.focused = ContinueID
		return p.activate(ActivateMsg{Kind: ItemContinue, Chat: p.chat()})
	case openFolderAction:
		p.focused = NewWorkspaceID
		return p.activate(ActivateMsg{Kind: ItemOpenFolder})
	case rowMenuAction:
		row, _ := action.Payload.(ui.ListItem)
		return p.command(action.ID, row.ID)
	case retryAction:
		return p.command(action.ID, "")
	}
	return ui.EventResult{Action: &action}
}

func (p *phonePage) children() []ui.Component {
	children := []ui.Component{p.newSession, p.resume, p.placeTitle, p.search, p.openWorkspace}
	if p.loadError != "" {
		children = append(children, p.retry)
	}
	if len(p.list.rows.Items()) == 0 {
		return append(children, p.empty)
	}
	return append(children, p.list, p.scrollbar)
}

// layout places the page on the phone grid: the cards on the side margin, the
// other workspaces as touch rows, and New workspace as a quiet button on the
// bottom margin. A search takes the page, as the keyboard leaves half a
// screen. A phone on its side puts the workspaces beside the cards.
func (p *phonePage) layout(ctx ui.LayoutContext, r ui.Rect) {
	p.syncCards()
	for _, c := range p.children() {
		c.Layout(ctx, ui.Rect{})
	}
	p.scrollbar.Layout(ctx, ui.Rect{})
	p.empty.Layout(ctx, ui.Rect{})
	p.list.Layout(ctx, ui.Rect{})
	page := ui.Rect{W: max(0, r.W), H: max(0, r.H)}
	m := ui.PhoneMargin
	content := ui.Rect{X: m, Y: 1, W: max(0, page.W-2*m), H: max(0, page.H-1)}
	action := ui.Rect{X: m, Y: page.H - 1 - ui.PhoneTargetRows, W: content.W, H: ui.PhoneTargetRows}
	if action.Y <= content.Y {
		action = ui.Rect{} // no room below the first card
	}
	bottom := action.Y - 1
	switch beside := page.W >= besideWidth; {
	case p.filterOn:
		p.newSession.Layout(ctx, ui.Rect{})
		bottom = page.H
	case beside:
		half := (content.W - 2*m) / 2
		p.layoutCards(ctx, ui.Rect{X: m, Y: 1, W: half, H: content.H}, page.H >= 2*CardRows+ui.PhoneTargetRows+4)
		action.W, bottom = half, page.H
		p.openWorkspace.Layout(ctx, action)
		content.X, content.W = m+half+2*m, content.W-half-2*m
	default:
		content.Y = p.layoutCards(ctx, content, true) + 1
		p.openWorkspace.Layout(ctx, action)
	}
	if p.list.rows.SetPhoneWidth(content.W) {
		p.syncList()
	}
	if len(p.infos) == 0 && p.loadError == "" && !p.loading {
		return
	}
	row := content.Y
	if !p.filterOn {
		p.layoutPlaceTitle(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: min(1, max(0, bottom-row))})
		row += 2
	}
	if p.hasSearch() {
		p.search.Layout(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: min(ui.PhoneTargetRows, max(0, bottom-row))})
		row += ui.PhoneTargetRows + 1
	}
	height := max(0, bottom-row)
	// A marked row reaches one column past its text, which stays on the
	// margin; the scrollbar stands in the margin.
	p.list.Layout(ctx, ui.Rect{X: content.X - 1, Y: row, W: content.W + 2, H: height})
	p.empty.Layout(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: height})
	p.scrollbar.Layout(ctx, ui.Rect{X: page.W - 1, Y: row, W: 1, H: height})
}

// layoutPlaceTitle places the title of the workspaces. A list that could not
// load has Try again at the end of its title.
func (p *phonePage) layoutPlaceTitle(ctx ui.LayoutContext, r ui.Rect) {
	p.placeTitle.note = ""
	switch {
	case p.loadError != "":
		p.placeTitle.note = "Not up to date"
		w := min(ui.ButtonWidth("Try again"), r.W)
		p.retry.Layout(ctx, ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H})
		r.W = max(0, r.W-w-1)
	case p.loading && len(p.infos) == 0:
		p.placeTitle.note = "Loading…"
	}
	p.placeTitle.Layout(ctx, r)
}

// layoutCards stacks the cards at the start of page and returns the row after
// them and a blank row. Without room, each card has one line of text and no
// blank row.
func (p *phonePage) layoutCards(ctx ui.LayoutContext, page ui.Rect, roomy bool) int {
	height, gap := CardRows, 1
	if !roomy {
		height, gap = cardShortRows, 0
	}
	first := ui.Rect{X: page.X, Y: page.Y, W: page.W, H: min(height, page.H)}
	next := page.Y + height
	if p.hasChat() {
		second := first
		second.Y = first.Y + height + gap
		second.H = max(0, min(height, page.Y+page.H-second.Y))
		next = second.Y + height
		p.resume.Layout(ctx, second)
	}
	p.newSession.Layout(ctx, first)
	return next + 1
}

// stop is a control that the keyboard can go to, in the order of the page.
type stop struct {
	id   ui.ComponentID
	rect ui.Rect
	list *ui.List
}

func (p *phonePage) stops() []stop {
	var all []stop
	add := func(c ui.Component, list *ui.List) {
		if r := c.Bounds(); !r.Empty() {
			all = append(all, stop{id: c.ID(), rect: r, list: list})
		}
	}
	add(p.newSession, nil)
	add(p.resume, nil)
	add(p.search, nil)
	if len(p.list.rows.Items()) > 0 {
		add(p.list, p.list.rows.List)
	}
	add(p.openWorkspace, nil)
	add(p.retry, nil)
	return all
}

func (p *phonePage) moveTo(to stop, row int) ui.EventResult {
	if n := 0; to.list != nil {
		n = len(to.list.Items())
		to.list.SelectIndex(max(0, min(n-1, row)))
	}
	p.filterOn = to.id == SearchID || p.Query() != ""
	p.focusID(to.id)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus | ui.InvalidateLayout}
}

// cycleFocus moves to the next control in the order of the page.
func (p *phonePage) cycleFocus(backward bool) ui.EventResult {
	all := p.stops()
	if len(all) == 0 {
		return ui.EventResult{Handled: true}
	}
	at, delta := slices.IndexFunc(all, func(stop stop) bool { return stop.id == p.current() }), 1
	if backward {
		delta = -1
	}
	to := all[(max(0, at)+delta+len(all))%len(all)]
	row := 0
	if to.list != nil {
		row = max(0, to.list.SelectedIndex())
	}
	return p.moveTo(to, row)
}

// step moves the keyboard to the nearest control in one direction, and keeps
// it where it is when there is none.
func (p *phonePage) step(dx, dy int) ui.EventResult {
	all := p.stops()
	at := slices.IndexFunc(all, func(stop stop) bool { return stop.id == p.current() })
	if at < 0 {
		p.syncFocus()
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
		if score := gap*1000 + off; gap >= 0 && (best < 0 || score < bestScore) {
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
	return p.moveTo(to, row)
}

// leaveRows moves the keyboard off the rows at their edges.
func (p *phonePage) leaveRows(list *ui.List, key tea.KeyPressMsg) (ui.EventResult, bool) {
	if key.Mod != 0 {
		return ui.EventResult{}, false
	}
	switch at := list.SelectedIndex(); {
	case key.Code == tea.KeyUp && at <= 0:
		return p.step(0, -1), true
	case key.Code == tea.KeyDown && at >= len(list.Items())-1:
		return p.step(0, 1), true
	case key.Code == tea.KeyLeft:
		return p.step(-1, 0), true
	case key.Code == tea.KeyRight:
		return p.step(1, 0), true
	}
	return ui.EventResult{}, false
}

// phoneList is the touch rows of the workspaces as one control of the page.
type phoneList struct {
	ui.Base
	owner  *phonePage
	rows   *WorkspaceRows
	hoverY int
}

func (l *phoneList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.rows.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (l *phoneList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if l.Bounds().Empty() {
		return
	}
	l.rows.cursor = l.owner.filterOn && l.owner.current() == SearchID
	l.rows.Paint(buf, ox+l.Bounds().X, oy+l.Bounds().Y, ctx)
}
func (l *phoneList) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	switch {
	case event.IsKey():
		if l.owner.filterOn && event.Key.Text != "" {
			return l.searchHandles(ctx, event)
		}
		if result, left := l.owner.leaveRows(l.rows.List, event.Key); left {
			return result
		}
	case event.Kind == ui.EventCustom && l.owner.filterOn:
		return l.searchHandles(ctx, event)
	case event.Kind == ui.EventMouseMotion:
		l.hoverY = ctx.LocalY
	}
	result := l.rows.Handle(ctx, event)
	if result.Action != nil && result.Action.ID == activateRowAction {
		return l.owner.activateWorkspace()
	}
	return result
}

// searchHandles gives typed text to the search, which stays on.
func (l *phoneList) searchHandles(ctx ui.EventContext, event ui.Event) ui.EventResult {
	l.owner.focusID(SearchID)
	ctx.Focused = true
	return l.owner.search.Handle(ctx, event)
}
func (l *phoneList) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleList, Label: "Workspaces"}
}

func (l *phoneList) Tooltip() (string, ui.Rect, bool) {
	entry := l.owner.workspaceItemAt(0, l.hoverY)
	if entry == nil {
		return "", ui.Rect{}, false
	}
	return WorkspaceTooltip(entry.Path, entry.activity), ui.Rect{Y: l.hoverY, W: l.Bounds().W, H: 1}, true
}
