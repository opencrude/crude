package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestScrollbarReleaseUsesFinalCoordinateAndMatchingButton(t *testing.T) {
	for _, direction := range []Direction{Vertical, Horizontal} {
		t.Run(map[Direction]string{Vertical: "vertical", Horizontal: "horizontal"}[direction], func(t *testing.T) {
			scroll := NewScrollModel()
			scroll.SetContent(100)
			scroll.SetViewport(10)
			bar := NewScrollbarControl("scroll", scroll, nil)
			bar.SetDirection(direction)
			r := Rect{W: 1, H: 10}
			if direction == Horizontal {
				r = Rect{W: 10, H: 1}
			}
			bar.Layout(LayoutContext{}, r)
			bar.Handle(EventContext{}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
			bar.Handle(EventContext{LocalX: 9, LocalY: 9}, MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseRight}))
			if !bar.IsDragging() || scroll.Offset() != 0 {
				t.Fatal("unrelated release ended thumb drag")
			}
			res := bar.Handle(EventContext{LocalX: 9, LocalY: 9}, MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
			if bar.IsDragging() || scroll.Offset() != 90 || res.Invalidate&InvalidateLayout == 0 {
				t.Fatalf("final thumb coordinate not applied: dragging=%v offset=%d invalidation=%v", bar.IsDragging(), scroll.Offset(), res.Invalidate)
			}
		})
	}
}

func TestScrollbarCellThumbMath(t *testing.T) {
	scroll := NewScrollModel()
	scroll.SetContent(20)
	scroll.SetViewport(5)
	scroll.ScrollTo(5)
	top, th := scroll.ThumbBounds(5)
	if top < 0 || th < 1 || top+th > 5 {
		t.Fatalf("ThumbBounds(5) = top=%d th=%d", top, th)
	}
	ts := NewTokenSet(theme.DefaultDark())
	bg := ts.Color(ColorSubPaneBg)
	c := ScrollbarCell(scroll, 5, top, ts, bg)
	if c.Char != '┃' {
		t.Fatalf("thumb row char=%q want ┃", string(c.Char))
	}
	track := ScrollbarCell(scroll, 5, 0, ts, bg)
	if track.Char != '│' && track.Char != '┃' {
		t.Fatalf("track cell char=%q", string(track.Char))
	}
}

func TestScrollbarCellNoOverflowUsesTrackFill(t *testing.T) {
	scroll := NewScrollModel()
	scroll.SetContent(3)
	scroll.SetViewport(5)
	ts := NewTokenSet(theme.DefaultDark())
	bg := cell.NoColor
	c := ScrollbarCell(scroll, 5, 0, ts, bg)
	if c.Char != '│' {
		t.Fatalf("no-overflow gutter char=%q want │", string(c.Char))
	}
}

