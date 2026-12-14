package sceneview

import (
	"bytes"
	"image"
	"image/png"
	"runtime"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/scene3d"
	"crude/tui/ui"
)

// settleDelay is how long the input must be quiet before a frame drawn at
// motion detail is drawn again at full detail.
const settleDelay = 150 * time.Millisecond

// FrameMsg carries a finished frame from a Screen's worker to the Bubble Tea
// program. The owner passes it back to the Screen with Apply.
type FrameMsg struct {
	// ID is the Screen that asked for the frame.
	ID ui.ComponentID
	// Generation is the camera and view state the frame shows. A larger
	// generation is newer.
	Generation uint64

	frame *frame
}

// frame is one drawn view: a picture for the pane's grid and how it was
// drawn.
type frame struct {
	picture  *ui.Picture
	detail   bool // full detail, not a motion frame
	protocol tea.ImageProtocol
}

// frameRequest is everything the worker needs to draw one frame. The scene
// is immutable; the camera is a copy.
type frameRequest struct {
	id         ui.ComponentID
	generation uint64
	scene      *scene3d.Scene
	camera     scene3d.Camera
	options    scene3d.Options
	// motionPixels bounds the frame while the input moves. Zero draws a
	// motion frame as a cell preview instead (a large Sixel pane).
	motionPixels int
	// previewWidth and previewHeight are the cell preview resolution.
	previewWidth, previewHeight int
	protocol                    tea.ImageProtocol
	native                      bool // the terminal draws the frame itself
	cols, rows                  int
	motion                      bool
}

// frameWorker draws the latest requested frame on one goroutine. Requests
// replace each other: the worker never queues frames, and it always draws the
// newest request it has. After a motion frame, it draws the same view again
// at full detail once no request arrives for settleDelay.
type frameWorker struct {
	post     func(tea.Msg)
	renderer *scene3d.Renderer

	mu      sync.Mutex
	pending *frameRequest
	closed  bool
	started bool

	wake chan struct{}
	quit chan struct{}
	done chan struct{}
}

func newFrameWorker(post func(tea.Msg)) *frameWorker {
	r := scene3d.NewRenderer()
	// Leave one processor for the UI goroutine.
	r.SetWorkers(max(1, runtime.GOMAXPROCS(0)-1))
	return &frameWorker{post: post, renderer: r,
		wake: make(chan struct{}, 1), quit: make(chan struct{}), done: make(chan struct{})}
}

// submit replaces any pending request with req and starts the goroutine on
// first use. It never blocks.
func (w *frameWorker) submit(req frameRequest) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.pending = &req
	if !w.started {
		w.started = true
		go w.run()
	}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// close stops the goroutine after the frame it is drawing, if any. It does
// not wait: delivering a frame may wait for the UI goroutine that calls it.
func (w *frameWorker) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	w.pending = nil
	close(w.quit)
	if !w.started {
		close(w.done)
	}
}

func (w *frameWorker) take() *frameRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	req := w.pending
	w.pending = nil
	return req
}

// motionInterval gives the Sixel writer time to finish a raster before a
// new identity cancels its encoder. Cost scales with destination pixels,
// not the lower-resolution scene. Never delay release or other protocols.
func (r *frameRequest) motionInterval() time.Duration {
	if !r.motion || !r.native || r.protocol != tea.ImageSixel || r.motionPixels == 0 {
		return 0
	}
	return max(16*time.Millisecond, time.Duration(r.options.Width*r.options.Height)*110*time.Nanosecond)
}

func (w *frameWorker) run() {
	defer close(w.done)
	timer := time.NewTimer(settleDelay)
	timer.Stop()
	defer timer.Stop()
	var scheduled *frameRequest
	var last time.Time
	for {
		var req *frameRequest
		select {
		case <-w.quit:
			return
		case <-w.wake:
			req = w.take()
		case <-timer.C:
			// A release or resize racing the timer takes priority.
			req = w.take()
			if req == nil {
				req = scheduled
			}
		}
		if req == nil {
			continue
		}
		if wait := req.motionInterval() - time.Since(last); wait > 0 {
			scheduled = req
			timer.Reset(wait)
			continue
		}
		timer.Stop()
		scheduled = nil
		if !w.deliver(*req) {
			return
		}
		if req.motionInterval() > 0 {
			last = time.Now()
		} else {
			last = time.Time{}
		}
		if req.motion {
			req.motion = false
			scheduled = req
			timer.Reset(settleDelay)
		}
	}
}

// deliver draws req and posts it. It reports false after close.
func (w *frameWorker) deliver(req frameRequest) bool {
	msg := FrameMsg{ID: req.id, Generation: req.generation, frame: w.draw(req)}
	select {
	case <-w.quit:
		return false
	default:
	}
	w.post(msg)
	return true
}

func (w *frameWorker) draw(req frameRequest) *frame {
	opt := req.options
	native := req.native
	if req.motion {
		if req.motionPixels > 0 {
			opt.MaxPixels = req.motionPixels
		} else {
			native = false
		}
	}
	if !native {
		// One pixel for each half cell: the preview paints exactly these.
		scale := float64(req.previewHeight) / float64(max(1, opt.Height))
		opt.Width, opt.Height, opt.MaxPixels = req.previewWidth, req.previewHeight, 0
		opt.Scale *= scale
	}
	img := w.renderer.Render(req.scene, req.camera, opt)
	f := &frame{detail: !req.motion, protocol: req.protocol}
	var resource *tea.TerminalImage
	if native {
		resource = terminalImage(img, req.protocol)
	}
	f.picture = ui.NewPicture(req.cols, req.rows, img, resource)
	return f
}

// terminalImage prepares img for protocol: Kitty needs a PNG, Sixel only the
// pixels. The image is never changed after this.
func terminalImage(img *image.RGBA, protocol tea.ImageProtocol) *tea.TerminalImage {
	if protocol != tea.ImageKitty {
		return tea.NewTerminalImage(nil, img)
	}
	var data bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&data, img); err != nil {
		return nil
	}
	return tea.NewTerminalImage(data.Bytes(), img)
}
