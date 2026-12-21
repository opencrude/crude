package settingspages

import (
	"fmt"
	"reflect"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func (view *capabilityStoreView) rowID(i int) string { return view.Items()[i].ID }

func (view *capabilityStoreView) targets(id string) (int, []captypes.Entry) {
	index := -1
	var entries []captypes.Entry
	for i, item := range view.Items() {
		if item.ID == id {
			index = i
		} else if !view.marks.Has(id) || !view.marks.Has(item.ID) {
			continue
		}
		entry, ok := item.Payload.(captypes.Entry)
		if !ok {
			return -1, nil
		}
		entries = append(entries, entry)
	}
	return index, entries
}

func (s *WorkspaceSettingsSurface) storeMenu(msg RowMenuMsg, apply func(ui.EventResult), copyText func(string) tea.Cmd) *ui.ContextMenuState {
	c := s.capCatalog
	view := c.store
	index, entries := view.targets(msg.ID)
	if index < 0 {
		return nil
	}
	menu := &ui.ContextMenuState{Title: entries[0].Name}
	var items []ui.ContextMenuItem
	add := func(label string, fn func(int) ui.EventResult) {
		items = append(items, ui.ContextMenuItem{Label: label, Action: func() {
			i, current := view.targets(msg.ID)
			if i >= 0 && s.current(msg) && !s.Busy() && reflect.DeepEqual(current, entries) {
				apply(fn(i))
			}
		}})
	}
	if len(entries) == 1 {
		open := func(label, id string) {
			add(label, func(i int) ui.EventResult {
				// A row action keeps the checks, like every other list.
				view.SelectIndex(i)
				return c.HandleAction(ui.EventContext{}, ui.Action{ID: id})
			})
		}
		label := "Open details"
		if c.kind == "source" {
			label = "Edit source"
		}
		open(label, "settings.capability.inspect")
		if b := c.storeButton(entries[0], view.Bounds().W); b.Action != "settings.capability.inspect" && !b.Disabled {
			open(b.Label+"…", b.Action)
		}
	} else {
		menu.Title = fmt.Sprintf("%d selected", len(entries))
	}
	add("Copy names", func(int) ui.EventResult {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name)
		}
		return ui.EventResult{Cmd: copyText(strings.Join(names, "\n"))}
	})
	add("Copy IDs", func(int) ui.EventResult {
		var ids []string
		for _, e := range entries {
			ids = append(ids, e.ID)
		}
		return ui.EventResult{Cmd: copyText(strings.Join(ids, "\n"))}
	})
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
	items = nil
	if len(entries) == 1 {
		label := "Select row"
		if view.marks.Has(msg.ID) {
			label = "Deselect row"
		}
		add(label, func(int) ui.EventResult { view.marks.Toggle(msg.ID); return c.changed() })
	}
	if view.marks.Count() < len(view.Items()) {
		add("Select all results", func(int) ui.EventResult { view.marks.SelectAll(len(view.Items()), view.rowID); return c.changed() })
	}
	if view.marks.Count() > 0 {
		add("Clear selection", func(int) ui.EventResult { view.marks.Clear(); return c.changed() })
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
	return menu
}
