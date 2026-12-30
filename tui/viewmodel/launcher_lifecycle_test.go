package viewmodel

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	"crude/tui/filetree"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	captypes "crude/types/capability"

	tea "charm.land/bubbletea/v2"
)

// The page keeps its parts inside its pane, centred, with and without the
// sidebar beside it, and the shell paints them where they get their clicks.
func TestLauncherStaysInItsPane(t *testing.T) {
	for _, width := range []int{90, 160, 220} {
		for _, sidebar := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d-sidebar-%v", width, sidebar), func(t *testing.T) {
				app := newFullTestApp(t)
				app.width, app.height = width, 40
				if sidebar {
					app.Tree = NewTreeState(filetree.NewFileTreeModel(t.TempDir()), 30)
				}
				app.Tree.Visible = sidebar
				app.tree.screen.SetModel(app.Tree.Model)
				app.launcher.screen.SetData("/projects/current", []projectstore.Info{{ProjectName: "alpha", ProjectDir: "/projects/alpha"}})
				app.launcher.screen.SetCapabilities(captypes.Snapshot{})
				app.paintShellFrame()
				page, _ := app.rootHost.ScreenRect(launcher.ScreenID)
				for _, id := range []ui.ComponentID{launcher.NewSessionID, launcher.LeadID, launcher.NewWorkspaceID, launcher.WorkspaceListID, launcher.SkillsID, launcher.MCPID} {
					r, ok := app.rootHost.ScreenRect(id)
					if !ok || r.Empty() || r.X < page.X || r.X+r.W > page.X+page.W || r.Y+r.H > page.Y+page.H {
						t.Fatalf("%s is at %+v of the page %+v", id, r, page)
					}
				}
				prompt, _ := app.rootHost.ScreenRect(launcher.NewSessionID)
				if left, right := prompt.X-page.X, page.X+page.W-prompt.X-prompt.W; left-right > 1 || right-left > 1 {
					t.Fatalf("the prompt is not in the middle: %d and %d columns", left, right)
				}
				list, _ := app.rootHost.ScreenRect(launcher.WorkspaceListID)
				row := make([]rune, list.W)
				for x := range row {
					row[x] = app.mainSurf.Buffer().Get(list.X+x, list.Y).Char
				}
				if !strings.Contains(string(row), "alpha") {
					t.Fatalf("the row of the workspace reads %q", string(row))
				}
			})
		}
	}
}

func TestLauncherLoadingOwnsAnimationAndRejectsStaleCompletion(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.Tree = &TreeState{}
	app.openLauncher()
	app.paintShellFrame()
	screen, gen := app.launcher.screen, app.launcher.loadGen.Load()
	if !screen.Loading() || !app.wantsFastTick() {
		t.Fatal("initial load missing animated lifecycle")
	}
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "Loading workspaces") || strings.Contains(text, "No other workspaces") {
		t.Fatal(text)
	}
	app.Update(launcherWorkspacesMsg{Screen: screen, Gen: gen - 1, Err: errors.New("old failure")})
	if !screen.Loading() {
		t.Fatal("stale completion stopped animation")
	}
	app.Update(launcherWorkspacesMsg{Screen: screen, Gen: gen, Cwd: app.ws.RootPath(), Err: errors.New("listing unavailable")})
	app.paintShellFrame()
	if screen.Loading() || app.wantsFastTick() {
		t.Fatal("settled load kept fast ticks")
	}
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "Try again") {
		t.Fatal(text)
	}
	retry, _ := app.rootHost.ScreenRect(launcher.RetryID)
	result := app.rootHost.Handle(tea.MouseClickMsg{X: retry.X + 1, Y: retry.Y, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("retry has no command")
	}
	app.Update(result.Cmd())
	if !screen.Loading() || app.launcher.loadGen.Load() <= gen {
		t.Fatal("retry did not start a fresh generation")
	}
}

func TestLauncherCapabilityResultsDoNotCrossOwnerOrWorkspace(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.Tree = &TreeState{}
	snapshot := captypes.Snapshot{Generation: 1, Entries: []captypes.Entry{
		{ID: "team:review", Name: "Review skill", Kind: captypes.KindSkill, State: "available", Mode: "automatic"},
		{ID: "git", Name: "GitHub", Kind: captypes.KindMCP, State: "connected"},
	}, Bindings: []captypes.AgentBinding{{AgentID: "missing-agent", ID: "team:review", Kind: captypes.KindSkill}}}
	app.launcher.capabilitySequence = 4
	msg := launcherCapabilitiesMsg{screen: app.launcher.screen, workspace: app.workspaces.switchGen.Load(), sequence: 4, snapshot: snapshot}
	app.applyLauncherCapabilities(msg)
	app.paintShellFrame()
	text := bufferPlain(app.mainSurf.Buffer())
	if !strings.Contains(text, "1 skill") || !strings.Contains(text, "1 MCP server") {
		t.Fatal("the capabilities are missing: " + text)
	}
	app.launcher.screen = launcher.New(app.Theme)
	app.applyLauncherCapabilities(msg)
	app.paintShellFrame()
	if strings.Contains(bufferPlain(app.mainSurf.Buffer()), "1 skill") {
		t.Fatal("old owner result attached to replacement launcher")
	}
	msg.screen = app.launcher.screen
	msg.workspace++
	app.applyLauncherCapabilities(msg)
	app.paintShellFrame()
	if strings.Contains(bufferPlain(app.mainSurf.Buffer()), "1 MCP server") {
		t.Fatal("foreign workspace result applied")
	}
	command := app.launcherCapabilitiesCmd(time.Now())
	if command == nil {
		t.Fatal("runtime observation was not scheduled")
	}
	app.cancelCapabilityOperations()
	result := command().(launcherCapabilitiesMsg)
	if result.err == nil {
		t.Fatal("runtime observation ignored teardown cancellation")
	}
}

func TestLauncherRefreshKeepsFocusOutsideLauncher(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.openLauncher()
	app.paintShellFrame()
	app.FocusStack.Push(FocusTree)
	app.syncRootFocus()
	focus := app.rootHost.Focused()
	app.Update(launcherWorkspacesMsg{Screen: app.launcher.screen, Cwd: app.ws.RootPath(), Gen: app.launcher.loadGen.Load(), Infos: []projectstore.Info{{ID: "other", ProjectDir: "/projects/other"}}})
	if app.rootHost.Focused() != focus {
		t.Fatal("workspace completion stole sidebar focus")
	}
}
