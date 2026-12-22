package activitybar

import (
	"testing"

	"github.com/charmbracelet/x/ansi"

	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// paintErrandRing paints the rail with the Errand star and its usage ring,
// and returns the three cells of the star's action.
func paintErrandRing(t *testing.T, crudeFont bool, percent, frame int) (*Screen, [3]rune, ui.Rect, *surface.CellBuffer) {
	t.Helper()
	th := theme.DefaultDark()
	th.Tree.Config.UseCrudeFont = &crudeFont
	th.Tree.Config.UseNerdFont = new(false)
	s := New(th)
	s.SetErrand(ui.SpanStyle{
		Tooltip: "Workspace Errand", Ink: ui.ColorAccent2, ActivityText: " ✧ ",
		Ring: ui.ProgressRing{Known: true, Percent: percent},
	})
	host := mountRail(s, Width, 20)
	host.SetFrame(frame)
	buf := surface.NewCellBuffer(Width, 20)
	host.Paint(buf)
	if r := s.ErrandBounds(); r.Y+r.H != s.settings.Bounds().Y || r.H != RowStride {
		t.Fatalf("star is not immediately above Settings: %v", r)
	}
	r := ui.Rect{X: iconCol - 1, Y: s.ErrandBounds().Y + iconRow, W: 3, H: 1}
	var cells [3]rune
	for i := range cells {
		cells[i] = buf.Get(r.X+i, r.Y).Char
	}
	return s, cells, r, buf
}

// With Crude RTL, the star's three cells are one circle that shows the exact
// percent; the activity clock swaps in the outline star without moving it.
func TestErrandRingIsACircleInCrudeFont(t *testing.T) {
	ring := func(star, percent int) [3]rune {
		var want [3]rune
		for i := range want {
			want[i] = fileicons.CrudeRing + rune((star*3+i)*fileicons.CrudeRingStride+percent)
		}
		return want
	}
	steady := ui.ActivityBlinkPhaseMillis / 2
	off := ui.ActivityBlinkPhaseMillis + 1
	s, cells, r, buf := paintErrandRing(t, true, 72, steady)
	if cells != ring(0, 72) {
		t.Fatalf("cells = %U, want the 72%% ring %U", cells, ring(0, 72))
	}
	for i := range 3 {
		if c := buf.Get(r.X+i, r.Y); !c.FG.Equal(s.tokens.Color(ui.ColorAccent2)) || c.Width != 1 {
			t.Fatalf("ring cell %d has ink %v and width %d", i, c.FG, c.Width)
		}
	}
	if _, cells, _, _ = paintErrandRing(t, true, 72, off); cells != ring(1, 72) {
		t.Fatalf("activity frame = %U, want the outline star %U", cells, ring(1, 72))
	}
	for _, percent := range []int{0, 1, 50, 99, 100} {
		if _, cells, _, _ := paintErrandRing(t, true, percent, steady); cells != ring(0, percent) {
			t.Fatalf("%d%%: cells = %U", percent, cells)
		}
	}
	s, _, r, buf = paintErrandRing(t, true, 15, steady)
	for i := range 3 {
		if c := buf.Get(r.X+i, r.Y); !c.FG.Equal(s.tokens.Color(ui.ColorWarning)) {
			t.Fatalf("low usage cell %d is not warning ink", i)
		}
	}
}

// Without Crude RTL the star keeps its glyph and the Braille ring beside it.
func TestErrandRingKeepsBrailleWithoutCrudeFont(t *testing.T) {
	_, cells, _, _ := paintErrandRing(t, false, 72, ui.ActivityBlinkPhaseMillis/2)
	if cells[1] != '✦' || cells[0] < 0x2800 || cells[0] > 0x28FF || cells[2] < 0x2800 || cells[2] > 0x28FF {
		t.Fatalf("cells = %q, want Braille around the star", string(cells[:]))
	}
}

// A terminal that measures private-use glyphs two cells wide would shift the
// rest of the rail. The ring then stays Braille even with Crude RTL.
func TestErrandRingKeepsBrailleWhenTheTerminalWidensPrivateUse(t *testing.T) {
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{AmbiguousWidth: 2})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	_, cells, _, _ := paintErrandRing(t, true, 72, ui.ActivityBlinkPhaseMillis/2)
	if cells[1] != '✦' || cells[0] < 0x2800 || cells[0] > 0x28FF || cells[2] < 0x2800 || cells[2] > 0x28FF {
		t.Fatalf("cells = %U, want Braille around the star", cells)
	}
}
