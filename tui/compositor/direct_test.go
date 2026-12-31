package compositor

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func assertCellGrids(t testing.TB, got, want uv.ScreenBuffer) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("bounds %v != %v", got.Bounds(), want.Bounds())
	}
	for y := 0; y < got.Height(); y++ {
		for x := 0; x < got.Width(); x++ {
			if !got.CellAt(x, y).Equal(want.CellAt(x, y)) {
				t.Fatalf("cell (%d,%d): got %#v want %#v", x, y, *got.CellAt(x, y), *want.CellAt(x, y))
			}
		}
	}
}

func TestDirectSurfaceMatchesANSIReference(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {19, 7}, {1, 1}, {120, 40}, {0, 0}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			c := NewCompositor(size[0], size[1])
			c.BeginFrame()
			root := c.Root().Buffer()
			root.Fill(cell.BlankCell(cell.NewTrueColor(12, 34, 56)))
			for y := 0; y < size[1]; y++ {
				root.WriteString(0, y, "Aé 界 ♻️ 👨‍👩‍👧‍👦 🇯🇵 END", cell.NewPaletteColor(uint8(y)), cell.NoColor, cell.Attrs(y%128))
			}
			popup := surface.NewSurface("popup", min(12, size[0]), min(3, size[1]), cell.TransparentBlank())
			popup.SetPosition(2, 1)
			popup.Buffer().WriteString(0, 0, "overlay 界", cell.White, cell.Blue, cell.AttrReverse|cell.AttrBold)
			c.Root().AddChild(popup)
			c.Composite()
			text := GenerateANSI(c.back)
			direct, reference := uv.NewScreenBuffer(size[0], size[1]), uv.NewScreenBuffer(size[0], size[1])
			reference.Method = ansi.GraphemeWidth
			uv.NewStyledString(text).Draw(reference, reference.Bounds())
			c.PresentSurface().Draw(direct, direct.Bounds())
			assertCellGrids(t, direct, reference)
		})
	}
}

func TestDirectPublicationTokenFollowsFrameAndGeometry(t *testing.T) {
	c := NewCompositor(8, 2)
	c.BeginFrame()
	c.Composite()
	first := c.PresentSurface().(uv.SnapshotSurface).SnapshotToken()
	if first.Owner == nil || first.Generation == 0 || c.CurrentSurface().(uv.SnapshotSurface).SnapshotToken() != first {
		t.Fatal("current completed frame has no stable publication identity")
	}
	c.BeginFrame()
	c.Composite()
	next := c.PresentSurface().(uv.SnapshotSurface).SnapshotToken()
	if next.Owner != first.Owner || next.Generation == first.Generation {
		t.Fatal("new completed frame retained its predecessor generation")
	}
	c.Resize(4, 1)
	resized := c.CurrentSurface().(uv.SnapshotSurface).SnapshotToken()
	if resized.Owner != first.Owner || resized.Generation == next.Generation {
		t.Fatal("resize reused a snapshot with old geometry")
	}
	other := NewCompositor(4, 1)
	other.finishFrame()
	if other.CurrentSurface().(uv.SnapshotSurface).SnapshotToken().Owner == first.Owner {
		t.Fatal("independent producer shared a publication identity")
	}
}

func TestDirectSurfacePreservesMeasuredWidthsAndUnderlineVariants(t *testing.T) {
	c := NewCompositor(10, 1)
	c.BeginFrame()
	c.Root().Buffer().Set(0, 0, cell.Cell{Char: '🧑', Content: "🧑‍🌾", Width: 4, Attr: cell.AttrUndercurl})
	c.Root().Buffer().Set(4, 0, cell.Cell{Char: '|', Width: 1, Attr: cell.AttrUnderlineDotted})
	c.Composite()
	buf := uv.NewScreenBuffer(10, 1)
	c.PresentSurface().Draw(buf, buf.Bounds())
	if got := buf.CellAt(0, 0); got.Content != "🧑‍🌾" || got.Width != 4 || got.Style.Underline != uv.UnderlineCurly {
		t.Fatalf("lost measured grapheme: %#v", got)
	}
	if got := buf.CellAt(4, 0); got.Content != "|" || got.Style.Underline != uv.UnderlineDotted {
		t.Fatalf("sentinel shifted or underline lost: %#v", got)
	}
}

