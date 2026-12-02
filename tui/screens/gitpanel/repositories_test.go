package gitpanel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace"
)

func TestRepositorySidebarTargetsExactRootAndPaintsActive(t *testing.T) {
	panel := New(nil)
	const first, second = "/one/project", "/two/project"
	panel.SetRepositories([]RepositoryRow{
		{Root: first, Name: "project", Path: "one/project", Branch: "main"},
		{Root: second, Name: "project", Path: "two/project", Branch: "feature"},
	}, "")
	panel.SetSnapshot(workspace.GitSnapshot{RepositoryRoot: first, Branch: "main"})
	host, text := mount(t, panel, 152, 15)
	for _, want := range []string{"Repositories", "project", "one/project", "two/project", "feature", "Open repository path", "Repository actions"} {
		if !strings.Contains(text, want) {
			t.Fatalf("initial paint missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "[ Repositories ]") {
		t.Fatal("legacy status row button is still visible")
	}
	list, ok := host.ScreenRect(repositoryListID)
	if !ok || !host.Focus(repositoryListID) {
		t.Fatal("repository list is not mounted and focusable")
	}
	checkAction := func(result ui.EventResult, id string, payload any) {
		t.Helper()
		if result.Action == nil || result.Action.ID != id || result.Action.Payload != payload {
			t.Fatalf("action = %+v, want %s %v", result.Action, id, payload)
		}
	}
	if result := host.Handle(key(tea.KeyDown, "")); result.Action != nil {
		t.Fatalf("browsing cursor switched the repository: %+v", result.Action)
	}
	checkAction(host.Handle(key(tea.KeyEnter, "")), ActionSelectRepository, second)
	for _, y := range []int{list.Y + 2, list.Y + 3} {
		checkAction(host.Handle(tea.MouseClickMsg{X: list.X + 2, Y: y, Button: tea.MouseLeft}), ActionSelectRepository, second)
		host.Handle(tea.MouseReleaseMsg{X: list.X + 2, Y: y, Button: tea.MouseLeft})
	}
	assertActive := func(y int) {
		t.Helper()
		buf := surface.NewCellBuffer(152, 15)
		host.Paint(buf)
		for i := 0; i < 4; i++ {
			if active := buf.Get(list.X+1, list.Y+i).BG == panel.tokens.Color(ui.ColorSelection); active != (i == y || i == y+1) {
				t.Fatalf("row %d highlighted = %v, want only rows %d and %d", i, active, y, y+1)
			}
		}
	}
	assertActive(0)
	panel.SetSnapshot(workspace.GitSnapshot{RepositoryRoot: second, Branch: "feature"})
	host.MarkLayout()
	assertActive(2)
	if !host.Focus(repositoryListID) {
		t.Fatal("list lost focus target after repository switch")
	}
	for _, button := range []*ui.Button{panel.repositories.open, panel.repositories.more} {
		host.Handle(key(tea.KeyTab, ""))
		if got := host.Focused(); got != button.ID() {
			t.Fatalf("Tab reached %s, want %s", got, button.ID())
		}
	}
	checkAction(host.Handle(key(tea.KeyEnter, "")), ActionRepositories, nil)
	checkAction(host.Handle(tea.KeyPressMsg{Code: 'r', Mod: tea.ModAlt}), ActionRepositories, nil)
}

func TestRepositorySidebarPersistsAcrossModesAndResize(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(workspace.GitSnapshot{})
	panel.SetRepositories([]RepositoryRow{{Root: "/a", Name: "alpha", Path: "src/alpha"}}, "")
	host, text := mount(t, panel, 140, 16)
	if strings.Count(text, "Select a repository.") != 2 || strings.Contains(text, "not a Git repository") {
		t.Fatalf("Changes list and preview must both ask for a repository:\n%s", text)
	}
	for _, mode := range []Mode{ModeChanges, ModeHistory, ModeBranches} {
		panel.SetMode(mode)
		host.Resize(50, 11)
		host.MarkLayout()
		text = repaint(host, 50, 11)
		for _, want := range []string{"alpha", "src/…pha", "[ Open ]", "[ More ]"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s compact dock missing %q:\n%s", mode, want, text)
			}
		}
		rail, _ := host.ScreenRect(repositoryListID)
		body, ok := host.ScreenRect(panel.PreferredFocus())
		if !ok || body.X <= rail.X+rail.W-1 {
			t.Fatalf("%s body overlaps the sidebar: body = %v, rail = %v", mode, body, rail)
		}
	}
	host.Resize(50, 5)
	if text := repaint(host, 50, 5); !strings.Contains(text, "alpha") || !strings.Contains(text, "[ Open ]") {
		t.Fatalf("short dock lost repository or open action:\n%s", text)
	}
}

func TestRepositorySidebarEmptyOpenPathAndStatus(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(workspace.GitSnapshot{})
	host, text := mount(t, panel, 152, 15)
	if !strings.Contains(text, "No repositories found.") || !strings.Contains(text, "Open repository path") {
		t.Fatalf("missing empty explanation or open action:\n%s", text)
	}
	if host.Component(repositoryListID) != nil {
		t.Fatal("no empty list should be focusable")
	}
	open, ok := host.ScreenRect(panel.repositories.open.ID())
	if !ok {
		t.Fatal("Open repository path is not mounted")
	}
	result := host.Handle(tea.MouseClickMsg{X: open.X + 1, Y: open.Y, Button: tea.MouseLeft})
	if result.Action == nil || result.Action.ID != ActionOpenRepositoryPath || result.Action.Payload != nil {
		t.Fatalf("Open repository path action = %+v", result.Action)
	}
	for _, state := range []string{"Finding repositories…", "Repository list failed."} {
		panel.SetRepositories(nil, state)
		host.MarkLayout()
		text = repaint(host, 152, 15)
		if !strings.Contains(text, state) || strings.Contains(text, "No repositories found.") {
			t.Fatalf("incorrect inventory state for %q:\n%s", state, text)
		}
	}
}

func TestRepositorySidebarRefreshKeepsCursorAndWheelScroll(t *testing.T) {
	panel := New(nil)
	rows := make([]RepositoryRow, 20)
	for i := range rows {
		root := fmt.Sprintf("/repo/%02d", i)
		rows[i] = RepositoryRow{Root: root, Name: fmt.Sprintf("worktree %02d", i), Path: root}
	}
	panel.SetSnapshot(workspace.GitSnapshot{RepositoryRoot: rows[0].Root})
	panel.SetRepositories(rows, "")
	host, _ := mount(t, panel, 152, 12)
	list, _ := host.ScreenRect(repositoryListID)
	if _, ok := host.ScreenRect(panel.repositories.bar.ID()); !ok {
		t.Fatal("overflowed repository list has no mounted scrollbar")
	}
	host.Focus(repositoryListID)
	host.Handle(key(tea.KeyDown, ""))
	for range 3 {
		host.Handle(tea.MouseWheelMsg{X: list.X + 2, Y: list.Y + 1, Button: tea.MouseWheelDown})
	}
	offset := panel.repositories.list.Scroll().Offset()
	if offset == 0 {
		t.Fatal("wheel did not scroll the sidebar")
	}
	// Publish changed data and a new order. The cursor follows exact identity,
	// but the list must not snap back to reveal the cursor.
	rows[0], rows[1] = rows[1], rows[0]
	rows[0].Branch = "updated"
	panel.SetRepositories(rows, "")
	host.MarkLayout()
	repaint(host, 152, 12)
	if got := panel.repositories.list.Scroll().Offset(); got != offset {
		t.Fatalf("refresh moved viewport from %d to %d", offset, got)
	}
	result := host.Handle(key(tea.KeyEnter, ""))
	if result.Action == nil || result.Action.ID != ActionSelectRepository || result.Action.Payload != "/repo/01" {
		t.Fatalf("refresh retargeted the cursor: %+v", result.Action)
	}
}
