package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func TestGitBranchContextClickDoesNotSwitchOrMoveTheCursor(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "branch", "review-topic")
	app := gitSyncApp(t, root)
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeBranches))
	_ = app.View()
	r, ok := app.screenRectOf(gitpanel.BranchesID)
	if !ok {
		t.Fatal("missing branches")
	}
	list := app.git.panel.BranchRows()
	before := list.SelectedIndex()
	for y := range r.H {
		row, ok := list.ItemAtRow(y)
		if !ok || row.ID != "branch:review-topic" {
			continue
		}
		app.Update(tea.MouseClickMsg{X: r.X + 3, Y: r.Y + y, Button: tea.MouseRight})
		if app.LastContextMenu == nil || app.LastContextMenu.Title != "review-topic" || list.SelectedIndex() != before {
			t.Fatal("wrong branch menu or changed selection")
		}
		return
	}
	t.Fatal("fixture did not render the second branch")
}

func TestGitHistoryMenuTargetsPaintedRowAcrossPlacements(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "second commit")
	for _, placement := range []string{"dock", "tab", "window"} {
		t.Run(placement, func(t *testing.T) {
			app := gitSyncApp(t, root)
			runAppCommand(t, app, openTestGitLog(t, app))
			switch placement {
			case "tab":
				app.openPanelAsTab(termdock.PanelGit)
			case "window":
				app.openPanelAsWindow(termdock.PanelGit)
			}
			_ = app.View()
			rect, ok := app.screenRectOf(gitpanel.HistoryID)
			if !ok || rect.H < 2 {
				t.Fatalf("History rows are not mounted: %+v", rect)
			}
			first, _ := app.git.panel.SelectedCommit()
			app.Update(tea.MouseClickMsg{X: rect.X + 2, Y: rect.Y + 1, Button: tea.MouseRight})
			if app.LastContextMenu == nil || !strings.Contains(app.LastContextMenu.Sections[0].SectionLabel, "initial") {
				t.Fatal("right-click did not use the older row under the pointer")
			}
			amend := findGitRefMenuItem(t, app, "Amend…")
			if !amend.Disabled || amend.Detail != "Latest commit only" {
				t.Fatal("the older row offered to amend a different commit")
			}
			if current, _ := app.git.panel.SelectedCommit(); first.Hash == "" || current.Hash != first.Hash {
				t.Fatal("right-click changed keyboard selection")
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			if app.LastContextMenu != nil {
				t.Fatal("Escape did not close the row menu")
			}
		})
	}
}