type countedRowScreen struct {
	benchmarkSnapshot
	rows, cells int
}

func (s *countedRowScreen) SetCellRow(y int, row []uv.Cell) {
	s.rows++
	copy(s.Lines[y], row)
}

func (s *countedRowScreen) SetCell(x, y int, c *uv.Cell) {
	s.cells++
	s.Buffer.SetCell(x, y, c)
}

func TestDirectSnapshotRowsMatchIndividualWrites(t *testing.T) {
	for _, area := range []uv.Rectangle{uv.Rect(0, 0, 12, 3), uv.Rect(2, 0, 8, 3), uv.Rect(-2, 0, 12, 3)} {
		for _, malformed := range []bool{false, true} {
			c := NewCompositor(12, 3)
			c.BeginFrame()
			c.Root().Buffer().Fill(cell.BlankCell(cell.Blue))
			c.Root().Buffer().WriteString(0, 0, "A界 é end", cell.White, cell.Blue, cell.AttrUndercurl)
			c.Root().Buffer().SetSpan(0, 1, cell.Cell{Content: "🧑‍🌾", Width: 4, BG: cell.Blue})
			c.Composite()
			c.PresentSurface()
			if malformed {
				c.front.Row(0)[0].Width = 0  // orphan
				c.front.Row(1)[2].Width = 1  // primary inside a measured span
				c.front.Row(2)[11].Width = 4 // crosses the edge
			}
			got := &countedRowScreen{benchmarkSnapshot: benchmarkSnapshot{uv.NewBuffer(12, 3)}}
			want := uv.NewScreenBuffer(12, 3)
			// Start with old wide cells and links: whole-row replacement must
			// erase them, while clipped writes retain the same UV behavior.
			for y := range 3 {
				old := &uv.Cell{Content: "界", Width: 2, Link: uv.Link{URL: "https://example.org"}}
				got.Buffer.SetCell(3, y, old)
				want.Buffer.SetCell(3, y, old)
			}
			cellSurface{buffer: c.front}.Draw(want, area)
			c.CurrentSurface().Draw(got, area)
			assertCellGrids(t, uv.ScreenBuffer{RenderBuffer: &uv.RenderBuffer{Buffer: got.Buffer}}, want)
			if !malformed && area == uv.Rect(0, 0, 12, 3) && (got.rows != 3 || got.cells != 0) {
				t.Fatalf("full snapshot must submit one row, not per-cell writes: rows=%d cells=%d", got.rows, got.cells)
			}
			if malformed && got.rows != 0 {
				t.Fatalf("malformed rows bypassed UV normalization: %d", got.rows)
			}
		}
	}
}

func TestDirectSnapshotReadsLatestCellsAndDoesNotAliasScratch(t *testing.T) {
	c := NewCompositor(8, 2)
	c.BeginFrame()
	c.Root().Buffer().Fill(cell.BlankCell(cell.Blue))
	c.Root().Buffer().WriteString(0, 0, "first", cell.White, cell.Blue, 0)
	c.Root().Buffer().WriteString(0, 1, "second", cell.Red, cell.Blue, 0)
	c.Composite()
	src := c.PresentSurface()
	dst := benchmarkSnapshot{uv.NewBuffer(8, 2)}
	src.Draw(dst, dst.Bounds())
	if dst.CellAt(0, 0).Content != "f" || dst.CellAt(0, 1).Content != "s" {
		t.Fatal("snapshot retained reused row scratch")
	}
	c.front.Set(0, 0, cell.NewCell('Z', cell.Green, cell.Blue, 0))
	if dst.CellAt(0, 0).Content != "f" {
		t.Fatal("snapshot aliased producer cells")
	}
	src.Draw(dst, dst.Bounds())
	if dst.CellAt(0, 0).Content != "Z" {
		t.Fatal("same source pointer hid a content mutation")
	}
}

