package imagepreview

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"sync"
	"time"

	"github.com/go-fonts/dejavu/dejavusans"
	"github.com/go-fonts/dejavu/dejavusansbold"
	"github.com/go-fonts/dejavu/dejavusansboldoblique"
	"github.com/go-fonts/dejavu/dejavusansmono"
	"github.com/go-fonts/dejavu/dejavusansoblique"
	"github.com/go-fonts/dejavu/dejavuserif"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// Built from tools/svgcodec with no host imports. There is no filesystem,
// network, clock or script engine available to a drawing.
//
//go:embed svgcodec.wasm.gz
var svgCodec []byte

type svgEngine struct {
	runtime wazero.Runtime
	code    wazero.CompiledModule
}

// Reuse only cleared backing storage, never an instance, parsed document or
// font database. A filtered drawing grows the heap many times. Doubling avoids
// copying all its earlier surfaces on each growth; the GC can reclaim idle
// buffers, and unusually large images leave no buffer in the pool.
type svgMemory struct {
	data []byte
	max  uint64
}

var svgBuffers sync.Pool

func allocateSVGMemory(_, limit uint64) experimental.LinearMemory {
	mem, _ := svgBuffers.Get().(*svgMemory)
	if mem == nil {
		mem = &svgMemory{}
	}
	mem.max = limit
	return mem
}

func (m *svgMemory) Reallocate(size uint64) []byte {
	if size > m.max {
		return nil
	}
	if size > uint64(cap(m.data)) {
		next := make([]byte, size, min(m.max, max(size, 2*uint64(cap(m.data)))))
		copy(next, m.data)
		m.data = next
	}
	m.data = m.data[:size]
	return m.data
}

func (m *svgMemory) Free() {
	if cap(m.data) <= 32<<20 {
		clear(m.data)
		m.data = m.data[:0]
		svgBuffers.Put(m)
	}
}

// wasmCodec is one bundled WebAssembly module. Only code is shared: each
// drawing owns its instance, tree, fonts and temporary surfaces, including
// those created by patterns, filters and nested images.
type wasmCodec struct {
	once   sync.Once
	gz     []byte
	engine svgEngine
	err    error
}

var (
	svgCompiler = wasmCodec{gz: svgCodec}
	// codecCacheDir is the private compilation cache that WarmSVG received.
	// Later engines, such as the Mermaid engine, compile into the same one.
	codecCacheDir struct {
		sync.Mutex
		dir string
	}
)

// WarmSVG prepares the bundled renderer off the UI thread. A cache directory
// must be private to the shell account: it contains native code, not pictures.
// Empty means memory only. An unavailable cache cannot disable SVG support.
func WarmSVG(ctx context.Context, privateDir string) error {
	codecCacheDir.Lock()
	if codecCacheDir.dir == "" {
		codecCacheDir.dir = privateDir
	}
	codecCacheDir.Unlock()
	return svgCompiler.warm(ctx)
}

// warm compiles the module once, with the shared cache when there is one.
func (c *wasmCodec) warm(ctx context.Context) error {
	c.once.Do(func() {
		codecCacheDir.Lock()
		dir := codecCacheDir.dir
		codecCacheDir.Unlock()
		if dir != "" {
			if cache, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
				c.engine, c.err = compileEngine(ctx, c.gz, cache)
				if c.err == nil {
					return
				}
				_ = cache.Close(context.Background())
			}
		}
		c.engine, c.err = compileEngine(ctx, c.gz, nil)
	})
	return c.err
}

func compileEngine(ctx context.Context, gz []byte, cache wazero.CompilationCache) (svgEngine, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return svgEngine{}, err
	}
	defer r.Close()
	code, err := io.ReadAll(r)
	if err != nil {
		return svgEngine{}, err
	}
	const pages = (192 << 20) / (64 << 10) // 64 KiB per WebAssembly page
	config := wazero.NewRuntimeConfig().WithMemoryLimitPages(pages).WithCloseOnContextDone(true)
	if cache != nil {
		config = config.WithCompilationCache(cache)
	}
	rt := wazero.NewRuntimeWithConfig(ctx, config)
	module, err := rt.CompileModule(ctx, code)
	if err != nil {
		_ = rt.Close(ctx)
		return svgEngine{}, err
	}
	return svgEngine{rt, module}, nil
}

type svgDocument struct {
	ctx           context.Context
	cancel        context.CancelFunc
	module        api.Module
	width, height float64
	missing       []string
}

func (d *svgDocument) close() {
	d.cancel()
	_ = d.module.Close(context.Background())
}

