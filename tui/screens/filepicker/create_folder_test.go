package filepicker

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

func TestCreateFolderPickerKeyboardValidationAndLifecycle(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown}) // selected folder is the parent
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Layout()
	if result.Cmd != nil || !screen.CreatingFolder() || host.Focused() != FolderNameID {
		t.Fatalf("New Folder did not open its name field: %#v focus=%s", result, host.Focused())
	}
	buf := surface.NewCellBuffer(80, 14)
	host.Paint(buf)
	text := pickerBufferText(buf)
	if screen.actions.Bounds().Y != screen.folderName.Bounds().Y || screen.tree.Bounds().Empty() || screen.folderName.Bounds().Y != screen.tree.Bounds().Y+1 || strings.Contains(text, "NEW FOLDER") {
		t.Fatal("name field did not follow its parent in the tree:\n" + text)
	}
	for _, want := range []string{"Search folders", "src", "Folder name", "Create", "Cancel"} {
		if !strings.Contains(text, want) {
			t.Fatalf("creation screen missing %q:\n%s", want, text)
		}
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil || !strings.Contains(screen.errText, "folder name") {
		t.Fatalf("empty name was not rejected: %#v %q", result, screen.errText)
	}
	host.Handle(tea.PasteMsg{Content: "../escape"})
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil || !strings.Contains(screen.errText, "single name") {
		t.Fatalf("path traversal was not rejected: %#v %q", result, screen.errText)
	}
	screen.folderName.SetValue("project")
	request := commandMessage[CreateFolderMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !request.ValidFor(screen) || request.Parent != pickerPath("src") || request.Name != "project" {
		t.Fatalf("wrong creation request: %#v", request)
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil {
		t.Fatal("pending creation was submitted twice")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !screen.CreatingFolder() {
		t.Fatal("pending creation was dismissed as if cancelled")
	}
	if !screen.CompleteCreateFolderFor(request.Intent(), errors.New("permission denied")) {
		t.Fatal("failure not accepted")
	}
	if screen.folderName.Value() != "project" || !screen.CreatingFolder() || !strings.Contains(screen.errText, "permission denied") {
		t.Fatal("failure discarded the name or its explanation")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	host.Layout()
	if screen.CreatingFolder() || screen.FocusedPath() != pickerPath("src") {
		t.Fatal("cancel did not restore the original selection")
	}
	if screen.CompleteCreateFolderFor(request.Intent(), nil) {
		t.Fatal("cancelled operation settled a later picker state")
	}
}

func TestNewFolderOnlyInWorkspacePickerAndBounded(t *testing.T) {
	for _, mode := range []Mode{ModeFile, ModeOpenFile, ModeFolder} {
		screen, host := pickerHost(t, mode)
		buf := surface.NewCellBuffer(80, 14)
		host.Paint(buf)
		if got := strings.Contains(pickerBufferText(buf), "New Folder"); got != (mode == ModeFolder) {
			t.Fatalf("mode %d: New Folder visible=%v", mode, got)
		}
		if mode != ModeFolder {
			screen.HandleAction(ui.EventContext{}, ui.Action{ID: "filepicker.new-folder"})
			if screen.CreatingFolder() {
				t.Fatal("file picker admitted folder creation")
			}
		}
	}
	for _, size := range []ui.Size{{W: 60, H: 18}, {W: 30, H: 12}, {W: 8, H: 5}, {W: 2, H: 1}} {
		screen, host := pickerHost(t, ModeFolder)
		screen.HandleAction(ui.EventContext{}, ui.Action{ID: "filepicker.new-folder"})
		host.Resize(size.W, size.H)
		host.Layout()
		for _, child := range screen.Children() {
			r := child.Bounds()
			if r.X < 0 || r.Y < 0 || r.X+r.W > size.W || r.Y+r.H > size.H {
				t.Fatalf("size=%+v child=%s bounds=%+v", size, child.ID(), r)
			}
		}
		host.Paint(surface.NewCellBuffer(size.W, size.H))
	}
}

func TestNewFolderMouseAndUnknownOutcomeDoesNotReplay(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	b := screen.newFolder.Bounds()
	if b.Empty() {
		t.Fatal("New Folder button is missing")
	}
	host.Handle(tea.MouseClickMsg{X: b.X + 1, Y: b.Y, Button: tea.MouseLeft})
	host.Layout()
	if !screen.CreatingFolder() || host.Focused() != FolderNameID {
		t.Fatal("pointer did not enter the folder name field")
	}
	host.Handle(tea.PasteMsg{Content: "project"})
	request := commandMessage[CreateFolderMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !screen.CompleteCreateFolderFor(request.Intent(), ErrFolderCreationUnknown) {
		t.Fatal("uncertain result was not applied")
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil {
		t.Fatal("uncertain creation was replayed")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.CreatingFolder() {
		t.Fatal("cannot return to inspect the parent")
	}
}

func TestNewFolderReverseTabReachesCancel(t *testing.T) {
	screen, host := pickerHost(t, ModeFolder)
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "filepicker.new-folder"})
	host.Layout()
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if host.Focused() != ActionsID {
		t.Fatal("reverse Tab did not reach the actions")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if screen.CreatingFolder() {
		t.Fatal("reverse Tab did not focus Cancel")
	}
}

func TestDrivesNavigateAndCancelKeepsFilteredParent(t *testing.T) {
	s, h := pickerHost(t, ModeFolder)
	s.SetDrives([]string{`C:\`, `D:\`})
	h.Resize(38, 12)
	h.Layout()
	buf := surface.NewCellBuffer(38, 12)
	h.Paint(buf)
	places := s.drives.Bounds()
	if places.Empty() || places.X+places.W >= s.tree.Bounds().X || places.Y != s.breadcrumb.Bounds().Y || s.tree.Bounds().Y != places.Y+1 || strings.Contains(pickerBufferText(buf), "[ C: ]") {
		t.Fatalf("locations must be beside the folders:\n%s", pickerBufferText(buf))
	}
	row := -1
	for y := range places.H {
		if strings.Contains(strings.Split(pickerBufferText(buf), "\n")[places.Y+y], "D:") {
			row = y
			break
		}
	}
	if row < 0 {
		t.Fatal("D: is not in the location list")
	}
	result := h.Handle(tea.MouseClickMsg{X: places.X + 2, Y: places.Y + row, Button: tea.MouseLeft})
	nav := commandMessage[NavigateMsg](t, result)
	if nav.Path != `D:\` || !nav.ValidFor(s) {
		t.Fatal(nav)
	}
	s.FocusFilter()
	h.Handle(tea.KeyPressMsg{Code: 's', Text: "s"})
	h.Handle(tea.KeyPressMsg{Code: 'c', Text: "c"})
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	before := s.FocusedPath()
	button := s.newFolder.Bounds()
	if button.Empty() {
		t.Fatal("New Folder is not reachable")
	}
	h.Handle(tea.MouseClickMsg{X: button.X + 1, Y: button.Y, Button: tea.MouseLeft})
	h.Layout()
	if s.tree.Bounds().Empty() || !s.tree.Bounds().Contains(s.folderName.Bounds().X, s.folderName.Bounds().Y) {
		t.Fatalf("New Folder: tree=%v field=%v focus=%s", s.tree.Bounds(), s.folderName.Bounds(), h.Focused())
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if s.filter.field.Value() != "sc" || s.FocusedPath() != before {
		t.Fatal("cancel lost the search or selected parent")
	}
}

func TestWorkspacePickerLocationsAndDraftSurviveResize(t *testing.T) {
	s, h := pickerHost(t, ModeFolder)
	var roots []string
	for letter := 'A'; letter <= 'Z'; letter++ {
		roots = append(roots, string(letter)+`:\`)
	}
	s.SetDrives(roots)
	for _, width := range []int{90, 38, 30} {
		h.Resize(width, 10)
		h.Layout()
		if s.tree.Bounds().H < 4 || s.drives.Bounds().H != s.tree.Bounds().H+1 {
			t.Fatalf("drives displaced the folders at %d: %v", width, s.tree.Bounds())
		}
	}
	h.Focus(FilterID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if h.Focused() != DrivesID {
		t.Fatal("cannot focus locations")
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	nav := commandMessage[NavigateMsg](t, h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if nav.Path != `Z:\` {
		t.Fatal(nav.Path)
	}
	h.Focus(ListID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "filepicker.new-folder"})
	h.Handle(tea.PasteMsg{Content: "Draft"})
	for _, w := range []int{90, 44, 32, 90} {
		h.Resize(w, 12)
		h.Layout()
		b := surface.NewCellBuffer(w, 12)
		h.Paint(b)
		text := pickerBufferText(b)
		f := s.folderName.Bounds()
		if !s.tree.Bounds().Contains(f.X, f.Y) || f.Y != s.tree.Bounds().Y+1 || !strings.Contains(text, "Draft") || !strings.Contains(text, "Create") || !strings.Contains(text, "Cancel") {
			t.Fatalf("draft at %d: %v\n%s", w, f, text)
		}
	}
	cancel, ok := s.actions.ButtonBounds("filepicker.create.cancel")
	if !ok {
		t.Fatal("missing inline cancel")
	}
	h.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: s.actions.Bounds().X + cancel.X + 1, Y: s.actions.Bounds().Y + cancel.Y})
	if s.CreatingFolder() || s.FocusedPath() != pickerPath("src") {
		t.Fatal("inline Cancel lost the parent")
	}
}
