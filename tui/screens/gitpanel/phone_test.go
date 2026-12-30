package gitpanel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func landscapePanel(t *testing.T, mode Mode, height int) (*Panel, *ui.Host, string) {
	t.Helper()
	th := theme.DefaultMidnight()
	p := New(th)
	state := snapshot(working("README.md"), working("day-one.txt"), working("day-two.txt"))
	state.RecentCommits = []gitrepo.CommitSummary{{Hash: "aaa111", ShortHash: "aaa111", Subject: "Include the paper map"}, {Hash: "bbb222", ShortHash: "bbb222", Subject: "Add the walking route"}}
	p.SetSnapshot(state)
	p.SetRepositories([]RepositoryRow{{Root: "/repo", Name: "Field-Notes", Branch: "main"}}, "")
	p.SetMode(mode)
	h := ui.NewHost(th, p)
	p.SetFocusHandler(h.Focus, h.Focused)
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	h.Resize(82, height)
	return p, h, repaint(h, 82, height)
}

// The Redmi in landscape has 82 columns and 11 rows inside the dock.
func TestLandscapeGitUsesBothColumns(t *testing.T) {
	p, h, body := landscapePanel(t, ModeChanges, 11)
	msg, commit, list := p.messageBox.Bounds(), p.commit.Bounds(), p.list.Bounds()
	if msg.H < ui.PhoneTargetRows || commit.H != ui.PhoneTargetRows || msg.X != 0 || commit.X != msg.X ||
		commit.Y < msg.Y+msg.H || list.X <= msg.X+msg.W || list.Y != ui.StripHeight ||
		!strings.Contains(body, "README.md") || !strings.Contains(body, "day-one.txt") || !strings.Contains(body, "Stage and commit all 3 files") {
		t.Fatalf("landscape commit area: field=%+v button=%+v list=%+v\n%s", msg, commit, list, body)
	}
	menu := p.PhoneMenu()
	if len(menu) != 2 || menu[0].Action != ActionGenerate || menu[1].Action != ActionEditMessage {
		t.Fatalf("missing message commands: %+v", menu)
	}
	if r := changeClick(h, list.X+5, list.Y+ui.PhoneTargetRows*2-1); r.Action == nil || r.Action.ID != ActionReview || r.Action.Payload != gitdiff.ChangeKey(working("README.md")) {
		t.Fatalf("file target: %+v", r.Action)
	}
	h.Resize(82, 20)
	h.Layout()
	if p.generate.Bounds().H != ui.PhoneTargetRows || p.edit.Bounds().H != ui.PhoneTargetRows || p.edit.Bounds().Y != p.generate.Bounds().Y || len(p.PhoneMenu()) != 0 {
		t.Fatal("helpers did not move back under Commit")
	}
}

func TestLandscapeGitKeepsSearchAndResults(t *testing.T) {
	for _, mode := range []Mode{ModeHistory, ModeRepositories} {
		t.Run(string(mode), func(t *testing.T) {
			p, h, body := landscapePanel(t, mode, 11)
			field, _ := h.ScreenRect(HistorySearchID)
			list := p.history
			if mode == ModeRepositories {
				field, _ = h.ScreenRect(RepositoryFilterID)
				list = p.repos.list
			}
			if field.H != ui.PhoneTargetRows || field.X <= p.statusRow.X || field.Y+1 != p.statusRow.Y || list.Bounds().H < 2*ui.PhoneTargetRows || !strings.Contains(body, "main") {
				t.Fatalf("header crowded out results: %+v %+v\n%s", field, p.statusRow, body)
			}
			if mode == ModeRepositories {
				if !strings.Contains(body, "Field-Notes") || p.RepositoryAt(2) != "/repo" {
					t.Fatalf("repository hidden or untappable:\n%s", body)
				}
				return
			}
			for _, want := range []string{"Include the paper map", "aaa111", "Add the walking route", "bbb222"} {
				if !strings.Contains(body, want) {
					t.Fatalf("missing %q:\n%s", want, body)
				}
			}
			for i, hash := range []string{"aaa111", "bbb222"} {
				for y := range ui.PhoneTargetRows {
					if c, ok := p.CommitAt(i*ui.PhoneTargetRows + y); !ok || c.Hash != hash {
						t.Fatalf("hit %d/%d: %+v", i, y, c)
					}
				}
			}
			if r := changeClick(h, 6, field.Y+field.H+5); r.Action == nil || r.Action.ID != ActionOpenCommit || r.Action.Payload.(gitrepo.CommitSummary).Hash != "bbb222" {
				t.Fatalf("opened wrong commit: %+v", r.Action)
			}
		})
	}
}

