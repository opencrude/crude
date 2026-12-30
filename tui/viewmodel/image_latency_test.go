package viewmodel

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/imagepreview"
)

// Run in a fresh test process to measure first compiler use, then reopening.
// The endpoint is the first frame with an image, not creation of the tab.
func TestImageOpenLatency(t *testing.T) {
	if os.Getenv("CRUDE_MEASURE_IMAGE_OPEN") != "1" {
		t.Skip("opt-in cold image timing")
	}
	app, ws := newRealShellApp(t)
	if dir := os.Getenv("CRUDE_MEASURE_SVG_CACHE"); dir != "" {
		start := time.Now()
		if err := imagepreview.WarmSVG(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		t.Logf("SVG renderer setup: %v", time.Since(start))
	}
	paneJourneySize(app, 100, 30)
	app.terminals.images = terminalImageState{started: true, cellWidth: 10, cellHeight: 21, sixel: true}
	app.refreshPaneImageGraphics()
	sink := make(markdownSink, 256)
	app.eventBus.SetSink(sink)
	png := writeSizedImageFixture(t, ws.RootPath, "photo.png", 2048, 1024)
	svg := filepath.Join(ws.RootPath, "diagram.svg")
	if err := os.WriteFile(svg, []byte(svgDiagram), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{png, svg} {
		for i := range 3 {
			start := time.Now()
			_, cmd := app.Update(filetree.FileSelectedMsg{Path: name})
			runAppCommand(t, app, cmd)
			app.presentImmediateFrame()
			first := time.Since(start)
			pumpMarkdown(t, app, sink, func() bool { return len(contentImages(app.View())) > 0 })
			visible := time.Since(start)
			if md := app.activeMarkdown(); md != nil {
				pumpMarkdown(t, app, sink, func() bool { return !md.Document().Refining })
			}
			t.Logf("%s %d tab=%v first image=%v full=%v", filepath.Base(name), i, first, visible, time.Since(start))
			_, cmd = app.Update(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
			runAppCommand(t, app, cmd)
			app.presentImmediateFrame()
			if len(contentImages(app.View())) != 0 {
				t.Fatal("closed tab retained an image")
			}
		}
	}
}

func BenchmarkReopenSVG(b *testing.B) {
	p := documentPictures{ctx: context.Background(), cache: imagepreview.NewCache(pictureCacheBytes, cachedPictureBytes),
		options: imagepreview.FitOptions{Protocol: tea.ImageSixel, CellWidth: 10, CellHeight: 21}}
	defer p.cache.Close()
	src := []byte(svgDiagram)
	if _, err := p.Draw(src, 88, 25); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Draw(src, 88, 25); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSVGPreviewCacheKeepsIndependentZoomResources(t *testing.T) {
	p := documentPictures{ctx: t.Context(), cache: imagepreview.NewCache(pictureCacheBytes, cachedPictureBytes),
		options: imagepreview.FitOptions{Protocol: tea.ImageSixel, CellWidth: 10, CellHeight: 21}}
	defer p.cache.Close()
	src := []byte(`<svg width="200" height="100"><rect width="100" height="100"/></svg>`)
	a, err := p.Draw(src, 64, 16)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.QuickDrawing(src, 64, 16); ok {
		t.Fatal("warm drawing showed an intermediate frame")
	}
	b, err := p.Draw(src, 64, 16)
	if err != nil || b.Picture.Pixels != a.Picture.Pixels || b.Picture.Resource.ID() == a.Picture.Resource.ID() {
		t.Fatal("two views need shared pixels and distinct placement IDs")
	}
}
