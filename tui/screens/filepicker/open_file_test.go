package filepicker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/third_party/fastwalk"
	"crude/tui/filetree"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/folderkind"
)

func BenchmarkRankedOpenFileInteraction(b *testing.B) {
	const count = 250_000
	root := b.TempDir()
	matches := make([]filetree.PathMatch, count)
	for i := range matches {
		name := fmt.Sprintf("down-%06d.go", i)
		matches[i].Entry = fastwalk.Entry{Name: name, Path: filepath.Join(root, "sub", name)}
	}
	model := filetree.NewSearchModel(root, filetree.ModelOptions{}, matches)
	items := filetree.TreeItems(model)
	screen := New(theme.DefaultDark())
	screen.Open(root, ModeOpenFile, nil)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(80, 24)
	screen.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	screen.filter.field.SetValue("down")
	screen.BeginPathSearch("down")
	buf := surface.NewCellBuffer(80, 24)
	b.Run("install-and-paint", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			screen.ApplyPathSearch("down", model, items, false)
			host.MarkLayout()
			host.Paint(buf)
		}
	})
	b.Run("down-hover-and-paint", func(b *testing.B) {
		screen.ApplyPathSearch("down", model, items, false)
		host.Layout()
		host.Focus(ListID)
		r, _ := host.ScreenRect(ListID)
		b.ReportAllocs()
		for b.Loop() {
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			host.Handle(tea.MouseMotionMsg{X: r.X + 2, Y: r.Y + 1})
			host.Paint(buf)
		}
	})
}

func assertDocumentSelection(t *testing.T, screen *Screen, result ui.EventResult, path string) SelectMsg {
	t.Helper()
	msg := commandMessage[SelectMsg](t, result)
	if msg.Target != screen || !msg.ValidFor(screen) || msg.Path != path || msg.Folder || len(msg.Paths) != 0 {
		t.Fatalf("document selection=%#v, want single file %q for current owner", msg, path)
	}
	if len(screen.SelectedPaths()) != 0 {
		t.Fatalf("document open accumulated attachments: %v", screen.SelectedPaths())
	}
	return msg
}

func TestOpenFileKeyboardSelectsDocumentWithoutAttach(t *testing.T) {
	for _, focus := range []ui.ComponentID{FilterID, ListID, ActionsID} {
		t.Run(string(focus), func(t *testing.T) {
			screen, host := pickerHost(t, ModeOpenFile)
			query := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'b', Text: "b"}))
			matches := []filetree.PathMatch{{Entry: fastwalk.Entry{Name: "b.txt", Path: pickerPath("b.txt")}}}
			model := filetree.NewSearchModel(screen.Current(), filetree.ModelOptions{}, matches)
			if !screen.ApplyPathSearch(query.Query, model, filetree.TreeItems(model), false) {
				t.Fatal("document search did not install its result")
			}
			if !host.Focus(focus) {
				t.Fatal("could not focus control")
			}
			assertDocumentSelection(t, screen, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}), pickerPath("b.txt"))
			if screen.TogglePath(pickerPath("b.txt")) {
				t.Fatal("document mode accepted attachment toggle")
			}
		})
	}
}

func TestOpenFileMouseArmsThenOpensExactFile(t *testing.T) {
	screen, host := pickerHost(t, ModeOpenFile)
	click := tea.MouseClickMsg{X: 3, Y: screen.tree.Bounds().Y + 2, Button: tea.MouseLeft}
	first := clickPickerRow(host, click)
	if first.Cmd != nil || !first.Handled || screen.FocusedPath() != pickerPath("a.txt") {
		t.Fatalf("first click must only select file: %#v path=%q", first, screen.FocusedPath())
	}
	assertDocumentSelection(t, screen, clickPickerRow(host, click), pickerPath("a.txt"))

	screen, host = pickerHost(t, ModeOpenFile)
	clickPickerRow(host, click)
	button, ok := screen.actions.ButtonBounds("filepicker.select")
	if !ok {
		t.Fatal("missing Open File button")
	}
	assertDocumentSelection(t, screen, host.Handle(tea.MouseClickMsg{
		X:      screen.actions.Bounds().X + button.X + 1,
		Y:      screen.actions.Bounds().Y + button.Y,
		Button: tea.MouseLeft,
	}), pickerPath("a.txt"))
}