func readSVG(ctx context.Context, data []byte, dark bool, ink color.Color, partial bool, limits svgLimits) (*svgDocument, error) {
	clean, text, missing, err := checkSVG(ctx, data, dark, ink, limits)
	if err != nil {
		return nil, err
	}
	if !partial && len(missing) != 0 {
		return nil, &SVGFeatureError{Missing: missing}
	}
	doc, err := newSVGDocument(ctx)
	if err != nil {
		return nil, err
	}
	doc.missing = missing
	if err := doc.parse(clean, text); err != nil {
		doc.close()
		return nil, err
	}
	return doc, nil
}

// newSVGDocument starts one renderer instance with its own memory and time
// budget. The caller closes it.
func newSVGDocument(ctx context.Context) (*svgDocument, error) {
	if err := svgCompiler.warm(context.Background()); err != nil {
		return nil, errors.New("cannot start the SVG renderer")
	}
	return instantiate(ctx, svgCompiler.engine, errors.New("the SVG image took too long to draw"))
}

const drawTimeout = 5 * time.Second

// instantiate starts one instance of a compiled engine. timeout is the
// cause reported when the instance runs past its budget.
func instantiate(ctx context.Context, engine svgEngine, timeout error) (*svgDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instanceCtx := experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(allocateSVGMemory))
	module, err := engine.runtime.InstantiateModule(instanceCtx, engine.code, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, errors.New("cannot open the SVG image")
	}
	// A drawing that exhausts its own budget is a cacheable failure, not a
	// cancelled request that the picture cache should immediately try again.
	work, cancel := context.WithTimeoutCause(ctx, drawTimeout, timeout)
	return &svgDocument{ctx: work, cancel: cancel, module: module}, nil
}

// call uses the fixed ABI in tools/svgcodec/src/lib.rs. Never show a guest
// trap or stack trace as part of the document.
func (d *svgDocument) call(name string, args ...uint64) (uint64, error) {
	results, err := d.module.ExportedFunction(name).Call(d.ctx, args...)
	if err != nil {
		if cause := context.Cause(d.ctx); cause != nil {
			return 0, cause
		}
		return 0, errors.New("the SVG image is too complex to draw")
	}
	if len(results) == 0 {
		return 0, nil
	}
	return results[0], nil
}

func (d *svgDocument) input(data []byte) error {
	ptr, err := d.call("input", uint64(len(data)))
	if err != nil {
		return err
	}
	if !d.module.Memory().Write(uint32(ptr), data) {
		return errors.New("cannot load the SVG image")
	}
	return nil
}

// fonts loads the bundled text fonts into the document's font database.
func (d *svgDocument) fonts(files ...[]byte) error {
	for _, font := range files {
		if err := d.input(font); err != nil {
			return err
		}
		if _, err := d.call("font"); err != nil {
			return err
		}
	}
	return nil
}

func (d *svgDocument) parse(data []byte, text bool) error {
	if text {
		if err := d.fonts(dejavusans.TTF, dejavusansbold.TTF, dejavusansoblique.TTF,
			dejavusansboldoblique.TTF, dejavusansmono.TTF, dejavuserif.TTF); err != nil {
			return err
		}
	}
	if err := d.input(data); err != nil {
		return err
	}
	return d.size()
}

// size parses the document in the input buffer and keeps its size.
func (d *svgDocument) size() error {
	size, err := d.call("parse")
	if err != nil {
		return err
	}
	d.width = float64(math.Float32frombits(uint32(size >> 32)))
	d.height = float64(math.Float32frombits(uint32(size)))
	if d.width <= 0 || d.height <= 0 || math.IsNaN(d.width+d.height) || math.IsInf(d.width+d.height, 0) {
		return errors.New("cannot read the SVG image or its size")
	}
	return nil
}

// render returns premultiplied pixels borrowed from the guest. They are
// valid only until the next guest call or close.
func (d *svgDocument) render(w, h int) (*image.RGBA, error) {
	ptr, err := d.call("render", uint64(w), uint64(h))
	if err != nil {
		return nil, err
	}
	pixels, ok := d.module.Memory().Read(uint32(ptr), uint32(w*h*4))
	if !ok {
		return nil, errors.New("cannot draw the SVG image")
	}
	return &image.RGBA{Pix: pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}, context.Cause(d.ctx)
}

func (d *svgDocument) draw(canvas *image.NRGBA, w, h int) error {
	src, err := d.render(w, h)
	if err != nil {
		return err
	}
	// tiny-skia returns premultiplied RGBA. Copy out of guest memory and
	// unpremultiply once, keeping the cell padding transparent.
	offset := image.Pt((canvas.Rect.Dx()-w)/2, (canvas.Rect.Dy()-h)/2)
	draw.Draw(canvas, src.Rect.Add(offset), src, image.Point{}, draw.Src)
	return context.Cause(d.ctx)
}
