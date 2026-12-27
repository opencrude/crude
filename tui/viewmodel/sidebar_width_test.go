package viewmodel

import (
	"testing"

	"crude/tui/filetree"
	"crude/tui/viewstate"
	"crude/types/setting"
)

// Settings saved a sidebar width that no code used.
func TestSidebarWidthFollowsSettings(t *testing.T) {
	start := func() *App {
		app := newFullTestApp(t)
		model := filetree.NewFileTreeModel(t.TempDir())
		app.Tree = NewTreeState(model, 24)
		app.Tree.Visible = true
		app.tree.screen.SetModel(model)
		app.width, app.height = 160, 40
		app.activity.toolLayout, app.activity.width = viewstate.DefaultToolLayout(), 0
		return app
	}
	app := start()
	apply := func(width int) {
		app.applyReadingSettings(setting.App{UI: setting.UI{SidebarWidth: width}})
	}
	expect := func(step string, want int) {
		t.Helper()
		if got := app.sidebarPanelWidth(); got != want {
			t.Errorf("%s: the sidebar has %d columns, want %d", step, got, want)
		}
	}
	apply(30)
	expect("at the start", 30)
	app.setActivity(activityAgents, true)
	expect("another bar", 30)

	// A dragged bar keeps its own width; the others still follow Settings.
	app.setSidebarWidth(50)
	app.captureToolView()
	app.setActivity(activityFiles, true)
	expect("a bar that was not dragged", 30)
	app.setActivity(activityAgents, true)
	expect("the dragged bar", 50)
	apply(30)
	expect("the same setting again", 50)

	// A new choice in Settings applies to every bar at once.
	version := app.savedViews.version
	apply(44)
	expect("a new choice", 44)
	app.setActivity(activityFiles, true)
	expect("a new choice in the other bar", 44)
	if app.savedViews.version == version {
		t.Error("the new width is not kept for the next start")
	}

	// A restart brings back the layout, then applies the same setting.
	saved := app.activity.toolLayout
	next := start()
	next.applyReadingSettings(setting.App{UI: setting.UI{SidebarWidth: 60}})
	next.activity.toolLayout = saved
	next.setActivity(activityFiles, true)
	if got := next.sidebarPanelWidth(); got != 60 {
		t.Errorf("after a restart the sidebar has %d columns, want 60", got)
	}
}
