package launcher

import (
	"strings"

	"crude/tui/ui"
)

// besideWidth is the width of a phone on its side, which puts the workspaces
// beside the cards.
const besideWidth = 72

func (s *Screen) phoneChildren() []ui.Component { return []ui.Component{s.newSession, s.resume} }

func (s *Screen) chat() ui.ListItem {
	if len(s.chats) == 0 {
		return ui.ListItem{}
	}
	return s.chats[0]
}

func (s *Screen) hasChat() bool { return s.chat().ID != "" }

// syncCards writes the two cards and reports a change.
func (s *Screen) syncCards() bool {
	text := CardText{Icon: ui.ActionIcon{Text: "+", Nerd: ui.AgentIcon.Nerd}.ForFont(s.tokens.NerdFont()), Title: "New session", Detail: "Start a chat with an agent"}
	if s.starting {
		text = CardText{Icon: ui.ActivityDot(s.frame), Title: "Starting session", Detail: "The chat opens when it is ready"}
	}
	changed := s.newSession.Show(text, nil)
	chat := s.chat()
	text = CardText{Icon: ui.ActionIcon{Text: "»", Nerd: ui.HistoryIcon.Nerd}.ForFont(s.tokens.NerdFont()), Title: "Continue " + chat.Label, Detail: chat.LabelSuffix, Note: chat.Detail}
	switch {
	case text.Detail != "":
	case strings.Contains(chat.Label, " "): // the title of a chat, not a name
		text.Title, text.Detail = "Continue", chat.Label
	default:
		text.Detail = "Go back to this chat"
	}
	return s.resume.Show(text, chat) || changed
}

// hasSearch reports whether the page shows its search field: a list too long
// to see at a glance has one.
func (s *Screen) hasSearch() bool { return s.filterOn || len(s.infos) >= SearchFrom }

// layoutPhone places the page on the phone grid: the cards on the side margin, the
// other workspaces as touch rows, and New workspace as a quiet button on the
// bottom margin. A search takes the page, as the keyboard leaves half a
// screen. A phone on its side puts the workspaces beside the cards.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.syncCards()
	page := ui.Rect{W: max(0, r.W), H: max(0, r.H)}
	m := ui.PhoneMargin
	content := ui.Rect{X: m, Y: 1, W: max(0, page.W-2*m), H: max(0, page.H-1)}
	action := ui.Rect{X: m, Y: page.H - 1 - ui.PhoneTargetRows, W: content.W, H: ui.PhoneTargetRows}
	if action.Y <= content.Y {
		action = ui.Rect{} // no room below the first card
	}
	bottom := action.Y - 1
	switch beside := page.W >= besideWidth; {
	case s.filterOn:
		s.newSession.Layout(ctx, ui.Rect{})
		bottom = page.H
	case beside:
		half := (content.W - 2*m) / 2
		s.layoutCards(ctx, ui.Rect{X: m, Y: 1, W: half, H: content.H}, page.H >= 2*CardRows+ui.PhoneTargetRows+4)
		action.W, bottom = half, page.H
		s.openWorkspace.Layout(ctx, action)
		content.X, content.W = m+half+2*m, content.W-half-2*m
	default:
		content.Y = s.layoutCards(ctx, content, true) + 1
		s.openWorkspace.Layout(ctx, action)
	}
	if s.list.rows.SetPhoneWidth(content.W) {
		s.syncList()
	}
	if len(s.infos) == 0 && s.loadError == "" && !s.loading {
		return
	}
	row := content.Y
	if !s.filterOn {
		s.layoutPlaceTitle(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: min(1, max(0, bottom-row))})
		row += 2
	}
	if s.hasSearch() {
		s.search.Layout(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: min(ui.PhoneTargetRows, max(0, bottom-row))})
		row += ui.PhoneTargetRows + 1
	}
	height := max(0, bottom-row)
	// A marked row reaches one column past its text, which stays on the
	// margin; the scrollbar stands in the margin.
	s.list.Layout(ctx, ui.Rect{X: content.X - 1, Y: row, W: content.W + 2, H: height})
	s.empty.Layout(ctx, ui.Rect{X: content.X, Y: row, W: content.W, H: height})
	s.scrollbar.Layout(ctx, ui.Rect{X: page.W - 1, Y: row, W: 1, H: height})
}

// layoutPlaceTitle places the title of the workspaces. A list that could not
// load has Try again at the end of its title.
func (s *Screen) layoutPlaceTitle(ctx ui.LayoutContext, r ui.Rect) {
	s.placeTitle.text, s.placeTitle.note = "Other workspaces", ""
	switch {
	case s.loadError != "":
		s.placeTitle.note = "Not up to date"
		w := min(ui.ButtonWidth("Try again"), r.W)
		s.retry.Layout(ctx, ui.Rect{X: r.X + r.W - w, Y: r.Y, W: w, H: r.H})
		r.W = max(0, r.W-w-1)
	case s.loading && len(s.infos) == 0:
		s.placeTitle.note = "Loading…"
	}
	s.placeTitle.Layout(ctx, r)
}

// layoutCards stacks the cards at the start of page and returns the row after
// them and a blank row. Without room, each card has one line of text and no
// blank row.
func (s *Screen) layoutCards(ctx ui.LayoutContext, page ui.Rect, roomy bool) int {
	height, gap := CardRows, 1
	if !roomy {
		height, gap = cardShortRows, 0
	}
	first := ui.Rect{X: page.X, Y: page.Y, W: page.W, H: min(height, page.H)}
	next := page.Y + height
	if s.hasChat() {
		second := first
		second.Y = first.Y + height + gap
		second.H = max(0, min(height, page.Y+page.H-second.Y))
		next = second.Y + height
		s.resume.Layout(ctx, second)
	}
	s.newSession.Layout(ctx, first)
	return next + 1
}
