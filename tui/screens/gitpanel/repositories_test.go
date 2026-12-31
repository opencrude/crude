package gitpanel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func repositoryRows(n int) []RepositoryRow {
	rows := make([]RepositoryRow, n)
	for i := range rows {
		path := fmt.Sprintf("sites/site-%04d", i)
		rows[i] = RepositoryRow{Root: "/ws/" + path, Name: fmt.Sprintf("site-%04d", i), Path: path, Branch: "main"}
	}
	return rows
}

func checkAction(t *testing.T, result ui.EventResult, id string, payload any) {
	t.Helper()
	if result.Action == nil || result.Action.ID != id || result.Action.Payload != payload {
		t.Fatalf("action = %+v, want %s %v", result.Action, id, payload)
	}
}

func TestRepositoriesTabTargetsExactRootAndMarksOpenRepository(t *testing.T) {
	panel := New(nil)
	const first, second = "/one/project", "/two/project"
	panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: first, Branch: "main"})
	panel.SetRepositories([]RepositoryRow{
		{Root: first, Name: "project", Path: "one/project", Branch: "main"},
		{Root: second, Name: "project", Path: "two/project", Branch: "feature"},
	}, "")
	panel.SetMode(ModeRepositories)
	host, text := mount(t, panel, 152, 15)
	for _, want := range []string{"Changes", "History", "Branches", "Repositories 2", "project", "one/project", "two/project", "feature", "Open path…", "Repository actions", "2 repositories"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Repositories tab missing %q:\n%s", want, text)
		}
	}
	// The status row names the open repository when there is more than one.
	if status := strings.Split(text, "\n")[2]; !strings.Contains(status, "one/project") || !strings.Contains(status, "main") {
		t.Fatalf("status row does not name the open repository: %q", status)
	}
	list, ok := host.ScreenRect(RepositoryListID)
	if !ok || list.X != 0 || list.W < 140 {
		t.Fatalf("repository list is not full width: %v", list)
	}
	// Rows paint on the panel background: only the cursor row is filled.
	buf := surface.NewCellBuffer(152, 15)
	host.Paint(buf)
	bg := panel.tokens.Color(ui.ColorBg)
	if got := buf.Get(list.X+60, list.Y+1).BG; got != bg {
		t.Fatalf("unselected row background = %v, want the panel background %v", got, bg)
	}
	// Names start in the column of the filter text; the gutter stays
	// empty. Neither name moves with the open state.
	filter, _ := host.ScreenRect(RepositoryFilterID)
	if buf.Get(list.X, list.Y).Content == panel.tokens.Glyphs().FocusEdge || buf.Get(list.X, list.Y+1).Content == panel.tokens.Glyphs().FocusEdge || buf.Get(list.X+1, list.Y+1).Char != 'p' {
		t.Fatal("repository padding or names are misaligned")
	}
	if name := buf.Get(list.X+1, list.Y); name.Char != 'p' || list.X+1 != filter.X || !name.Attr.Has(cell.AttrBold) {
		t.Fatalf("open repository name = %q at column %d with %v, want bold at the filter column %d", name.Char, list.X+1, name.Attr, filter.X)
	}
	if !host.Focus(RepositoryListID) {
		t.Fatal("the repository list is not focusable")
	}
	if result := host.Handle(key(tea.KeyDown, "")); result.Action != nil {
		t.Fatalf("moving the cursor switched the repository: %+v", result.Action)
	}
	checkAction(t, host.Handle(key(tea.KeyEnter, "")), ActionSelectRepository, second)
	result := host.Handle(tea.MouseClickMsg{X: list.X + 5, Y: list.Y + 1, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: list.X + 5, Y: list.Y + 1, Button: tea.MouseLeft})
	checkAction(t, result, ActionSelectRepository, second)
	checkAction(t, host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModAlt}), ActionRepositoryActions, second)

	// Activating the open repository shows its changes; nothing is reselected.
	host.Handle(key(tea.KeyUp, ""))
	if result := host.Handle(key(tea.KeyEnter, "")); result.Action == nil || result.Action.ID != ActionLogEnter || panel.Mode() != ModeChanges {
		t.Fatalf("Enter on the open repository = %+v, mode %s", result.Action, panel.Mode())
	}
	host.MarkLayout()
	repaint(host, 152, 15)
	if result := host.Handle(tea.KeyPressMsg{Code: 'r', Mod: tea.ModAlt}); !result.Handled || panel.Mode() != ModeRepositories {
		t.Fatalf("Alt+R did not show the Repositories tab: mode %s", panel.Mode())
	}
	// The filter mounts with the tab; the host focuses it after layout.
	repaint(host, 152, 15)
	if id := panel.TakePendingFocus(); id != RepositoryFilterID || !host.Focus(id) {
		t.Fatalf("Alt+R asked to focus %q, want the repository filter", id)
	}
}

