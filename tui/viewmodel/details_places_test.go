package viewmodel

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/terminalvt"
	"crude/internal/testterminal"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/details"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
	"crude/workspace/terminalruntime"
)

func chooseDetails(t *testing.T, app *App, menu *ui.ContextMenuState) {
	t.Helper()
	runAppCommand(t, app, app.openContextMenuState(tea.Mouse{X: 10, Y: 5}, menu))
	app.View()
	chooseMenuItem(t, app, "Details")
	app.View()
	detailsRect(t, app, details.ScreenID)
}

func TestDetailsPlacesFileRowAndTab(t *testing.T) {
	app := detailsTestApp(t, 180)
	files := openEditorTabs(t, app, "other.txt", "third.txt")
	app.View()
	active := app.Win.ActiveTab().ID
	root := filepath.Join(app.ws.RootPath(), "main.go")
	node := app.Tree.Model.NodeByPath(root)
	if node == nil {
		t.Fatal("no main.go in Files")
	}
	chooseDetails(t, app, app.treeResourceMenu(node))
	if app.Win.ActiveTab().ID != active || app.details.mount.screen.Data().Title != "main.go" {
		t.Fatal("Details changed the selected tab or missed the row")
	}
	first := app.Win.TabByTitle(app.editorTabTitle(files[0]))
	app.Win.SwitchTo(app.Win.IndexOf(first.ID))
	app.handleTabSwitch()
	app.View()
	if app.details.mount.screen.Data().Title != "other.txt" {
		t.Fatal("selection did not replace preview")
	}
	chooseDetails(t, app, app.tabContextMenu(*app.Win.TabByID(active)))
	if app.Win.ActiveTab().ID != first.ID || app.details.mount.screen.Data().Title != "third.txt" {
		t.Fatal("wrong inactive file tab")
	}
}

func TestDetailsPlacesChat(t *testing.T) {
	app := detailsTestApp(t, 180)
	app.AddOrchestrator("one")
	app.AddOrchestrator("two")
	app.View()
	first := app.Win.TabByTitle(app.agentTabTitle("one"))
	chooseDetails(t, app, app.tabContextMenu(*first))
	if app.activeAgentTabID() != "two" || app.details.mount.screen.Data().Subject != "agent:one" {
		t.Fatal("wrong chat tab")
	}
	app.setActivity(activityAgents, true)
	app.View()
	chooseDetails(t, app, app.sidebarItemMenu(findSidebarAgent(t, app, "two")))
	if app.details.mount.screen.Data().Subject != "agent:two" {
		t.Fatal("wrong chat row")
	}
}

func TestDetailsPlacesTerminal(t *testing.T) {
	app := detailsTestApp(t, 180)
	cmd, args := testterminal.Command(t, "idle")
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{Command: cmd, Args: args, CWD: app.ws.RootPath(), Cols: 80, Rows: 20})
	if errors.Is(err, terminalvt.ErrNoCGO) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.discardTerminalUI)
	app.openTerminalAsTab(info.ID)
	app.View()
	chooseDetails(t, app, app.tabContextMenu(*app.Win.ActiveTab()))
	text := app.details.mount.screen.Data().Text()
	for _, want := range []string{"Folder: " + app.ws.RootPath(), "Command: " + filepath.Base(cmd), "Process ID:", "Started:", "Size:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in %s", want, text)
		}
	}
	if strings.Contains(text, "Ended:") || strings.Contains(text, "Shell:") {
		t.Fatal(text)
	}
	pressDetail(t, app, "Open the folder in Files")
	if app.focusTarget() != FocusTree {
		t.Fatal("folder did not open")
	}
}

func TestDetailsPlacesReview(t *testing.T) {
	app := detailsTestApp(t, 180)
	view := app.openGitReviewTab(gitReviewResource("", "abc"), "abc")
	var pairs []gitrepo.ChangeComparison
	for _, path := range []string{"src/a.go", "src/b.go", "notes.txt"} {
		pairs = append(pairs, gitrepo.ChangeComparison{Change: gitrepo.Change{Path: path, Area: gitrepo.AreaWorking, Code: "M"}, Comparison: gitrepo.Comparison{Path: path, BaseLabel: "Earlier", TargetLabel: "Later", Before: []byte("old\n"), After: []byte("new\n"), BeforePresent: true, AfterPresent: true}})
	}
	view.screen.ShowCommit(gitrepo.CommitEvidence{Commit: gitrepo.CommitSummary{Hash: "abc", ShortHash: "abc", Author: "Ana", When: time.Now()}}, gitdiff.PrepareChanges(pairs))
	app.activateGitReviewTab(view)
	app.View()
	detailsShortcut(t, app)
	r := detailsRect(t, app, details.ScreenID)
	if text := paneJourneyText(app, r); !strings.Contains(text, "Ana") || !strings.Contains(text, "Files") || !strings.Contains(text, "b.go") {
		t.Fatal(text)
	}
	pressDetail(t, app, "src")
	if strings.Contains(paneJourneyText(app, r), "b.go") {
		t.Fatal("folder did not fold")
	}
	pressDetail(t, app, "src")
	pressDetail(t, app, "b.go")
	if current, ok := view.screen.Document().CurrentFile(); !ok || current.Path() != "src/b.go" {
		t.Fatalf("wrong review destination %q", current.Path())
	}
}

