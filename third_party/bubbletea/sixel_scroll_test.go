package tea

import (
	"image"
	"image/color"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// Model two contiguous document tiles. Rows of different colors expose
// stale pixels, a reversed copy, or an off-by-one at the tile boundary.
func documentScrollView(tb testing.TB, cols, rows, cw, ch int) func(int) View {
	source := &generationSurface{Buffer: uv.NewBuffer(cols+4, rows+2)}
	tiles := make([]ImagePlacement, 2)
	for i := range tiles {
		pixels := image.NewRGBA(image.Rect(0, 0, cols*cw, rows*ch))
		for y := range rows * ch {
			for x := range cols * cw {
				c := color.RGBA{R: uint8(i * 255), G: uint8(y / ch * 51), A: 255}
				if x%cw < cw/2 && y%ch < ch/2 {
					c.B = uint8(x % 8 * 32)
				}
				pixels.SetRGBA(x, y, c)
			}
		}
		resource, err := NewSixelTile(tb.Context(), pixels)
		if err != nil {
			tb.Fatal(err)
		}
		tiles[i] = ImagePlacement{Image: resource.NewPlacementResource(), Columns: cols, Rows: rows,
			CellWidth: cw, CellHeight: ch, Protocol: ImageSixel, KeepUpload: true}
	}
	return func(offset int) View {
		source.Clear()
		source.generation++
		setSixelWindow(source.Buffer, tiles[0], image.Rect(0, offset, cols, rows), 2, 1)
		setSixelWindow(source.Buffer, tiles[1], image.Rect(0, 0, cols, offset), 2, 1+rows-offset)
		v := NewViewFromSurface(source)
		v.Images, v.AltScreen, v.SixelCopy = tiles, true, true
		return v
	}
}

func TestSixelDocumentScroll(t *testing.T) {
	const cols, rows, cw, ch = 24, 6, 2, 4
	view := documentScrollView(t, cols, rows, cw, ch)
	screen := newSixelScreen(t, cols+4, rows+2, cw, ch)
	r := newSixelTestRenderer(t, screen, cols+4, rows+2)
	screen.check = requireImageArea(t, image.Rect(2, 1, cols+2, rows+1), image.Rectangle{})
	t.Cleanup(func() { screen.check = nil })
	r.show(t, view(0))
	for _, offset := range []int{1, 2, 1, 0} {
		start, copies := len(screen.payloads), screen.copies
		r.show(t, view(offset))
		for y := range rows {
			for x := range cols {
				got, ok := screen.pixel(2+x, 1+y, 1, 0)
				want := color.NRGBA{R: uint8((y + offset) / rows * 255), G: uint8((y + offset) % rows * 51), A: 255}
				if !ok || got != want {
					t.Fatalf("offset %d cell %d,%d = %v, want %v", offset, x, y, got, want)
				}
			}
		}
		sizes := screen.payloadSizes(start)
		if screen.copies == copies || len(sizes) != 1 || sizes[0] != image.Pt(cols*cw, ch) {
			t.Fatalf("scroll to row %d: %d copies, payloads %v, want only one new row", offset, screen.copies-copies, sizes)
		}
	}
}

func TestSixelDocumentScrollFallback(t *testing.T) {
	const cols, rows, cw, ch = 24, 6, 2, 4
	view := documentScrollView(t, cols, rows, cw, ch)
	screen := newSixelScreen(t, cols+4, rows+2, cw, ch)
	r := newSixelTestRenderer(t, screen, cols+4, rows+2)
	r.show(t, view(0))
	v := view(1)
	v.SixelCopy = false
	r.show(t, v)
	if screen.copies != 0 {
		t.Fatal("sent a copy to an unsupported terminal")
	}
	v = view(2)
	v.Surface.(*generationSurface).SetCell(10, 3, &uv.Cell{Content: "!", Width: 1})
	r.show(t, v)
	if screen.copies != 0 || screen.shows(10, 3) || screen.textAt(10, 3) != "!" {
		t.Fatal("copied through an overlay")
	}
	r.show(t, view(3))
	requireImageArea(t, image.Rect(2, 1, cols+2, rows+1), image.Rectangle{})(screen)
	r.w = kittyFailWriter{}
	r.render(view(4))
	if err := r.flush(false); err == nil {
		t.Fatal("rectangle copy accepted a failed write")
	}
	r.w = screen
	start := len(screen.payloads)
	r.show(t, view(4))
	area := 0
	for _, size := range screen.payloadSizes(start) {
		area += size.X * size.Y
	}
	if area != cols*rows*cw*ch {
		t.Fatalf("after a failed copy, repainted %d pixels instead of the full view", area)
	}
}

// Include the writer, not just the cell handoff. A three-row wheel step
// changes every marker but should transfer only three rows of pixels.
func BenchmarkSixelDocumentScroll(b *testing.B) {
	const cols, rows = 120, 16
	view := documentScrollView(b, cols, rows, 10, 20)
	out := new(sixelBenchmarkWriter)
	r := newSixelTestRenderer(b, out, cols+4, rows+2)
	r.show(b, view(0))
	r.show(b, view(rows))
	out.n = 0
	offset, step := rows, -3
	b.ReportAllocs()
	for b.Loop() {
		if offset+step < 0 || offset+step > rows {
			step = -step
		}
		offset += step
		r.show(b, view(offset))
	}
	b.ReportMetric(float64(out.n)/float64(b.N), "wire-B/op")
}
