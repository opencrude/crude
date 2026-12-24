package markdownlive

import (
	"context"
	"fmt"
	"image"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"crude/tui/imagepreview"
	"crude/tui/ui"
)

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
