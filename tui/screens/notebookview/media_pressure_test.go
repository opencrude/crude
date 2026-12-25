package notebookview

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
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

type largePictures struct{ fakePictures }

func (*largePictures) Picture(rendering.MarkdownImage, int) (*ui.Picture, bool) {
	pixels := image.NewNRGBA(image.Rect(0, 0, 1536, 1024))
	return ui.NewPicture(48, 16, pixels, tea.NewTerminalImage(nil, pixels)), false
}

func TestNotebookResizeReleasesOffscreenPixels(t *testing.T) {
	hs := newHarness(t, 90, 36)
	hs.s.SetPictures(&largePictures{})
	hs.s.SetImageGraphics(tea.ImageSixel, 32, 64)
	hs.open(notebook(testCell{typ: "code", source: "show()", outputs: []map[string]any{displayOutput(mimePNG, "AAAA")}}))
	for _, width := range []int{90, 91, 92, 93, 94, 95, 96, 90} {
		hs.w = width
		hs.host.Resize(width, hs.h)
		hs.layout()
		hs.pump(func() bool { return len(hs.s.mediaJobs) == 0 })
		hs.paint()
		if got := hs.s.AppendImagePlacements(nil); len(got) != 1 || got[0].Columns != 48 || got[0].Rows != 16 {
			t.Fatalf("width %d lost visible picture: %+v", width, got)
		}
		var total int
		for _, st := range hs.s.picCache {
			if st.raster != nil {
				total += cap(st.raster.Pixels.(*image.NRGBA).Pix)
			}
		}
		if total > 32<<20 {
			t.Fatalf("one output retained %d pixel bytes after resizing to %d columns", total, width)
		}
	}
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

func pressureOutputs(t testing.TB) map[string]*nbformat.Output {
	t.Helper()
	doc := &nbformat.Output{Type: nbformat.OutputDisplayData}
	const depth = 128
	raw := strings.Repeat("[", depth) + strings.Repeat("0,", 8191) + "1" + strings.Repeat("]", depth)
	if err := doc.Data.SetJSON(mimeJSON, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	return map[string]*nbformat.Output{
		"json":   doc,
		"error":  {Type: nbformat.OutputError, EName: "ValueError", EValue: strings.Repeat("bad\n", 16<<10)},
		"stream": {Type: nbformat.OutputStream, Text: strings.Repeat("a", 64<<10) + "z"},
		"rtl":    {Type: nbformat.OutputStream, Text: strings.Repeat("שלום עולם\n", 128)},
		"sgr":    {Type: nbformat.OutputStream, Text: strings.Repeat("\x1b[1mx", 4096)},
	}
}

func TestJSONPreviewKeepsExactLines(t *testing.T) {
	raw := []byte(`{"f":[[],{},[1,2],{"text":"a\"b,\n:c","nested":[[{},[]],3.00e+2]}],"tail":true}`)
	var b nbformat.Bundle
	if err := b.SetJSON(mimeJSON, raw); err != nil {
		t.Fatal(err)
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(formatted.String(), "\n")
	for n := 1; n <= len(lines)+1; n++ {
		text, hidden, ok := b.JSONPreview(mimeJSON, n)
		if !ok || hidden != max(0, len(lines)-n) || text != strings.Join(lines[:min(n, len(lines))], "\n") {
			t.Errorf("limit %d: %q, hidden %d", n, text, hidden)
		}
	}
	if got, _ := b.JSON(mimeJSON); !bytes.Equal(raw, got) {
		t.Error("preview changed the saved JSON")
	}
}

func TestNarrowOutputWork(t *testing.T) {
	for name, out := range pressureOutputs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Screen{contentW: 1}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			rows := s.renderOutput(out, nil, 6).rows
			runtime.ReadMemStats(&after)
			if used := after.TotalAlloc - before.TotalAlloc; used > 5<<20 {
				t.Errorf("allocated %d bytes for %d displayed rows", used, len(rows))
			}
			last := rows[len(rows)-1].line
			switch name {
			case "error":
				if len(rows) <= maxOutputRows || rows[0].line.Spans[0].Attr&cell.AttrBold == 0 || strings.Join(texts(rows[maxOutputRows:]), " ") != "15884 more lines are hidden." {
					t.Errorf("wrong exception window or style (%d rows)", len(rows))
				}
			case "json":
				if got := strings.Join(texts(rows[maxOutputRows:]), " "); got != "7948 more lines are hidden." || rows[0].line.PlainText() != "[" {
					t.Errorf("wrong JSON window: %q", got)
				}
			case "stream":
				if last.PlainText() != "z" || !strings.Contains(strings.Join(texts(rows[:len(rows)-maxOutputRows]), " "), "hidden.") {
					t.Error("lost stream tail or cut notice")
				}
			case "rtl":
				if last.PlainText() != "ם" || last.Spans[0].Copy.String() != "ם" {
					t.Error("lost right-to-left source")
				}
			case "sgr":
				if last.PlainText() != "x" || last.Spans[0].Attr != cell.AttrBold {
					t.Error("lost style on stream tail")
				}
			}
		})
	}
}

func TestLongErrorKeepsTraceAndFullCopy(t *testing.T) {
	hs := newHarness(t, 120, 24)
	value := strings.Repeat("bad\n", maxOutputLines) + "last diagnostic"
	hs.open(notebook(testCell{typ: "code", source: "check(data)", outputs: []map[string]any{
		{"output_type": "error", "ename": "ValueError", "evalue": value, "traceback": []string{"Traceback line"}},
	}}))
	for _, w := range []int{120, 40, 41} {
		hs.w = w
		hs.host.Resize(w, hs.h)
		hs.layout()
		if !containsRow(hs.paint(), "ValueError: bad") {
			t.Fatalf("width %d lost the exception", w)
		}
		hs.s.scrollBy(len(hs.s.visible[0].render.rows))
		hs.layout()
		rows := hs.paint()
		if !containsRow(rows, "1 more line is hidden.") || !containsRow(rows, "Traceback line") || containsRow(rows, "last diagnostic") {
			t.Errorf("width %d lost the count or trace:\n%s", w, joinRows(rows))
		}
		hs.s.scrollToOffset(0)
		hs.layout()
	}
	var copied string
	hs.host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	hs.choose(cmdCopyOutput)
	if copied != "ValueError: "+value+"\nTraceback line" {
		t.Error("Copy output lost the exception or its traceback")
	}
}

func TestEmptyErrorTitleKeepsTrace(t *testing.T) {
	hs := newHarness(t, 40, 12)
	hs.open(notebook(testCell{typ: "code", source: "run()", outputs: []map[string]any{
		{"output_type": "error", "ename": "", "evalue": "", "traceback": []string{"No result"}},
		{"output_type": "error", "ename": "Error", "evalue": "bad", "traceback": []string{"\x1b[31mError: bad\x1b[0m"}},
	}}))
	var copied string
	hs.host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	hs.choose(cmdCopyOutput)
	if !containsRow(hs.paint(), "No result") || copied != "No result\nError: bad" {
		t.Fatal("empty error name hid the trace or Copy output repeated the exception")
	}
}

func BenchmarkNarrowOutput(b *testing.B) {
	for name, out := range pressureOutputs(b) {
		b.Run(name, func(b *testing.B) {
			s := &Screen{contentW: 1}
			b.ReportAllocs()
			for b.Loop() {
				s.renderOutput(out, nil, 6)
			}
		})
	}
}
