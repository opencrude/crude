package viewmodel

import (
	"testing"

	"crude/tui/editor"
)

func TestStopAsyncIOReleasesEditorWatchers(t *testing.T) {
	app, _ := newRealShellApp(t)
	paths := openEditorTabs(t, app, "one.txt", "two.txt")
	editors := []*editor.Editor{app.EditorState.Tabs[paths[0]].Editor, app.EditorState.Tabs[paths[1]].Editor}
	orphan := editor.New(app.Theme)
	if err := orphan.Open(paths[0]); err != nil {
		t.Fatal(err)
	}
	app.EditorState.Editor = orphan
	editors = append(editors, orphan)
	// Keep the regression test self-cleaning even before the shutdown fix.
	t.Cleanup(func() { app.closeWorkspaceEditors() })
	app.StopAsyncIO()
	for _, ed := range editors {
		if ed.IsOpen() {
			t.Error("shutdown retained a TUI-owned editor and its watcher")
		}
	}
	app.StopAsyncIO() // repeated teardown is safe
}
