package boardbrowser

import (
	"fmt"
	"slices"
	"time"

	"crude/agent/collaboration"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/workspace"
)

// On a phone the Board is a list below its search bar. A tap opens a thread
// or an agent as a page of its own, with its title and Back in the app bar
// (PhoneTitle). A button shows only when there is more to read.

// phoneStatusRows is the most rows of a message above the list.
const phoneStatusRows = 3

// setPhone gives the commands their phone form.
func (s *Screen) setPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone, s.actionsMenu = on, false
	s.updateRows()
}

// PhoneTitle names the open thread or agent, or is empty on the lists.
func (s *Screen) PhoneTitle() string {
	switch s.thread {
	case "":
		return ""
	case "agent":
		if row, ok := s.table.Selected(); ok {
			if participant, ok := row.Payload.(workspace.BoardParticipant); ok {
				return participant.Name
			}
		}
		return "Agent"
	}
	return "Thread"
}

// PhoneMenu implements ui.PhoneMenu.
func (s *Screen) PhoneMenu() []ui.ActionBarButton {
	if s.snapshot.Page.Snapshot <= s.snapshot.Page.HumanReadThrough {
		return nil
	}
	return []ui.ActionBarButton{{Label: "Mark as read", Action: "board.mark-read", Enabled: true}}
}

// phoneActions drops the commands that a phone has in its app bar: Back and
// the menu.
func phoneActions(buttons []ui.ActionBarButton) []ui.ActionBarButton {
	return slices.DeleteFunc(buttons, func(b ui.ActionBarButton) bool {
		return b.Action == "board.back" || b.Action == "board.mark-read"
	})
}

// phoneEventRow is the row of a message: who wrote to whom, then its kind when
// it is more than a message, its age and how it starts.
func phoneEventRow(event collaboration.Event, body string) ui.TableRow {
	return ui.TableRow{ID: event.ID, Payload: event, Cells: []ui.TableCell{
		{Text: senderName(event) + " → " + recipientNames(event.Recipients)},
		{Text: eventType(event.Kind)},
		{Text: ui.RelativeAge(event.CreatedAt, time.Now())},
		{Text: body},
	}}
}

// phoneParticipant says what an agent does now.
func phoneParticipant(p workspace.BoardParticipant) string {
	state, work := participantState(p)
	return fmt.Sprintf("%s\n%s\n\n%s", p.Name, state, work)
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, width, height int) {
	for _, child := range []ui.Component{s.tabs, s.filter, s.selection, s.bar, s.overflowActions, s.narrowActions, s.table, s.scroll, s.detail} {
		child.Layout(ctx, ui.Rect{})
	}
	s.moreActions, s.compactActions = false, false
	bottom := height
	if len(s.actionSpecs) > 0 {
		h := min(height, s.bar.HeightAt(ctx, width, height))
		bottom = max(0, height-h-1)
		s.bar.Layout(ctx, ui.Rect{Y: bottom, W: width, H: h})
		bottom = max(0, bottom-1)
	}
	y := 0
	if s.thread == "" {
		s.tabs.SetRuleBleed(ctx.DockRule(width))
		s.tabs.Layout(ctx, ui.Rect{W: width, H: min(ui.StripHeight, height)})
		y = ui.StripHeight + 1
		header := ui.Rect{Y: y, W: width, H: min(ui.PhoneTargetRows, max(0, bottom-y))}
		if marked := s.table.Marks().Count(); marked > 0 {
			s.selection.LayoutSelection(ctx, header, 0, marked)
		} else {
			s.filter.Layout(ctx, header)
		}
		y += ui.PhoneTargetRows + 1
	}
	s.statusY = y
	if lines := s.phoneStatus(width); len(lines) > 0 {
		y += len(lines) + 1
	}
	body := ui.Rect{Y: y, W: width, H: max(0, bottom-y)}
	if s.thread != "" {
		s.detail.Layout(ctx, body)
		return
	}
	s.table.Layout(ctx, body)
	if s.scroll.NeededForViewport(body.H) {
		s.scroll.Layout(ctx, ui.Rect{X: width - 1, Y: body.Y, W: 1, H: body.H})
	}
}

// phoneStatus is the message above the list, in lines: what the Board waits
// for or could not do.
func (s *Screen) phoneStatus(width int) []string {
	text, role := s.status(width)
	if role == ui.ColorMuted && (!s.loading || len(s.table.Rows()) != 0) {
		return nil
	}
	lines := rendering.WordWrap(text, max(1, width))
	return lines[:min(len(lines), phoneStatusRows)]
}

// emptyState is the page in place of an empty list. It is false while there
// are rows, or a message about the Board to read.
func (s *Screen) emptyState() (ui.EmptyState, bool) {
	if s.thread != "" || len(s.table.Rows()) > 0 || s.loading || s.errorText != "" || s.statusStale {
		return ui.EmptyState{}, false
	}
	state := ui.EmptyState{Icon: ui.ActionIcon{Nerd: "\uf01c"}, Title: "No agents yet", Hint: "The agents of this workspace show here."}
	switch {
	case s.filter.Value() != "":
		return ui.NoMatches, true
	case s.page == "reports":
		state.Title, state.Hint = "No reports yet", "Agents publish the results of their work here."
	case s.page == "threads":
		state.Title, state.Hint = "No messages yet", "Agents write to each other here."
	}
	return state, true
}
