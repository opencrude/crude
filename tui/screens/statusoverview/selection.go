package statusoverview

import (
	"strconv"

	"crude/tui/ui"
)

// Selection commands use the same identities in the header and row menu.
const (
	ActionSelection = "status.selection"
	CopySummaries   = "status.copy-summaries"
	CopyPaths       = "status.copy-paths"
	ShowDetails     = "status.show-details"
	HideDetails     = "status.hide-details"
	ClearSessions   = "status.clear-sessions"
	MarkRead        = "status.mark-read"
	MarkUnread      = "status.mark-unread"
	Dismiss         = "status.dismiss"
)

// Selection identifies the page that issued a group command.
type Selection struct {
	Target *Surface
	Action string
}

// SelectionButtonBounds returns the button's position within the action bar.
func (s *Surface) SelectionButtonBounds(action string) (ui.Rect, bool) {
	return s.utilityActions.ButtonBounds(action)
}

// MarkedItems resolves checked resources in display order, never the cursor.
func (s *Surface) MarkedItems() []Item {
	rows := s.list.list.MarkedRows()
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		if item, ok := s.itemForRow(row); ok {
			items = append(items, item)
		}
	}
	return items
}

// ClearSelection releases the checks without changing the query or disclosure.
func (s *Surface) ClearSelection() { s.list.list.Marks().Clear() }

// SelectionButtons lists the applicable operations for both the header and its menu.
func (s *Surface) SelectionButtons() []ui.ActionBarButton {
	n := s.list.list.Marks().Count()
	if n == 0 {
		return nil
	}
	count := strconv.Itoa(n)
	button := ui.SelectionButton
	clear := button(ui.SelectionClear, "Clear")
	copyRows := button(CopySummaries, "Copy")
	switch s.activeView {
	case ViewNotifications:
		buttons := []ui.ActionBarButton{button(Dismiss, "Dismiss "+count)}
		read, unread := false, false
		for id := range s.list.list.Marks().IDs() {
			if s.items[id].NotificationUnread {
				unread = true
			} else {
				read = true
			}
			if read && unread {
				break
			}
		}
		if unread {
			buttons = append(buttons, button(MarkRead, "Mark read"))
		}
		if read {
			buttons = append(buttons, button(MarkUnread, "Mark unread"))
		}
		return append(buttons, copyRows, clear)
	case ViewSessions:
		label := "Clear " + count + " sessions…"
		if n == 1 {
			label = "Clear 1 session…"
		}
		// Never give the destructive operation and deselection the same name.
		return []ui.ActionBarButton{button(ClearSessions, label), copyRows, button(ShowDetails, "Show details"), button(HideDetails, "Hide details"), button(ui.SelectionClear, "Deselect all")}
	default:
		buttons := []ui.ActionBarButton{button(ShowDetails, "Show details"), button(HideDetails, "Hide details"), button(CopySummaries, "Copy "+count)}
		for id := range s.list.list.Marks().IDs() {
			if s.items[id].FilePath == "" {
				return append(buttons, clear)
			}
		}
		return append(buttons, button(CopyPaths, "Copy paths"), clear)
	}
}
