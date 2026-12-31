package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func treeCheck(t *testing.T, app *App, names ...string) {
	t.Helper()
	for _, name := range names {
		x, y := editorTreePoint(t, app, name)
		app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
		treeRelease(t, app, x, y)
	}
}

func TestTreeCheckedPaneDropUsesOneSplitAndFirstFile(t *testing.T) {
	app, root := treeActionsApp(t)
	names := []string{}
	for i := range 14 {
		name := fmt.Sprintf("checked%02d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	_ = app.View()
	treeCheck(t, app, names...)
	group := app.Win.ActiveGroup()
	body := app.panes.layout.groups[group].body
	x, y := body.X+body.W-3, body.Y+body.H/2
	treeDrag(t, app, names[4], x, y)
	if d := app.panes.layout.drop; d == nil || d.edge != "right" {
		t.Fatal("no pane preview")
	}
	treeRelease(t, app, x, y)
	active := app.Win.ActiveGroup()
	tabs := app.Win.GroupTabs(active)
	if len(app.Win.GroupIDs()) != 2 || group == active || len(tabs) != 12 {
		t.Fatalf("wanted one split with twelve tabs, got %d groups, %d tabs", len(app.Win.GroupIDs()), len(tabs))
	}
	for i, tab := range tabs {
		if tab.Title != app.editorTabTitle(filepath.Join(root, names[i])) {
			t.Fatalf("wrong tab %d: %s", i, tab.Title)
		}
	}
	if app.Win.GroupActiveTab(active).ID != tabs[0].ID {
		t.Fatal("first file did not become active")
	}
}

func TestTreeCheckedMoveCollisionAfterConfirmationAndUndo(t *testing.T) {
	app, root := treeActionsApp(t)
	treeCheck(t, app, "main.go", "notes.txt")
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", x, y)
	treeRelease(t, app, x, y)
	if !strings.Contains(frameText(app), "Move 2 files to target?") {
		t.Fatal("did not confirm both files")
	}
	conflict := filepath.Join(root, "target", "notes.txt")
	if err := os.WriteFile(conflict, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	_ = app.View()
	requireFile(t, conflict, "new")
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
	requireMissing(t, filepath.Join(root, "main.go"))
	if !strings.Contains(frameText(app), "1 selected") {
		t.Error("did not keep the failed check")
	}
	treeKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	requireMissing(t, filepath.Join(root, "target", "main.go"))
	requireFile(t, conflict, "new")
}

func TestTreeCheckedUndoOnlyRetriesFailedEntries(t *testing.T) {
	app, root := treeActionsApp(t)
	treeCheck(t, app, "main.go", "notes.txt")
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", x, y)
	treeRelease(t, app, x, y)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	conflict := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(conflict, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	undo := tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}
	treeKey(t, app, undo)
	requireFile(t, conflict, "new")
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "notes")
	requireMissing(t, filepath.Join(root, "target", "main.go"))
	if err := os.Rename(conflict, conflict+".aside"); err != nil {
		t.Fatal(err)
	}
	treeKey(t, app, undo)
	requireFile(t, conflict, "notes")
	requireFile(t, conflict+".aside", "new")
	if app.tree.lastMove != nil {
		t.Fatal("undo retried a completed entry")
	}
}

func TestTreeStaleSearchCannotOpenBackgroundPaste(t *testing.T) {
	app, _ := treeActionsApp(t)
	x, y := editorTreePoint(t, app, "notes.txt")
	app.tree.screen.BeginPathSearch("n")
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	if app.LastContextMenu != nil {
		t.Fatal("stale row opened a menu")
	}
}

func TestTreeCheckedParentCarriesChildJustOnce(t *testing.T) {
	app, root := treeActionsApp(t)
	treeSelect(t, app, "manual")
	treeCheck(t, app, "manual", "guide.txt")
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "guide.txt", x, y)
	treeRelease(t, app, x, y)
	if !strings.Contains(frameText(app), "Move manual to target?") {
		t.Fatal("a checked child was counted twice")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	requireMissing(t, filepath.Join(root, "manual"))
	requireMissing(t, filepath.Join(root, "target", "guide.txt"))
	requireFile(t, filepath.Join(root, "target", "manual", "guide.txt"), "guide")
	treeKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "manual", "guide.txt"), "guide")
}

func TestTreeCheckedSameNamePreviewsWinner(t *testing.T) {
	app, root := treeActionsApp(t)
	nested := filepath.Join(root, "manual", "notes.txt")
	if err := os.WriteFile(nested, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	treeSelect(t, app, "manual")
	x, y := editorTreePoint(t, app, "notes.txt")
	tx, ty := editorTreePoint(t, app, "target")
	var second int
	for i := ty + 1; i < app.height; i++ {
		if strings.Contains(rowText(app, i), "notes.txt") {
			second = i
			break
		}
	}
	if second == 0 || y >= ty {
		t.Fatal("missing duplicate fixture")
	}
	for _, row := range []int{second, y} {
		app.Update(tea.MouseClickMsg{X: x, Y: row, Button: tea.MouseLeft, Mod: tea.ModCtrl})
		treeRelease(t, app, x, row)
	}
	treeDrag(t, app, "notes.txt", tx, ty)
	treeRelease(t, app, tx, ty)
	text := frameText(app)
	if !strings.Contains(text, "2 files have the name notes.txt.") || !strings.Contains(text, "Only manual/notes.txt moves.") {
		t.Fatalf("missing duplicate preview: %s", text)
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "inside")
	requireMissing(t, nested)
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
}