// Random resize, clearing, overlap and frame-reuse sequences compare the direct
// output against an independently parsed full repaint. A skipped presentation
// does not change the state being painted by either route.
func FuzzDirectSurfaceResize(f *testing.F) {
	f.Add([]byte{80, 24, 1, 4, 40, 12, 0, 2, 1, 1, 1, 3})
	f.Add([]byte{0, 0, 0, 0, 32, 8, 1, 255})
	f.Fuzz(func(t *testing.T, sequence []byte) {
		if len(sequence) > 256 {
			sequence = sequence[:256]
		}
		c := NewCompositor(1, 1)
		delta := benchmarkSnapshot{uv.NewBuffer(1, 1)}
		var held uv.SnapshotToken
		for i := 0; i+3 < len(sequence); i += 4 {
			w, h := int(sequence[i]%81), int(sequence[i+1]%25)
			c.Resize(w, h)
			c.BeginFrame()
			c.Root().Buffer().Fill(cell.BlankCell(cell.NoColor))
			if h > 0 && sequence[i+2]&1 != 0 {
				c.Root().Buffer().WriteString(0, int(sequence[i+3])%h, "é 界 🇯🇵 end", cell.Red, cell.Blue, cell.AttrBold)
			}
			c.Composite()
			reference := uv.NewScreenBuffer(w, h)
			reference.Method = ansi.GraphemeWidth
			uv.NewStyledString(GenerateANSI(c.back)).Draw(reference, reference.Bounds())
			c.PresentSurface()
			for range 2 {
				direct := uv.NewScreenBuffer(w, h)
				c.CurrentSurface().Draw(direct, direct.Bounds())
				assertCellGrids(t, direct, reference)
			}
			// A renderer that keeps its copy applies only changed rows. When
			// the surface cannot prove the copy, the renderer redraws it.
			published := c.CurrentSurface().(uv.DeltaSurface)
			if delta.Bounds() != published.Bounds() {
				delta = benchmarkSnapshot{uv.NewBuffer(w, h)}
				held = uv.SnapshotToken{}
			}
			if !published.DrawSince(delta, delta.Bounds(), held) {
				delta.Clear()
				published.Draw(delta, delta.Bounds())
			}
			held = published.SnapshotToken()
			assertCellGrids(t, uv.ScreenBuffer{RenderBuffer: &uv.RenderBuffer{Buffer: delta.Buffer}}, reference)
		}
	})
}

func BenchmarkDirectCellPresentation(b *testing.B) {
	for _, size := range [][2]int{{80, 24}, {200, 60}} {
		for _, direct := range []bool{false, true} {
			b.Run(fmt.Sprintf("%dx%d/direct=%v", size[0], size[1], direct), func(b *testing.B) {
				src := surface.NewCellBuffer(size[0], size[1])
				src.Fill(cell.BlankCell(cell.Blue))
				for y := 0; y < size[1]; y++ {
					src.WriteString(0, y, "Dense styled text 界 é ♻️ 🧑‍🌾 sentinel", cell.White, cell.Blue, cell.AttrBold)
				}
				dst := uv.NewScreenBuffer(size[0], size[1])
				dst.Method = ansi.GraphemeWidth
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					dst.Clear()
					if direct {
						cellSurface{buffer: src}.Draw(dst, dst.Bounds())
					} else {
						uv.NewStyledString(GenerateANSI(src)).Draw(dst, dst.Bounds())
					}
				}
			})
		}
	}
}

