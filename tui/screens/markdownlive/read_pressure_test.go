package markdownlive

import (
	"context"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"crude/tui/imagepreview"
	"crude/tui/ui"
)

func TestReadLongListReusesCells(t *testing.T) {
	const count = 2000
	doc := ParseRead(strings.Repeat("- **release** with `code` and parser 検索\n", count))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, _, _ := (Reader{}).Read(doc, 80)
	runtime.ReadMemStats(&after)
	if len(rows) != count {
		t.Fatalf("got %d rows, want %d", len(rows), count)
	}
	for i, row := range rows {
		var text strings.Builder
		for _, run := range row.Runs {
			if run.Copy.Valid() {
				if run.Copy.Text.Block != i {
					t.Fatalf("row %d points to block %d", i, run.Copy.Text.Block)
				}
				text.WriteString(run.Copy.String())
			}
		}
		if text.String() != "release with code and parser 検索" {
			t.Fatalf("row %d copies %q", i, text.String())
		}
	}
	// Allocating the whole list's grapheme cells at once takes more than
	// this budget before converting a single row to runs.
	if used := after.TotalAlloc - before.TotalAlloc; used > 8<<20 {
		t.Fatalf("reading %d list items allocated %d bytes", count, used)
	}
}

func TestFormulaRowsReleaseEvictedPixels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewReadPictures(fakePictures{graphics: true}, "", false, nil)
		defer p.Close()
		p.cache = imagepreview.NewCache(1, func(pictureResult) int64 { return 1 })
		layout := &ReadLayout{}
		p.FormulaRows("x", 32, false, layout)
		synctest.Wait()
		p.FormulaRows("y", 32, true, &ReadLayout{})
		synctest.Wait()
		rows, pending := p.FormulaRows("x", 32, false, layout)
		if pending || len(rows) == 0 {
			t.Fatal("cache eviction reopened the formula layout")
		}
		if rows[0].Media.parts[0].picture.Visible() != nil {
			t.Fatal("offscreen MIME formula pinned evicted drawing")
		}
		synctest.Wait()
		if rows[0].Media.parts[0].picture.Visible() == nil || !p.TakeRepaint() {
			t.Fatal("scrolling back did not restore the measured formula")
		}
	})
}

func TestLiveGalleryBeyondPictureCache(t *testing.T) {
	const n = maxPictureEntries + 18
	var src strings.Builder
	src.WriteString("First\n\n")
	for i := range n {
		fmt.Fprintf(&src, "![Photo](%d.png) ", i)
	}
	v, _ := testView(t, src.String(), 40, 12)
	synctest.Test(t, func(t *testing.T) {
		defer v.Close()
		msgs := make(chan tea.Msg, n*2)
		v.pics.deliver = func(msg tea.Msg) { msgs <- msg }
		photos := &countedPhotos{}
		v.SetPictures(photos)
		for range 64 {
			painted := strings.Join(screen(v), "\n")
			synctest.Wait()
			if got := int(photos.draws.Load()); got > n+40*12/6 {
				t.Fatalf("repeated measurement: %d draws for %d photos before settling", got, n)
			}
			if len(msgs) == 0 && !v.PicturesPending() {
				if !strings.Contains(painted, "▀▀▀▀▀▀") {
					t.Fatal("gallery settled without painting photos")
				}
				num := 0
				for _, row := range v.rows(1) {
					for _, c := range row.cells {
						if c.pic != nil && c.picRow == 0 {
							if c.pic.Pixels != nil {
								t.Fatal("settled row retained pixels")
							}
							num++
						}
					}
				}
				if num != n {
					t.Fatalf("%d photos in the settled paragraph, want %d", num, n)
				}
				layout := v.layout(1)
				for _, delta := range []int{len(layout.rows), -len(layout.rows)} {
					v.scroll(delta)
					screen(v)
					synctest.Wait()
					for len(msgs) > 0 {
						v.Apply((<-msgs).(PictureMsg))
					}
					if !strings.Contains(strings.Join(screen(v), "\n"), "▀▀▀▀▀▀") || v.layout(1) != layout {
						t.Fatal("scrolling did not restore photos in the same measured rows")
					}
					synctest.Wait()
					if len(msgs) != 0 {
						t.Fatal("settled viewport started more work")
					}
				}
				return
			}
			for range min(len(msgs), 16) {
				v.Apply((<-msgs).(PictureMsg))
			}
		}
		t.Fatalf("live paragraph never settled: %d draws for %d photos", photos.draws.Load(), n)
	})
}

