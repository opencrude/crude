package largetext

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/markdownlive"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func paintText(v *markdownlive.View) string {
	b := v.Bounds()
	buf := surface.NewCellBuffer(b.W, b.H)
	v.Paint(buf, 0, 0, ui.PaintContext{})
	var s strings.Builder
	for y := range b.H {
		for x := range b.W - ui.ScrollbarWidth {
			c := buf.Get(x, y)
			switch {
			case c.Content != "":
				s.WriteString(c.Content)
			case c.Char != 0:
				s.WriteRune(c.Char)
			}
		}
		s.WriteByte('\n')
	}
	return s.String()
}

// TestLiveViewScrollsThroughALargeDocument pages down from the start of
// a document much larger than one part to its end: the view moves from
// part to part and shows each section in turn.
func TestLiveViewScrollsThroughALargeDocument(t *testing.T) {
	f := &disk{data: sample(40000)}
	d := openDisk(t, f)
	v := markdownlive.New(theme.DefaultDark(), "live", nil)
	v.BindText(d)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: 60, H: 40})
	frame := func() string {
		out := paintText(v)
		settle(t, d, f)
		return out
	}
	if !strings.Contains(frame(), "Section 0") {
		t.Fatal("the first section is not in view")
	}
	pgdown := tea.KeyPressMsg{Code: tea.KeyPgDown}
	seen := 0
	last := -1
	for range 20000 {
		v.HandleKey(pgdown)
		text := frame()
		_, after, found := strings.Cut(text, "Section ")
		if !found {
			continue
		}
		var n int
		for _, r := range after {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		if n < last {
			t.Fatalf("the view went back from section %d to %d", last, n)
		}
		if n > last {
			seen++
			last = n
		}
		if strings.Contains(text, "Section 39999") {
			break
		}
	}
	if last < 39997 {
		t.Fatalf("paging stopped at section %d", last)
	}
	start, _ := d.Span()
	if start == 0 {
		t.Fatal("the view never moved to a later part")
	}
	// Ctrl+Home jumps back to the start of the document.
	v.HandleKey(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
	frame()
	if text := frame(); !strings.Contains(text, "Section 0") {
		t.Fatalf("Ctrl+Home did not go to the start:\n%s", text)
	}
	// Typing at the start changes the document.
	if err := d.Type("X"); err != nil {
		t.Fatal(err)
	}
	if text := frame(); !strings.Contains(text, "X") {
		t.Fatalf("the typed text is not in view:\n%s", text)
	}
}
