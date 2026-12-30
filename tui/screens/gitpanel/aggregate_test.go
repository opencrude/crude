package gitpanel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func groupedChanges(n int) (*Panel, []RepositoryChanges) {
	panel := New(nil)
	rows := repositoryRows(n)
	panel.SetRepositories(rows, "")
	groups := make([]RepositoryChanges, n)
	for i, row := range rows {
		changes := []gitrepo.Change{working("same.txt"), staged("ready.txt")}
		for j := range changes {
			changes[j].AbsolutePath = row.Root + "/" + changes[j].Path
		}
		groups[i] = RepositoryChanges{Root: row.Root, Label: row.Name, Changes: changes}
	}
	panel.SetAllChanges(groups, "All changes", true)
	return panel, groups
}

func TestGroupedChangesKeepExactChecksAcrossFoldAndRefresh(t *testing.T) {
	panel, groups := groupedChanges(2)
	host, text := mount(t, panel, 52, 16)
	if !strings.Contains(text, "Changes 4") || strings.Count(text, "same.txt") != 2 {
		t.Fatal(text)
	}
	r, ok := host.ScreenRect(AllChangesID)
	if !ok || r.Empty() {
		t.Fatal("grouped list is not visible")
	}
	changeClick(host, r.X+changeCheckX+1, r.Y)
	changeClick(host, r.X+panel.allList.textX(), r.Y)
	panel.SetAllChanges([]RepositoryChanges{groups[1], groups[0]}, "All changes", true)
	host.MarkLayout()
	if text := repaint(host, 52, 16); strings.Count(text, "same.txt") != 1 || !strings.Contains(text, "site-0000") {
		t.Fatal(text)
	}
	for _, step := range []struct {
		id           ui.ComponentID
		action, path string
	}{
		{StageSelectedID, ActionStageRepositories, "same.txt"},
		{UnstageSelectedID, ActionUnstageRepositories, "ready.txt"},
	} {
		result := clickChangeControl(t, host, step.id)
		if result.Action == nil || result.Action.ID != step.action {
			t.Fatalf("%s: %+v", step.id, result.Action)
		}
		sets := result.Action.Payload.([]RepositoryChangeSet)
		if len(sets) != 1 || sets[0].Root != groups[0].Root || len(sets[0].Changes) != 1 || sets[0].Changes[0].Path != step.path {
			t.Fatalf("%s acted on the wrong rows: %+v", step.id, sets)
		}
	}
	host.Focus(MessageID)
	host.Handle(key(tea.KeyEsc, ""))
	if host.Focused() != AllChangesID {
		t.Fatalf("Esc in the empty message focused %q", host.Focused())
	}
}

func TestGroupedChangesNarrowCommitAndStaleRows(t *testing.T) {
	panel, groups := groupedChanges(2)
	panel.SetMessage("Two repositories")
	host, _ := mount(t, panel, 30, 15)
	checkAction(t, clickChangeControl(t, host, CommitID), ActionCommitRepositories, "Two repositories")
	groups[0].Stale = true
	panel.SetAllChanges(groups, "1 unavailable", true)
	host.MarkLayout()
	repaint(host, 30, 15)
	host.Focus(AllChangesID)
	host.Handle(key(tea.KeyHome, ""))
	host.Handle(key(tea.KeySpace, " "))
	host.Handle(key(tea.KeyDown, ""))
	if result := host.Handle(key('d', "d")); result.Action != nil {
		t.Fatalf("stale working change offered Discard: %+v", result.Action)
	}
	repaint(host, 30, 15)
	// Stage takes what the other repository has, never the stale rows.
	for _, set := range clickChangeControl(t, host, StageSelectedID).Action.Payload.([]RepositoryChangeSet) {
		if set.Root == groups[0].Root {
			t.Fatalf("Stage took the rows of a repository that could not be read: %+v", set)
		}
	}
}

// A row of the grouped list reports what an action on it takes, in every
// repository, and Esc clears the checks.
func TestGroupedChangeRowTakesTheCheckedRows(t *testing.T) {
	panel, groups := groupedChanges(2)
	host, _ := mount(t, panel, 80, 20)
	rowOf := func(root string) ChangeRow {
		t.Helper()
		for y := range 20 {
			if row, ok := panel.ChangeRowAt(y); ok && row.Root == root && row.Change.Area == gitrepo.AreaWorking {
				return row
			}
		}
		t.Fatalf("no working change of %s", root)
		return ChangeRow{}
	}
	panel.SetRowChecked(rowOf(groups[0].Root), true)
	if row := rowOf(groups[1].Root); row.Checked || len(row.Sets) != 1 || row.Sets[0].Root != groups[1].Root {
		t.Fatalf("a row beside the checked one: %+v", row)
	}
	panel.SetRowChecked(rowOf(groups[1].Root), true)
	if row := rowOf(groups[1].Root); !row.Checked || len(row.Sets) != 2 || len(row.Paths()) != 2 {
		t.Fatalf("a checked row: %+v", row)
	}
	host.Focus(AllChangesID)
	if result := host.Handle(key(tea.KeyEsc, "")); !result.Handled || panel.AnyChecked() {
		t.Fatal("Esc did not clear the checks")
	}
	groups[1].Stale = true
	panel.SetAllChanges(groups, "", true)
	if row := rowOf(groups[1].Root); !row.Stale {
		t.Fatal("a repository that could not be read allows changes")
	}
}

func BenchmarkGroupedChanges(b *testing.B) {
	panel, _ := groupedChanges(2000)
	host := ui.NewHost(panel.th, panel)
	panel.SetFocusHandler(host.Focus, host.Focused)
	host.Resize(100, 24)
	host.Layout()
	buf := surface.NewCellBuffer(100, 24)
	host.Paint(buf)
	b.Run("layout-paint", func(b *testing.B) {
		for b.Loop() {
			host.MarkLayout()
			host.Layout()
			host.Paint(buf)
		}
	})
	b.Run("check-one", func(b *testing.B) {
		host.Focus(AllChangesID)
		host.Handle(key(tea.KeyDown, ""))
		for b.Loop() {
			host.Handle(key(tea.KeySpace, " "))
		}
	})
}
