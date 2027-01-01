package activitylist

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
	"fmt"
	"strings"
	"testing"
)

func groupedRows(current, saved int) []ui.ListItem {
	var rows []ui.ListItem
	if current > 0 {
		rows = append(rows, ui.ListItem{ID: "now", Label: "Active", Header: true})
	}
	for i := range current {
		rows = append(rows, ui.ListItem{ID: fmt.Sprintf("agent:a%d", i), Label: fmt.Sprintf("Agent%d", i), Icon: "◆"})
	}
	if current > 0 && saved > 0 {
		rows = append(rows, ui.ListItem{Spacer: true})
	}
	if saved > 0 {
		rows = append(rows, ui.ListItem{ID: "older", Label: "Older", Header: true})
	}
	for i := range saved {
		rows = append(rows, ui.ListItem{ID: fmt.Sprintf("session:s%02d", i), Label: fmt.Sprintf("Old%02d", i), Icon: "○", Detail: "3d", Subtitle: fmt.Sprintf("fix the flaky build number %02d and keep the tests quiet", i), Prose: true, SearchText: fmt.Sprintf("prompt%02d", i)})
	}
	return rows
}

func TestSidebarStartsFollowSearchAndKeepTheirOwnTargets(t *testing.T) {
	for _, height := range []int{9, 22} {
		for count := 1; count <= 2; count++ {
			s, h := newTestScreen(t, groupedRows(0, 20))
			starts := []Start{{Label: "New chat", Icon: ui.AddIcon, More: "Other ways to start a chat"}, {Label: "Pair a device", Icon: ui.PhoneIcon}}
			s.SetStarts(starts[:count]...)
			h.Resize(36, height)
			b := paintFrame(h, 36, height)
			if !strings.Contains(rowText(b, 0), "Search") || h.HitTest(5, 0) != FilterID {
				t.Fatal("search is not the first control")
			}
			h.Focus(FilterID)
			for i, start := range starts[:count] {
				id := s.StartID(i)
				r, ok := h.ScreenRect(id)
				if !ok || r.Y != i+1 || !strings.Contains(rowText(b, r.Y), start.Label) || h.HitTest(r.X+2, r.Y) != id || b.Get(r.X+2, r.Y).BG != s.tokens.Color(ui.ColorBg) {
					t.Fatalf("start %d: %+v %v", i, r, paintedRows(b))
				}
				h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
				if h.Focused() != id {
					t.Fatalf("Down skipped %s: %s", id, h.Focused())
				}
				check := func(msg tea.Msg, want string) {
					t.Helper()
					res := h.Handle(msg)
					if res.Action == nil || res.Action.ID != want || res.Action.Payload != id {
						t.Errorf("%s via %+v: %+v", id, msg, res.Action)
					}
				}
				check(tea.KeyPressMsg{Code: tea.KeyEnter}, ActionStart)
				check(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, ActionStart)
				check(tea.MouseClickMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft}, ActionStart)
				if start.More != "" {
					check(tea.KeyPressMsg{Code: tea.KeyRight}, ActionStartMenu)
					check(tea.MouseClickMsg{X: r.X + r.W - 2, Y: r.Y, Button: tea.MouseLeft}, ActionStartMenu)
				}
			}
			h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			want := 1 + count
			if height == 22 {
				want++
			}
			if h.Focused() != ListID || !strings.Contains(rowText(b, want), "Older") || !strings.Contains(rowText(b, want+1), "Old00") {
				t.Fatalf("empty group reserved rows: %v", paintedRows(b))
			}
			h.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
			if h.Focused() != s.StartID(count-1) {
				t.Fatal("Up did not return to the last start")
			}
		}
	}
}

func TestTouchStartRemainsReachableAboveTheList(t *testing.T) {
	s, h := newTestScreen(t, groupedRows(0, 10))
	s.SetStarts(Start{Label: "New chat", Icon: ui.AddIcon})
	h.SetCoarsePointer(true)
	h.Resize(42, 22)
	b := paintFrame(h, 42, 22)
	r, ok := h.ScreenRect(s.StartID(0))
	if !ok || r.H != ui.PhoneTargetRows || !strings.Contains(strings.Join(paintedRows(b), "\n"), "New chat") || s.list.Bounds().Y+s.list.Bounds().H > r.Y {
		t.Fatalf("floating command: %+v %v", r, paintedRows(b))
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		res := h.Handle(tea.MouseClickMsg{X: r.X + 2, Y: y, Button: tea.MouseLeft})
		if res.Action == nil || res.Action.ID != ActionStart || res.Action.Payload != s.StartID(0) {
			t.Fatalf("touch at %d: %+v", y, res.Action)
		}
	}
}