func TestOpenFileMarksAcrossPlaces(t *testing.T) {
	s, h := pickerHost(t, ModeOpenFile)
	other := filepath.Join(t.TempDir(), "incoming")
	s.SetLocations(nil, []folderkind.Place{{Name: "Downloads", Path: other}})
	h.MarkLayout()
	h.Layout()
	h.Focus(ListID)
	s.model.Select(pickerPath("a.txt"))
	h.Handle(tea.KeyPressMsg{Code: ' '})
	h.Focus(DrivesID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	nav := commandMessage[NavigateMsg](t, h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	second := filepath.Join(other, "a.txt")
	if nav.Path != other || !s.BeginAsyncDirectoryLoadFor(other, nav.Intent()) || !s.CompleteAsyncDirectoryLoadFor(nav.Intent(), other, []Entry{{Name: "a.txt", Path: second}}) {
		t.Fatalf("cannot navigate: %+v", nav)
	}
	h.MarkLayout()
	h.Layout()
	h.Focus(ListID)
	clickPickerRow(h, tea.MouseClickMsg{X: s.tree.Bounds().X + 3, Y: s.tree.Bounds().Y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
	m := commandMessage[SelectMsg](t, h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if len(m.Paths) != 2 || !s.selected[second] || !s.selected[pickerPath("a.txt")] || !m.ValidFor(s) {
		t.Fatalf("lost marks: %+v", m)
	}
}

func TestOpenFileKeepsHostPathSyntax(t *testing.T) {
	for _, tc := range []struct{ root, parent, path, name string }{
		{`D:\users\alex`, `D:\users`, `D:\users\alex\report.md`, "report.md"},
		{`/home/alex`, `/home`, `/home/alex/notes\one.md`, `notes\one.md`},
	} {
		s, h := pickerHost(t, ModeOpenFile)
		s.Open(tc.root, ModeOpenFile, []Entry{{Name: tc.name, Path: tc.path}})
		h.MarkLayout()
		h.Layout()
		h.Focus(ListID)
		if s.Current() != tc.root || s.FocusedPath() != tc.path {
			t.Fatalf("host path rewritten: %q, %q", s.Current(), s.FocusedPath())
		}
		if nav := commandMessage[NavigateMsg](t, h.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})); nav.Path != tc.parent {
			t.Fatalf("parent: %q", nav.Path)
		}
	}
}

func TestOpenFileDirectoriesAndEmptyStateCannotConfirm(t *testing.T) {
	for _, focus := range []ui.ComponentID{FilterID, ListID} {
		screen, host := pickerHost(t, ModeOpenFile)
		host.Focus(focus)
		load := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
		if load.Path != pickerPath("src") || !load.ValidFor(screen) {
			t.Fatalf("folder Enter must browse: %#v", load)
		}
	}
	screen, host := pickerHost(t, ModeOpenFile)
	host.Focus(ActionsID)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil {
		t.Fatalf("folder enabled Open File: %#v", result)
	}
	load := commandMessage[LoadMsg](t, clickPickerRow(host, tea.MouseClickMsg{X: 3, Y: screen.tree.Bounds().Y, Button: tea.MouseLeft}))
	if load.Path != pickerPath("src") {
		t.Fatalf("folder click did not expand: %#v", load)
	}
	nav := commandMessage[NavigateMsg](t, clickPickerRow(host, tea.MouseClickMsg{X: 3, Y: screen.tree.Bounds().Y, Button: tea.MouseLeft}))
	if !nav.ValidFor(screen) || nav.Path != pickerPath("src") {
		t.Fatalf("folder double click did not navigate: %#v", nav)
	}
	screen.SetDirectory(pickerPath(""), []Entry{})
	host.Layout()
	host.Focus(ActionsID)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil {
		t.Fatalf("empty browser enabled Open File: %#v", result)
	}
}

func TestOpenFilePaintAndSemanticsDescribeDocumentIntent(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		for _, width := range []int{40, 60, 100} {
			screen, host := pickerHost(t, ModeOpenFile)
			host.SetTheme(th)
			host.Resize(width, 18)
			host.Layout()
			buf := surface.NewCellBuffer(width, 18)
			host.Paint(buf)
			text := pickerBufferText(buf)
			hint := "Search files and folders or enter a full path"
			if width == 40 {
				hint = "Search or enter a full path"
			}
			for _, want := range []string{hint, "Open File", "Cancel", "a.txt"} {
				if !strings.Contains(text, want) {
					t.Fatalf("width=%d missing %q:\n%s", width, want, text)
				}
			}
			for _, unwanted := range []string{"fuzzy-search", "OPEN FILE", "ATTACH", "Attach", "conversation", "selected"} {
				if strings.Contains(text, unwanted) {
					t.Fatalf("document chrome contains %q:\n%s", unwanted, text)
				}
			}
			if sem := screen.Semantics(); sem.Role != ui.RoleDialog || sem.Label != "Open File" {
				t.Fatalf("document semantics=%#v", sem)
			}
		}
	}
}

func TestOpenFileSearchAndDirectoryIntentsRetainOwnerFences(t *testing.T) {
	screen, host := pickerHost(t, ModeOpenFile)
	search := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'b', Text: "b"}))
	if !search.ValidFor(screen) || search.ValidFor(New(nil)) || !screen.BeginPathSearch(search.Query) {
		t.Fatal("search lost exact owner")
	}
	matches := []filetree.PathMatch{{Entry: fastwalk.Entry{Path: pickerPath("nested/b.txt"), Name: "b.txt", Relative: "nested/b.txt"}}}
	model := filetree.NewSearchModel(screen.Current(), filetree.ModelOptions{}, matches)
	if !screen.ApplyPathSearch(search.Query, model, filetree.TreeItems(model), false) {
		t.Fatal("search result not applied")
	}
	selected := assertDocumentSelection(t, screen, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}), pickerPath("nested/b.txt"))
	if search.ValidFor(screen) || selected.ValidFor(New(nil)) {
		t.Fatal("selection did not supersede search with exact owner")
	}
	screen.Close()
	screen.Open(pickerPath(""), ModeOpenFile, pickerEntries())
	if search.ValidFor(screen) || selected.ValidFor(screen) {
		t.Fatal("reopened picker accepted old search/selection")
	}
	host.Layout()
	host.Focus(ListID)
	load := commandMessage[LoadMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}))
	if !screen.BeginAsyncDirectoryExpandFor(load.Path, load.Intent()) {
		t.Fatal("current expansion did not start")
	}
	if result := clickPickerRow(host, tea.MouseClickMsg{X: 3, Y: screen.tree.Bounds().Y + 1, Button: tea.MouseLeft}); result.Cmd != nil {
		t.Fatalf("file activated during directory load: %#v", result)
	}
	screen.Close()
	screen.Open(pickerPath(""), ModeOpenFile, pickerEntries())
	if screen.CompleteAsyncDirectoryLoadFor(load.Intent(), load.Path, []Entry{{Name: "stale.go", Path: pickerPath("src/stale.go")}}) {
		t.Fatal("old directory result mutated reopened document picker")
	}
}