func TestLandscapeGitScrollReachesCommit(t *testing.T) {
	p, h, body := landscapePanel(t, ModeChanges, 8)
	if p.messageBox.Bounds().H != ui.PhoneTargetRows {
		t.Fatalf("short draft:\n%s", body)
	}
	p.SetMessage("Keep this text")
	var track ui.ScrollArea
	h.ScrollAreas(func(a ui.ScrollArea) {
		if a.Area.X == 0 {
			track = a
		}
	})
	if !track.Area.Contains(5, p.messageBox.Bounds().Y+1) || track.Step != ui.PhoneTargetRows || track.Max != ui.PhoneTargetRows {
		t.Fatalf("wrong touch scroll surface: %+v", track)
	}
	for i := range ui.PhoneTargetRows {
		h.Handle(tea.MouseWheelMsg{X: 5, Y: p.messageBox.Bounds().Y + 1, Button: tea.MouseWheelDown})
		h.Layout()
		if i+1 < ui.PhoneTargetRows && !p.commit.Bounds().Empty() {
			t.Fatal("a one-line swipe jumped a whole target")
		}
	}
	body = repaint(h, 82, 8)
	if b := p.commit.Bounds(); b.H != ui.PhoneTargetRows || b.Y+b.H > 8 || !strings.Contains(body, "Keep this text") {
		t.Fatalf("short landscape Commit not in reach: %+v\n%s", b, body)
	}
	for range ui.PhoneTargetRows {
		h.Handle(tea.MouseWheelMsg{X: 5, Y: p.commit.Bounds().Y + 1, Button: tea.MouseWheelUp})
	}
	body = repaint(h, 82, 8)
	if !strings.Contains(body, "main") || !strings.Contains(body, "Keep this text") {
		t.Fatalf("lost the branch or draft:\n%s", body)
	}
}

func TestLandscapeGitTargetsFollowRowsThroughRotation(t *testing.T) {
	p, h, _ := landscapePanel(t, ModeRepositories, 11)
	rows := make([]RepositoryRow, 2000)
	for i := range rows {
		name := fmt.Sprintf("field-%04d", i)
		rows[i] = RepositoryRow{Root: "/" + name, Name: name, Branch: "topic/" + name}
	}
	p.SetRepositories(rows, "")
	for _, grid := range [][3]int{{82, 11, ui.PhoneTargetRows}, {41, 34, ui.PhoneNotedRows}, {82, 11, ui.PhoneTargetRows}} {
		w, height, pitch := grid[0], grid[1], grid[2]
		h.Resize(w, height)
		h.MarkLayout()
		h.Layout()
		p.RepositoryRows().Scroll().ScrollTo(1700)
		body := repaint(h, w, height)
		visible := p.VisibleRepositories()
		if len(visible) != p.RepositoryRows().Bounds().H/pitch || len(visible) < 2 || !strings.Contains(body, "field-1700") || !strings.Contains(body, "topic/field-1701") {
			t.Fatalf("%dx%d: wrong rows: %v\n%s", w, height, visible, body)
		}
		for i, root := range visible {
			for y := range pitch {
				if got := p.RepositoryAt(i*pitch + y); got != root || got != rows[1700+i].Root {
					t.Fatalf("%dx%d: row %d of %q hits %q", w, height, y, root, got)
				}
			}
		}
		if p.RepositoryAt(pitch*len(visible)) != "" {
			t.Fatal("a partial row opened an invisible repository")
		}
	}
}

func TestLandscapeGitKeyboardKeepsTheActiveField(t *testing.T) {
	for mode, id := range map[Mode]ui.ComponentID{ModeChanges: MessageID, ModeHistory: HistorySearchID, ModeRepositories: RepositoryFilterID} {
		_, h, _ := landscapePanel(t, mode, 11)
		if !h.Focus(id) {
			t.Fatal(id)
		}
		h.Resize(82, 5)
		body := repaint(h, 82, 5)
		if field, ok := h.ScreenRect(id); !ok || field.H != ui.PhoneTargetRows || h.Focused() != id {
			t.Errorf("%s lost keyboard focus: %+v\n%s", id, field, body)
		}
	}
}

