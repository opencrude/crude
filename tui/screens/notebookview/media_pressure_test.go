package notebookview

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/scene3d"
	"crude/tui/ui"
)

func displayOutput(mime string, data any) map[string]any {
	return map[string]any{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{mime: data}}
}

func imageGallery(n int) string {
	var html strings.Builder
	for i := range n {
		fmt.Fprintf(&html, `<img src="data:image/png;base64,%s">`, base64.StdEncoding.EncodeToString([]byte(itoa(i))))
	}
	return notebook(testCell{typ: "code", source: "gallery()", outputs: []map[string]any{displayOutput(mimeHTML, html.String())}})
}

type galleryPictures struct{ fakePictures }

func (p *galleryPictures) Picture(image rendering.MarkdownImage, cols int) (*ui.Picture, bool) {
	pic, _ := p.fakePictures.Picture(image, cols)
	return ui.NewPicture(6, 1, pic.Pixels, nil), false
}

func TestGalleryBeyondPictureCache(t *testing.T) {
	hs := newHarness(t, 40, 12)
	pictures := &galleryPictures{}
	hs.s.SetPictures(pictures)
	const n = maxPictures + 1
	hs.open(imageGallery(n))
	hs.pump(func() bool { return hs.s.mediaGen >= n })
	cr := hs.s.visible[0].render
	if cr.pending || !containsRow(hs.paint(), "▀▀▀▀▀▀") {
		t.Fatalf("gallery did not settle:\n%s", joinRows(hs.paint()))
	}
	shown, retained := 0, 0
	for _, row := range cr.rows {
		if p, r, _ := row.line.Picture(); p != nil && r == 0 {
			if p.Pixels != nil || p.Resource != nil {
				retained++
			}
			shown++
		}
	}
	if shown != n {
		t.Fatalf("showed %d of %d images", shown, n)
	}
	if retained != 0 {
		t.Fatalf("%d raster references retained in %d measured rows, independent of the %d-entry cache", retained, n, len(hs.s.picCache))
	}
	if len(hs.s.picCache) > maxPictures {
		t.Fatalf("%d cached images, limit %d", len(hs.s.picCache), maxPictures)
	}
	pictures.mu.Lock()
	draws := len(pictures.seen)
	pictures.mu.Unlock()
	if draws != n {
		t.Fatalf("%d draws for %d images", draws, n)
	}
	hs.s.scrollBy(len(cr.rows))
	hs.layout()
	if len(hs.s.rasters) > hs.s.body.H || !containsRow(hs.paint(), "▀▀▀▀▀▀") {
		t.Fatal("scrolling did not move the pinned drawings to the last images")
	}
	hs.s.scrollToOffset(0)
	hs.layout()
	hs.pump(func() bool { return len(hs.s.mediaJobs) == 0 })
	if hs.s.visible[0].render != cr || !containsRow(hs.paint(), "▀▀▀▀▀▀") || hs.s.mediaGen <= n {
		t.Fatal("returning to an evicted drawing did not refill the same measured rows")
	}
}

func TestMediaAdmissionWaitsForDelivery(t *testing.T) {
	hs := newHarness(t, 40, 12)
	hs.s.SetPictures(&fakePictures{})
	hs.open(imageGallery(24))
	if len(hs.s.mediaJobs) != mediaWorkers {
		t.Fatalf("admitted %d requests before delivery", len(hs.s.mediaJobs))
	}
	var latest *fakePictures
	for i := range 12 {
		latest = &fakePictures{}
		hs.s.SetPictures(latest)
		hs.w = 40 + i
		hs.host.Resize(hs.w, hs.h)
		hs.layout()
	}
	if len(hs.s.picCache) != 0 || len(hs.s.mediaJobs) != mediaWorkers {
		t.Fatalf("admitted more requests before delivery: %d cached, %d active", len(hs.s.picCache), len(hs.s.mediaJobs))
	}
	hs.pump(func() bool { return !hs.s.visible[0].render.pending && len(hs.s.mediaJobs) == 0 })
	latest.mu.Lock()
	defer latest.mu.Unlock()
	if len(latest.seen) != 24 {
		t.Fatalf("new source drew %d of 24 images", len(latest.seen))
	}
	if rows := hs.paint(); !containsRow(rows, "▀▀▀▀▀▀") || hs.s.mediaGen != mediaWorkers+24 {
		t.Fatalf("new graphics after %d deliveries:\n%s", hs.s.mediaGen, joinRows(rows))
	}
}

