package viewmodel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	"crude/workspace"
)

type workspaceActivityTestPort struct {
	shellport.Workspace
	root, namespace string
	read            map[string]projectstore.Activity
	readErr         error
	reads           int
}

func (*workspaceActivityTestPort) Logger() workspace.Logger            { return stubLogger{} }
func (p *workspaceActivityTestPort) RootPath() string                  { return p.root }
func (p *workspaceActivityTestPort) WorkspaceID() string               { return "test-attachment" }
func (p *workspaceActivityTestPort) WorkspaceCatalogNamespace() string { return p.namespace }
func (p *workspaceActivityTestPort) Close() error                      { return nil }
func (p *workspaceActivityTestPort) AttachWorkspace(context.Context, string) (shellport.Workspace, error) {
	return nil, errors.New("unexpected attachment")
}
func (p *workspaceActivityTestPort) ReadWorkspaceActivity(context.Context) (map[string]projectstore.Activity, error) {
	p.reads++
	if p.readErr != nil {
		return nil, p.readErr
	}
	return p.read, nil
}

func observedActivity(agents, terminals, files int) projectstore.Activity {
	return projectstore.Activity{
		Agents:    projectstore.ActivityCount{Value: agents, Observed: true},
		Terminals: projectstore.ActivityCount{Value: terminals, Observed: true},
		Unsaved:   projectstore.ActivityCount{Value: files, Observed: true},
	}
}

func TestWorkspaceActivityPaintsSharedViewsAndDoesNotMoveBrowseSelection(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.rootHost.SetTheme(app.Theme)
	const root = "/srv/user/deep/project"
	const peer = "/srv/user/deep/Project"
	port := &workspaceActivityTestPort{Workspace: app.ws, root: root, namespace: "ssh:dev",
		read: map[string]projectstore.Activity{
			"mine": observedActivity(1, 0, 0), "peer": observedActivity(2, 1, 3),
		}}
	app.ws = port
	app.Update(tea.WindowSizeMsg{Width: 144, Height: 38})
	app.workspaces.infos = []projectstore.Info{
		{ID: "peer", ProjectName: "Project", ProjectDir: peer, DisplayPath: "~/deep/Project"},
		{ID: "mine", ProjectName: "project", ProjectDir: root, DisplayPath: "~/deep/project"},
		{ID: "cold", ProjectName: "cold", ProjectDir: "/srv/user/deep/cold", DisplayPath: "~/deep/cold"},
	}
	app.launcher.screen = launcher.New(app.Theme)
	app.launcher.screen.SetData(root, app.workspaces.infos)
	app.setActivity(activityWorkspaces, true)
	app.Tree.Width = 32
	app.setFocusTree()
	app.paintShellFrame()
	app.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	browse := app.activity.list.ViewState()

	now := time.Now()
	read := app.workspaceActivityCmd(now)
	if read == nil {
		t.Fatal("visible Workspaces did not schedule a retained read")
	}
	if app.workspaceActivityCmd(now) != nil || port.reads != 0 {
		t.Fatal("a command performed I/O on Update or admitted a duplicate")
	}
	app.Update(read())
	app.paintShellFrame()
	if after := app.activity.list.ViewState(); after != browse {
		t.Fatalf("activity moved the list cursor or viewport: %+v -> %+v", browse, after)
	}
	side, _ := app.rootHost.ScreenRect(activitylist.ListID)
	home, _ := app.rootHost.ScreenRect(launcher.WorkspaceListID)
	line := func(r ui.Rect, row int) string {
		buf := app.mainSurf.Buffer()
		var b strings.Builder
		for x := r.X; x < r.X+r.W; x++ {
			b.WriteRune(buf.Get(x, r.Y+row).Char)
		}
		return strings.TrimRight(b.String(), " \x00")
	}
	if got := line(side, 0); !strings.HasSuffix(got, "2A 1T 3U") {
		t.Fatalf("sidebar did not right-align exact positive counts: %q", got)
	}
	if home.Empty() || !strings.HasSuffix(line(home, 0), "2 agents · 1 terminal") {
		t.Fatalf("Home did not paint the same activity: %+v %q", home, line(home, 0))
	}
	items := app.workspaceSidebarItems()
	if !strings.HasPrefix(items[0].Tooltip, "~/deep/Project") || strings.Contains(items[0].Tooltip, "/srv/user") {
		t.Fatalf("sidebar used the unabridged foreign path: %q", items[0].Tooltip)
	}
	if items[0].Active || !items[1].Active || items[0].ID != sidebarItemWorkspacePrefix+peer {
		t.Fatalf("local path rules or browse state changed attached identity: %+v", items)
	}
	if strings.Contains(line(side, 2), "0") || strings.Contains(line(side, 2), "0A") {
		t.Fatalf("unobserved cold workspace claimed zero or activity: %q", line(side, 2))
	}
	app.Update(tea.MouseMotionMsg{X: side.X + 3, Y: side.Y})
	if tip := app.tooltip.pending; tip == nil || !strings.Contains(tip.text, "~/deep/Project") ||
		!strings.Contains(tip.text, "1 open terminal") || !strings.Contains(tip.text, "3 unsaved files") {
		t.Fatalf("hover omitted full path or count meanings: %+v", tip)
	}

	// A new observation can remove counts without reopening a list. The header
	// menu updates in place; its original cursor and actions stay installed.
	app.openWorkspacePathSwitcher()
	menu := app.LastContextMenu
	fw := app.overlayHost.Window(ui.OverlayContextMenu)
	list := ui.ContextMenuList(fw.Content.(*ui.ComponentWidget))
	selected := list.SelectedIndex()
	if entry, _ := list.Selected(); entry.Label != "Project" || entry.Trailing[2] != "3U" {
		t.Fatalf("header did not share the retained snapshot: %+v", entry)
	}
	port.read = map[string]projectstore.Activity{"mine": observedActivity(0, 0, 0), "peer": observedActivity(0, 0, 0)}
	read = app.workspaceActivityCmd(now.Add(time.Second))
	if read == nil {
		t.Fatal("open header switcher stopped refreshing its activity")
	}
	app.Update(read())
	if app.LastContextMenu != menu || list.SelectedIndex() != selected || list.Items()[selected].Trailing != (ui.RowBadges{}) {
		t.Fatal("settled activity changed header selection or left stale badges")
	}
	app.overlayHost.Close(ui.OverlayContextMenu)
	app.paintShellFrame()
	if strings.Contains(line(side, 1), "3U") || strings.Contains(line(home, 0), "1T") {
		t.Fatalf("finished work stayed visible after the updated read: %q / %q", line(side, 1), line(home, 0))
	}
}