type widePhotos struct{ fakePictures }

func (widePhotos) Image(_ context.Context, _ string, cols, rows int) (*ui.Picture, error) {
	return ui.NewPicture(cols, rows, image.NewNRGBA(image.Rect(0, 0, cols*20, rows*40)), nil), nil
}

func TestLiveGalleryRetainsOnlyBoundedPixels(t *testing.T) {
	v, _ := testView(t, pressureDocument(12).src, 90, 24)
	synctest.Test(t, func(t *testing.T) {
		defer v.Close()
		msgs := make(chan tea.Msg, 24)
		v.pics.deliver = func(msg tea.Msg) { msgs <- msg }
		v.SetPictures(widePhotos{})
		for i := range v.tree.Len() {
			v.layout(i)
			synctest.Wait()
			for len(msgs) != 0 {
				v.Apply((<-msgs).(PictureMsg))
			}
			v.layout(i)
		}
		var bytes int
		for _, e := range v.pics.entries {
			if e.picture != nil {
				bytes += len(e.picture.Pixels.(*image.NRGBA).Pix)
			}
		}
		if bytes > 32<<20 {
			t.Fatalf("12 high-DPI photos retained %d MiB beyond the workspace cache", bytes>>20)
		}
		screen(v)
		synctest.Wait()
		for len(msgs) != 0 {
			v.Apply((<-msgs).(PictureMsg))
		}
		if !strings.Contains(strings.Join(screen(v), "\n"), "▀▀▀") {
			t.Fatal("an evicted picture did not return")
		}
		// Prime unrelated offscreen blocks while the current viewport is
		// pinned. A text-only heading change reflows without changing pixels.
		for i := 3; i < v.tree.Len(); i++ {
			v.pics.lookup(pictureRequest{source: fmt.Sprintf("other%d.png", i), maxCols: 86, maxRows: 16})
		}
		synctest.Wait()
		for len(msgs) != 0 {
			v.Apply((<-msgs).(PictureMsg))
		}
		v.SetHeadings("text", false)
		if !strings.Contains(strings.Join(screen(v), "\n"), "▀▀▀") || v.NeedsFrame() {
			t.Fatal("a text reflow replaced a visible drawing with an animation")
		}
	})
}

type countedPhotos struct {
	fakePictures
	draws atomic.Int32
}

func (p *countedPhotos) Image(_ context.Context, _ string, cols, _ int) (*ui.Picture, error) {
	p.draws.Add(1)
	return ui.NewPicture(min(cols, 6), 2, image.NewNRGBA(image.Rect(0, 0, 60, 40)), nil), nil
}

func pressureDocument(count int) *ReadDocument {
	var text strings.Builder
	for i := range count {
		fmt.Fprintf(&text, "![Photo %d](%d.png)\n\n", i, i)
	}
	return ParseRead(text.String())
}

func checkReadProgress(t *testing.T, count, budget, width int) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		photos := &countedPhotos{}
		p := NewReadPictures(photos, "text", false, nil)
		defer p.Close()
		p.cache = imagepreview.NewCache(int64(budget), func(pictureResult) int64 { return 1 })
		reader := Reader{Pictures: p}
		doc := pressureDocument(count)
		for pass := 0; pass <= count+1; pass++ {
			rows, _, pending := reader.Read(doc, width)
			synctest.Wait()
			if pending {
				continue
			}
			if n := photos.draws.Load(); int(n) != count {
				t.Fatalf("measured %d pictures %d times", count, n)
			}
			media := 0
			for _, row := range rows {
				if row.Media != nil {
					media++
				}
			}
			if media != count*2 {
				t.Fatalf("retained %d picture rows, want %d", media, count*2)
			}
			return
		}
		t.Fatalf("reader cannot settle: %d draws for %d photos, cache holds %d", photos.draws.Load(), count, budget)
	})
}

func TestReadProgressExceedsCache(t *testing.T) {
	checkReadProgress(t, 54, 38, 90)
	checkReadProgress(t, 530, 600, 34)
}

func FuzzReadProgress(f *testing.F) {
	f.Add(uint8(54), uint8(38), uint8(90))
	f.Add(uint8(72), uint8(1), uint8(36))
	f.Fuzz(func(t *testing.T, count, budget, width uint8) {
		checkReadProgress(t, int(count)+1, int(budget), int(width)+8)
	})
}

