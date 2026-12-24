package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/pdfview"
	"crude/tui/screens/shellfooter"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/control"
)

// An agent that works in an open document is its guest. One note names the
// agent and the place, in the same words everywhere: over the first row of
// the pages while a pane shows the document, or in the footer while a chat
// covers it. Click the note to go to the place. The pages follow the agent
// only while the user rests (pdfview/guest.go), and the note ends with the
// agent's turn.

const readerGuestAction = "reader.guest"

// readerPlace is where a guest works and what it does there.
type readerPlace struct {
	doing      string // "reads", "writes on"
	page       int
	area       pdfview.Area
	line, last int
}

type readerGuest struct {
	readerPlace
	agent, name string
	turn        uint64
	opened      bool // the document came into view for this turn
	note        *guestNote
}

func (g *readerGuest) sentence(short bool) string {
	place := ""
	switch {
	case g.page > 0:
		place = fmt.Sprintf("page %d", g.page)
	case g.last > g.line:
		place = fmt.Sprintf("lines %d–%d", g.line, g.last)
	case g.line > 0:
		place = fmt.Sprintf("line %d", g.line)
	default:
		place = "this document"
	}
	if short {
		return g.name + " · " + place
	}
	return g.name + " " + g.doing + " " + place
}

// setGuest moves the note and the frame of an agent to its place. The first
// time in a turn, a document that the agent's own chat covers opens next to
// that chat; the user can close it again.
func (m *App) setGuest(caller control.Caller, d readerDoc, place readerPlace) tea.Cmd {
	name := m.readerAuthor(caller)
	if name == "" || caller.Kind != control.AgentCaller || !m.ws.AgentTurnActive(caller.AgentID) {
		return nil
	}
	if d.pdf != nil && place.page == 0 {
		place.page = max(1, d.pdf.State().Page)
	}
	id := d.tab.ID
	var turn uint64
	if node := m.ws.AgentMgr().Node(caller.AgentID); node != nil && node.State != nil {
		turn = node.State.TurnIdentity.Generation
	}
	guest := m.panes.guests[id]
	if guest == nil || guest.agent != caller.AgentID || guest.turn != turn {
		guest = &readerGuest{agent: caller.AgentID, turn: turn}
		if m.panes.guests == nil {
			m.panes.guests = make(map[window.TabID]*readerGuest)
		}
		m.panes.guests[id] = guest
	}
	guest.name, guest.readerPlace = name, place
	if !d.shown && !guest.opened && m.askChatAgent(m.Win.GroupOf(id), false) == caller.AgentID {
		m.showBesideChat(id)
	}
	guest.opened = true
	var cmd tea.Cmd
	if d.pdf != nil {
		d.pdf.SetGuest(place.page, place.area)
		cmd = d.pdf.Follow(place.page, place.area)
		m.markScenePaint(d.pdf.ID())
	}
	m.rootHost.MarkLayout()
	m.forceFrame()
	return cmd
}

// endGuest removes the notes of an agent whose turn ended.
func (m *App) endGuest(agent string) {
	for id, guest := range m.panes.guests {
		if guest.agent != agent {
			continue
		}
		delete(m.panes.guests, id)
		if pdf := m.panes.pdfView(id); pdf != nil {
			pdf.SetGuest(0, pdfview.Area{})
			m.markScenePaint(pdf.ID())
		}
		m.rootHost.MarkLayout()
	}
}

// guestOf returns the guest of an open document. A turn can end without an
// event for this shell, for example after a reconnect.
func (m *App) guestOf(id window.TabID) *readerGuest {
	guest := m.panes.guests[id]
	if guest == nil {
		return nil
	}
	if m.Win.TabByID(id) == nil || !m.ws.AgentTurnActive(guest.agent) {
		m.endGuest(guest.agent)
		return nil
	}
	return guest
}

// visitGuest shows the place where a guest works. The footer's note has no
// payload: it means the document that no pane shows.
func (m *App) visitGuest(payload any) tea.Cmd {
	id, ok := payload.(window.TabID)
	if !ok {
		id = m.hiddenGuest()
	}
	guest, tab := m.guestOf(id), m.Win.TabByID(id)
	if guest == nil || tab == nil {
		return nil
	}
	d, ok := m.readerDocument(*tab)
	if !ok {
		return nil
	}
	in := readerInput{Page: guest.page, Area: guest.area, Line: guest.line}
	if d.pdf == nil && guest.line == 0 {
		if !d.shown && !m.showBesideChat(id) {
			m.showReaderTab(id)
		}
		return nil
	}
	_ = m.showReader(d, in) // the note stays when the view is busy
	return nil
}

