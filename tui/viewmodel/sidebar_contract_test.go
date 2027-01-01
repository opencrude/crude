package viewmodel

import (
	"crude/tui/ui"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/tui/filetree"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/shelltree"
	"crude/workspace/projectstore"
)

// Exercise the real sidebar projection and the two routes to its menu. A
// command in the builder alone is not evidence that a person can reach it.
func TestSidebarSearchStartsAndPanelCommands(t *testing.T) {
	for _, tc := range []struct {
		view             activitybar.View
		starts, commands []string
	}{
		{activityFiles, nil, []string{"New file", "New folder", "Paste", "Focus search", "Refresh", "Collapse folders", "Hide hidden files"}},
		{activityAgents, []string{"New chat"}, []string{"New chat", "New incognito chat", "New chat with", "Show all chats"}},
		{activityWorkspaces, []string{"New workspace"}, []string{"New workspace", "Refresh recent workspaces"}},
		{activityRemotes, []string{"Add a computer", "Pair a device"}, []string{"Add a computer", "Pair a device", "Refresh"}},
	} {
		for _, via := range []string{"pointer", "keyboard"} {
			t.Run(tc.view.Label()+"/"+via, func(t *testing.T) {
				app := newAgentsViewApp(t, "Investigate failures")
				root := app.ws.RootPath()
				if err := os.MkdirAll(filepath.Join(root, "folder"), 0700); err != nil {
					t.Fatal(err)
				}
				model := filetree.NewFileTreeModel(root)
				model.SetShowHidden(true)
				app.Tree = NewTreeState(model, 36)
				app.tree.screen.SetModel(model)
				if tc.view == activityRemotes {
					app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
					defer app.StopRemotes()
					runAppCommand(t, app, app.OpenRemotes())
				}
				if tc.view == activityWorkspaces {
					app.workspaces.infos = []projectstore.Info{{ProjectDir: root, ProjectName: "Current"}}
				}
				app.setActivity(tc.view, true)
				app.setFocusTree()
				app.paintShellFrame()
				panel, filter := activitylist.ScreenID, activitylist.FilterID
				if tc.view == activityFiles {
					panel, filter = shelltree.ScreenID, shelltree.FilterID
				}
				r, ok := app.rootHost.ScreenRect(panel)
				search, found := app.rootHost.ScreenRect(filter)
				if !ok || !found || search.Y != r.Y || search.Empty() || !strings.Contains(rowTextFrom(app, search.Y, r.X), "Search") || app.rootHost.HitTest(search.X+2, search.Y) != filter {
					t.Fatalf("search not first: panel %+v search %+v", r, search)
				}
				for i, label := range tc.starts {
					id := app.activity.list.StartID(i)
					at, ok := app.rootHost.ScreenRect(id)
					if !ok || at.Y != r.Y+1+i || !strings.Contains(rowTextFrom(app, at.Y, r.X), label) || app.rootHost.HitTest(at.X+2, at.Y) != id {
						t.Errorf("start %q is not mounted below search: %+v", label, at)
					}
				}
				if via == "pointer" {
					x, y := r.X+4, r.Y+r.H-2
					button := tea.MouseRight
					if tc.view == activityFiles {
						at, ok := app.rootHost.ScreenRect(shelltree.MoreID)
						if !ok || at.Empty() {
							t.Fatal("no path commands")
						}
						x, y, button = at.X+1, at.Y, tea.MouseLeft
					}
					_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: button})
					runAppCommand(t, app, cmd)
				} else {
					// The search and every start row open the commands of the panel;
					// a row of the list opens its own.
					stops := []ui.ComponentID{filter}
					for i := range tc.starts {
						stops = append(stops, app.activity.list.StartID(i))
					}
					if !app.rootHost.Focus(stops[len(stops)-1]) {
						t.Fatal("cannot focus the panel")
					}
					_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift})
					runAppCommand(t, app, cmd)
				}
				app.paintShellFrame()
				menu, _, _ := app.contextMenuLevel(0)
				if menu == nil {
					t.Fatalf("no command menu for %v", tc.commands)
				}
				for _, label := range tc.commands {
					item, found := contextMenuItem(menu, label)
					if !found || item.Action == nil && item.Submenu == nil || item.Disabled && label != "Paste" && label != "New incognito chat" {
						t.Errorf("no command %q on %s", label, via)
					}
				}
			})
		}
	}
}