func TestLandscapeGitOneTouchRow(t *testing.T) {
	for _, mode := range []Mode{ModeChanges, ModeHistory, ModeRepositories} {
		t.Run(string(mode), func(t *testing.T) {
			p, h, _ := landscapePanel(t, mode, 11)
			p.SetMessage("First line\nSecond line\nLast line")
			h.Resize(82, 5)
			seen := map[ui.ComponentID]bool{}
			ids := []ui.ComponentID{MessageID, CommitID}
			switch mode {
			case ModeHistory:
				ids = []ui.ComponentID{HistorySearchID, HistoryID}
			case ModeRepositories:
				ids = []ui.ComponentID{RepositoryFilterID, RepositoryListID}
			}
			for i := range 5 {
				body := repaint(h, 82, 5)
				for _, id := range ids {
					if at, ok := h.ScreenRect(id); ok && !at.Empty() {
						if at.Y < ui.StripHeight || at.Y+at.H > 5 || at.H < ui.PhoneTargetRows {
							t.Fatalf("%s overlaps or clips: %+v\n%s", id, at, body)
						}
						seen[id] = true
					}
				}
				btn := tea.MouseWheelDown
				if i >= 2 {
					btn = tea.MouseWheelUp
				}
				for range ui.PhoneTargetRows {
					h.Handle(tea.MouseWheelMsg{X: 5, Y: 3, Button: btn})
				}
			}
			if len(seen) != len(ids) || p.Message() != "First line\nSecond line\nLast line" {
				t.Fatalf("some controls unreachable or draft lost: %v", seen)
			}
		})
	}
}

func TestGroupedPhoneTargetsMatchPaint(t *testing.T) {
	p, groups := groupedChanges(2000)
	h := ui.NewHost(p.th, p)
	p.SetFocusHandler(h.Focus, h.Focused)
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	for _, grid := range [][2]int{{82, 11}, {41, 34}, {82, 11}} {
		w, height := grid[0], grid[1]
		h.Resize(w, height)
		h.Layout()
		p.allList.scroll.ScrollTo(3 * 1789)
		body := repaint(h, w, height)
		area, ok := h.ScreenRect(AllChangesID)
		if !ok || p.allList.scroll.Step() != ui.PhoneTargetRows || area.H < 3*ui.PhoneTargetRows || !strings.Contains(body, groups[1789].Label) || !strings.Contains(body, "same.txt") || !strings.Contains(body, "Staged") {
			t.Fatalf("grouped rows at %dx%d: %+v\n%s", w, height, area, body)
		}
		if p.selectAll.Bounds().H != 0 || p.stageSelected.Bounds().H != 0 {
			t.Fatal("desktop actions took space above the files")
		}
		for i := range 3 * ui.PhoneTargetRows {
			row, hit := p.ChangeRowAt(i)
			if i < ui.PhoneTargetRows {
				if hit {
					t.Fatalf("heading opened a file: %+v", row)
				}
				continue
			}
			wanted := groups[1789].Changes[i/ui.PhoneTargetRows-1]
			if !hit || row.Root != groups[1789].Root || row.Change.Area != wanted.Area || row.Change.Path != wanted.Path {
				t.Fatalf("row %d: %+v", i, row)
			}
		}
		r := changeClick(h, area.X+4, area.Y+ui.PhoneTargetRows*2-1)
		if r.Action == nil || r.Action.ID != ActionOpenRepositoryChange || r.Action.Payload.(RepositoryChange).Root != groups[1789].Root {
			t.Fatalf("wrong target: %+v", r.Action)
		}
		if row, ok := p.ChangeRowAt(area.H); ok {
			t.Fatalf("invisible hit: %+v", row)
		}
		changeClick(h, area.X+5, area.Y)
		if !p.allList.folded[groups[1789].Root] {
			t.Fatal("group did not fold")
		}
		changeClick(h, area.X+5, area.Y)
	}
}