func TestOpenFileFailedNavigationKeepsSearchRows(t *testing.T) {
	screen, host := pickerHost(t, ModeOpenFile)
	query := commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: 'b', Text: "b"}))
	matches := []filetree.PathMatch{
		{Entry: fastwalk.Entry{Name: "branch", Path: pickerPath("branch"), IsDir: true}},
		{Entry: fastwalk.Entry{Name: "branch.txt", Path: pickerPath("near/branch.txt"), Relative: "near/branch.txt"}},
	}
	model := filetree.NewSearchModel(screen.Current(), filetree.ModelOptions{}, matches)
	if !screen.ApplyPathSearch(query.Query, model, filetree.TreeItems(model), true) {
		t.Fatal("document search did not install its result")
	}
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)
	before := pickerBufferText(buf)
	if note, _ := screen.WindowNote(); !strings.Contains(before, "branch.txt") || !strings.Contains(note, "limit") {
		t.Fatalf("missing ranked rows or limit notice %q:\n%s", note, before)
	}
	nav := commandMessage[NavigateMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !screen.BeginAsyncDirectoryLoadFor(nav.Path, nav.Intent()) {
		t.Fatal("directory load did not start")
	}
	host.MarkLayout()
	host.Paint(buf)
	if !screen.FailAsyncDirectoryLoadFor(nav.Intent(), errors.New("folder moved")) {
		t.Fatal("directory failure lost its owner")
	}
	host.MarkLayout()
	host.Paint(buf)
	if after := pickerBufferText(buf); !strings.Contains(after, "branch.txt") {
		t.Fatalf("directory failure did not restore painted results:\n%s", after)
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.FocusedPath() != pickerPath("near") {
		t.Fatal("missing parent of restored search result")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	assertDocumentSelection(t, screen, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}), pickerPath("near/branch.txt"))
}

