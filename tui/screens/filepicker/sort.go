package filepicker

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/ui"
)

// SortID is the sort control on the search row. It names the current order
// and opens the sort menu; the same choices are in the list's menu.
const SortID ui.ComponentID = "filepicker/sort"

const actionSort = "filepicker.sort"

// SortMenuMsg asks the host to open the sort menu below the sort control.
type SortMenuMsg struct{ Screen *Screen }

// SortChangedMsg reports an order the user chose, so the host can remember
// it for the next file window.
type SortChangedMsg struct {
	Screen *Screen
	Order  filetree.SortOrder
}

// sortButton routes Tab between the search field, New Folder and the list,
// in the order they appear on screen.
type sortButton struct {
	*ui.Button
	owner *Screen
}

func (b *sortButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyTab && b.owner != nil {
		s := b.owner
		if evt.Key.Mod.Contains(tea.ModShift) {
			s.FocusFilter()
		} else {
			s.focusAfterSort()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return b.Button.Handle(ctx, evt)
}

type sortKey struct {
	key   filetree.SortKey
	label string
}

// sortKeys are the keys of the sort menu, in its order.
var sortKeys = []sortKey{{filetree.SortName, "Name"}, {filetree.SortModified, "Date modified"}, {filetree.SortSize, "Size"}, {filetree.SortType, "Type"}}

// offeredSortKeys are the keys this window offers. Folders have no size or
// type of their own, so a folder window sorts by name or date.
func (s *Screen) offeredSortKeys() []sortKey {
	if s.mode == ModeFolder {
		return sortKeys[:2]
	}
	return sortKeys
}

// SortOrder is the order of the browsed folders: the chosen order, or names
// when this window does not offer the chosen key.
func (s *Screen) SortOrder() filetree.SortOrder {
	order := s.sortOrder
	if !slices.ContainsFunc(s.offeredSortKeys(), func(k sortKey) bool { return k.key == order.Key }) {
		order.Key, order.Descending = filetree.SortName, false
	}
	return order
}

// SetSortOrder orders every loaded folder and keeps the order for later
// folders and later openings. Search results keep their ranking: shallow
// matches stay first whatever the order.
func (s *Screen) SetSortOrder(order filetree.SortOrder) {
	if s == nil || s.sortOrder == order {
		return
	}
	s.sortOrder = order
	if s.browseModel != nil {
		s.browseModel.SetSortOrder(s.SortOrder())
	}
	s.syncSortEnabled()
	s.sync()
}

// syncSortEnabled leaves the label to the navigation layout.
func (s *Screen) syncSortEnabled() {
	if s.sort == nil {
		return
	}
	s.sort.SetDisabled(!s.active || s.creating || s.savePending)
}

// SortLabel names an order in the words of the menu: "Name A–Z",
// "Newest first", "Largest first" or "Type A–Z".
func SortLabel(order filetree.SortOrder) string {
	direction := sortDirectionLabel(order.Key, order.Descending)
	switch order.Key {
	case filetree.SortModified, filetree.SortSize:
		return upperFirst(direction)
	case filetree.SortType:
		return "Type " + direction
	default:
		return "Name " + direction
	}
}

// sortDirectionLabel says what comes first, in the words of the key.
func sortDirectionLabel(key filetree.SortKey, descending bool) string {
	switch key {
	case filetree.SortModified:
		if descending {
			return "newest first"
		}
		return "oldest first"
	case filetree.SortSize:
		if descending {
			return "largest first"
		}
		return "smallest first"
	default:
		if descending {
			return "Z–A"
		}
		return "A–Z"
	}
}

// naturalDescending is the direction a key starts with: names from A, the
// newest and the largest files first, as native file windows do.
func naturalDescending(key filetree.SortKey) bool {
	return key == filetree.SortModified || key == filetree.SortSize
}

// SortMenu is the sort choice of the list menu and of the sort control.
// dispatch receives the command that reports the chosen order to the host.
func (s *Screen) SortMenu(dispatch func(tea.Cmd)) *ui.ContextMenuState {
	if s == nil || !s.active {
		return nil
	}
	epoch := s.openEpoch
	apply := func(order filetree.SortOrder) func() {
		return func() {
			if !s.active || s.openEpoch != epoch {
				return
			}
			s.SetSortOrder(order)
			if dispatch != nil {
				dispatch(func() tea.Msg { return SortChangedMsg{Screen: s, Order: order} })
			}
		}
	}
	current := s.SortOrder()
	keys := s.offeredSortKeys()
	byKey := make([]ui.ContextMenuItem, 0, len(keys))
	for _, k := range keys {
		order := current
		if order.Key != k.key {
			order.Key, order.Descending = k.key, naturalDescending(k.key)
		}
		byKey = append(byKey, ui.ContextMenuItem{ID: "sort-key:" + k.label, Label: k.label, Checked: current.Key == k.key, Action: apply(order)})
	}
	direction := make([]ui.ContextMenuItem, 0, 2)
	for _, descending := range []bool{naturalDescending(current.Key), !naturalDescending(current.Key)} {
		order := current
		order.Descending = descending
		label := sortDirectionLabel(current.Key, descending)
		direction = append(direction, ui.ContextMenuItem{ID: "sort-direction:" + label, Label: upperFirst(label), Checked: current.Descending == descending, Action: apply(order)})
	}
	sections := []ui.ContextMenuSection{{SectionLabel: "Sort by", Items: byKey}, {SectionLabel: "Order", Items: direction}}
	if s.mode != ModeFolder {
		folders := current
		folders.FoldersFirst = !current.FoldersFirst
		sections = append(sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{ID: "sort-folders-first", Label: "Folders first", Checked: current.FoldersFirst, Action: apply(folders)}}})
	}
	return &ui.ContextMenuState{Title: "Sort", Sections: sections}
}

// sortSubmenu is the "Sort by" row of the list menu; Detail names the order.
func (s *Screen) sortSubmenu(dispatch func(tea.Cmd)) (ui.ContextMenuItem, bool) {
	menu := s.SortMenu(dispatch)
	if menu == nil {
		return ui.ContextMenuItem{}, false
	}
	return ui.ContextMenuItem{Label: "Sort by", Detail: SortLabel(s.SortOrder()), Submenu: menu}, true
}

func upperFirst(text string) string {
	if text == "" || text[0] < 'a' || text[0] > 'z' {
		return text
	}
	return string(text[0]-'a'+'A') + text[1:]
}