// The Repositories tab owns its width only while it is shown, so Changes
// for the current repository keeps its files and commit half side by side.
func TestRepositoriesLeaveChangesFullWidth(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(snapshot(working("src/main.go")))
	panel.SetRepositories(repositoryRows(40), "")
	if !panel.AllRepositoryChanges() {
		t.Fatal("40 repositories did not open every repository's Changes")
	}
	panel.SetAllRepositoryChanges(false)
	host, text := mount(t, panel, 102, 15)
	if !strings.Contains(text, "Repositories 40") || !strings.Contains(text, "main.go") {
		t.Fatalf("Changes tab or Repositories count missing:\n%s", text)
	}
	list, ok := host.ScreenRect(ListID)
	message, shown := host.ScreenRect(MessageID)
	if !ok || !shown || list.X != 0 || message.X <= list.W || message.X+message.W < 98 {
		t.Fatalf("Changes lost its full width or its commit half: list=%v message=%v", list, message)
	}
	if host.Component(RepositoryListID) != nil {
		t.Fatal("the repository list is mounted outside its tab")
	}
}

func TestRepositoriesTabEmptyLoadingAndErrorStates(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(gitrepo.Snapshot{})
	panel.SetMode(ModeRepositories)
	host, text := mount(t, panel, 120, 12)
	if !strings.Contains(text, "No Git repositories found in this workspace. Use Open path to choose one.") {
		t.Fatalf("missing empty explanation:\n%s", text)
	}
	open, ok := host.ScreenRect(OpenRepositoryPathID)
	if !ok {
		t.Fatal("Open path is not mounted")
	}
	checkAction(t, host.Handle(tea.MouseClickMsg{X: open.X + 1, Y: open.Y, Button: tea.MouseLeft}), ActionOpenRepositoryPath, nil)
	panel.SetRepositories(nil, "Finding repositories…")
	host.MarkLayout()
	if text := repaint(host, 120, 12); !strings.Contains(text, "Finding repositories…") || strings.Contains(text, "No Git repositories") {
		t.Fatalf("loading state not shown:\n%s", text)
	}
	panel.SetRepositories(repositoryRows(3), "Could not list repositories.")
	host.MarkLayout()
	if text := repaint(host, 120, 12); !strings.Contains(text, "Could not list repositories.") || !strings.Contains(text, "site-0002") {
		t.Fatalf("a failed refresh must keep the last list and say why:\n%s", text)
	}
}

func TestRepositoriesTabRefreshKeepsCursorAndWheelScroll(t *testing.T) {
	panel := New(nil)
	rows := repositoryRows(30)
	panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: rows[0].Root})
	panel.SetRepositories(rows, "")
	panel.SetMode(ModeRepositories)
	host, _ := mount(t, panel, 152, 12)
	list, _ := host.ScreenRect(RepositoryListID)
	if _, ok := host.ScreenRect(panel.repos.bar.ID()); !ok {
		t.Fatal("an overflowing repository list has no scrollbar")
	}
	host.Focus(RepositoryListID)
	host.Handle(key(tea.KeyDown, ""))
	for range 3 {
		host.Handle(tea.MouseWheelMsg{X: list.X + 2, Y: list.Y + 1, Button: tea.MouseWheelDown})
	}
	offset := panel.repos.list.Scroll().Offset()
	if offset == 0 {
		t.Fatal("the wheel did not scroll the list")
	}
	// New data and order: the cursor follows the exact root and the viewport
	// stays where the reader left it.
	rows[0], rows[1] = rows[1], rows[0]
	rows[0].Branch = "updated"
	panel.SetRepositories(rows, "")
	host.MarkLayout()
	repaint(host, 152, 12)
	if got := panel.repos.list.Scroll().Offset(); got != offset {
		t.Fatalf("refresh moved the viewport from %d to %d", offset, got)
	}
	checkAction(t, host.Handle(key(tea.KeyEnter, "")), ActionSelectRepository, "/ws/sites/site-0001")
}

