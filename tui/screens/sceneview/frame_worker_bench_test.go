package sceneview

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/scene3d"
)

// BenchmarkKittyFrame measures one full-detail frame of a 160 × 47 cell pane
// at 8 × 17 pixel cells (1280 × 799 pixels): drawing and PNG encoding.
func BenchmarkKittyFrame(b *testing.B) {
	s := cube()
	w := newFrameWorker(func(tea.Msg) {})
	req := frameRequest{scene: s, camera: scene3d.NewCamera(s), protocol: tea.ImageKitty, native: true, cols: 160, rows: 47,
		options: scene3d.Options{Width: 1280, Height: 799, MaxPixels: fullPixels, Axes: true}}
	for b.Loop() {
		req.camera.Orbit(.01, 0)
		if f := w.draw(req); f.picture.Resource == nil {
			b.Fatal("no resource")
		}
	}
}

// BenchmarkSixelOrbit measures how many new image identities compete for
// the terminal encoder during a paced orbit, including the settled frame.
func BenchmarkSixelOrbit(b *testing.B) {
	var sent int
	for b.Loop() {
		f := make(frames, 100)
		w := newFrameWorker(f.post)
		scene := cube()
		req := frameRequest{scene: scene, camera: scene3d.NewCamera(scene), protocol: tea.ImageSixel,
			native: true, cols: 120, rows: 36, motion: true, motionPixels: 960 * 576 / 4,
			options: scene3d.Options{Width: 960, Height: 576, MaxPixels: fullPixels, Axes: true}}
		for i := range 40 {
			req.generation = uint64(i + 1)
			req.camera.Orbit(.01, 0)
			w.submit(req)
			time.Sleep(8 * time.Millisecond)
		}
		req.motion = false
		req.generation++
		w.submit(req)
		for msg := range f {
			sent++
			if msg.Generation == req.generation && msg.frame.detail {
				break
			}
		}
		w.close()
		<-w.done
	}
	b.ReportMetric(float64(sent)/float64(b.N), "images/orbit")
}