func TestFlatGroupsKeepSelectionSearchAndActivation(t *testing.T) {
	s, h := newTestScreen(t, groupedRows(2, 12))
	h.Resize(40, 20)
	h.Layout()
	h.Focus(ListID)
	check := func(want string) {
		t.Helper()
		item, ok := s.SelectedItem()
		if !ok || item.ID != want {
			t.Fatalf("selected %+v, want %s", item, want)
		}
	}
	check("agent:a0")
	for _, step := range []struct {
		key  rune
		want string
	}{{tea.KeyDown, "agent:a1"}, {tea.KeyDown, "session:s00"}, {tea.KeyUp, "agent:a1"}, {tea.KeyEnd, "session:s11"}, {tea.KeyHome, "agent:a0"}} {
		h.Handle(tea.KeyPressMsg{Code: step.key})
		check(step.want)
	}
	b := paintFrame(h, 40, 20)
	var heading, old int
	for y, row := range paintedRows(b) {
		if strings.Contains(row, "Older") {
			heading = y
		}
		if strings.Contains(row, "Old00") {
			old = y
		}
	}
	if old != heading+1 || heading < 3 || !strings.Contains(rowText(b, old+1), "fix the flaky") {
		t.Fatalf("missing group or prompt: %v", paintedRows(b))
	}
	if result := h.Handle(tea.MouseClickMsg{X: 5, Y: heading, Button: tea.MouseLeft}); result.Action != nil {
		t.Fatalf("heading activated a row: %+v", result.Action)
	}
	for _, y := range []int{old, old + 1} {
		row, ok := s.ItemAtLocalY(y)
		if !ok || row.ID != "session:s00" {
			t.Fatalf("row %d: %+v", y, row)
		}
	}
	for click := range 2 {
		res := h.Handle(tea.MouseClickMsg{X: 6, Y: old + 1, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: 6, Y: old + 1, Button: tea.MouseLeft})
		if click == 0 && res.Action != nil || click == 1 && (res.Action == nil || res.Action.ID != ActionActivate || res.Action.Payload.(ui.ListItem).ID != "session:s00") {
			t.Fatalf("click %d: %+v", click, res.Action)
		}
	}
	check("session:s00")
	saved := s.ViewState()
	s.SetItems(groupedRows(2, 12))
	check("session:s00")
	s.SetItems(gitItems(2))
	if strings.Contains(strings.Join(paintedRows(paintFrame(h, 40, 20)), "\n"), "Older") {
		t.Fatal("group leaked into next view")
	}
	s.SetItems(groupedRows(2, 12))
	s.RestoreViewState(saved)
	check("session:s00")
	h.Focus(FilterID)
	for _, r := range "prompt05" {
		h.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	check("session:s05")
	res := h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if res.Action == nil || res.Action.ID != ActionActivate || res.Action.Payload.(ui.ListItem).ID != "session:s05" {
		t.Fatalf("Enter did not open the match: %+v", res.Action)
	}
}
func TestSearchMatchesPromptsByWordsAndNamesByLetters(t *testing.T) {
	_, host := newTestScreen(t, groupedRows(2, 3))
	host.Resize(40, 20)
	search := func(query string) string {
		host.Focus(FilterID)
		for range 32 {
			host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
		}
		for _, r := range query {
			host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		return strings.Join(paintedRows(paintFrame(host, 40, 20)), "\n")
	}
	if rows := search("quiet flaky 01"); !strings.Contains(rows, "Old01") || strings.Contains(rows, "Old00") || strings.Contains(rows, "Old02") {
		t.Fatalf("every word of a search must appear in the prompt:\n%s", rows)
	}
	if rows := search("fbnk"); strings.Contains(rows, "Old0") {
		t.Fatalf("scattered letters matched a prompt:\n%s", rows)
	}
	if rows := search("agt1"); !strings.Contains(rows, "Agent1") || strings.Contains(rows, "Agent0") {
		t.Fatalf("a name must still match letter by letter:\n%s", rows)
	}
}