// A Persian half-space (ZWNJ) belongs to the cell of the letter before it.
// Once Crude has joined and arranged the line, the terminal must receive only
// the glyph: Ghostty drew "ـه‌" as a replacement character and WezTerm drew
// the letter twice. Copying the painted text still returns the half-space.
func TestArrangedCellsReachTheTerminalWithoutAppliedControls(t *testing.T) {
	const label = "\u0645\u06cc\u200c\u0634\u0648\u062f \u200fok"
	c := NewCompositor(20, 1)
	c.BeginFrame()
	root := c.Root().Buffer()
	root.WriteString(0, 0, label, cell.White, cell.NoColor, 0)
	c.Composite()
	text := GenerateANSI(c.back)
	copied := surface.ReadLogical(c.back.Row(0))
	direct := uv.NewScreenBuffer(20, 1)
	direct.Method = ansi.GraphemeWidth
	c.PresentSurface().Draw(direct, direct.Bounds())
	sent := ""
	for x := range 20 {
		if cl := direct.CellAt(x, 0); cl != nil {
			sent += cl.Content
		}
	}
	for _, r := range sent {
		if r == '\u200c' || r == '\u200f' {
			t.Fatalf("terminal receives control %U in %+q", r, sent)
		}
	}
	reference := uv.NewScreenBuffer(20, 1)
	reference.Method = ansi.GraphemeWidth
	uv.NewStyledString(text).Draw(reference, reference.Bounds())
	assertCellGrids(t, direct, reference)
	if !strings.Contains(copied, "\u0645\u06cc\u200c\u0634\u0648\u062f") {
		t.Fatalf("copy lost the half-space: %+q", copied)
	}
}

// An animation frame usually changes one row. A renderer that still holds the
// previous publication receives only that row; every other state, including a
// frame in progress, a resize or a malformed changed row, refuses the delta.
func TestDirectDeltaConvertsOnlyChangedRows(t *testing.T) {
	paint := func(c *Compositor, status string) {
		c.BeginFrame()
		root := c.Root().Buffer()
		root.Fill(cell.BlankCell(cell.Blue))
		for y := range 6 {
			root.WriteString(0, y, fmt.Sprintf("row %d 界 é", y), cell.White, cell.Blue, 0)
		}
		root.WriteString(0, 3, status, cell.Red, cell.Blue, cell.AttrBold)
		c.Composite()
		c.PresentSurface()
	}
	c := NewCompositor(20, 6)
	paint(c, "working.")
	first := c.CurrentSurface().(uv.DeltaSurface)
	dst := &countedRowScreen{benchmarkSnapshot: benchmarkSnapshot{uv.NewBuffer(20, 6)}}
	first.Draw(dst, dst.Bounds())
	held := first.SnapshotToken()

	paint(c, "working..")
	next := c.CurrentSurface().(uv.DeltaSurface)
	dst.rows, dst.cells = 0, 0
	if !next.DrawSince(dst, dst.Bounds(), held) {
		t.Fatal("renderer holding the previous publication was refused")
	}
	if dst.rows != 1 || dst.cells != 0 {
		t.Fatalf("one changed row converted rows=%d cells=%d", dst.rows, dst.cells)
	}
	want := uv.NewScreenBuffer(20, 6)
	want.Method = ansi.GraphemeWidth
	next.Draw(want, want.Bounds())
	assertCellGrids(t, uv.ScreenBuffer{RenderBuffer: &uv.RenderBuffer{Buffer: dst.Buffer}}, want)

	for name, token := range map[string]uv.SnapshotToken{
		"unknown copy":   {},
		"older copy":     {Owner: held.Owner, Generation: held.Generation - 1},
		"current copy":   next.SnapshotToken(),
		"another source": {Owner: &uv.SnapshotOwner{}, Generation: held.Generation},
	} {
		if next.DrawSince(dst, dst.Bounds(), token) {
			t.Fatalf("%s accepted a delta", name)
		}
	}
	held = next.SnapshotToken()
	c.BeginFrame() // The back buffer no longer holds the published frame.
	if c.CurrentSurface().(uv.DeltaSurface).DrawSince(dst, dst.Bounds(), held) {
		t.Fatal("a frame in progress offered a delta")
	}
	c.Composite()
	c.PresentSurface()
	held = c.CurrentSurface().(uv.SnapshotSurface).SnapshotToken()
	c.Resize(21, 6)
	if c.CurrentSurface().(uv.DeltaSurface).DrawSince(dst, dst.Bounds(), held) {
		t.Fatal("a resize offered a delta")
	}
	c.Resize(20, 6)
	paint(c, "working.")
	held = c.CurrentSurface().(uv.SnapshotSurface).SnapshotToken()
	paint(c, "working..")
	c.front.Row(3)[0].Width = 0 // orphan in the changed row
	if c.CurrentSurface().(uv.DeltaSurface).DrawSince(dst, dst.Bounds(), held) {
		t.Fatal("a malformed changed row bypassed UV normalization")
	}
}