func BenchmarkReadPicturePressure(b *testing.B) {
	doc := pressureDocument(54)
	photos := &countedPhotos{}
	p := NewReadPictures(photos, "text", false, nil)
	defer p.Close()
	p.cache = imagepreview.NewCache(38, func(pictureResult) int64 { return 1 })
	reader := Reader{Pictures: p}
	b.ReportAllocs()
	for b.Loop() {
		reader.Read(doc, 90)
	}
	b.ReportMetric(float64(photos.draws.Load())/float64(b.N), "draws/op")
}

func TestVisiblePicturesSurviveEvictionAndScroll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		photos := &countedPhotos{}
		p := NewReadPictures(photos, "text", false, nil)
		defer p.Close()
		p.cache = imagepreview.NewCache(1, func(pictureResult) int64 { return 1 })
		reader := Reader{Pictures: p, Layout: &ReadLayout{}}
		source := pressureDocument(12).src
		reader.ReadRows(source, 38)
		synctest.Wait()
		rows, _, pending := reader.ReadRows(source, 38)
		if pending {
			t.Fatal("reparsing lost the completed measurements")
		}
		var first []*ReadMedia
		for _, row := range rows {
			if m := row.Media; m != nil && m.parts[0].row == 0 {
				if pic := m.parts[0].picture; pic.Pixels != nil || pic.Resource != nil {
					t.Fatal("offscreen row pins a raster")
				}
				first = append(first, m)
			}
		}
		if len(first) != 12 {
			t.Fatalf("got %d pictures", len(first))
		}
		visit := func(start int) []*ui.Picture {
			var shown []*ui.Picture
			for _, m := range first[start : start+4] {
				m.Pictures(func(pic *ui.Picture) { shown = append(shown, pic) })
			}
			p.FinishFrame()
			synctest.Wait()
			return shown
		}
		for _, start := range []int{0, 8, 0} {
			visit(start)
			current := visit(start)
			if len(current) != 4 || len(p.visible) != 4 {
				t.Fatalf("viewport at %d: %d pictures, %d pins", start, len(current), len(p.visible))
			}
			draws := photos.draws.Load()
			for i, pic := range visit(start) {
				if pic != current[i] || pic.Pixels == nil {
					t.Fatalf("unstable picture %d", start+i)
				}
			}
			if photos.draws.Load() != draws {
				t.Fatal("idle publication started more work")
			}
		}
		p.FinishFrame()
		if len(p.visible) != 0 {
			t.Fatal("hidden reader retained the last viewport")
		}
	})
}

func TestGrowingReplyKeepsMeasuredPicturesBeyondCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		photos := &countedPhotos{}
		p := NewReadPictures(photos, "text", false, nil)
		defer p.Close()
		p.cache = imagepreview.NewCache(1, func(pictureResult) int64 { return 1 })
		reader := Reader{Pictures: p, Layout: &ReadLayout{}}
		src := pressureDocument(12).src
		reader.ReadRows(src, 44)
		synctest.Wait()
		rows, _, waiting := reader.ReadRows(src+"Another line.\n", 44)
		if waiting || photos.draws.Load() != 12 {
			t.Fatalf("append reopened 12 drawings: pending %v, draws %d", waiting, photos.draws.Load())
		}
		if len(rows) < 24 {
			t.Fatalf("measured picture rows lost: %d", len(rows))
		}
		if _, _, pending := reader.ReadRows(src+"Another line.\n", 23); !pending {
			t.Fatal("reused a fit at a different width")
		}
		synctest.Wait()
	})
}

func TestGrowingDiagramKeepsLastDrawing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewReadPictures(fakePictures{graphics: true}, "text", false, nil)
		defer p.Close()
		reader := Reader{Pictures: p, Layout: &ReadLayout{}}
		src := "```mermaid\ngraph LR\nA-->B\n"
		reader.ReadRows(src, 44)
		synctest.Wait()
		previous, _, pending := reader.ReadRows(src, 44)
		if pending || len(previous) != 5 {
			t.Fatal("first chart never appeared")
		}
		for i := range 20 {
			src += fmt.Sprintf("B-->C%d\n", i)
			rows, _, waiting := reader.ReadRows(src, 44)
			if !waiting || len(rows) != len(previous) || rows[0].Media == nil || rows[0].Media.Loading() {
				t.Fatalf("line %d replaced a %d-row drawing with %d new rows, pending %v", i, len(previous), len(rows), waiting)
			}
			synctest.Wait()
			reader.ReadRows(src, 44)
		}
		if rows, _, waiting := reader.ReadRows(src+"```\n", 44); waiting || len(rows) != 5 || rows[0].Media.Loading() {
			t.Fatal("closing a diagram lost its final drawing")
		}
	})
}
