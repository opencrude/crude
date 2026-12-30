package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
)

// The menu of a folder opens Find in Files for that folder, and the window
// keeps the scope until the person clears it.
func TestConnectedFindInFolder(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"src/a.go", "src/b.txt", "notes/a.md"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("needle\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	found := func(want ...string) {
		t.Helper()
		var got []string
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			got = got[:0]
			seen := map[string]bool{}
			for _, match := range app.find.inFiles.Results() {
				if !match.NameOnly && !seen[match.RelativePath] {
					seen[match.RelativePath] = true
					got = append(got, match.RelativePath)
				}
			}
			if len(got) != len(want) {
				return false
			}
			for _, name := range want {
				if !seen[name] {
					return false
				}
			}
			return true
		})
	}
	src := filepath.Join(app.ws.RootPath(), "src")
	menuItem(t, app.treeResourceMenu(&filetree.TreeNode{Name: "src", Path: src, IsDir: true}), "Find in this folder…")
	app.find.searchDraft.query = "needle"
	runAppCommand(t, app, app.findInFolder(src))
	found("src/a.go", "src/b.txt")
	app.find.inFiles.SetScope("src", "*.go")
	runAppCommand(t, app, app.find.inFiles.ScheduleSearch())
	found("src/a.go")
	app.closeFindInFiles()
	_, command := app.toggleFindInFiles()
	runAppCommand(t, app, command)
	if options := app.find.inFiles.Options(); options.Folder != "src" || options.Files != "*.go" {
		t.Fatalf("the window lost its scope: %+v", options)
	}
	found("src/a.go")
	runAppCommand(t, app, app.findInFolder(app.ws.RootPath()))
	app.find.inFiles.SetScope("", "")
	runAppCommand(t, app, app.find.inFiles.ScheduleSearch())
	found("src/a.go", "src/b.txt", "notes/a.md")
}
