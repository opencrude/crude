package statusoverview

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// A phone has no room to open an item's details inside the list. A row shows
// what the item is about with its time below it, and a tap opens it: the
// owner of the list decides what that means (OpenMsg). A long press opens the
// row's menu, as in every phone list.

// OpenMsg reports a tap on the row of an item on a phone.
type OpenMsg struct {
	Item   Item
	Target *Surface
}

// phoneRow is the row of an item. A prompt is known by its text, which a
// desktop has beside the time.
func phoneRow(item Item) ui.ListItem {
	row := ui.ListItem{ID: item.ID, Label: item.Label, Detail: item.Summary, Icon: item.Icon, IconTone: item.IconTone, Payload: statusRow{ItemID: item.ID}}
	row.RegularLabel = item.NotificationID != "" && !item.NotificationUnread
	if item.Context != "" {
		row.Label, row.Detail = item.Context, item.Label
		if item.Summary != "" {
			row.Detail += ui.TableSep + item.Summary
		}
	}
	return row
}

// openPhoneItem answers the tap on the selected row.
func (s *Surface) openPhoneItem() tea.Cmd {
	item, ok := s.Selected()
	if !ok {
		return nil
	}
	return func() tea.Msg { return OpenMsg{Item: item, Target: s} }
}

// layoutPhone places the search bar and the list as touch rows.
func (s *Surface) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	if !s.docked {
		ctx.DockInset = max(ctx.DockInset, 1) // the sheet has the margins already
	} else if n := s.list.list.Marks().Count(); n == 0 {
		s.list.list.SetFlatRows(true)
	}
	s.search.Layout(ctx, ui.Rect{W: r.W, H: min(ui.PhoneTargetRows, r.H)})
	top := min(ui.PhoneTargetRows+ui.PhoneSearchGap(r.H), r.H)
	area := ui.Rect{Y: top, W: r.W, H: r.H - top}
	s.list.Layout(ctx, s.listScroll.LayoutRight(ctx, area, 0))
	s.listWidth = s.list.Bounds().W
}