// One animated status row on a dense 200×60 screen. The delta converts one
// row; a full snapshot converts all of them.
func BenchmarkDirectAnimationFrame(b *testing.B) {
	for _, delta := range []bool{false, true} {
		b.Run(fmt.Sprintf("delta=%v", delta), func(b *testing.B) {
			c := NewCompositor(200, 60)
			dst := benchmarkSnapshot{uv.NewBuffer(200, 60)}
			var held uv.SnapshotToken
			frame := func(i int) {
				c.BeginFrame()
				root := c.Root().Buffer()
				root.Fill(cell.BlankCell(cell.Blue))
				for y := range 60 {
					root.WriteString(0, y, "Dense styled text 界 é ♻️ 🧑‍🌾 sentinel", cell.White, cell.Blue, cell.AttrBold)
				}
				root.WriteString(0, 59, strings.Repeat("·", i%40), cell.Red, cell.Blue, 0)
				c.Composite()
				c.PresentSurface()
				surface := c.CurrentSurface().(uv.DeltaSurface)
				if !delta || !surface.DrawSince(dst, dst.Bounds(), held) {
					dst.Clear()
					surface.Draw(dst, dst.Bounds())
				}
				held = surface.SnapshotToken()
			}
			frame(0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				frame(i + 1)
			}
		})
	}
}

// The font draws a wide icon into the blank cell after it. A terminal takes the
// ink of that half from the blank cell, so both halves must have one ink.
func TestDirectSurfaceGivesTheCellAfterAnIconItsInk(t *testing.T) {
	c := NewCompositor(4, 1)
	c.BeginFrame()
	ink, other := cell.NewTrueColor(200, 100, 50), cell.NewTrueColor(1, 2, 3)
	row := c.Root().Buffer()
	row.Set(0, 0, cell.Cell{Char: '\uf07b', Width: 1, FG: ink, Attr: cell.AttrDim})
	row.Set(1, 0, cell.Cell{Char: ' ', Width: 1, FG: other})
	row.Set(2, 0, cell.Cell{Char: 'a', Width: 1, FG: other})
	row.Set(3, 0, cell.Cell{Char: ' ', Width: 1, FG: other})
	c.Composite()
	buf := uv.NewScreenBuffer(4, 1)
	c.PresentSurface().Draw(buf, buf.Bounds())
	if icon, blank := buf.CellAt(0, 0), buf.CellAt(1, 0); blank.Style.Fg != icon.Style.Fg || blank.Style.Attrs != icon.Style.Attrs {
		t.Fatalf("the halves of an icon have the inks %v and %v", icon.Style, blank.Style)
	}
	if text, blank := buf.CellAt(2, 0), buf.CellAt(3, 0); blank.Style.Fg != text.Style.Fg {
		t.Fatalf("a blank after a letter changed: %v", blank.Style.Fg)
	}
}