func TestGroupedPhoneMessageAndSelection(t *testing.T) {
	p, groups := groupedChanges(2)
	h := ui.NewHost(p.th, p)
	p.SetFocusHandler(h.Focus, h.Focused)
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	h.Resize(82, 11)
	p.SetMessage("Both maps")
	body := repaint(h, 82, 11)
	menu := p.PhoneMenu()
	if len(menu) == 0 || menu[0].Action != ActionEditMessage || !menu[0].Enabled {
		t.Fatalf("missing shared editor: %+v\n%s", menu, body)
	}
	for _, action := range menu {
		if action.Action == ActionGenerate {
			t.Fatal("one-repository generation for an aggregate message")
		}
	}
	checkAction(t, h.RunAction(ScreenID, ui.Action{ID: ActionEditMessage}), ActionEditMessage, "Both maps")
	if p.messageBox.Bounds().H != ui.PhoneTargetRows || p.commit.Bounds().H != ui.PhoneTargetRows || p.allList.Bounds().Y != ui.StripHeight {
		t.Fatalf("not the phone form:\n%s", body)
	}
	checkAction(t, clickChangeControl(t, h, CommitID), ActionCommitRepositories, "Both maps")
	p.SetRowChecked(p.ChangeRow(groups[1].Root, groups[1].Changes[0]), true)
	h.MarkLayout()
	body = repaint(h, 82, 11)
	if p.stageSelected.Bounds().H != ui.PhoneTargetRows || !strings.Contains(body, "Stage 1") {
		t.Fatalf("selection controls:\n%s", body)
	}
	action := clickChangeControl(t, h, StageSelectedID).Action
	if action == nil || action.ID != ActionStageRepositories {
		t.Fatalf("stage: %+v", action)
	}
	if sets := action.Payload.([]RepositoryChangeSet); len(sets) != 1 || sets[0].Root != groups[1].Root || len(sets[0].Changes) != 1 {
		t.Fatalf("took another worktree: %+v", sets)
	}
}

func TestGroupedShortPhoneMenuActsOnExactChecks(t *testing.T) {
	p, groups := groupedChanges(2)
	h := ui.NewHost(p.th, p)
	p.SetFocusHandler(h.Focus, h.Focused)
	h.SetCoarsePointer(true)
	h.SetPhoneScreen(true)
	h.Resize(82, 8)
	p.SetRowChecked(p.ChangeRow(groups[1].Root, groups[1].Changes[0]), true)
	p.SetRowChecked(p.ChangeRow(groups[0].Root, groups[0].Changes[1]), true)
	h.MarkLayout()
	body := repaint(h, 82, 8)
	if p.allList.Bounds().H < ui.PhoneTargetRows {
		t.Fatalf("no room for a file:\n%s", body)
	}
	run := func(id string) *ui.Action {
		t.Helper()
		for _, choice := range p.PhoneMenu() {
			if choice.Action == id && choice.Enabled {
				return h.RunAction(ScreenID, ui.Action{ID: choice.Action}).Action
			}
		}
		t.Fatalf("missing %s: %+v\n%s", id, p.PhoneMenu(), body)
		return nil
	}
	check := func(id, want, root, name string) {
		t.Helper()
		a := run(id)
		if a == nil || a.ID != want {
			t.Fatalf("%s: %+v", id, a)
		}
		sets := a.Payload.([]RepositoryChangeSet)
		if len(sets) != 1 || sets[0].Root != root || len(sets[0].Changes) != 1 || sets[0].Changes[0].Path != name {
			t.Fatalf("%s chose the wrong change: %+v", id, sets)
		}
	}
	check(actionStageChecked, ActionStageRepositories, groups[1].Root, "same.txt")
	check(actionUnstageChecked, ActionUnstageRepositories, groups[0].Root, "ready.txt")
	run(actionClearChecks)
	if p.AnyChecked() {
		t.Fatal("Clear selection left checked changes")
	}
	run(actionToggleChecks)
	if n, _ := p.allList.stageSelection(); n != 2 || p.allList.checkedIndex != 0 {
		t.Fatal("Select all did not select exactly the two unstaged files")
	}
}

func TestPhoneCommitEditorButtonsFitAboveKeyboard(t *testing.T) {
	th := theme.DefaultMidnight()
	for _, grid := range [][2]int{{37, 19}, {76, 8}} {
		editor := NewMessageEditor(ui.NewTokenSet(th), "Review both maps", true, nil)
		host := ui.NewHost(th, editor)
		host.SetCoarsePointer(true)
		host.SetPhoneScreen(true)
		host.Resize(grid[0], grid[1])
		body := repaint(host, grid[0], grid[1])
		field := editor.area.Bounds()
		if field.H < 1 || !strings.Contains(body, "Review both maps") || !strings.Contains(body, "Subject 16/72") {
			t.Fatalf("hidden draft: %v\n%s", grid, body)
		}
		for _, id := range []string{ActionMessageSave, ActionMessageCommit, ActionMessageCancel} {
			bounds, ok := editor.actions.ButtonBounds(id)
			bounds.Y += editor.actions.Bounds().Y
			if !ok || bounds.H < ui.PhoneTargetRows || bounds.Y <= field.Y+field.H || bounds.Y+bounds.H > grid[1] {
				t.Fatalf("%v: %s has no full touch row: %+v\n%s", grid, id, bounds, body)
			}
		}
	}
}
