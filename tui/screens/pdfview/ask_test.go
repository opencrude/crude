package pdfview

import (
	"math"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func (h *harness) mouse(at [2]int, kind string) ui.EventResult {
	switch kind {
	case "press":
		return h.send(tea.MouseClickMsg{X: at[0], Y: at[1], Button: tea.MouseLeft})
	case "move":
		return h.send(tea.MouseMotionMsg{X: at[0], Y: at[1], Button: tea.MouseLeft})
	}
	return h.send(tea.MouseReleaseMsg{X: at[0], Y: at[1], Button: tea.MouseLeft})
}

func askedPart(res ui.EventResult) (AskRequest, bool) {
	if res.Action == nil || res.Action.ID != AskAction {
		return AskRequest{}, false
	}
	req, ok := res.Action.Payload.(AskRequest)
	return req, ok
}

func takeAsk(s *Screen) (AskRequest, bool) { return askedPart(ui.EventResult{Action: s.TakeAction()}) }

var askKey = tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}

func TestAskMarksAPartWithADragOrTwoClicks(t *testing.T) {
	h := agentBook(t)
	s := h.s
	from, to := [2]int{30, 8}, [2]int{50, 16}
	near := func(req AskRequest) {
		t.Helper()
		x0, y0 := s.viewPoint(from[0], from[1])
		x1, y1 := s.viewPoint(to[0], to[1])
		page, left, top, _ := s.layout.toPage(x0, y0)
		_, right, bottom, _ := s.layout.toPage(x1, y1)
		cell := float64(s.layout.cellH) / s.layout.scale
		for i, want := range [4]float64{left, top, right, bottom} {
			if math.Abs(req.Area[i]-want) > cell {
				t.Fatalf("asked about %v, marked %.0f %.0f %.0f %.0f", req.Area, left, top, right, bottom)
			}
		}
		if req.Page != page+1 || req.Text != "" || req.Target != s {
			t.Fatalf("request %+v", req)
		}
	}
	for name, mark := range map[string]func() ui.EventResult{
		"drag": func() ui.EventResult { h.mouse(from, "press"); h.mouse(to, "move"); return h.mouse(to, "release") },
		// Some terminals and every finger give no motion.
		"press and release": func() ui.EventResult { h.mouse(from, "press"); return h.mouse(to, "release") },
		"two clicks":        func() ui.EventResult { h.mouse(from, "press"); h.mouse(from, "release"); return h.mouse(to, "press") },
		"upward":            func() ui.EventResult { h.mouse(to, "press"); h.mouse(from, "move"); return h.mouse(from, "release") },
	} {
		if res := h.send(askKey); res.Action != nil || s.placing != askArea {
			t.Fatalf("%s: nothing is selected, so the user must mark a part first", name)
		}
		req, ok := askedPart(mark())
		if !ok {
			t.Fatalf("%s: no question; notice %q", name, s.notice)
		}
		near(req)
		if s.placing != "" || s.asking.started {
			t.Fatalf("%s: the mark stayed", name)
		}
		h.mouse(to, "release")
	}
	if got := s.State().Asked; len(got) != 4 || got[3].Area == (Area{}) {
		t.Fatalf("the agent cannot see what was asked: %+v", got)
	}

	// The part shows while it is marked, and Esc removes it.
	h.send(askKey)
	h.mouse(from, "press")
	h.mouse(to, "move")
	page := s.asking.page
	if len(s.pageMarks[page]) != 1 {
		t.Fatalf("marks %+v", s.pageMarks[page])
	}
	h.key("esc")
	if len(s.pageMarks[page]) != 0 || s.placing != "" {
		t.Fatal("Esc left the mark")
	}
	if res := h.mouse(to, "release"); res.Action != nil {
		t.Fatal("a cancelled mark asked a question")
	}
}

func TestAskTakesTheSelectionOrAllThatShows(t *testing.T) {
	h := agentBook(t)
	s := h.s
	s.selFrom, s.selTo, s.hasSel = textPos{0, 0}, textPos{0, 10}, true
	req, ok := askedPart(h.send(askKey))
	if !ok || !strings.HasPrefix(req.Text, "Exercise") || req.Page != 1 || req.Area == (Area{}) {
		t.Fatalf("selection request %+v", req)
	}
	s.clearSelection()
	h.send(askKey)
	req, ok = askedPart(h.key("enter"))
	if !ok || req.Text != "" || req.Page != 1 || req.Area[2] <= req.Area[0] {
		t.Fatalf("whole view request %+v", req)
	}

	// The menu offers the same question with prepared requests.
	menu := h.key("a").Action.Payload.(NotesMenu)
	var solve func()
	for _, item := range menu.Menu.Sections[0].Items {
		if item.Label == "Solve on the page" {
			solve = item.Action
		}
	}
	if solve == nil {
		t.Fatal("the menu cannot ask for a solution")
	}
	s.selFrom, s.selTo, s.hasSel = textPos{0, 0}, textPos{0, 10}, true
	solve()
	if req, ok := takeAsk(s); !ok || req.Task != AskSolve || req.Text == "" {
		t.Fatalf("menu request %+v", req)
	}
	if _, again := takeAsk(s); again {
		t.Fatal("one question was asked twice")
	}
}

// The menu of selected text asks about exactly that text.
func TestMenuAsksAboutTheSelection(t *testing.T) {
	h := agentBook(t)
	s := h.s
	item := func(menu NotesMenu, label string) ui.ContextMenuItem {
		t.Helper()
		if !menu.Current() {
			t.Fatal("no menu")
		}
		for _, section := range menu.Menu.Sections {
			for _, it := range section.Items {
				if it.Label == label {
					return it
				}
			}
		}
		t.Fatalf("the menu has no %q", label)
		return ui.ContextMenuItem{}
	}
	s.selFrom, s.selTo, s.hasSel = textPos{0, 0}, textPos{0, 9}, true
	want := s.selectedText()
	item(s.PageMenu(30, 8), "Ask Crude").Action()
	if req, ok := takeAsk(s); !ok || req.Text != want || req.Task != AskChat {
		t.Fatalf("asked %+v, want %q", req, want)
	}
	item(s.PageMenu(30, 8), "Explain").Action()
	if req, ok := takeAsk(s); !ok || req.Text != want || req.Task != AskExplain {
		t.Fatalf("asked %+v, want %q", req, want)
	}
	item(s.PageMenu(30, 8), "Copy selection").Action()
	if a := s.TakeAction(); a == nil || a.ID != CopyAction || a.Payload != want || s.HasActiveSelection() {
		t.Fatalf("copy gave %+v", a)
	}
	// Without a selection the menu is about the page.
	item(s.PageMenu(30, 8), "Add comment here").Action()
	if s.editing == nil {
		t.Fatal("no comment to write")
	}
}
