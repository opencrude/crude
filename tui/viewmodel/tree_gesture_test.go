package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shelltree"
	"crude/tui/ui"
)

func TestTreePasteUsesDiskInClosedFolder(t *testing.T) {
	app, root := treeActionsApp(t)
	target := filepath.Join(root, "target")
	for _, name := range []string{"notes.txt", "notes copy.txt"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	treeSelect(t, app, "notes.txt")
	treeKey(t, app, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	x, y := editorTreePoint(t, app, "target")
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	pasteFromTreeMenu(t, app)
	requireFile(t, filepath.Join(target, "notes.txt"), "existing")
	requireFile(t, filepath.Join(target, "notes copy.txt"), "existing")
	requireFile(t, filepath.Join(target, "notes copy 2.txt"), "notes")
}

func TestTreeFailedUndoCanRetryWithoutReplacingAnything(t *testing.T) {
	app, root := treeActionsApp(t)
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", x, y)
	treeRelease(t, app, x, y)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	original := filepath.Join(root, "notes.txt")
	moved := filepath.Join(root, "target", "notes.txt")
	requireMissing(t, original)
	requireFile(t, moved, "notes")
	if err := os.WriteFile(original, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	undo := tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}
	treeKey(t, app, undo)
	requireFile(t, original, "other")
	requireFile(t, moved, "notes")
	if err := os.Rename(original, original+".aside"); err != nil {
		t.Fatal(err)
	}
	treeKey(t, app, undo)
	requireFile(t, original, "notes")
	requireMissing(t, moved)
	requireFile(t, original+".aside", "other")
}

func TestTreeSearchOnlyFolderReceivesNewFileAndPaste(t *testing.T) {
	for _, action := range []string{"Paste", "New file"} {
		t.Run(action, func(t *testing.T) {
			app, root := treeActionsApp(t)
			target := filepath.Join(root, "manual", "unloaded-folder")
			if err := os.MkdirAll(target, 0700); err != nil {
				t.Fatal(err)
			}
			treeSelect(t, app, "notes.txt")
			treeKey(t, app, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			app.rootHost.Focus(shelltree.FilterID)
			for _, r := range "unloaded-folder" {
				_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
				runAppCommand(t, app, cmd)
			}
			x, y := editorTreePoint(t, app, "unloaded-folder")
			if app.Tree.Model.NodeByPath(target) != nil {
				t.Fatal("fixture did not leave the target unloaded")
			}
			app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
			if action == "Paste" {
				pasteFromTreeMenu(t, app)
				requireFile(t, filepath.Join(target, "notes.txt"), "notes")
			} else {
				editorChooseTreeMenu(t, app, action)
				submitTreeName(t, app, "inside.txt")
				requireFile(t, filepath.Join(target, "inside.txt"), "")
			}
		})
	}
}

func TestCheckedTreeDragAsksOnceAndUndoesTogether(t *testing.T) {
	app, root := treeActionsApp(t)
	for _, name := range []string{"main.go", "notes.txt"} {
		x, y := editorTreePoint(t, app, name)
		app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
		treeRelease(t, app, x, y)
	}
	tx, ty := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", tx, ty)
	if !strings.Contains(frameText(app), "2 files") {
		t.Errorf("missing checked drag count")
	}
	treeRelease(t, app, tx, ty)
	if !strings.Contains(frameText(app), "Move 2 files to target?") {
		t.Fatal("expected one question for the checked files")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	for _, name := range []string{"main.go", "notes.txt"} {
		requireMissing(t, filepath.Join(root, name))
		if _, err := os.Stat(filepath.Join(root, "target", name)); err != nil {
			t.Fatal(err)
		}
	}
	treeKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	for _, name := range []string{"main.go", "notes.txt"} {
		requireMissing(t, filepath.Join(root, "target", name))
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTreeRestOpensFolderAndScrollsUntilCancel(t *testing.T) {
	app, root := treeActionsApp(t)
	// An onboarding dialog cancels pointer capture. Finish that interaction
	// before holding the button through a tick.
	app.Update(TickMsg(time.Now()))
	if app.overlayHost.IsOpen(ui.OverlayWorkspaceTrust) {
		app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	}
	for i := range 40 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("z%02d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	_ = app.View()
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", x, y)
	target := filepath.Join(root, "target")
	node := app.Tree.Model.NodeByPath(target)
	if state, ok := app.tree.screen.DragState(); !ok || state.TargetDir != target {
		t.Fatalf("drag missed target: %+v, pointer=%d,%d", state, x, y)
	}
	if node.IsExpanded {
		t.Fatal("opened on arrival")
	}
	time.Sleep(720 * time.Millisecond)
	app.Update(TickMsg(time.Now()))
	_ = app.View()
	if !app.Tree.Model.NodeByPath(target).IsExpanded {
		state, ok := app.tree.screen.DragState()
		t.Errorf("closed after rest: drag=%t %+v", ok, state)
	}
	r, _ := app.rootHost.ScreenRect(shelltree.TreeID)
	app.Update(tea.MouseMotionMsg{X: x, Y: r.Y + r.H - 1, Button: tea.MouseLeft})
	for range 2 {
		before := app.Tree.Model.ScrollOffset()
		time.Sleep(120 * time.Millisecond)
		app.Update(TickMsg(time.Now()))
		_ = app.View()
		if app.Tree.Model.ScrollOffset() <= before {
			state, ok := app.tree.screen.DragState()
			t.Errorf("did not scroll %v %+v in %+v", ok, state, r)
		}
	}
	app.Update(tea.BlurMsg{})
	if app.tree.screen.Dragging() {
		t.Fatal("blur retained drag")
	}
	treeRelease(t, app, x, y)
	if app.overlayHost.Window(overlayTreeMove) != nil {
		t.Fatal("cancelled release offered a move")
	}
}

func TestTreeCollisionPreflightNeverOffersOccupiedName(t *testing.T) {
	app, root := treeActionsApp(t)
	target := filepath.Join(root, "target", "notes.txt")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	x, y := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", x, y)
	treeRelease(t, app, x, y)
	if frame := frameText(app); !strings.Contains(frame, "Nothing to move") || !strings.Contains(frame, "Close") || strings.Contains(frame, "Move notes.txt to target?") {
		t.Error("existing name offered as a move")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	requireFile(t, target, "old")
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
}

func pasteFromTreeMenu(t *testing.T, app *App) {
	t.Helper()
	answer := make(chan tea.Msg, 1)
	defer installDetachedMessageSinkForTest(app, func(msg tea.Msg) { answer <- msg })()
	editorChooseTreeMenu(t, app, "Paste")
	select {
	case msg := <-answer:
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	case <-time.After(5 * time.Second):
		t.Fatal("paste never returned")
	}
}