// hiddenGuest is a document with a guest that no pane shows, or zero.
func (m *App) hiddenGuest() window.TabID {
	found := window.TabID(0)
	for id := range m.panes.guests {
		if active := m.Win.GroupActiveTab(m.Win.GroupOf(id)); (active == nil || active.ID != id) && (found == 0 || id < found) {
			found = id
		}
	}
	if m.guestOf(found) == nil {
		return 0
	}
	return found
}

// guestFooter is the note about hiddenGuest.
func (m *App) guestFooter() (shellfooter.Segment, bool) {
	guest := m.panes.guests[m.hiddenGuest()]
	if guest == nil {
		return shellfooter.Segment{}, false
	}
	return shellfooter.Segment{Text: "● " + guest.sentence(false), Role: ui.ColorAccent2, Action: readerGuestAction, Priority: 0}, true
}

// guestNote is the note over a document. It stands in the last columns of
// the first row, where a page has its margin.
type guestNote struct {
	*ui.Button
	guest  *readerGuest
	tokens *ui.TokenSet
	tab    window.TabID
	stage  func() ui.Rect
	away   func() bool
	text   string
}

func (m *App) addGuestNote(g *mainPaneGroup, tab *window.Tab) {
	if tab == nil || len(g.parts) == 0 {
		return
	}
	body := g.parts[len(g.parts)-1].rect // the content, below the tabs and bars
	guest := m.guestOf(tab.ID)
	if guest == nil {
		return
	}
	n := guest.note
	if n == nil {
		n = &guestNote{Button: ui.NewButton(ui.ComponentID(fmt.Sprintf("main-panes/guest-%d", tab.ID)), "", readerGuestAction), guest: guest, tab: tab.ID}
		guest.note = n
	}
	n.tokens = m.rootHost.Tokens()
	n.SetTokens(n.tokens)
	n.stage, n.away = func() ui.Rect { return body }, func() bool { return false }
	if g.view != nil && g.view.pdf != nil {
		pdf := g.view.pdf
		n.stage = func() ui.Rect {
			r := pdf.Stage()
			r.X, r.Y = r.X+body.X, r.Y+body.Y
			return r
		}
		n.away = func() bool { return !pdf.Sees(guest.page, guest.area) }
	}
	g.add(n, body)
}

// Layout takes only the columns of the text, at the right of the stage.
func (n *guestNote) Layout(ctx ui.LayoutContext, _ ui.Rect) {
	stage := n.stage()
	n.text = n.guest.sentence(rendering.VisibleWidth(n.guest.sentence(false))+6 > stage.W)
	w := rendering.VisibleWidth(n.text) + 5 // the dot, the direction and the edges
	if stage.W < 16 || stage.H < 3 {
		n.Button.Layout(ctx, ui.Rect{})
		return
	}
	w = min(w, stage.W)
	n.Button.Layout(ctx, ui.Rect{X: stage.X + stage.W - w, Y: stage.Y, W: w, H: 1})
}

func (n *guestNote) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := n.Bounds()
	if r.Empty() {
		return
	}
	x, y := ox+r.X, oy+r.Y
	bg, fg, dot := n.tokens.Color(ui.ColorPopupBg), n.tokens.Color(ui.ColorFg), n.tokens.Color(ui.ColorAccent2)
	if ctx.Hovered || ctx.Focused {
		bg = n.tokens.Color(ui.ColorHover)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(bg))
	buf.WriteString(x+1, y, "●", dot, bg, 0)
	buf.WriteString(x+3, y, rendering.TruncateVisual(n.text, r.W-5, "…"), fg, bg, 0)
	if n.away() {
		buf.WriteString(x+r.W-1, y, "›", dot, bg, cell.AttrBold)
	}
}

// Handle goes to the place on a click.
func (n *guestNote) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	res := n.Button.Handle(ctx, evt)
	if res.Action != nil {
		res.Action.Payload = n.tab
	}
	return res
}

func (n *guestNote) Tooltip() (string, ui.Rect, bool) {
	r := n.Bounds()
	return "Go to the place", ui.Rect{W: r.W, H: r.H}, !r.Empty()
}

func (n *guestNote) Semantics() ui.Semantics {
	sem := n.Button.Semantics()
	sem.Label, sem.Description = n.guest.sentence(false), "Go to the place"
	return sem
}