func TestRepositoryFilterShallowFirst(t *testing.T) {
	panel := New(nil)
	panel.SetRepositories([]RepositoryRow{
		{Root: "/ws/a/sub/site", Path: "a/sub/site", Name: "site"},
		{Root: "/ws/Site", Path: "Site", Name: "Site"},
		{Root: "/ws/site", Path: "site", Name: "site"},
	}, "")
	panel.SetMode(ModeRepositories)
	host, _ := mount(t, panel, 80, 14)
	host.Focus(RepositoryFilterID)
	host.Handle(tea.PasteMsg{Content: "site"})
	checkAction(t, host.Handle(key(tea.KeyEnter, "")), ActionSelectRepository, "/ws/site")
}

func TestRepositoryFilterFindsOneAmongTwoThousand(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(gitrepo.Snapshot{})
	panel.SetRepositories(repositoryRows(2000), "")
	// A folder of repositories opens Changes for all of them; nobody has to
	// pick a repository first. The Repositories tab is one click away.
	if panel.Mode() != ModeChanges || !panel.AllRepositoryChanges() {
		t.Fatalf("a folder of repositories opened on %s (all=%v), want every repository's Changes", panel.Mode(), panel.AllRepositoryChanges())
	}
	panel.SetMode(ModeRepositories)
	host, text := mount(t, panel, 120, 14)
	if !strings.Contains(text, "Repositories 2000") || !strings.Contains(text, "2000 repositories") {
		t.Fatalf("count missing:\n%s", text)
	}
	host.Focus(RepositoryFilterID)
	host.Handle(tea.PasteMsg{Content: "199"})
	text = repaint(host, 120, 14)
	if !strings.Contains(text, "12 of 2000") || !strings.Contains(text, "site-0199") || !strings.Contains(text, "site-1990") || strings.Contains(text, "site-0001") {
		t.Fatalf("filter did not narrow the list:\n%s", text)
	}
	// Arrows move the match cursor without leaving the field.
	host.Handle(key(tea.KeyDown, ""))
	if host.Focused() != RepositoryFilterID {
		t.Fatal("arrow keys left the filter")
	}
	checkAction(t, host.Handle(key(tea.KeyEnter, "")), ActionSelectRepository, "/ws/sites/site-1199")
	// Esc clears the query and keeps the reached row under the cursor.
	host.Handle(key(tea.KeyEsc, ""))
	if root, ok := panel.SelectedRepository(); !ok || root != "/ws/sites/site-1199" {
		t.Fatalf("clearing the filter moved the cursor to %q", root)
	}
	// A tab the user chose stays chosen when the list refreshes.
	panel.SetMode(ModeChanges)
	panel.SetRepositories(repositoryRows(2001), "")
	if panel.Mode() != ModeChanges {
		t.Fatal("a refresh moved the user off the tab they chose")
	}
	host.MarkLayout()
	if text := repaint(host, 120, 14); !strings.Contains(text, "Every repository is clean") || !strings.Contains(text, "Current repository") {
		t.Fatalf("Changes does not show every repository:\n%s", text)
	}
}

func TestRepositoriesTabNarrowDockKeepsFilterAndNames(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(gitrepo.Snapshot{})
	panel.SetRepositories(repositoryRows(5), "")
	panel.SetMode(ModeRepositories)
	host, text := mount(t, panel, 44, 9)
	if !strings.Contains(text, "Search repositories") || !strings.Contains(text, "Repository  Branch") || !strings.Contains(text, "site-0003") {
		t.Fatalf("narrow dock lost the filter or the names:\n%s", text)
	}
	if _, ok := host.ScreenRect(RepositoryActionsID); ok {
		t.Fatal("Repository actions must yield to the filter on a narrow dock")
	}
}

