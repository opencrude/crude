package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/screens/activitylist"
	"crude/tui/ui"
	"crude/workspace/document"
	"crude/workspace/projectstore"
)

func workspaceRowMenu(t *testing.T, shell remoteJourneyShell, root string) *ui.ContextMenuState {
	t.Helper()
	app := shell.app
	if app.activity.view != activityWorkspaces || !app.sidebarHostVisible() {
		runAppCommand(t, app, app.toggleActivity(activityWorkspaces))
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.workspaces.listLoading && len(app.workspaces.infos) > 0
	})
	app.paintShellFrame()
	r, _ := app.rootHost.ScreenRect(activitylist.ListID)
	for y := range r.H {
		row, ok := app.activityItemAtMouse(tea.Mouse{X: r.X + 2, Y: r.Y + y})
		if !ok || row.ID != sidebarItemWorkspacePrefix+root {
			continue
		}
		rowJourneyClick(t, app, r.X+2, r.Y+y, tea.MouseRight)
		if app.LastContextMenu == nil || !app.LastContextMenu.Searchable() {
			t.Fatalf("the workspace row did not offer resource search:\n%s", paintedText(app))
		}
		return app.LastContextMenu
	}
	t.Fatalf("workspace row not found: %s\n%s", root, paintedText(app))
	return nil
}

func workspaceSubmenu(t *testing.T, menu *ui.ContextMenuState, label string) *ui.ContextMenuState {
	t.Helper()
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == label && item.Submenu != nil && item.Submenu.Searchable() {
				return item.Submenu
			}
		}
	}
	t.Fatalf("missing searchable group %q", label)
	return nil
}

func TestWorkspaceResourcesOpenDetachedEditsThroughConsent(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	rt := remoteJourneyRuntime(t, "")
	root, other := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "review.txt")
	if err := os.WriteFile(path, []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	first := newRemoteJourneyShell(t, rt, root)
	live := first.app.ws.(shellport.LiveDocuments)
	named, err := live.OpenDocument(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	untitled, err := first.app.ws.(shellport.UntitledDocuments).CreateUntitledDocument(t.Context(), "Scratch", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []document.Snapshot{named, untitled} {
		receipt, err := live.EditDocument(t.Context(), document.Change{Owner: live.DocumentOwner(), DocumentID: s.ID,
			RequestID: "edit-" + s.Name + "fixture", BaseRevision: s.Revision, Edits: []document.Edit{{End: len(s.Text), Text: "retained " + s.Name}}})
		if err != nil || !receipt.Accepted {
			t.Fatalf("edit: %+v %v", receipt, err)
		}
	}
	first.app.StopAsyncIO()
	if err := first.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, rt, other)
	app := shell.app
	menu := workspaceRowMenu(t, shell, root)
	docs := workspaceSubmenu(t, menu, "Unsaved documents")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(docs.Sections[0].Items) == 2 })
	for _, row := range docs.Sections[0].Items {
		if row.ID == named.ID && row.FilePath != path || row.ID == untitled.ID && row.FilePath != "" {
			t.Fatalf("wrong file decoration for %q: %q", row.Label, row.FilePath)
		}
	}
	if app.ws.RootPath() != other || len(app.EditorState.Tabs) != 0 {
		t.Fatal("reading the menu attached the other workspace")
	}
	for _, r := range "scratch" {
		menuKey(app, r)
	}
	if text := paintedText(app); !strings.Contains(text, "Scratch") || strings.Contains(text, "review.txt") {
		t.Fatalf("parent search did not isolate the untitled document:\n%s", text)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	if p := app.settings.preferencePrompt; p == nil || p.root != root {
		t.Fatal("opening a search result bypassed the switch decision")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.ws.RootPath() != other {
		t.Fatal("cancel switched workspaces")
	}
	menu = workspaceRowMenu(t, shell, root)
	docs = workspaceSubmenu(t, menu, "Unsaved documents")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(docs.Sections) == 2 })
	for _, r := range "open all unsaved" {
		menuKey(app, r)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	if app.settings.preferencePrompt == nil {
		t.Fatal("missing Open all confirmation")
	}
	runAppCommand(t, app, app.resolvePreferencePrompt(true))
	if app.ws.RootPath() != root {
		t.Fatal("did not open exact destination")
	}
	for _, s := range []document.Snapshot{named, untitled} {
		tab := app.EditorState.Tabs[s.ID]
		if tab == nil || !tab.Editor.Modified() || tab.Editor.LineText(0) != "retained "+s.Name || tab.Editor.DocumentState().DocumentID != s.ID {
			t.Fatalf("wrong retained editor for %q:\n%s", s.Name, paintedText(app))
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "disk" {
		t.Fatal("opening unsaved work wrote to disk")
	}
	if reason := app.coreRestartBlocked(); !strings.Contains(reason, "Scratch") && !strings.Contains(reason, "review.txt") {
		t.Fatalf("restart did not name the dirty document: %q", reason)
	}
}

func TestWorkspaceResourcesFindTerminalInShortGrid(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	rt := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	first := newRemoteJourneyShell(t, rt, root)
	var chosen string
	for _, name := range []string{"FIRST-TERMINAL", "SECOND-TERMINAL"} {
		info, err := first.app.ws.Terminals().Create(*echoTerminal(t, name, 8))
		if err != nil {
			t.Fatal(err)
		}
		chosen = info.ID
	}
	first.app.StopAsyncIO()
	if err := first.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, rt, root)
	app := shell.app
	menu := workspaceRowMenu(t, shell, root)
	terms := workspaceSubmenu(t, menu, "Open terminals")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(terms.Sections[0].Items) == 2 })
	app.closeContextMenu()
	app.Update(tea.WindowSizeMsg{Width: 48, Height: 18})
	app.openWorkspacePathSwitcher()
	_, win, frame := app.contextMenuLevel(0)
	x, y := win.Position()
	r, _ := frame.Host().ScreenRect(ui.ContextMenuListID)
	rowJourneyClick(t, app, x+r.X+2, y+r.Y+1, tea.MouseRight)
	if app.LastContextMenu == nil || app.workspaceSwitcherVisible() {
		t.Fatalf("current workspace did not offer row actions:\n%s", paintedText(app))
	}
	terms = workspaceSubmenu(t, app.LastContextMenu, "Open terminals")
	for _, r := range "open terminals" {
		menuKey(app, r)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	if app.activeContextMenuDepth() != 1 {
		t.Fatalf("cannot enter terminal list:\n%s", paintedText(app))
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(terms.Sections[0].Items) == 2 })
	for _, r := range "terminal 2" {
		menuKey(app, r)
	}
	if text := paintedText(app); !strings.Contains(text, "Terminal 2") {
		t.Fatalf("missing terminal:\n%s", text)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.terminals.lastUsedID == chosen && strings.Contains(paintedText(app), "SECOND-TERMINAL")
	})
	if len(app.terminalInfos()) != 2 {
		t.Fatal("opening a terminal created a new PTY")
	}
}

