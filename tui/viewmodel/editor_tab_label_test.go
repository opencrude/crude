package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace"
)

func TestSameNamedFileTabsShowParentsAndOpenExactFile(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	names := []string{"client/shared/settings.txt", "server/shared/settings.txt", "single.txt"}
	for _, name := range names {
		path := filepath.Join(app.ws.RootPath(), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := openEditorTabs(t, app, names[:2]...)
	got := paintedTabStrip(t, app, 34)
	if !strings.Contains(got, " (cli") || !strings.Contains(got, " (ser") {
		t.Fatalf("constrained strip lost distinguishing folder context: %q", got)
	}
	openEditorTabs(t, app, names[2:]...)
	group := app.Win.ActiveGroup()
	strip := func() ui.Rect {
		t.Helper()
		_ = app.View()
		rect, ok := app.rootHost.ScreenRect(app.mainPanes.groups[group].tabs.TabsControl().ID())
		if !ok {
			t.Fatal("tab strip is not mounted")
		}
		rect.H = 1
		return rect
	}
	got = paneJourneyText(app, strip())
	for _, want := range []string{"settings.txt (client/shared/)", "settings.txt (server/shared/)", "single.txt"} {
		if !strings.Contains(got, want) {
			t.Fatalf("tab strip missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "single.txt (") {
		t.Fatalf("unique filename shows unnecessary path: %q", got)
	}
	// A pane window titled by a shared filename writes its folder the same way.
	app.activateEditorTab(paths[1])
	if title := app.paneWindowTitle(group); !strings.HasPrefix(title, "settings.txt (server/shared/)") {
		t.Fatalf("pane window title = %q, want the tab's file context form", title)
	}
	paneJourneySize(app, 80, 24)
	rect := strip()
	for x := rect.X; x < rect.X+rect.W; x++ {
		index, closeHit := app.mainPanes.groups[group].tabs.TabsControl().HitTest(x - rect.X)
		if index == 0 && !closeHit {
			_, _ = app.Update(tea.MouseClickMsg{X: x, Y: rect.Y, Button: tea.MouseLeft})
			_, _ = app.Update(tea.MouseReleaseMsg{X: x, Y: rect.Y, Button: tea.MouseLeft})
			break
		}
	}
	if app.EditorState.ActiveView != paths[0] {
		t.Fatalf("click activated %q, want %q", app.EditorState.ActiveView, paths[0])
	}
	_ = app.View()
	paneJourneyRequireText(t, app, group, names[0])
	app.closeEditorTab()
	if got := paneJourneyText(app, strip()); !strings.Contains(got, "settings.txt") || strings.Contains(got, "server/shared") {
		t.Fatalf("last same-name tab did not return to filename only: %q", got)
	}
}

// paintedTabStrip renders the shell tab strip and returns its label row, so tab
// marker assertions read what the user actually sees instead of the label field.
func paintedTabStrip(t *testing.T, app *App, width int) string {
	t.Helper()
	app.syncTabBarHost()
	tabs := app.tabScreen.TabsControl()
	tabs.Layout(ui.LayoutContext{}, ui.Rect{X: 0, Y: 0, W: width, H: ui.StripHeight})
	buf := surface.NewCellBuffer(width, ui.StripHeight)
	tabs.Paint(buf, 0, 0, ui.PaintContext{})
	var b strings.Builder
	for x := 0; x < width; x++ {
		b.WriteRune(buf.Get(x, 0).Char)
	}
	return b.String()
}

// A dirty editor tab carries exactly one unsaved marker, in front of the
// filename, with no marker glued to the name and no second dot beside it.
func TestEditorTabPrefixesTheUnsavedMarker(t *testing.T) {
	app := newFullTestApp(t)
	path := filepath.Join(t.TempDir(), "dirty.go")
	ed := newSaveTestEditorAt(t, app, path, "base")
	app.Win.OpenTab(app.editorTabTitle(path), "✎", true)

	if got := paintedTabStrip(t, app, 40); strings.Contains(got, "●") {
		t.Fatalf("clean tab already shows an unsaved marker: %q", got)
	}

	ed.InsertRune('x')
	got := paintedTabStrip(t, app, 40)
	if !strings.Contains(got, "● dirty.go") {
		t.Fatalf("dirty tab label=%q, want a prefix unsaved marker", got)
	}
	if strings.Contains(got, "dirty.go ●") {
		t.Fatalf("unsaved marker collides with the filename: %q", got)
	}
	if strings.Contains(got, "● ●") {
		t.Fatalf("unsaved marker duplicated: %q", got)
	}

	finishSaveCommand(t, app, app.requestEditorSave(ed, workspace.DocumentSaveManual, false))
	if got := paintedTabStrip(t, app, 40); strings.Contains(got, "●") {
		t.Fatalf("saved tab kept the unsaved marker: %q", got)
	}
}

// The tab marker follows a rename: the strip must show the new filename with
// its unsaved marker, never the old path.
func TestEditorTabMarkerTracksRenamedPath(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "before.go")
	newPath := filepath.Join(root, "after.go")
	if err := os.WriteFile(oldPath, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	app, _ := newUndrainedTreeMutationApp(t, root)
	if _, err := app.openEditorTab(oldPath); err != nil {
		t.Fatal(err)
	}
	app.EditorState.Editor.InsertRune('x')
	if got := paintedTabStrip(t, app, 40); !strings.Contains(got, "● before.go") {
		t.Fatalf("pre-rename label=%q", got)
	}

	app.startRenameInTree(oldPath)
	app.TextPrompt.Edit.SetValue(filepath.Base(newPath))
	updateTreeMutationWithoutDeadlock(t, app, "rename with a dirty editor tab")

	got := paintedTabStrip(t, app, 40)
	if !strings.Contains(got, "● after.go") || strings.Contains(got, "before.go") {
		t.Fatalf("renamed tab label=%q, want the new path with its marker", got)
	}
}

// The editor status prefix owns one dirty marker; the old code appended a second
// dot because Editor.Title() already carried one.
func TestEditorStatusPrefixShowsOneUnsavedMarker(t *testing.T) {
	app := newFullTestApp(t)
	ed := newSaveTestEditor(t, app, "base")
	app.EditorState.ActiveView = ed.FilePath()
	ed.InsertRune('x')

	prefix, _ := app.contextualHelpSegments()
	if !strings.HasPrefix(prefix, "● ") {
		t.Fatalf("status prefix=%q, want a leading unsaved marker", prefix)
	}
	if count := strings.Count(prefix, "●"); count != 1 {
		t.Fatalf("status prefix=%q carries %d markers, want 1", prefix, count)
	}
	if strings.HasSuffix(strings.SplitN(prefix, "  ", 2)[0], " ●") {
		t.Fatalf("status prefix=%q still glues the marker to the filename", prefix)
	}
}
