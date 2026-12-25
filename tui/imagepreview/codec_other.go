//go:build !js

package imagepreview

import (
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"crude/internal/buildinfo"
	"crude/internal/wasmcompile"

	"github.com/go-fonts/dejavu/dejavusans"
	"github.com/go-fonts/dejavu/dejavusansbold"
	"github.com/go-fonts/dejavu/dejavusansboldoblique"
	"github.com/go-fonts/dejavu/dejavusansmono"
	"github.com/go-fonts/dejavu/dejavusansoblique"
	"github.com/go-fonts/dejavu/dejavuserif"
	"github.com/gofrs/flock"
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
	slot   wasmcompile.Slot
	gz     []byte
	engine svgEngine
}

// Built from tools/mermaidcodec with no host imports, like the SVG engine.
//
//go:embed mermaidcodec.wasm.gz
var mermaidCodec []byte

// Built from tools/typstcodec with no host imports, like the SVG engine. The
// Typst compiler and its default fonts are inside. Only the host can supply
// virtual files, through the bounded import protocol in typst_imports.go.
//
//go:embed typstcodec.wasm.gz
var typstCodec []byte

//go:embed typstpackages/*.tar.gz
var bundledTypstPackages embed.FS

var (
	svgCompiler     = wasmCodec{gz: svgCodec}
	mermaidCompiler = wasmCodec{gz: mermaidCodec}
	typstCompiler   = wasmCodec{gz: typstCodec}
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

// PrimeCodecs fills the private machine-code cache for the large optional
// renderers. No guest runs. Only a codec requested while compiling stays
// in the shell's working set.
func PrimeCodecs(ctx context.Context, privateDir string) {
	if privateDir == "" || ctx.Err() != nil {
		return
	}
	// This hint skips speculative work only. A real request always goes
	// through wazero's module, platform, version and CPU cache checks.
	hint := filepath.Join(privateDir, "prepared-"+buildinfo.ProtocolBuild)
	if _, err := os.Lstat(hint); !os.IsNotExist(err) {
		return
	}
	// An update can restart many windows at once. Never queue another
	// speculative build behind a different process or delay a real open.
	lock := flock.New(filepath.Join(privateDir, "prepare.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		return
	}
	defer func() { _ = lock.Unlock() }()
	if _, err := os.Lstat(hint); !os.IsNotExist(err) {
		return
	}
	for _, c := range []*wasmCodec{&typstCompiler, &mermaidCompiler} {
		err := c.slot.Prime(ctx, privateDir, c.build, func() error {
			rt := c.engine.runtime
			c.engine = svgEngine{}
			return rt.Close(context.Background())
		})
		if err != nil {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	if f, err := os.OpenFile(hint, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		_ = f.Close()
	}
}

// warm compiles the module once, with the shared cache when there is one.
func (c *wasmCodec) warm(ctx context.Context) error {
	codecCacheDir.Lock()
	dir := codecCacheDir.dir
	codecCacheDir.Unlock()
	return c.slot.Load(ctx, dir, c.build)
}

func (c *wasmCodec) build(ctx context.Context, cache wazero.CompilationCache) error {
	engine, err := compileEngine(ctx, c.gz, cache)
	if err == nil {
		c.engine = engine
	}
	return err
}

func compileEngine(ctx context.Context, gz []byte, cache wazero.CompilationCache) (svgEngine, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return svgEngine{}, err
	}
	defer r.Close()
	// These are single, embedded gzip members. Size the buffer once,
	// then read through EOF to verify the trailer and reject a mismatch.
	size := binary.LittleEndian.Uint32(gz[len(gz)-4:])
	if size == 0 || size > 64<<20 {
		return svgEngine{}, errors.New("invalid renderer size")
	}
	code := make([]byte, int(size)+1)
	if n, err := io.ReadFull(r, code); n != int(size) || err != io.ErrUnexpectedEOF {
		return svgEngine{}, errors.New("invalid renderer data")
	}
	code = code[:size]
	const pages = (192 << 20) / (64 << 10) // 64 KiB per WebAssembly page
	config := wasmcompile.Config(pages, cache)
	rt := wazero.NewRuntimeWithConfig(ctx, config)
	module, err := rt.CompileModule(ctx, code)
	if err != nil {
		_ = rt.Close(ctx)
		return svgEngine{}, err
	}
	return svgEngine{rt, module}, nil
}

// instantiate starts one instance of a compiled engine. timeout is the
// cause reported when the instance runs past its budget.
func (c *wasmCodec) instantiate(ctx context.Context, timeout error) (*svgDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instanceCtx := experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(allocateSVGMemory))
	module, err := c.engine.runtime.InstantiateModule(instanceCtx, c.engine.code, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, errors.New("cannot open the SVG image")
	}
	// A drawing that exhausts its own budget is a cacheable failure, not a
	// cancelled request that the picture cache should immediately try again.
	work, cancel := context.WithTimeoutCause(ctx, drawTimeout, timeout)
	return &svgDocument{ctx: work, cancel: cancel, module: &localGuest{module: module}}, nil
}

// localGuest runs a renderer in this process.
type localGuest struct {
	module api.Module
	// ExportedFunction allocates a call engine and its own Wasm stack. A
	// document has one exclusive worker; never share these across modules.
	exports map[string]api.Function
}

func (g *localGuest) call(ctx context.Context, name string, args ...uint64) (uint64, error) {
	fn := g.exports[name]
	if fn == nil {
		fn = g.module.ExportedFunction(name)
		if fn == nil {
			return 0, errNoExport
		}
		if g.exports == nil {
			g.exports = make(map[string]api.Function)
		}
		g.exports[name] = fn
	}
	results, err := fn.Call(ctx, args...)
	if err != nil || len(results) == 0 {
		return 0, err
	}
	return results[0], nil
}

func (g *localGuest) read(ptr, n uint32) ([]byte, bool)  { return g.module.Memory().Read(ptr, n) }
func (g *localGuest) write(ptr uint32, data []byte) bool { return g.module.Memory().Write(ptr, data) }
func (g *localGuest) size() uint32                       { return g.module.Memory().Size() }
func (g *localGuest) close()                             { _ = g.module.Close(context.Background()) }

func (g *localGuest) font(d *svgDocument, file font) error {
	if err := d.input(file.data); err != nil {
		return err
	}
	_, err := d.call("font")
	return err
}

var (
	sansFont            = font{"DejaVuSans.ttf", dejavusans.TTF}
	sansBoldFont        = font{"DejaVuSans-Bold.ttf", dejavusansbold.TTF}
	sansObliqueFont     = font{"DejaVuSans-Oblique.ttf", dejavusansoblique.TTF}
	sansBoldObliqueFont = font{"DejaVuSans-BoldOblique.ttf", dejavusansboldoblique.TTF}
	monoFont            = font{"DejaVuSansMono.ttf", dejavusansmono.TTF}
	serifFont           = font{"DejaVuSerif.ttf", dejavuserif.TTF}
)

// hasBundledPackage reports a Typst package that comes with Crude.
func hasBundledPackage(archive string) bool {
	_, err := fs.Stat(bundledTypstPackages, "typstpackages/"+archive)
	return err == nil
}

func bundledPackage(_ context.Context, archive string) ([]byte, error) {
	return bundledTypstPackages.ReadFile("typstpackages/" + archive)
}

// RendererFile is a part of the renderers that a browser shell loads when it
// first draws with it.
type RendererFile struct {
	Name string
	Data []byte
	// Gzipped data is served as it is, under its name without the suffix.
	Gzipped bool
}

// RendererFiles lists the renderers, their fonts and the bundled Typst
// packages for the page that serves a browser shell.
func RendererFiles() []RendererFile {
	files := []RendererFile{{"svg.wasm", svgCodec, true}, {"mermaid.wasm", mermaidCodec, true}, {"typst.wasm", typstCodec, true}}
	for _, f := range []font{sansFont, sansBoldFont, sansObliqueFont, sansBoldObliqueFont, monoFont, serifFont} {
		files = append(files, RendererFile{Name: f.file, Data: f.data})
	}
	packages, err := bundledTypstPackages.ReadDir("typstpackages")
	if err != nil {
		panic(err) // the embedded folder always exists
	}
	for _, entry := range packages {
		data, err := bundledTypstPackages.ReadFile("typstpackages/" + entry.Name())
		if err != nil {
			panic(err)
		}
		files = append(files, RendererFile{Name: entry.Name(), Data: data})
	}
	return files
}