func TestDetailsPlacesOpenFileFromTree(t *testing.T) {
	app := detailsTestApp(t, 180)
	files := openEditorTabs(t, app, "main.go", "other.txt")
	app.View()
	active := app.Win.ActiveTab().ID
	chooseDetails(t, app, app.treeResourceMenu(app.Tree.Model.NodeByPath(files[0])))
	if text := app.details.mount.screen.Data().Text(); app.Win.ActiveTab().ID != active || !strings.Contains(text, "Encoding:") {
		t.Fatalf("Files lost the open document's facts or changed tabs: %s", text)
	}
}

func TestDetailsPlacesClosedTabMenu(t *testing.T) {
	app := detailsTestApp(t, 180)
	files := openEditorTabs(t, app, "main.go", "other.txt")
	app.View()
	first := app.Win.TabByTitle(app.editorTabTitle(files[0]))
	menu := app.tabContextMenu(*first)
	app.closeDocumentTab(first.ID)
	app.View()
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Details" {
				item.Action()
				app.View()
				if app.details.open || app.details.pick != nil {
					t.Fatal("a closed tab opened Details")
				}
				return
			}
		}
	}
	t.Fatal("missing file tab Details action")
}

func TestDetailsPlacesSavedChatPreview(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings")
	app.registerOverlayHandlers()
	rows := agentsPanel(t, app)
	rect, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	before, count := app.ActiveSession, app.Win.TabCount()
	chooseDetails(t, app, app.buildAgentSidebarContextMenu(tea.Mouse{X: rect.X + 3, Y: rect.Y + panelRow(rows, "Fix compiler")}))
	data := app.details.mount.screen.Data()
	if app.ActiveSession != before || app.Win.TabCount() != count || !strings.Contains(data.Title, "Fix compiler") || !strings.Contains(data.Text(), "Session ID: saved-a") || data.Icon != "" {
		t.Fatalf("expected the saved row in plain mode, without opening it: %s", data.Text())
	}
}

func TestDetailsPlacesEndedShell(t *testing.T) {
	now := time.Date(2026, 1, 2, 14, 5, 0, 0, time.Local)
	data := terminalDetails(terminalruntime.Info{Shell: true, Command: "sh", EndedAt: now, ExitCode: 7}, now, false, false)
	text := data.Text()
	if data.Subtitle != "Ended at 14:05" || !strings.Contains(text, "Shell: sh") || !strings.Contains(text, "Ended: Today 14:05, exit 7") || strings.Contains(text, "Command:") || strings.Contains(text, "Started:") {
		t.Fatal(text)
	}
}

func TestDetailsPlacesLocalComparison(t *testing.T) {
	app := detailsTestApp(t, 180)
	openEditorTabs(t, app, "local-change.txt")
	ed := app.EditorState.Editor
	ed.ReplaceDocument("working copy marker\nsecond change\n")
	text, revision := ed.Value(), ed.Revision()
	cmd := app.compareEditorWithDisk(ed)
	if cmd == nil {
		t.Fatal("missing disk comparison")
	}
	app.Update(cmd())
	app.View()
	detailsShortcut(t, app)
	view := app.activeLocalDiff()
	if view == nil {
		t.Fatal("lost comparison tab")
	}
	c := view.screen.Comparison()
	facts := app.details.mount.screen.Data().Text()
	if !strings.Contains(facts, "Compared: "+c.BeforeLabel+" → "+c.AfterLabel) || !strings.Contains(facts, "local-change.txt") || text != ed.Value() || revision != ed.Revision() || !ed.Modified() {
		t.Fatal(facts)
	}
}

// One path can have two independent rows. The comparison and its destination
// must both describe the selected area, not the first file with that name.
func TestDetailsPlacesReviewBothAreas(t *testing.T) {
	app := detailsTestApp(t, 180)
	view := app.openGitReviewTab(gitReviewResource("", ""), "Changes")
	pairs := []gitrepo.ChangeComparison{
		{Change: gitrepo.Change{Path: "main.go", Area: gitrepo.AreaStaged, Code: "M"}, Comparison: gitrepo.Comparison{Path: "main.go", BaseLabel: "HEAD", TargetLabel: "Index"}},
		{Change: gitrepo.Change{Path: "main.go", Area: gitrepo.AreaWorking, Code: "M"}, Comparison: gitrepo.Comparison{Path: "main.go", BaseLabel: "Index", TargetLabel: "Working tree"}},
	}
	for i := range pairs {
		c := &pairs[i].Comparison
		c.Before, c.After = []byte("before\n"), []byte("after\n")
		c.BeforePresent, c.AfterPresent = true, true
	}
	view.screen.ShowChanges(gitdiff.PrepareChanges(pairs), "main")
	app.activateGitReviewTab(view)
	app.View()
	detailsShortcut(t, app)
	facts := app.details.mount.screen.Data()
	files := facts.Groups[len(facts.Groups)-1].Rows
	if len(files) != 2 || files[0].ID == files[1].ID || !strings.Contains(facts.Text(), "Compared: HEAD → Index") {
		t.Fatal(facts.Text())
	}
	app.detailsAction(&ui.Action{ID: details.ActionOpen, Payload: ui.VirtItem{ID: files[1].ID}})
	app.tickDetails(time.Now().Add(time.Second))
	app.View()
	current, ok := view.screen.Document().CurrentFile()
	if text := app.details.mount.screen.Data().Text(); !ok || current.Change.Area != gitrepo.AreaWorking || !strings.Contains(text, "Compared: Index → Working tree") {
		t.Fatal(text)
	}
}