func TestAttachModeStillTogglesMultipleFilesOnSingleClick(t *testing.T) {
	screen, host := pickerHost(t, ModeFile)
	for _, click := range []tea.MouseClickMsg{{X: 3, Y: screen.tree.Bounds().Y + 2, Button: tea.MouseLeft}, {X: 3, Y: screen.tree.Bounds().Y + 3, Button: tea.MouseLeft}} {
		toggle := commandMessage[ToggleMsg](t, clickPickerRow(host, click))
		if !toggle.ValidFor(screen) || !screen.TogglePath(toggle.Path) {
			t.Fatal("attach click failed to toggle")
		}
	}
	host.Focus(ActionsID)
	msg := commandMessage[SelectMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !msg.ValidFor(screen) || msg.Folder || len(msg.Paths) != 2 || msg.Paths[0] != pickerPath("a.txt") || msg.Paths[1] != pickerPath("b.txt") {
		t.Fatalf("attach multi-select changed: %#v", msg)
	}
}

func TestBreadcrumbKeepsCurrentFolderThroughResize(t *testing.T) {
	s := New(theme.DefaultDark())
	b := s.breadcrumb
	for _, dir := range []string{"a-very-long-folder-name", "a-second-long-folder-name"} {
		path := filepath.Join(t.TempDir(), "parent", dir)
		b.SetPath(path)
		for _, w := range []int{120, 28, 12, 120} {
			b.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: 1})
			if len(b.parts) == 0 {
				t.Fatal("no folder")
			}
			current := b.parts[len(b.parts)-1]
			if current.path != path || current.w == 0 || current.x+current.w > w || w == 120 && !strings.Contains(current.label, dir) {
				t.Fatalf("width %d: %+v", w, b.parts)
			}
		}
	}
}

func TestPickerEllipsisOpensHiddenFolders(t *testing.T) {
	s, h := pickerHost(t, ModeFolder)
	s.SetDirectory(pickerPath("alpha/bravo/charlie/delta/echo/foxtrot/golf/hotel/india/juliet/kilo/lima/mike/november/oscar"), nil)
	h.MarkLayout()
	h.Layout()
	h.Paint(surface.NewCellBuffer(80, 14))
	r, _ := h.ScreenRect(BreadcrumbID)
	for _, part := range s.breadcrumb.parts {
		if part.label != "…" {
			continue
		}
		res := h.Handle(tea.MouseClickMsg{X: r.X + part.x, Y: r.Y, Button: tea.MouseLeft})
		msg := commandMessage[MenuMsg](t, res)
		var chosen tea.Cmd
		anchor, menu := msg.Menu(h, func(cmd tea.Cmd) { chosen = cmd })
		if menu == nil || menu.SearchPlaceholder != "Find a folder" || menu.Title != "" || anchor.X != r.X+part.x {
			t.Fatalf("missing hidden folders: %+v", menu)
		}
		items := menu.Sections[0].Items
		if len(items) < 8 || items[0].Label != "root" || items[1].Label != "alpha" {
			t.Fatal(items)
		}
		items[1].Action()
		if nav := chosen().(NavigateMsg); nav.Path != pickerPath("alpha") {
			t.Fatal(nav.Path)
		}
		return
	}
	t.Fatal("no overflow")
}