func TestWorkspaceResourcesIgnoreLateMenuRead(t *testing.T) {
	app := newFullTestApp(t)
	old := ui.QuickMenu("Old", ui.ContextMenuItem{Label: "Resource"})
	next := ui.QuickMenu("New", ui.ContextMenuItem{Label: "Other"})
	app.openContextMenuState(tea.Mouse{}, next)
	app.Update(workspaceResourcesMsg{owner: app.ws, generation: app.workspaces.switchGen.Load(), menu: old,
		items: projectstore.Resources{Documents: []projectstore.Resource{{Name: "wrong"}}}})
	if app.LastContextMenu != next || next.Sections[0].Items[0].Label != "Other" {
		t.Fatal("late result changed another menu")
	}
}

func TestWorkspaceResourcesKeepChosenAgentAcrossInitialPublication(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	server := providersim.New(t)
	gate := providersim.NewGate()
	defer gate.Release()
	server.Respond(func(providersim.Request) providersim.Turn {
		return providersim.Turn{}.WithTextDeltas("work in progress", "done").WithoutUsage().WithGateAfter(chatFirstTextEvents, gate)
	})
	rt := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	author := newRemoteJourneyShell(t, rt, root)
	remoteJourneyCreate(t, author)
	id := remoteJourneyCreate(t, author)
	author.app.composer.input.SetInput("work here")
	author.app.setFocusInput()
	rowJourneyKey(t, author.app, tea.KeyEnter)
	remoteJourneyUntil(t, []remoteJourneyShell{author}, func() bool {
		return strings.Contains(paintedText(author.app), "work in progress")
	})

	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	app := shell.app
	group := workspaceSubmenu(t, workspaceRowMenu(t, shell, root), "Running agents")
	remoteJourneyUntil(t, []remoteJourneyShell{shell, author}, func() bool {
		return len(group.Sections[0].Items) == 1 && group.Sections[0].Items[0].ID == id
	})
	for _, r := range "running agents" {
		menuKey(app, r)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	rowJourneyKey(t, app, tea.KeyEnter)
	if app.settings.preferencePrompt == nil {
		t.Fatal("agent did not request its workspace")
	}
	runAppCommand(t, app, app.resolvePreferencePrompt(true))
	remoteJourneyUntil(t, []remoteJourneyShell{shell, author}, func() bool {
		return app.AgentView.ActiveID() == id && strings.Contains(paintedText(app), "work in progress")
	})
	assertAgentIsPaintedView(t, app, id)
}
