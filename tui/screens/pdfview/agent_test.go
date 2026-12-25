package pdfview

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
)

func agentBook(t *testing.T) *harness {
	t.Helper()
	book := testpdf.Document{Title: "Test book"}
	for p := range 4 {
		book.Pages = append(book.Pages, testpdf.Lines(612, 792, fmt.Sprintf("Exercise %d", p+1), "Solve a x^2 + b x + c = 0 for x.", "Show each step."))
	}
	h := mount(t, book.Bytes(), 92, 32)
	h.s.SetOriginalColors(true)
	h.s.SetImageGraphics(tea.ImageKitty, 9, 18)
	h.opened()
	h.until("page", func() bool { return h.visibleTilesDrawn() && h.s.texts[0] != nil })
	return h
}

func (h *harness) annotate(edits ...Edit) ([]EditResult, error) {
	h.t.Helper()
	prepare, err := h.s.PrepareEdits(edits, "Guadalupe", nil)
	if err != nil {
		return nil, err
	}
	batch, err := prepare(h.t.Context())
	if err != nil {
		return nil, err
	}
	return h.s.ApplyEdits(batch)
}

// An agent must be able to find a line, see the same place as a picture,
// answer beside it and check the answer, all in the same coordinates.
func TestAgentReadsAnswersAndChecksThePage(t *testing.T) {
	h := agentBook(t)
	s := h.s
	read, err := s.ReadLines(1, 0, 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	page, err := read(t.Context())
	if err != nil || len(page.Lines) == 0 {
		t.Fatalf("no lines: %+v %v", page, err)
	}
	line := page.Lines[0]
	find, err := s.FindPlaces(strings.ToUpper(line.Text), 1)
	if err != nil {
		t.Fatal(err)
	}
	places, _, err := find(t.Context())
	if err != nil || len(places) == 0 || places[0].Page != 1 || places[0].Area != line.Area {
		t.Fatalf("found %+v, line %+v: %v", places, line, err)
	}

	picture := func(area Area) (dark, red int) {
		draw, err := s.Picture(1, area, false)
		if err != nil {
			t.Fatal(err)
		}
		img, got, err := draw(t.Context())
		if err != nil || got.Area != area || max(img.Rect.Dx(), img.Rect.Dy()) > MaxPictureSide+1 {
			t.Fatalf("picture of %v: %+v %v", area, got, err)
		}
		for i := 0; i < len(img.Pix); i += 4 {
			r, g, b := img.Pix[i], img.Pix[i+1], img.Pix[i+2]
			if r < 100 && g < 100 && b < 100 {
				dark++
			}
			if r > 150 && g < 90 && b < 90 {
				red++
			}
		}
		return dark, red
	}
	if dark, _ := picture(line.Area); dark == 0 {
		t.Fatal("the picture does not show the line's words")
	}

	free := Area{60, page.Size[1] - 200, 360, page.Size[1] - 60}
	if dark, red := picture(free); dark+red != 0 {
		t.Fatalf("the test needs an empty place: %d %d", dark, red)
	}
	version, _ := s.Fence()
	results, err := h.annotate(
		Edit{Action: "add", Kind: "highlight", Page: 1, Quote: "  " + strings.ToLower(line.Text) + "\n"},
		Edit{Action: "add", Kind: "drawing", Page: 1, X: free[0], Y: free[1], Text: "Solution", Typst: "$ x = (-b plus.minus sqrt(b^2 - 4 a c)) / (2 a) $"},
		Edit{Action: "add", Kind: "drawing", Page: 1, X: 200, Y: free[1], Width: 90, SVG: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 90 60"><circle cx="45" cy="30" r="28" fill="#d02020"/></svg>`},
	)
	if err != nil || len(results) != 3 || results[0].Area != line.Area || results[1].CoversText || results[2].Area != (Area{200, free[1], 290, free[1] + 60}) {
		t.Fatalf("results %+v: %v", results, err)
	}
	if next, _ := s.Fence(); next == version {
		t.Fatal("an earlier inspection stayed current")
	}
	if dark, red := picture(free); dark == 0 || red == 0 {
		t.Fatalf("the agent cannot see its answer: %d dark, %d red", dark, red)
	}
	notes, next := s.ListNotes(1, 0, 2)
	if len(notes) != 2 || next != 2 || notes[1].Kind != "drawing" || !strings.Contains(notes[1].Typst, "plus.minus") || notes[1].Author != "Guadalupe" {
		t.Fatalf("list %+v next %d", notes, next)
	}
	if !strings.Contains(s.notice, "Guadalupe made 3 changes") {
		t.Fatalf("the user is not told: %q", s.notice)
	}
	// One request is one Undo for the user.
	h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if len(s.notes.items) != 0 {
		t.Fatalf("undo left %d marks", len(s.notes.items))
	}
}

func TestAgentBatchIsAllOrNothing(t *testing.T) {
	h := agentBook(t)
	s := h.s
	if _, err := h.annotate(Edit{Action: "add", Kind: "text_box", Page: 2, X: 80, Y: 90, Text: "Keep"}, Edit{Action: "add", Kind: "bookmark", Page: 3}); err != nil {
		t.Fatal(err)
	}
	keep := s.notes.items[0]
	for name, edits := range map[string][]Edit{
		"missing quote":  {{Action: "add", Kind: "bookmark", Page: 1}, {Action: "add", Kind: "highlight", Page: 1, Quote: "words that are not there"}},
		"bad typst":      {{Action: "add", Kind: "drawing", Page: 1, X: 9, Y: 9, Typst: "$ missingname $"}},
		"page":           {{Action: "add", Kind: "bookmark", Page: 99}},
		"outside":        {{Action: "add", Kind: "text_box", Page: 1, X: 9000, Y: 1, Text: "x"}},
		"unknown":        {{Action: "delete", ID: "n99"}},
		"changed twice":  {{Action: "delete", ID: keep.ID}, {Action: "update", ID: keep.ID, Text: "x"}},
		"kind changed":   {{Action: "update", ID: keep.ID, Kind: "drawing"}},
		"sized box":      {{Action: "add", Kind: "text_box", Page: 1, X: 5, Y: 5, Width: 300, Text: "x = (7 ± sqrt(25)) / 4"}},
		"nothing to say": {{Action: "add", Kind: "comment", Page: 1, X: 5, Y: 5}},
	} {
		if _, err := h.annotate(edits...); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(s.notes.items) != 2 || s.notes.items[0] != keep {
			t.Fatalf("%s: left a partial change", name)
		}
	}

	// The user edits the box while the agent prepares its change.
	prepare, err := s.PrepareEdits([]Edit{{Action: "update", ID: keep.ID, Text: "Agent"}}, "Guadalupe", nil)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := prepare(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mine := *keep
	mine.Text = "Mine"
	s.notes.change(keep, &mine)
	if _, err := s.ApplyEdits(batch); err == nil || s.notes.items[0].Text != "Mine" {
		t.Fatalf("the agent overwrote the user's note: %v", err)
	}

	results, err := h.annotate(Edit{Action: "update", ID: keep.ID, X: 100, Y: 120}, Edit{Action: "delete", ID: s.notes.items[1].ID})
	if err != nil || len(results) != 2 || len(s.notes.items) != 1 || s.notes.items[0].Text != "Mine" || s.notes.items[0].X != 100 || s.notes.items[0].ID != keep.ID {
		t.Fatalf("update %+v %+v %v", results, s.notes.items[0], err)
	}
	s.notes.history(false)
	if len(s.notes.items) != 2 || s.notes.items[0].X != 80 {
		t.Fatal("undo did not restore the whole batch")
	}
}

func TestAgentShowsAPlace(t *testing.T) {
	h := agentBook(t)
	s := h.s
	s.selFrom, s.selTo, s.hasSel = textPos{0, 0}, textPos{0, 7}, true
	if sel := s.State().Selection; sel == nil || sel.Text == "" || len(sel.Areas) != 1 || sel.Areas[0].Page != 1 {
		t.Fatalf("selection %+v", sel)
	}
	target := Area{100, 300, 200, 340}
	if err := s.Go(3, target, 150); err != nil {
		t.Fatal(err)
	}
	state := s.State()
	seen := false
	for _, v := range state.Visible {
		seen = seen || v.Page == 3 && v.Area[0] <= target[0] && v.Area[1] <= target[1] && v.Area[2] >= target[2] && v.Area[3] >= target[3]
	}
	if !seen || state.Zoom != 150 || !s.hasSel {
		t.Fatalf("view %+v, selection kept %v", state, s.hasSel)
	}
	// A zoom that would cut the sides of the area gives way to the pane.
	wide := Area{54, 100, 558, 300}
	if err := s.Go(2, wide, 400); err != nil {
		t.Fatal(err)
	}
	for _, v := range s.State().Visible {
		if v.Page == 2 && (v.Area[0] > wide[0] || v.Area[2] < wide[2]) {
			t.Fatalf("the area is cut: %+v", v)
		}
	}
	if s.Go(9, Area{}, 0) == nil || s.Go(1, Area{}, 5000) == nil {
		t.Fatal("accepted a place that does not exist")
	}
}