// The section label and file label share a leading column. The optional
// file icon is part of the label, not a change to the checkbox or code column.
func TestChangeRowsAlignWithSectionHeaders(t *testing.T) {
	for _, icons := range []bool{false, true} {
		t.Run(fmt.Sprintf("icons=%t", icons), func(t *testing.T) {
			th := theme.DefaultDark()
			th.Tree.Config.ShowIcons = true
			th.Tree.Config.UseNerdFont = &icons
			panel := New(th)
			panel.SetSnapshot(snapshot(working("src/main.go")))
			host, text := mount(t, panel, 120, 14)
			lines := strings.Split(text, "\n")
			header, row := -1, -1
			for i, line := range lines {
				if strings.Contains(line, "Changes  1") && header < 0 && i > 1 {
					header = i
				}
				if strings.Contains(line, "main.go") {
					row = i
				}
			}
			if header < 0 || row < 0 {
				t.Fatalf("missing section header or row:\n%s", text)
			}
			line := lines[row]
			fileLabel := "main.go"
			if icons {
				fileLabel = "\ue627  main.go"
			}
			chevron := strings.Index(lines[header], panel.tokens.Glyphs().TreeExpanded)
			label := strings.Index(lines[header], "Changes")
			code, file := strings.Index(line, "M"), strings.Index(line, fileLabel)
			if chevron < 0 || code < 0 || file < 0 || strings.Index(lines[header], "[ ]") != strings.Index(line, "[ ]") ||
				rendering.VisibleWidth(line[:code]) != rendering.VisibleWidth(lines[header][:chevron]) ||
				rendering.VisibleWidth(line[:file]) != rendering.VisibleWidth(lines[header][:label]) {
				t.Fatalf("header and row no longer share columns:\n%s\n%s", lines[header], line)
			}
			host.Focus(ListID)
			if again := repaint(host, 120, 14); strings.Split(again, "\n")[row] != line {
				t.Fatalf("focusing the list moved the row text:\n%q\n%q", line, strings.Split(again, "\n")[row])
			}
		})
	}
}

// Each row says what is happening in its repository, under a title that
// starts in the same column as its values.
func TestRepositoryRowsShowStatusUnderAlignedTitles(t *testing.T) {
	panel := New(nil)
	rows := repositoryRows(4)
	panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: rows[0].Root, Branch: "main", Ahead: 2, Behind: 1,
		Changes:       []gitrepo.Change{{Path: "a.html"}, {Path: "b.css"}, {Path: "a.html", Area: gitrepo.AreaStaged}},
		RecentCommits: []gitrepo.CommitSummary{{Subject: "Add tax helper", When: time.Now().Add(-2 * time.Hour)}}})
	panel.SetRepositories(rows, "")
	panel.SetRepositoryStates(map[string]RepositoryState{
		rows[1].Root: {Known: true},
		rows[2].Root: {Known: true, Operation: gitrepo.OperationMerge, Changes: 1},
	})
	panel.SetMode(ModeRepositories)
	_, text := mount(t, panel, 150, 12)
	lines := strings.Split(text, "\n")
	find := func(want string) (int, int) {
		for i, line := range lines {
			if before, _, ok := strings.Cut(line, want); ok {
				return i, len([]rune(before))
			}
		}
		t.Fatalf("missing %q:\n%s", want, text)
		return -1, -1
	}
	_, statusTitle := find("Status")
	_, commitTitle := find("Last commit")
	if _, col := find("2 changes ↑2 ↓1"); col != statusTitle {
		t.Fatalf("status value starts at %d, title at %d:\n%s", col, statusTitle, text)
	}
	if _, col := find("Add tax helper"); col != commitTitle {
		t.Fatalf("last commit starts at %d, title at %d:\n%s", col, commitTitle, text)
	}
	for _, want := range []string{"2h", "clean", "Merging 1 change", "…"} {
		find(want)
	}
}
