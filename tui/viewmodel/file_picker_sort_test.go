package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/tui/viewstate"
	"crude/tui/wm"
)

func openSortTestPicker(t *testing.T, app *App, mode filepickerscreen.Mode) {
	t.Helper()
	app.windowManager = wm.NewWindowManager()
	app.overlayHost = ui.NewOverlayHost(app.windowManager)
	app.FilePicker = filepickerscreen.New(app.Theme)
	app.FilePicker.Open(t.TempDir(), mode, nil)
	app.openFilePickerWindow()
}

// The order chosen in one file window applies to the next one, and to the
// next start through view memory. The default order is not saved.
func TestFileWindowSortIsRememberedAcrossWindowsAndStarts(t *testing.T) {
	app := newFullTestApp(t)
	openSortTestPicker(t, app, filepickerscreen.ModeOpenFile)
	before := app.viewMemoryMarks()
	if memory := app.captureViewMemory(); memory.FileSort != nil {
		t.Fatalf("default order was saved: %+v", memory.FileSort)
	}
	menu := app.FilePicker.SortMenu(func(cmd tea.Cmd) { app.Update(cmd()) })
	chose := false
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Date modified" {
				item.Action()
				chose = true
			}
		}
	}
	if !chose {
		t.Fatal("the sort menu has no Date modified row")
	}
	newest := filetree.SortOrder{Key: filetree.SortModified, Descending: true, FoldersFirst: true}
	if app.viewMemoryMarks() == before {
		t.Fatal("choosing an order did not mark view memory dirty")
	}
	saved := app.captureViewMemory()
	if saved.FileSort == nil || *saved.FileSort != (viewstate.FileSort{Key: viewstate.FileSortModified, Descending: true, FoldersFirst: true}) {
		t.Fatalf("saved order = %+v", saved.FileSort)
	}

	app.overlayHost.Close(ui.OverlayFilePicker)
	openSortTestPicker(t, app, filepickerscreen.ModeSaveFile)
	if got := app.FilePicker.SortOrder(); got != newest {
		t.Fatalf("next window order = %+v, want %+v", got, newest)
	}

	restarted := newFullTestApp(t)
	restarted.installViewMemory(saved)
	openSortTestPicker(t, restarted, filepickerscreen.ModeOpenFile)
	if got := restarted.FilePicker.SortOrder(); got != newest {
		t.Fatalf("order after a restart = %+v, want %+v", got, newest)
	}
	restarted.installViewMemory(viewstate.Memory{})
	openSortTestPicker(t, restarted, filepickerscreen.ModeOpenFile)
	if got := restarted.FilePicker.SortOrder(); got != filetree.DefaultSortOrder() {
		t.Fatalf("empty view memory kept order %+v", got)
	}
}
