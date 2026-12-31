package memorybrowser

import (
	"slices"
	"strings"
	"time"

	"crude/agent/memory"
	"crude/tui/ui"
)

// On a phone the browser is a list below its search bar. A tap opens a row
// and a long press has its commands, so the list needs no buttons until rows
// are checked. An open memory, prompt or episode is a page of its own: the
// app bar has its title and Back (PhoneTitle), and its commands stand on the
// bottom margin.

// phoneEmptyRows is the most rows of the status line above the list.
const phoneEmptyRows = 3

// setPhone gives the rows and commands their phone form.
func (s *Screen) setPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone = on
	s.list.list.SetActivateOnClick(on)
	s.status.SetWrap(on, phoneEmptyRows)
	s.syncList()
	s.syncActions()
	s.syncStatus()
}

// PhoneTitle names the open page, or is empty on the list.
func (s *Screen) PhoneTitle() string {
	switch s.page {
	case pageBrowse:
		return ""
	case pageDelete:
		return "Delete"
	}
	switch {
	case s.detail.Prompt.ID != "":
		return "Prompt"
	case s.detail.Record.ID == "":
		return "Episode"
	}
	return "Memory"
}

// recordRow is the row of a memory: its title, then its kind and age. A phone
// shows how its text starts below the title instead. Revisions and evidence
// are on the page of the memory.
func (s *Screen) recordRow(record memory.ScoredRecord) ui.ListItem {
	row := ui.ListItem{ID: record.ID, Label: record.Title, Payload: record}
	kind := []string{strings.ToUpper(record.Kind[:min(1, len(record.Kind))]) + record.Kind[min(1, len(record.Kind)):]}
	switch record.Status {
	case memory.StatusSuperseded:
		kind = append(kind, "replaced")
	case memory.StatusArchived:
		kind = append(kind, "archived")
	}
	if record.UpdatedAt > 0 {
		kind = append(kind, ui.RelativeAge(time.Unix(0, record.UpdatedAt), time.Now()))
	}
	row.Detail = strings.Join(kind, " · ")
	if start, _, _ := strings.Cut(strings.TrimSpace(record.Content), "\n"); s.phone && start != "" {
		row.Detail = start
	}
	if nerd := s.tokens.NerdFont(); nerd && !s.phone {
		row.Icon = ui.MemoryIcon.Nerd
	}
	if record.Pinned {
		row.Trailing[0] = ui.ActionIcon{Text: "Pinned", Nerd: ui.PinnedIcon.Nerd}.ForFont(s.tokens.NerdFont())
	}
	return row
}

// phoneActions are the commands on the bottom margin. Back is in the app bar
// and on the device, and the list has commands only for checked rows.
func (s *Screen) phoneActions(specs []ui.ActionBarButton) []ui.ActionBarButton {
	if s.page == pageBrowse && s.marks().Count() == 0 && s.searchError == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(specs), func(spec ui.ActionBarButton) bool {
		return spec.Action == "memorybrowser.back" && spec.Label == "Back"
	})
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, width, height int) {
	for _, child := range []ui.Component{s.title, s.browseMore, s.actionList, s.actions, s.tabs, s.search, s.status, s.list, s.prompts, s.scrollbar, s.reader} {
		child.Layout(ctx, ui.Rect{})
	}
	s.browseOverflow, s.compactActions = false, false
	bottom := height
	if len(s.actionSpecs) > 0 && s.page != pageMenu {
		s.actions.SetShowRule(false)
		h := min(height, s.actions.HeightAt(ctx, width, height))
		bottom = max(0, height-h-1)
		s.actions.Layout(ctx, ui.Rect{Y: bottom, W: width, H: h})
		bottom = max(0, bottom-1)
	}
	y := 0
	if s.page == pageBrowse {
		s.tabs.SetRuleFullBleed(true)
		s.tabs.SetRuleBleed(ctx.DockRule(width))
		s.tabs.Layout(ctx, ui.Rect{W: width, H: min(ui.StripHeight, height)})
		y = ui.StripHeight + 1
		s.search.Layout(ctx, ui.Rect{Y: y, W: width, H: min(ui.PhoneTargetRows, max(0, bottom-y))})
		y += ui.PhoneTargetRows + 1
	}
	if s.status.Text() != "" && y < bottom {
		h := s.status.Measure(ctx, ui.Loose(width, min(phoneEmptyRows, bottom-y))).H
		s.status.Layout(ctx, ui.Rect{Y: y, W: width, H: h})
		y += h + 1
	}
	body := ui.Rect{Y: y, W: width, H: max(0, bottom-y)}
	bar := func(control *ui.ScrollbarControl) {
		if control.NeededForViewport(body.H) {
			control.Layout(ctx, ui.Rect{X: width - 1, Y: body.Y, W: 1, H: body.H})
		}
	}
	switch s.page {
	case pageBrowse:
		if !s.hasRows() {
			if s.status.Text() == "" {
				s.emptyRect = body
			}
			return
		}
		if s.mode == ModePrompts {
			s.scrollbar.SetScroll(s.prompts.Scroll())
			s.prompts.Layout(ctx, body)
		} else {
			s.scrollbar.SetScroll(s.list.list.Scroll())
			s.list.Layout(ctx, body)
		}
		bar(s.scrollbar)
	case pageEdit:
		s.formScroll.Layout(ctx, ui.Rect{})
		s.form.Layout(ctx, body)
		bar(s.formScroll)
	case pageMenu, pageBrowseActions:
		s.actionList.Layout(ctx, body)
	default:
		s.reader.Layout(ctx, body)
	}
}
