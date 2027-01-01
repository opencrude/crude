package ui

import (
	"testing"

	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestRendererShapeCapabilities(t *testing.T) {
	for _, mode := range []theme.ShapeMode{theme.SquareShapes, theme.RasterCurves, theme.ShapeCells} {
		for _, icons := range []bool{false, true} {
			for _, lines := range []bool{false, true} {
				th := theme.DefaultDark()
				th.Shapes = mode
				th.Lines = lines
				th.Tree.Config.UseNerdFont, th.Tree.Config.UseCrudeFont = new(icons), new(icons)
				tks := NewTokenSet(th)
				buf := surface.NewCellBuffer(13, 10)
				fill, bg := tks.Color(ColorSelection), tks.Color(ColorBg)
				PaintDrop(buf, Rect{X: 1, W: 11, H: 1}, fill, bg, tks)
				PaintPlace(buf, Rect{X: 1, Y: 1, W: 11, H: 1}, fill, bg, tks)
				PaintRoundedRect(buf, 0, 0, Rect{X: 1, Y: 2, W: 11, H: 3}, fill, bg, tks)
				PaintTouchSwitch(buf, 1, 5, true, false, false, tks, bg)
				PaintOutline(buf, Rect{X: 1, Y: 6, W: 11, H: 2}, tks, fill, bg)
				PaintMeter(buf, 1, 8, meterColumns, 60, fill, bg, bg, tks)
				curves := mode != theme.SquareShapes && !lines
				direct := mode == theme.ShapeCells && !lines
				thumb, ok := scrollbarGlyph(tks, true, false, 0, 0, 3)
				if !ok || (thumb == fileicons.ScrollThumb(true, false, 0, 3)) != (curves && icons) || (buf.Get(1, 8).Char == fileicons.MeterCell(0)) != (curves && icons) {
					t.Errorf("meter or scrollbar: mode=%d icons=%v lines=%v", mode, icons, lines)
				}
				if tks.NerdFont() != icons || tks.Chips() != (icons && !lines) || (buf.Get(1, 0).Char == dropLeft) != (curves && icons) || (buf.Get(1, 1).Char == fileicons.RowCorner(false, true, true)) != (curves && icons) || (buf.Get(1, 2).Char == FirstRune(RoundTopLeft, 0)) != direct || (buf.Get(1, 5).Char == FirstRune(switchOn, 0)) != direct || (buf.Get(1, 6).Char == '╭') != curves {
					t.Errorf("shape mismatch: mode=%d icons=%v lines=%v", mode, icons, lines)
				}
				for y := range 5 {
					if !buf.Get(5, y).BG.Equal(fill) || buf.Get(0, y).BG.Equal(fill) || buf.Get(12, y).BG.Equal(fill) {
						t.Fatalf("fill moved in mode %d", mode)
					}
				}
			}
		}
	}
}

func TestFractionalLineOffsetsFollowTheRenderer(t *testing.T) {
	for _, mode := range []theme.ShapeMode{theme.SquareShapes, theme.RasterCurves, theme.ShapeCells} {
		th := theme.DefaultDark()
		th.Shapes = mode
		tks := NewTokenSet(th)
		buf := surface.NewCellBuffer(45, 4)
		for y, offset := range []LineOffset{LeadTitle, LeadNote, LeadCenter, 0} {
			tks.OffsetLine(buf, 2, y, 42, offset)
			mark := buf.Get(1, y).Char
			if mode == theme.ShapeCells && offset != 0 {
				if mark != rune(0x10F100+y*256+40) {
					t.Fatalf("offset %d: %U", offset, mark)
				}
			} else if !buf.Get(1, y).IsBlank() {
				t.Fatalf("unsupported offset leaked in mode %d: %U", mode, mark)
			}
		}
	}
}
