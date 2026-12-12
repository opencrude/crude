package ui

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestPlanCompactTableKeepsDataTogether(t *testing.T) {
	for _, width := range []int{80, 160, 320} {
		p := planCompactTable(width, 11, 1, []int{16, 11, 24})
		if p.gapL != TableMinGap || p.colW[0] != 16 || p.colW[1] != 11 || p.colW[2] != 24 {
			t.Fatalf("width %d stretched data: %+v", width, p)
		}
	}
}

func TestPlanCompactTableAlignsSharedColumns(t *testing.T) {
	cols := []int{16, 11, 24}
	a := planCompactTable(80, 11, 1, cols)
	b := planCompactTable(80, 11, 1, cols)
	if a.gapL != b.gapL {
		t.Fatalf("identical inputs must share a plan: %+v vs %+v", a, b)
	}
	if a.labelW+a.gapL != 11+a.gapL {
		t.Fatal("values must start after the shared label column")
	}
}

func TestPaintMenuDetailUsesMinimumGap(t *testing.T) {
	buf := surface.NewCellBuffer(20, 1)
	buf.Fill(cell.BlankCell(cell.NoColor))
	paintMenuDetail(buf, 0, 0, 20, "Save", "Ctrl+S", cell.White, cell.GrayMid, cell.NoColor, 0)
	labelEnd := rendering.VisibleWidth("Save")
	detailStart := -1
	for x := range 20 {
		if buf.Get(x, 0).Char == 'C' {
			detailStart = x
			break
		}
	}
	if detailStart < 0 {
		t.Fatal("detail was not painted")
	}
	if detailStart-labelEnd < TableMinGap {
		t.Fatalf("gap=%d, want at least %d", detailStart-labelEnd, TableMinGap)
	}
}

func TestMenuInkKeepsMetaReadableOnFocus(t *testing.T) {
	ts := NewTokenSet(theme.DefaultDark())
	fg, _ := ts.ListRowColors(StateFocused)
	primary, muted := ts.MenuInk(StateFocused, fg)
	if !primary.Equal(fg) || !muted.Equal(fg) {
		t.Fatalf("focused meta must match row ink, primary=%v muted=%v fg=%v", primary, muted, fg)
	}
	idle, idleMuted := ts.MenuInk(StateDefault, ts.Color(ColorFg))
	if !idle.Equal(ts.Color(ColorFg)) {
		t.Fatal("idle primary must be ColorFg")
	}
	if !idleMuted.Equal(ts.Color(ColorMuted)) {
		t.Fatal("idle meta must be ColorMuted")
	}
}