func TestConnectedGitHistorySearchAndFilters(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "Reconnect workspace")
	runGitFixture(t, root, "commit", "--allow-empty", "-m", "Reconnect terminal")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.git.panel.Snapshot().RepositoryRoot != ""
	})
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.log.entries) == 3 })
	event := func(msg tea.Msg) {
		t.Helper()
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
	}
	click := func(r ui.Rect) {
		t.Helper()
		if r.Empty() {
			t.Fatal("control is not painted")
		}
		event(tea.MouseClickMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
		event(tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
	}
	paint := ansi.Strip(app.View().RenderContent())
	if !strings.Contains(paint, "Search commits") || strings.Contains(paint, "Commit actions") || strings.Contains(paint, "More commits") {
		t.Fatalf("History did not replace the old toolbar:\n%s", paint)
	}
	search, _ := app.screenRectOf(gitpanel.HistorySearchID)
	click(search)
	event(tea.PasteMsg{Content: "reconnct"})
	if len(app.git.log.entries) != 2 {
		t.Fatalf("fuzzy search did not find both subjects: %+v", app.git.log.entries)
	}
	filters, _ := app.screenRectOf(gitpanel.HistoryFiltersID)
	click(filters)
	event(tea.KeyPressMsg{Code: tea.KeyTab})
	event(tea.PasteMsg{Content: "Crude Test"})
	event(tea.KeyPressMsg{Code: tea.KeyTab})
	event(tea.PasteMsg{Content: "tracked.txt"})
	_ = app.View()
	apply := historyFilterButton(t, app, gitpanel.ActionHistoryFiltersApply)
	click(apply)
	if app.overlayHost.IsOpen(gitLogFiltersOverlay) || app.git.log.query.Author != "Crude Test" ||
		app.git.log.query.Path != "tracked.txt" || len(app.git.log.entries) != 1 || app.git.log.entries[0].Subject != "Reconnect workspace" {
		t.Fatalf("Apply did not combine search and both filters: query=%+v rows=%+v", app.git.log.query, app.git.log.entries)
	}
	if !strings.Contains(ansi.Strip(app.View().RenderContent()), "Filters (2)") {
		t.Fatal("the applied filter count did not paint")
	}
	filters, _ = app.screenRectOf(gitpanel.HistoryFiltersID)
	click(filters)
	_ = app.View()
	clear := historyFilterButton(t, app, gitpanel.ActionHistoryFiltersClear)
	click(clear)
	if app.git.log.query.Search != "reconnct" || len(app.git.log.entries) != 2 {
		t.Fatal("Clear filters did not preserve the fuzzy search")
	}
}

func historyFilterButton(t *testing.T, app *App, action string) ui.Rect {
	t.Helper()
	const barID ui.ComponentID = "gitpanel/history-filter-actions"
	window := app.overlayHost.Window(gitLogFiltersOverlay)
	if window == nil {
		t.Fatal("filter dialog did not open")
	}
	host := window.Content.(*ui.WindowFrameWidget).Host()
	bar := host.Component(barID).(*ui.ActionBar)
	r, ok := bar.ButtonBounds(action)
	origin, mounted := host.ScreenRect(barID)
	if !ok || !mounted {
		t.Fatalf("filter action %q is not mounted", action)
	}
	x, y := window.Position()
	r.X, r.Y = r.X+origin.X+x, r.Y+origin.Y+y
	return r
}

func TestConnectedGitHistoryAmend(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "config", "user.name", "Crude Test")
	runGitFixture(t, root, "config", "user.email", "crude@example.test")
	runGitFixture(t, root, "commit", "-am", "second commit")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.git.panel.Snapshot().RepositoryRoot != ""
	})
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.git.log.started && app.git.log.cancel == nil
	})
	app.paintShellFrame()
	row, ok := app.screenRectOf(gitpanel.HistoryID)
	if !ok || row.H < 2 {
		t.Fatalf("History rows are not mounted: %+v", row)
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: row.X + 2, Y: row.Y, Button: tea.MouseRight})
	runAppCommand(t, app, cmd)
	item := findGitRefMenuItem(t, app, "Amend…")
	if item.Disabled || strings.Contains(app.LastContextMenu.String(), "Cancel") {
		t.Fatal("HEAD must offer Amend, without a dismiss-only item")
	}
	clickGitHistoryMenuItem(t, app, "Amend…")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.overlayHost.IsOpen(gitAmendEditorOverlay)
	})
	head := app.git.panel.Snapshot().Head
	_, cmd = app.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.PasteMsg{Content: "amended from history"})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	if !app.overlayHost.IsOpen(gitCommitActionOverlay) || app.git.panel.Snapshot().Head != head {
		t.Fatal("saving the amend draft must open a confirmation without changing HEAD")
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd, func(msg tea.Msg) {
		if result, ok := msg.(sourceControlResultMsg); ok && result.remoteSeq != 0 && result.err != nil {
			t.Errorf("reviewed amend failed: %v", result.err)
		}
	})
	if app.git.panel.Snapshot().Head == head || app.git.panel.Snapshot().RecentCommits[0].Subject != "amended from history" {
		t.Fatalf("amend did not replace the commit with the edited message: %+v", app.git.panel.Snapshot().RecentCommits)
	}
}

func clickGitHistoryMenuItem(t *testing.T, app *App, label string) {
	t.Helper()
	app.paintShellFrame()
	window := app.overlayHost.Window(ui.OverlayContextMenu)
	if window == nil {
		t.Fatal("missing menu")
	}
	host := window.Content.(*ui.ComponentWidget).Host()
	w, h := window.Size()
	host.Resize(w, h)
	host.Layout()
	list := host.Component(ui.ContextMenuListID).(*ui.List)
	r, _ := host.ScreenRect(ui.ContextMenuListID)
	x, y := window.Position()
	for i := range r.H {
		if row, ok := list.ItemAtRow(i); ok && row.Label == label {
			_, cmd := app.Update(tea.MouseClickMsg{X: x + r.X + 2, Y: y + r.Y + i, Button: tea.MouseLeft})
			runAppCommand(t, app, cmd)
			return
		}
	}
	t.Fatalf("menu action %q is not visible", label)
}

// The text of every page of the Git panel starts on the column of its tabs.
func TestGitPagesStartOnTheColumnOfTheTabs(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	for _, mode := range []gitpanel.Mode{gitpanel.ModeChanges, gitpanel.ModeHistory, gitpanel.ModeBranches, gitpanel.ModeRepositories} {
		runAppCommand(t, app, app.openGitPanel(mode))
		_ = app.View()
		tabs, ok := app.screenRectOf(gitpanel.TabsID)
		if !ok {
			t.Fatal("the Git panel has no tabs")
		}
		first := app.width
		for y := tabs.Y + ui.StripHeight; y < app.height-2; y++ {
			for x := tabs.X - 1; x < tabs.X+6; x++ {
				if c := app.shellCell(x, y); c.Char != ' ' && c.Char != 0 && !strings.ContainsRune("\ue0b6│", c.Char) {
					first = min(first, x)
				}
			}
		}
		if first != tabs.X {
			t.Errorf("mode %v starts at column %d, its tabs at %d", mode, first, tabs.X)
		}
	}
}