func TestWorkspaceActivityFencesSwitchesAndDoesNotReadWhileHidden(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.rootHost.SetTheme(app.Theme)
	const samePath = "/srv/user/repo"
	const stableID = "shared-id"
	local := &workspaceActivityTestPort{Workspace: app.ws, root: samePath, namespace: "",
		read: map[string]projectstore.Activity{stableID: observedActivity(7, 4, 2)}}
	foreign := &workspaceActivityTestPort{Workspace: app.ws, root: samePath, namespace: "ssh:distinct-host",
		read: map[string]projectstore.Activity{stableID: observedActivity(1, 0, 0)}}
	app.ws = local
	app.bindWorkspaceCatalogOwner()
	app.workspaces.infos = []projectstore.Info{{ID: stableID, ProjectDir: samePath, DisplayPath: "~/local/repo"}}
	app.launcher.screen = nil
	app.Tree.Visible = false
	now := time.Now()
	if app.workspaceActivityCmd(now) != nil || local.reads != 0 {
		t.Fatal("hidden workspaces incurred a background read")
	}
	app.setActivity(activityWorkspaces, true)
	initial := app.workspaceActivityCmd(now)
	if initial == nil {
		t.Fatal("showing Workspaces did not start observing")
	}
	old := initial()
	app.beginWorkspaceSwitch()
	app.ws = foreign
	app.resetWorkspaceNavigation()
	if len(app.workspaces.infos) != 0 {
		t.Fatal("a backend switch let the previous host's catalog remain actionable")
	}
	app.Update(launcherWorkspacesMsg{Gen: app.launcher.loadGen.Load(), Infos: []projectstore.Info{
		{ID: stableID, ProjectDir: samePath, DisplayPath: "~/remote/repo"},
	}})
	read := app.workspaceActivityCmd(now)
	if read == nil {
		t.Fatal("the new attachment inherited the old owner's read slot")
	}
	app.Update(old)
	if seen := app.workspaceSidebarItems()[0]; seen.Trailing != (ui.RowBadges{}) || !strings.Contains(seen.Tooltip, "~/remote/repo") {
		t.Fatalf("old owner changed the same ID on another host: %+v", seen)
	}
	app.Update(read())
	seen := app.workspaceSidebarItems()[0]
	if seen.Trailing[0] != "1A" || seen.Trailing[1] != "" || seen.Trailing[2] != "" || !seen.Active {
		t.Fatalf("new owner did not establish its own current row and counts: %+v", seen)
	}
}

// A read that times out while the core is busy is not an observation of zero
// activity. It used to install empty counts, so every badge blinked off until
// the next completed read.
func TestWorkspaceActivityKeepsBadgesWhenAReadFails(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.rootHost.SetTheme(app.Theme)
	const root = "/srv/user/repo"
	port := &workspaceActivityTestPort{Workspace: app.ws, root: root,
		read: map[string]projectstore.Activity{"repo": observedActivity(2, 1, 0)}}
	app.ws = port
	app.bindWorkspaceCatalogOwner()
	app.workspaces.infos = []projectstore.Info{{ID: "repo", ProjectDir: root, DisplayPath: "~/repo"}}
	app.setActivity(activityWorkspaces, true)
	now := time.Now()
	app.Update(app.workspaceActivityCmd(now)())
	if seen := app.workspaceSidebarItems()[0]; seen.Trailing[0] != "2A" || seen.Trailing[1] != "1T" {
		t.Fatalf("first read did not paint the badges: %+v", seen)
	}
	port.readErr = context.DeadlineExceeded
	read := app.workspaceActivityCmd(now.Add(time.Second))
	if read == nil {
		t.Fatal("the next poll was not scheduled")
	}
	app.Update(read())
	if seen := app.workspaceSidebarItems()[0]; seen.Trailing[0] != "2A" || seen.Trailing[1] != "1T" {
		t.Fatalf("a failed read erased the badges: %+v", seen)
	}
	if app.workspaces.activity.cancel != nil {
		t.Fatal("a failed read left its slot busy, so the next poll cannot start")
	}
	port.readErr, port.read = nil, map[string]projectstore.Activity{"repo": observedActivity(0, 0, 0)}
	app.Update(app.workspaceActivityCmd(now.Add(2 * time.Second))())
	if seen := app.workspaceSidebarItems()[0]; seen.Trailing != (ui.RowBadges{}) {
		t.Fatalf("the next completed read did not replace the kept badges: %+v", seen)
	}
}
