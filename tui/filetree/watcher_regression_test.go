package filetree

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestTreeScrollbarHasContentGutter(t *testing.T) {
	dir := t.TempDir()
	for i := range 20 {
		path := filepath.Join(dir, fmt.Sprintf("file-%02d.go", i))
		if err := os.WriteFile(path, []byte("package sample\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	model := NewFileTreeModel(dir)
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	cfg := PaintConfigFromTheme(th)
	tree := ui.NewTree("test-tree", tokens)
	tree.SetRowPainter(NewTreeRowPainter(model, model.IconResolver(), cfg))
	tree.SetItems(TreeItems(model))
	model.Update(TreeHeightMsg{Height: 4})
	SyncScrollModel(model, tree.Scroll(), 4)
	scroll := ui.NewScrollbarControl("sb", tree.Scroll(), tokens)

	panelW := 30
	contentW := SidebarContentWidth(panelW, true)
	tree.Layout(ui.LayoutContext{}, ui.Rect{W: contentW, H: 4})
	scroll.Layout(ui.LayoutContext{}, ui.Rect{X: panelW - 1, Y: 0, W: 1, H: 4})

	buf := surface.NewCellBuffer(panelW, 4)
	tree.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	scroll.Paint(buf, 0, 0, ui.PaintContext{})

	for y := range 4 {
		gutter := buf.Get(contentW-1, y)
		if gutter.Char != ' ' && gutter.Char != 0 {
			t.Fatalf("row %d gutter col=%q, want blank", y, string(gutter.Char))
		}
		sb := buf.Get(contentW, y)
		if sb.Char == ' ' || sb.Char == 0 {
			t.Fatalf("row %d expected scrollbar glyph at col %d", y, contentW)
		}
	}
}

func TestProcessWatcherEventCallsBackOutsideTreeLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := NewFileTreeModel(dir)
	callbackDone := make(chan struct{})
	model.SetOnFileChanged(func(filePath string, changeType int) {
		if filePath != path || changeType != 2 {
			t.Errorf("callback=(%q,%d), want (%q,2)", filePath, changeType, path)
		}
		_ = model.VisibleNodes()
		_ = model.RootPath()
		close(callbackDone)
	})

	go model.ProcessWatcherEvent(FileChangeEvent{Type: FileModified, Path: path})
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("watcher callback deadlocked against tree readers")
	}
}

func TestWatcherStopIsIdempotent(t *testing.T) {
	w := NewWatcher(t.TempDir())
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	w.Stop()
	w.Stop()
	select {
	case <-w.Done():
	case <-time.After(time.Second):
		t.Fatal("watcher Done channel was not closed")
	}
}

// A new hidden folder, such as a copy's staging folder, gets no watch of its
// own, as Start gives it none. A new visible folder gets one.
func TestWatcherDoesNotWatchNewHiddenFolders(t *testing.T) {
	root := t.TempDir()
	w := NewWatcher(root)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	hidden := filepath.Join(root, ".guide copy.copy-1")
	visible := filepath.Join(root, "guide copy")
	for _, dir := range []string{hidden, visible} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	watched := func(dir string) bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.watchedDirs[dir]
	}
	deadline := time.Now().Add(5 * time.Second)
	for !watched(visible) {
		if time.Now().After(deadline) {
			t.Fatal("the new visible folder got no watch")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if watched(hidden) {
		t.Fatal("the new hidden staging folder got a watch")
	}
}
