package markdownlive

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

type nativePictures struct {
	fakePictures
	protocol tea.ImageProtocol
}

func TestLiveHeadingNegotiation(t *testing.T) {
	v, ed := testView(t, "## abc界xyz\n\nnext", 45, 10)
	defer v.Close()
	msgs := make(chan tea.Msg, 16)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	for _, tc := range []struct {
		choice        string
		osc, graphics bool
		want          string
	}{
		{"auto", true, true, "osc66"}, {"graphics", true, true, "graphics"}, {"text", true, true, "text"},
		{"osc66", false, true, "text"}, {"auto", false, true, "graphics"}, {"auto", true, false, "osc66"},
		{"graphics", true, false, "text"}, {"auto", false, false, "text"},
	} {
		v.EndEdit()
		p := fakePictures{graphics: tc.graphics}
		v.SetPictures(p)
		v.SetHeadings(tc.choice, tc.osc)
		settle(t, v, msgs)
		buf := surface.NewCellBuffer(45, 10)
		v.Paint(buf, 0, 0, ui.PaintContext{Images: p.Graphics()})
		got := setting.MarkdownHeadingsText
		if buf.Get(v.pad, 0).TextSize != 0 {
			got = setting.MarkdownHeadingsTerminal
		}
		if len(v.AppendImagePlacements(nil)) != 0 {
			got = setting.MarkdownHeadingsGraphics
		}
		if got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
		if got == "graphics" && buf.Get(v.pad+5, 0).Char != '界' {
			t.Fatal("the missing glyph was not painted as text")
		}
		if got == "osc66" {
			v.pointer = pointerState{}
			pressAt(v, v.pad+9, 1)
			if _, at := ed.CaretOffsets(); at != len("## abc") {
				t.Fatalf("lower half of wide character: %d", at)
			}
			v.HandleKey(key("right"))
			v.Paint(buf, 0, 0, ui.PaintContext{Images: p.Graphics(), Focused: true})
			if cur := buf.Get(v.pad+16, 0); !cur.Attr.Has(cell.AttrReverse) || cur.Char != 'x' {
				t.Fatalf("expected caret on x, got %+v", cur)
			}
		}
	}
}
func (p nativePictures) Graphics() ui.ImageGraphics {
	return ui.ImageGraphics{Protocol: p.protocol, CellWidth: 10, CellHeight: 20}
}

func TestLiveHeadingNativeSizeAndHit(t *testing.T) {
	var src strings.Builder
	for i := 1; i <= 6; i++ {
		src.WriteString(strings.Repeat("#", i))
		src.WriteString(" Heading\n")
	}
	src.WriteString("## گزارش آزمون\n")
	old := bidi.Current()
	defer bidi.SetPresentation(old)
	for _, protocol := range []tea.ImageProtocol{tea.ImageKitty, tea.ImageSixel} {
		bidi.SetPresentation(bidi.Presentation{Arrange: protocol == tea.ImageKitty, Join: true})
		v, ed := testView(t, src.String(), 80, 24)
		defer v.Close()
		msgs := make(chan tea.Msg, 32)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		p := nativePictures{protocol: protocol}
		v.SetPictures(p)
		settle(t, v, msgs)
		buf := surface.NewCellBuffer(80, 24)
		paint := func() { v.Paint(buf, 0, 0, ui.PaintContext{Images: p.Graphics(), Focused: v.editing}) }
		paint()
		if got := len(v.AppendImagePlacements(nil)); got != 7 {
			t.Fatalf("protocol %v: got %d pictures", protocol, got)
		}
		last := 1000
		for i, scale := range []int{200, 175, 155, 140, 125, 110} {
			r := v.rows(i)[0]
			pic := r.heading.pic.Visible()
			rect := pic.Pixels.Bounds()
			x0, x1 := rect.Max.X, 0
			for y := 0; y < rect.Dy(); y++ {
				for x := 0; x < rect.Dx(); x++ {
					if _, _, _, a := pic.Pixels.At(x, y).RGBA(); a > 0 {
						x0 = min(x0, x)
						x1 = max(x1, x)
					}
				}
			}
			if x1 <= x0 || x1-x0 >= last {
				t.Fatalf("H%d ink width %d, previous %d", i+1, x1-x0, last)
			}
			last = x1 - x0
			y := 2*i + min(i, 2)
			x := v.pad + 3*scale/100
			pressAt(v, x, y+1)
			_, caret := ed.CaretOffsets()
			if caret != ed.LineOffset(i)+i+2+3 {
				t.Fatalf("H%d click at (%d,%d) selected byte %d", i+1, x, y+1, caret)
			}
			settle(t, v, msgs)
			paint()
			// The active heading includes its literal prefix. Both halves
			// must use the inverse glyph, not a vertical stripe beside it.
			h := v.rows(i)[0].heading
			left := (i + 2 + 3) * scale / 100
			for dy := range 2 {
				for j := left; j < (i+2+4)*scale/100; j++ {
					if cur := buf.Get(v.pad+j, y+dy); cur.Content != rendering.ImagePlaceholder(h.reverse.Visible().Resource.ID(), dy, j) || cur.FG != rendering.ImagePlaceholderColor(h.reverse.Visible().Resource.ID()) {
						t.Fatalf("H%d missing inverse glyph in row %d, col %d", i+1, y+dy, j)
					}
				}
			}
			v.EndEdit()
		}
		if v.rows(6)[0].visualCol(0) < 60 {
			t.Fatal("RTL picture must align right even on terminals that arrange text themselves")
		}
	}
}
