package diffview

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func resolvingScreen(t *testing.T, c Comparison, initial Choice) (*Screen, *ui.Host) {
	t.Helper()
	s := New(theme.DefaultDark())
	s.SetResolvable(true, initial)
	prepared, err := PrepareContext(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPrepared(prepared)
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(100, 12)
	host.Layout()
	return s, host
}

func paintText(host *ui.Host, w, h int) string {
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	var out strings.Builder
	for y := range h {
		for x := range w {
			if c := buf.Get(x, y); c.Char != 0 && c.Width != 0 {
				out.WriteRune(c.Char)
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// Each change keeps the left side, the right side or both; equal text stays.
func TestResolvedTextFollowsEachChoice(t *testing.T) {
	c := Comparison{Path: "a.txt", Before: "one\ntwo\nthree\nfour\n", After: "one\n2\nthree\n4\n"}
	s, _ := resolvingScreen(t, c, ChoiceRight)
	if got, ok := s.ResolvedText(); !ok || got != c.After {
		t.Fatalf("initial right choices must keep the right text: %q %v", got, ok)
	}
	s.choose(0, ChoiceLeft)
	s.choose(1, ChoiceBoth)
	if got, _ := s.ResolvedText(); got != "one\ntwo\nthree\nfour\n4\n" {
		t.Fatalf("mixed choices: %q", got)
	}
	s.choose(0, ChoiceLeft)
	s.choose(1, ChoiceLeft)
	if got, _ := s.ResolvedText(); got != c.Before {
		t.Fatalf("all left: %q", got)
	}
}

// Open changes block the result; the keys and the gutter boxes decide them.
func TestResolutionKeysAndGutterBoxesDecideChanges(t *testing.T) {
	c := Comparison{Path: "a.txt", BeforeLabel: "On disk", AfterLabel: "Your changes", Before: "a\nb\nc\n", After: "a\nB\nc\n"}
	s, host := resolvingScreen(t, c, ChoiceNone)
	if _, ok := s.ResolvedText(); ok || s.Decided() {
		t.Fatal("an open change must block the result")
	}
	painted := paintText(host, 100, 12)
	// The bar names the sides as the panes do, and states the open choice.
	for _, want := range []string{"1 change to choose", "Keep on disk", "Keep your changes", "Keep both", "[ ]"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("missing %q in:\n%s", want, painted)
		}
	}
	s.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: '1', Text: "1"}))
	if got, ok := s.ResolvedText(); !ok || got != c.Before {
		t.Fatalf("key 1 must accept the left side: %q", got)
	}
	// Clicking the right pane's box adds the right side: both are kept.
	row := s.prepared.hunks[0] - s.scroll.Offset() + 1
	s.after.Handle(ui.EventContext{LocalX: 1, LocalY: row}, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if s.Choices()[0] != ChoiceBoth {
		t.Fatalf("the right box must add the right side, got %v", s.Choices()[0])
	}
	if painted := paintText(host, 100, 12); strings.Count(painted, "[x]") != 2 {
		t.Fatalf("both boxes must be checked:\n%s", painted)
	}
	if status := s.ResolutionStatus(); status != "1 change chosen" {
		t.Fatalf("status %q", status)
	}
}

// Git conflicts supply their regions; each region is one change.
func TestPrepareChangesUsesExactRegions(t *testing.T) {
	c := Comparison{Before: "x\nours\ny\n", After: "x\ntheirs\ny\n"}
	changes := []textdiff.Hunk{{OldStart: 1, NewStart: 1, OldLines: []string{"ours\n"}, NewLines: []string{"theirs\n"}}}
	p, err := PrepareChangesContext(context.Background(), c, changes)
	if err != nil || p.HunkCount() != 1 {
		t.Fatalf("exact regions: %v %d", err, p.HunkCount())
	}
	if _, err := PrepareChangesContext(context.Background(), c, []textdiff.Hunk{{OldStart: 2, NewStart: 1}}); err == nil {
		t.Fatal("misaligned regions must be refused")
	}
}

func TestResolutionActionsStayWhole(t *testing.T) {
	c := Comparison{BeforeLabel: "Current · HEAD", AfterLabel: "Incoming · topic", Before: "mine\n", After: "theirs\n"}
	s, host := resolvingScreen(t, c, ChoiceLeft)
	s.SetCommit("Resolve file", "Ctrl+S", "save", true)
	for _, w := range []int{44, 33, 110} {
		host.Resize(w, 14)
		host.Layout()
		text := paintText(host, w, 14)
		for _, want := range []string{"Resolve file", "mine", "theirs"} {
			if !strings.Contains(text, want) {
				t.Fatalf("width %d missing %q:\n%s", w, want, text)
			}
		}
		for y, row := range strings.Split(text, "\n") {
			if prefix, _, ok := strings.Cut(row, "Resolve file"); ok {
				x := len([]rune(prefix)) + 1
				result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				if result.Action == nil || result.Action.ID != "save" {
					t.Fatalf("width %d: click at %d,%d did not resolve: %+v\n%s", w, x, y, result.Action, text)
				}
			}
		}
	}
}

func TestResultTracksUnequalRegionsAndResize(t *testing.T) {
	c := Comparison{Before: "head\na\nb\ncontext\nc\ntail\n", After: "head\nx\ncontext\ny\nz\ntail\n"}
	s, h := resolvingScreen(t, c, ChoiceNone)
	s.EnableResult()
	s.SetChoices([]Choice{ChoiceBoth, ChoiceBoth})
	for _, width := range []int{120, 64, 40, 120} {
		h.Resize(width, 18)
		h.Layout()
		painted := paintText(h, width, 18)
		if width < 84 {
			if strings.Contains(painted, "Result") {
				t.Fatal(painted)
			}
			continue
		}
		if s.rowCount() != 9 || !strings.Contains(painted, "tail") {
			t.Fatalf("rows=%d:\n%s", s.rowCount(), painted)
		}
		s.result.selected, s.result.all = true, true
		if text := s.result.SelectedText(); text != "head\na\nb\nx\ncontext\nc\ny\nz\ntail\n" {
			t.Fatalf("wrong result: %q", text)
		}
		if change, first := s.firstChangeRow(5); change != 1 || !first {
			t.Fatal("wrong gutter after keeping both")
		}
	}
	s.choose(0, ChoiceRight)
	s.choose(1, ChoiceLeft)
	if s.rowCount() != 7 || s.result.HasActiveSelection() {
		t.Fatal("old alignment or selection survived")
	}
	s.result.selected, s.result.all = true, true
	if out, ok := s.ResolvedText(); !ok || s.result.SelectedText() != out {
		t.Fatalf("preview %q != resolved %q", s.result.SelectedText(), out)
	}
}

// Keep both creates extra rows in the middle pane. A switch of layout must
// still point at the same source change, not the row with the same offset.
func TestDenseConflictIndicatorsAcrossWidths(t *testing.T) {
	const count = 1200
	var changes []textdiff.Hunk
	choices := make([]Choice, count)
	for i := range count {
		changes = append(changes, textdiff.Hunk{OldStart: i * 2, NewStart: i * 2, OldLines: []string{"local\n"}, NewLines: []string{"remote\n"}})
		choices[i] = ChoiceBoth
	}
	c := Comparison{Before: strings.Repeat("local\ncontext\n", count), After: strings.Repeat("remote\ncontext\n", count)}
	p, err := PrepareChangesContext(t.Context(), c, changes)
	if err != nil {
		t.Fatal(err)
	}
	s := New(theme.DefaultDark())
	s.SetResolvable(true, ChoiceNone)
	s.EnableResult()
	s.SetPrepared(p)
	s.SetChoices(choices)
	h := host(s, 144, 21)
	const change = 1100
	s.scroll.ScrollTo(s.displayRow(s.prepared.hunks[change]))
	for _, w := range []int{144, 72, 48, 128, 45, 144} {
		h.Resize(w, 21)
		h.Layout()
		painted := paintText(h, w, 21)
		if s.changeAt(s.scroll.Offset()) != change || !strings.Contains(painted, "local") || !strings.Contains(painted, "remote") {
			t.Fatalf("width %d lost conflict %d at offset %d", w, change, s.scroll.Offset())
		}
		if s.showResult() {
			index, ok := s.firstChangeRow(s.scroll.Offset())
			if !ok || index != change {
				t.Fatalf("width %d: conflict control at %d, want %d", w, index, change)
			}
		}
	}
	s.result.selected, s.result.all = true, true
	if result, ok := s.ResolvedText(); !ok || result != s.result.SelectedText() {
		t.Fatal("crowded preview disagrees with resolution")
	}
}

func BenchmarkDenseConflictResize(b *testing.B) {
	s := New(theme.DefaultDark())
	s.SetResolvable(true, ChoiceBoth)
	s.EnableResult()
	s.SetPrepared(Prepare(dense(100000)))
	h := host(s, 144, 24)
	b.ReportAllocs()
	for b.Loop() {
		s.scroll.ScrollTo(99000)
		h.Resize(48, 24)
		h.Layout()
		h.Resize(144, 24)
		h.Layout()
	}
}

func TestResizeFollowsVisibleSourceAcrossMixedChanges(t *testing.T) {
	p := Prepare(Comparison{Before: "aa\nremoved\nkeep\nold\nold2\ncontext\ntail\n", After: "aa\nkeep\nnew\ncontext\nextra\nsecond\ntail\n"})
	for _, from := range []Presentation{SideBySide, Unified} {
		source, target := p.rows, p.unified
		if from == Unified {
			source, target = target, source
		}
		for i, row := range source {
			at := p.otherRow(i, from)
			if at < 0 || at >= len(target) {
				t.Fatalf("%s: %d → %d", from, i, at)
			}
			if row.AfterLine > 0 && target[at].AfterLine != row.AfterLine || row.AfterLine == 0 && target[at].BeforeLine != row.BeforeLine {
				t.Fatalf("%s: line %+v went to %+v", from, row, target[at])
			}
		}
	}
}
