package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

// The fields beside the search filter the history with two clicks each. They
// show their value, add up, and leave the typed words alone.
func TestConnectedHistoryFilterFields(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "Reconnect workspace")
	runGitFixture(t, root, "-c", "user.name=Ada Cole", "-c", "user.email=ada@example.test", "commit", "--allow-empty", "--author", "Ada Cole <ada@example.test>", "-m", "Reconnect terminal")
	runGitFixture(t, root, "branch", "old", "HEAD~2")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app, shells := shell.app, []remoteJourneyShell{shell}
	app.Update(tea.WindowSizeMsg{Width: 190, Height: 48})
	remoteJourneyUntil(t, shells, func() bool { return app.git.panel.Snapshot().RepositoryRoot != "" })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, shells, func() bool { return len(app.git.log.entries) == 3 })
	paint := func() string { return ansi.Strip(app.View().RenderContent()) }
	event := func(msg tea.Msg) {
		t.Helper()
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
	}
	click := func(id ui.ComponentID) {
		t.Helper()
		_ = app.View()
		r, ok := app.screenRectOf(id)
		if !ok || r.Empty() {
			t.Fatalf("%s is not on the screen", id)
		}
		event(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
		event(tea.MouseReleaseMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
	}
	choose := func(field ui.ComponentID, label string, left int) {
		t.Helper()
		click(field)
		remoteJourneyUntil(t, shells, func() bool { return app.LastContextMenu != nil })
		item := menuItem(t, app.LastContextMenu, label)
		app.closeContextMenu()
		item.Action()
		remoteJourneyUntil(t, shells, func() bool { return app.git.log.cancel == nil && len(app.git.log.entries) == left })
	}
	if text := paint(); !strings.Contains(text, "Branch") || !strings.Contains(text, "Author") || !strings.Contains(text, "Date") || !strings.Contains(text, "Path") {
		t.Fatalf("the filters are not beside the search:\n%s", text)
	}
	click(gitpanel.HistorySearchID)
	event(tea.PasteMsg{Content: "reconnct"})
	remoteJourneyUntil(t, shells, func() bool { return len(app.git.log.entries) == 2 })

	choose(gitpanel.HistoryAuthorID, "Ada Cole", 1)
	if text := paint(); !strings.Contains(text, "Author: Ada Cole") || app.git.log.entries[0].Subject != "Reconnect terminal" {
		t.Fatalf("the author does not show:\n%s", text)
	}
	choose(gitpanel.HistoryDateID, "Today", 1)
	choose(gitpanel.HistoryBranchID, "old", 0)
	text := paint()
	if app.git.panel.CommitOnShow().Hash != "" || !strings.Contains(text, "Select a commit") {
		t.Fatalf("an empty list shows a commit beside it:\n%s", text)
	}
	if !strings.Contains(text, "Branch: old") || !strings.Contains(text, "Date: Today") || !strings.Contains(text, "Filters (3)") || !strings.Contains(text, "Clear the filters") {
		t.Fatalf("an empty list does not show why, or no way out:\n%s", text)
	}
	click(gitpanel.HistoryAuthorID)
	remoteJourneyUntil(t, shells, func() bool { return app.LastContextMenu != nil })
	if item := menuItem(t, app.LastContextMenu, "Ada Cole"); !item.Checked || !app.LastContextMenu.CheckRight {
		t.Fatalf("the menu does not mark its value at the right side: %+v", item)
	}
	app.closeContextMenu()
	_ = app.View()
	list, _ := app.screenRectOf(gitpanel.HistoryID)
	for y := range list.H {
		if row, ok := app.git.panel.HistoryRows().ItemAtRow(y); ok && row.Label == "Clear the filters" {
			event(tea.MouseClickMsg{X: list.X + 3, Y: list.Y + y, Button: tea.MouseLeft})
			event(tea.MouseReleaseMsg{X: list.X + 3, Y: list.Y + y, Button: tea.MouseLeft})
			break
		}
	}
	remoteJourneyUntil(t, shells, func() bool { return len(app.git.log.entries) == 2 })
	if query := app.git.log.query; query.Search != "reconnct" || gitLogFilterCount(query) != 0 {
		t.Fatalf("Clear removed the typed words or left a filter: %+v", query)
	}
	if text := paint(); strings.Contains(text, "Author:") || strings.Contains(text, "Branch:") {
		t.Fatalf("a cleared field still shows a value:\n%s", text)
	}
}

// A row of fields that does not fit leaves the last ones out before it takes
// the search, and the button of all filters before them is always there.
func TestHistoryFilterFieldsFitTheWidth(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	runAppCommand(t, app, openTestGitLog(t, app))
	fields := []ui.ComponentID{gitpanel.HistoryBranchID, gitpanel.HistoryAuthorID, gitpanel.HistoryDateID, gitpanel.HistoryPathID}
	last := 0
	for _, width := range []int{60, 80, 100, 120, 160, 200} {
		app.width = width
		app.paintShellFrame()
		search, ok := app.screenRectOf(gitpanel.HistorySearchID)
		filters, both := app.screenRectOf(gitpanel.HistoryFiltersID)
		if !ok || !both || search.W < 12 || filters.Empty() {
			t.Fatalf("%d columns: the search has %d, the filters %+v", width, search.W, filters)
		}
		if filters.X < search.X+search.W {
			t.Fatalf("%d columns: the button of all filters is at %+v, on the search", width, filters)
		}
		shown, x := 0, filters.X+filters.W
		for i, id := range fields {
			r, ok := app.screenRectOf(id)
			if !ok || r.Empty() {
				continue
			}
			if shown != i || r.X < x || r.X+r.W > width {
				t.Fatalf("%d columns: field %d is at %+v after column %d", width, i, r, x)
			}
			shown, x = shown+1, r.X+r.W
		}
		if shown < last {
			t.Fatalf("%d columns show %d fields, fewer than a narrower panel", width, shown)
		}
		last = shown
	}
	if last != len(fields) {
		t.Fatalf("a wide panel shows only %d fields", last)
	}
}