func TestScrollbarTrackClickPagesAndRequestsLayout(t *testing.T) {
	scroll := NewScrollModel()
	scroll.SetContent(100)
	scroll.SetViewport(10)
	bar := NewScrollbarControl("scroll", scroll, nil)
	bar.Layout(LayoutContext{}, Rect{W: 1, H: 10})
	var oldSeen, newSeen int
	bar.OnScroll(func(oldOffset, newOffset int) { oldSeen, newSeen = oldOffset, newOffset })

	res := bar.Handle(EventContext{LocalY: 9}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if scroll.Offset() != 9 {
		t.Fatalf("track click offset=%d want one page (9)", scroll.Offset())
	}
	if bar.IsDragging() {
		t.Fatal("track click must page, not turn into a thumb drag")
	}
	if oldSeen != 0 || newSeen != 9 {
		t.Fatalf("OnScroll=(%d,%d) want (0,9)", oldSeen, newSeen)
	}
	if res.Invalidate&InvalidateLayout == 0 || res.Invalidate&InvalidatePaint == 0 {
		t.Fatalf("scroll invalidation=%v must include layout and paint", res.Invalidate)
	}
}

func TestScrollbarNeededForCurrentLayoutViewport(t *testing.T) {
	scroll := NewScrollModel()
	scroll.SetContent(8)
	scroll.SetViewport(20) // previous frame
	bar := NewScrollbarControl("scroll", scroll, nil)
	if !bar.NeededForViewport(4) {
		t.Fatal("shrinking viewport must expose scrollbar in the same layout pass")
	}
	scroll.SetViewport(4)
	if bar.NeededForViewport(8) {
		t.Fatal("growing viewport must hide scrollbar in the same layout pass")
	}
}

func TestScrollbarControlOnDemandWhenContentFits(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	scroll := NewScrollModel()
	scroll.SetContent(5)
	scroll.SetViewport(10)
	bar := NewScrollbarControl("scroll", scroll, tokens)
	bar.Layout(LayoutContext{}, Rect{X: 0, Y: 0, W: 1, H: 10})
	if bar.Needed() {
		t.Fatal("scrollbar must stay hidden when content fits")
	}
	buf := surface.NewCellBuffer(1, 10)
	bar.Paint(buf, 0, 0, PaintContext{})
	if ch := buf.Get(0, 0).Char; ch == '│' || ch == '┃' || ch == '█' {
		t.Fatalf("idle scrollbar painted track/thumb %q", ch)
	}

	scroll.SetContent(20)
	if !bar.Needed() {
		t.Fatal("scrollbar must appear when content overflows")
	}
	bar.Paint(buf, 0, 0, PaintContext{})
	if buf.Get(0, 0).Char != '│' && buf.Get(0, 0).Char != '┃' && buf.Get(0, 0).Char != '█' {
		t.Fatalf("overflow scrollbar char=%q", buf.Get(0, 0).Char)
	}
}

func TestScrollbarPaddedHoverAndHorizontalOrientation(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	scroll := NewScrollModel()
	scroll.SetContent(100)
	scroll.SetViewport(10)
	bar := NewScrollbarControl("scroll", scroll, tokens)
	bar.Layout(LayoutContext{}, Rect{W: 3, H: 10})
	buf := surface.NewCellBuffer(3, 10)
	bar.Paint(buf, 0, 0, PaintContext{})
	if buf.Get(0, 0).Char != ' ' || buf.Get(2, 0).Char != ' ' || buf.Get(1, 0).Char != '┃' {
		t.Fatalf("padded vertical thumb = %q %q %q", buf.Get(0, 0).Char, buf.Get(1, 0).Char, buf.Get(2, 0).Char)
	}
	bar.Paint(buf, 0, 0, PaintContext{Hovered: true})
	if buf.Get(1, 0).Char != '█' {
		t.Fatalf("hover thumb = %q", buf.Get(1, 0).Char)
	}

	bar.SetDirection(Horizontal)
	bar.Layout(LayoutContext{}, Rect{W: 10, H: 3})
	buf = surface.NewCellBuffer(10, 3)
	bar.Paint(buf, 0, 0, PaintContext{})
	if buf.Get(0, 0).Char != ' ' || buf.Get(0, 2).Char != ' ' || buf.Get(0, 1).Char != '━' || buf.Get(9, 1).Char != '─' {
		t.Fatalf("horizontal thumb/padding = %q %q %q", buf.Get(0, 0).Char, buf.Get(0, 1).Char, buf.Get(0, 2).Char)
	}
	bar.Paint(buf, 0, 0, PaintContext{Hovered: true})
	if got := buf.Get(0, 1); got.Char != '━' || !got.FG.Equal(tokens.Color(ColorFg)) || !got.BG.Equal(tokens.Color(ColorBg)) {
		t.Fatalf("horizontal hover thumb=%+v want a bright line without a fill", got)
	}
}

// TestScrollbarSurfaceBackgroundRole pins the gutter fill contract: the fill
// adopts the surface role so a popup-hosted scrollbar matches the popup body
// instead of painting a darker ColorBg strip. The shell default must remain
// ColorBg, and track/thumb FG roles are unaffected.
func TestScrollbarSurfaceBackgroundRole(t *testing.T) {
	th := theme.DefaultDark()
	tokens := NewTokenSet(th)
	scroll := NewScrollModel()
	scroll.SetContent(100)
	scroll.SetViewport(10)
	bar := NewScrollbarControl("scroll", scroll, tokens)
	bar.Layout(LayoutContext{}, Rect{W: 1, H: 10})
	buf := surface.NewCellBuffer(1, 10)
	bar.Paint(buf, 0, 0, PaintContext{})
	if bg := buf.Get(0, 5).BG; !bg.Equal(tokens.Color(ColorBg)) {
		t.Fatalf("default gutter bg=%v want ColorBg %v", bg, tokens.Color(ColorBg))
	}

	bar.SetSurfaceBackground(ColorPopupBg)
	buf = surface.NewCellBuffer(1, 10)
	bar.Paint(buf, 0, 0, PaintContext{})
	popup := tokens.Color(ColorPopupBg)
	if popup.Equal(tokens.Color(ColorBg)) {
		t.Fatal("harness: dark theme popup bg must differ from shell bg")
	}
	if bg := buf.Get(0, 5).BG; !bg.Equal(popup) {
		t.Fatalf("popup gutter bg=%v want ColorPopupBg %v", bg, popup)
	}
	// The track glyph color is independent of the surface fill.
	if fg := buf.Get(0, 5).FG; !fg.Equal(tokens.Color(ColorBorder)) {
		t.Fatalf("track fg=%v want ColorBorder %v", fg, tokens.Color(ColorBorder))
	}
}

func TestScrollbarOverviewSharesThumbCaptureAndPaint(t *testing.T) {
	scroll := NewScrollModel()
	SyncScrollModel(scroll, 1000, 20, 0)
	tokens := NewTokenSet(theme.DefaultDark())
	bar := NewScrollbarControl("map", scroll, tokens)
	cells := make([]rune, 40)
	for i := range cells {
		cells[i] = '⠿'
	}
	bar.SetOverview(&ScrollbarOverview{Width: 4, Height: 10, Cells: cells})
	bar.Layout(LayoutContext{}, Rect{X: 2, Y: 1, W: 5, H: 10})
	buf := surface.NewCellBuffer(10, 12)
	bar.Paint(buf, 0, 0, PaintContext{})
	if buf.Get(2, 1).Char != '⠿' || buf.Get(6, 1).Char != '┃' || buf.Get(2, 1).BG.Equal(buf.Get(2, 5).BG) {
		t.Fatal("overview does not share thumb geometry")
	}
	res := bar.Handle(EventContext{LocalY: 5}, NormalizeEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if !res.Handled || res.Action == nil || !bar.IsDragging() || scroll.Offset() < 400 {
		t.Fatal("overview click did not jump/capture", scroll.Offset(), res)
	}
	bar.Handle(EventContext{LocalY: 9}, NormalizeEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
	if bar.IsDragging() || scroll.Offset() != scroll.MaxOffset() {
		t.Fatal("overview release did not commit its final position")
	}
	bar.SetOverview(nil)
	scroll.ScrollTo(0)
	bar.Handle(EventContext{LocalY: 5}, NormalizeEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if bar.IsDragging() || scroll.Offset() != 19 {
		t.Fatal("ordinary scrollbar paging changed")
	}
}

// In Crude's own font a thumb has round ends in both directions, and the
// horizontal one lies on the track of the same font.
func TestScrollbarThumbHasRoundEndsInCrudeFont(t *testing.T) {
	th := theme.DefaultDark()
	th.Shapes = theme.RasterCurves
	th.Tree.Config.UseCrudeFont = new(true)
	tokens := NewTokenSet(th)
	for _, direction := range []Direction{Vertical, Horizontal} {
		scroll := NewScrollModel()
		scroll.SetContent(40)
		scroll.SetViewport(20)
		bar := NewScrollbarControl("bar", scroll, tokens)
		size, at := Rect{W: 1, H: 20}, func(buf *surface.CellBuffer, i int) cell.Cell { return buf.Get(0, i) }
		if direction == Horizontal {
			bar.SetDirection(Horizontal)
			size, at = Rect{W: 20, H: 1}, func(buf *surface.CellBuffer, i int) cell.Cell { return buf.Get(i, 0) }
		}
		bar.Layout(LayoutContext{}, size)
		for _, hovered := range []bool{false, true} {
			buf := surface.NewCellBuffer(size.W, size.H)
			bar.Paint(buf, 0, 0, PaintContext{Hovered: hovered})
			top, length := scroll.ThumbBounds(20)
			for i := range length {
				if c, want := at(buf, top+i), fileicons.ScrollThumb(direction == Horizontal, hovered, i, length); c.Char != want {
					t.Fatalf("direction %v, hovered %t, cell %d = U+%X, want U+%X", direction, hovered, i, c.Char, want)
				}
			}
			if track := at(buf, 19).Char; direction == Horizontal && track != fileicons.ScrollTrack || direction == Vertical && track != '│' {
				t.Fatalf("direction %v: the track is %q", direction, track)
			}
		}
	}
}
