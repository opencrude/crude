package gitdiff

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func stackedBands() BandStrip {
	s := BandStrip{Graphics: ui.ImageGraphics{Protocol: tea.ImageSixel, CellWidth: 12, CellHeight: 26}, Cols: joinWidth, Rows: 40, base: cell.Black, deleted: cell.Red, added: cell.Green}
	for i := 1; i < 23; i += 2 {
		s.paths = append(s.paths, joinRows{i, i + 1, i + 16, i + 17})
	}
	return s
}

func TestCrowdedBandsSeparateEveryChange(t *testing.T) {
	s := stackedBands()
	base := rendering.CellPixelColor(s.base)
	for _, reverse := range []bool{false, true} {
		if reverse {
			for i, j := range s.paths {
				s.paths[i] = joinRows{j.new0, j.new1, j.old0, j.old1}
			}
		}
		pixels, err := s.Draw(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		// Count each separate ribbon at every column, including the steepest point.
		for x := range pixels.Bounds().Dx() {
			runs, first := 0, -1
			inside := false
			for y := range pixels.Bounds().Dy() {
				p := pixels.RGBAAt(x, y)
				ink := p.R != base.R || p.G != base.G || p.B != base.B
				if ink && !inside {
					runs++
					if first < 0 {
						first = y
					}
				}
				inside = ink
			}
			if runs != len(s.paths) {
				t.Fatalf("column %d: %d bands, want %d", x, runs, len(s.paths))
			}
			if x < 2 && (first < s.paths[0].old0*s.Graphics.CellHeight-2 || first > s.paths[0].old0*s.Graphics.CellHeight+2) {
				t.Fatalf("band does not leave level: %d at %d", first, x)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Draw(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Rows = 1 << 25
	if _, err := s.Draw(t.Context()); err == nil {
		t.Fatal("unbounded divider raster")
	}
}

type bandProbe struct {
	last    BandStrip
	picture *ui.Picture
	ahead   map[string]bool
}

func (p *bandProbe) BandPicture(strip BandStrip, preload bool) *ui.Picture {
	if preload {
		if p.ahead == nil {
			p.ahead = make(map[string]bool)
		}
		p.ahead[strip.Key()] = true
		return nil
	}
	if strip.Key() != p.last.Key() {
		p.last = strip
		return nil
	}
	return p.picture
}

func TestNativeBandScrollAndStage(t *testing.T) {
	before := lines(140, nil)
	after := strings.Replace(before, "line 6\n", "line 6\n"+strings.Repeat("new\n", 24), 1)
	doc := wholeDocument(before, after)
	th := theme.DefaultDark()
	th.Shapes = theme.RasterCurves
	th.Tree.Config.UseNerdFont = new(true)
	doc.SetTokens(ui.NewTokenSet(th))
	p := &bandProbe{}
	doc.SetBandPictures(p)
	doc.Layout(ui.LayoutContext{}, ui.Rect{W: 139, H: 34})
	buf := surface.NewCellBuffer(139, 34)
	ctx := ui.PaintContext{Images: stackedBands().Graphics}
	paintFrame := func() { doc.Paint(buf, 0, 0, ctx) }
	paintFrame()
	strip := p.last
	img, err := strip.Draw(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.picture = ui.NewPicture(strip.Cols, strip.Rows, img, tea.NewTerminalImage(nil, img))
	paintFrame()
	if len(doc.AppendImagePlacements(nil)) != 1 {
		t.Fatal("no native band")
	}
	box, ok := doc.changeBox(6)
	if !ok || buf.Get(box.X, 6).Char == ' ' {
		t.Fatal("picture covered the stage action")
	}
	hit := click(doc, box.X, 6)
	if hit.Action == nil || hit.Action.Payload.(FileIntent).Hunk != (gitrepo.HunkRange{OldStart: 6, OldEnd: 6, NewStart: 6, NewEnd: 30}) {
		t.Fatal("wrong change under pointer")
	}
	doc.scroll.ScrollTo(ui.WheelNotch)
	paintFrame()
	if !p.ahead[p.last.Key()] || p.last.Key() == strip.Key() {
		t.Fatal("next notch not prepared for a moving pane")
	}
	doc.scroll.ScrollTo(7)
	paintFrame()
	if len(doc.AppendImagePlacements(nil)) > 0 || p.last.Key() == strip.Key() || strip.paths[0].new0 != 6 {
		t.Fatal("scroll reused or mutated an in-flight strip")
	}
	doc.scroll.ScrollTo(91)
	paintFrame()
	if len(doc.AppendImagePlacements(nil)) > 0 {
		t.Fatal("picture on unchanged text")
	}
}

func BenchmarkCrowdedBandRaster(b *testing.B) {
	s := stackedBands()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Draw(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCrowdedBandWidthStaysPutAndPreservesSource(t *testing.T) {
	before := lines(240, nil)
	after := strings.Replace(before, "line 6\n", "line 6\n"+strings.Repeat("new\n", 24), 1)
	doc := wholeDocument(before, after)
	for _, width := range []int{160, 82, 154} {
		paint(doc, width, 24)
		old, newer := doc.sourceRect(sideOld), doc.sourceRect(sideNew)
		if min(old.W, newer.W) < doc.maxWidth {
			t.Fatalf("width %d clipped short lines", width)
		}
		if width >= 154 && doc.newPane.X-doc.oldPane.W < 15 {
			t.Fatal("unused columns did not separate the changes")
		}
		for off := 0; off < 140; off += 7 {
			doc.scroll.ScrollTo(off)
			paint(doc, width, 24)
			if doc.sourceRect(sideOld) != old || doc.sourceRect(sideNew) != newer {
				t.Fatalf("source jumped at %d", off)
			}
		}
	}
}
