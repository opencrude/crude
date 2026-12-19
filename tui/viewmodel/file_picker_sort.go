package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/tui/viewstate"
)

// openFilePickerSortMenu opens the sort choices below the file window's sort
// control. A late request from a closed or replaced window opens nothing.
func (m *App) openFilePickerSortMenu(msg filepickerscreen.SortMenuMsg) tea.Cmd {
	if msg.Screen == nil || msg.Screen != m.FilePicker || !msg.Screen.IsOpen() || m.overlayHost == nil {
		return nil
	}
	fw := m.overlayHost.Window(ui.OverlayFilePicker)
	host := windowContentHost(fw)
	if host == nil {
		return nil
	}
	anchor, ok := host.ScreenRect(filepickerscreen.SortID)
	if !ok || anchor.Empty() {
		return nil
	}
	x, y := fw.Position()
	anchor.X, anchor.Y = anchor.X+x, anchor.Y+y
	menu := msg.Screen.SortMenu(func(cmd tea.Cmd) {
		m.menus.command = cmd
		m.markFilePickerDirty()
	})
	return m.openMenuFor(anchor, menu)
}

// rememberFilePickerSort keeps this client's order for the next file window
// and for the next start, through view memory.
func (m *App) rememberFilePickerSort(msg filepickerscreen.SortChangedMsg) {
	if msg.Screen != m.FilePicker {
		return
	}
	order := msg.Order
	m.panes.filePickerSort = &order
	m.markFilePickerDirty()
}

// applyFilePickerSort gives a file window the order this client chose last.
func (m *App) applyFilePickerSort() {
	if m.FilePicker == nil {
		return
	}
	order := filetree.DefaultSortOrder()
	if m.panes.filePickerSort != nil {
		order = *m.panes.filePickerSort
	}
	m.FilePicker.SetSortOrder(order)
}

// fileSortKeys names each sort key in view memory.
var fileSortKeys = []struct {
	key  filetree.SortKey
	name string
}{
	{filetree.SortName, viewstate.FileSortName},
	{filetree.SortModified, viewstate.FileSortModified},
	{filetree.SortSize, viewstate.FileSortSize},
	{filetree.SortType, viewstate.FileSortType},
}

// fileSortMemory is the saved form of the chosen order; the default order
// is not saved.
func fileSortMemory(order *filetree.SortOrder) *viewstate.FileSort {
	if order == nil || *order == filetree.DefaultSortOrder() {
		return nil
	}
	for _, k := range fileSortKeys {
		if k.key == order.Key {
			return &viewstate.FileSort{Key: k.name, Descending: order.Descending, FoldersFirst: order.FoldersFirst}
		}
	}
	return nil
}

func fileSortFromMemory(memory *viewstate.FileSort) *filetree.SortOrder {
	if memory == nil {
		return nil
	}
	for _, k := range fileSortKeys {
		if k.name == memory.Key {
			return &filetree.SortOrder{Key: k.key, Descending: memory.Descending, FoldersFirst: memory.FoldersFirst}
		}
	}
	return nil
}