func TestCloseCancelsBlockedMediaHandoff(t *testing.T) {
	hs := newHarness(t, 40, 12)
	s := hs.s
	started := make(chan tea.Msg, mediaWorkers)
	ended := make(chan struct{}, mediaWorkers)
	s.post = func(msg tea.Msg) {
		started <- msg
		<-s.Context().Done()
		ended <- struct{}{}
	}
	s.SetPictures(&fakePictures{})
	hs.open(imageGallery(24))
	var late []tea.Msg
	deadline := time.After(5 * time.Second)
	for range mediaWorkers {
		select {
		case msg := <-started:
			late = append(late, msg)
		case <-deadline:
			t.Fatal("no worker handoff")
		}
	}
	s.retireSession()
	if s.Context().Err() != nil {
		t.Fatal("replacing a kernel stopped picture delivery")
	}
	s.Close()
	for _, msg := range late {
		select {
		case <-ended:
		case <-deadline:
			t.Fatal("delivery did not stop on close")
		}
		s.Apply(msg)
	}
	if s.mediaGen != 0 || !s.visible[0].render.pending {
		t.Fatal("a late result replaced the retired view's placeholder")
	}
}

func TestOnlyVisibleFiguresNeedViews(t *testing.T) {
	hs := newHarness(t, 60, 14)
	var outs []map[string]any
	for range maxIdleScenes + 4 {
		outs = append(outs, displayOutput(scene3d.PlotlyMIME, plotlyFigure()))
	}
	hs.open(notebook(testCell{typ: "code", source: "plots()", outputs: outs}))
	hs.pump(func() bool { return len(hs.s.scenes) > 0 })
	first := hs.s.visible[0].render
	seq := hs.s.sceneSeq
	hs.layout()
	if hs.s.sceneSeq != seq || hs.s.visible[0].render != first {
		t.Fatalf("idle layout recreated figures, %d views became %d", seq, hs.s.sceneSeq)
	}
	hs.s.scrollBy(len(first.rows))
	hs.layout()
	last := hs.s.nb.Cells[0].Outputs[len(outs)-1]
	if sl := hs.s.scenes[sceneKey{out: last}]; sl == nil || !sl.mounted {
		t.Fatal("last figure is not mounted after scrolling")
	}
}

func TestHTMLNarrowRowsKeepStylesAndCutNotice(t *testing.T) {
	src := strings.Repeat("<b>a</b><i>b</i>", maxOutputRows)
	doc := parseHTML(src)
	rows, _ := (&cellMedia{}).htmlRows(doc, 1)
	if len(rows) <= maxOutputRows || !strings.Contains(strings.Join(texts(rows[maxOutputRows:]), ""), "hidden.") {
		t.Fatal("missing HTML cut notice")
	}
	for i, r := range rows[:maxOutputRows] {
		want := []cell.Attrs{cell.AttrBold, cell.AttrItalic}[i%2]
		if len(r.line.Spans) != 1 || r.line.Spans[0].Attr != want || r.line.Spans[0].Text != string("ab"[i%2]) {
			t.Fatalf("style or text lost on row %d: %+v", i, r.line.Spans)
		}
	}
}

func BenchmarkNarrowHTMLParagraph(b *testing.B) {
	doc := parseHTML(strings.Repeat("<b>a</b><i>b</i>", 2048))
	s := &Screen{}
	b.ReportAllocs()
	for b.Loop() {
		(&cellMedia{s: s}).htmlRows(doc, 1)
	}
}
