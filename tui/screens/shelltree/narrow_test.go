package shelltree_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/tui/filetree"
	"crude/tui/screens/shelltree"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// The narrowest sidebar still shows which folder is in which: a child starts to
// the right of its parent. The folder above the rows ends with a mark when its
// name has no room.
func TestNarrowTreeKeepsItsHierarchy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "a-long-project-name")
	folders := []string{"aa", "bb", "cc", "dd", "ee", "ff"}
	if err := os.MkdirAll(filepath.Join(append([]string{root}, folders...)...), 0o755); err != nil {
		t.Fatal(err)
	}
	// More files than rows: the scrollbar takes its column too.
	for i := range 20 {
		name := filepath.Join(append(append([]string{root}, folders...), fmt.Sprintf("n%02d-notes.txt", i))...)
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := filetree.NewFileTreeModel(root)
	path := root
	for _, folder := range folders {
		path = filepath.Join(path, folder)
		model.Expand(path)
	}
	host := ui.NewHost(theme.DefaultDark(), shelltree.New(theme.DefaultDark(), model))
	host.Resize(20, 14)
	host.Layout()
	buf := surface.NewCellBuffer(20, 14)
	host.Paint(buf)
	last := -1
	for _, folder := range append(folders, "n00") {
		at := -1
		for y := range 14 {
			if before, _, found := strings.Cut(shelltree.PlainRow(buf, y, 20), folder); found {
				// A file has no arrow in plain mode, so the lines tell the level.
				at = strings.IndexAny(before, "├└")
				at = len([]rune(before[:max(0, at)]))
				break
			}
		}
		if at <= last {
			t.Fatalf("%s starts at %d and its parent at %d", folder, at, last)
		}
		last = at
	}
	title := ""
	for y := range 14 {
		if row := shelltree.PlainRow(buf, y, 20); strings.Contains(row, "a-lon") {
			title = row
		}
	}
	if !strings.Contains(title, "…") {
		t.Fatalf("the cut name of the project has no mark: %q", title)
	}
}
