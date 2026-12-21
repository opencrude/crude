package pdfdoc

import (
	"context"
	"io"
	"runtime"
	"sync"
	"time"

	"crude/internal/wasmcompile"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

const (
	// memoryPages bounds the memory of one PDFium instance: 512 MiB in
	// 64 KiB WebAssembly pages.
	memoryPages = (512 << 20) / (64 << 10)
	// docsPerInstance is how many documents one instance keeps open. A
	// document that it closed opens again on its next call, in a few
	// milliseconds.
	docsPerInstance = 3
	// idleRelease is how long the instances stay after the last document
	// closes. Closing them gives their memory back.
	idleRelease = 2 * time.Minute
)

// ErrClosed is returned by calls on a closed document.
var ErrClosed error = &textError{"the document is closed", "The document is closed."}

// ErrEngine is returned when PDFium cannot start.
var ErrEngine error = &textError{"cannot start the PDF engine", "Crude cannot start its PDF reader."}

// engine owns the compiled PDFium module and its instances.
type engine struct {
	slot wasmcompile.Slot
	pool pdfium.Pool

	mu        sync.Mutex
	size      int
	free      chan *instance
	documents int
	idle      *time.Timer
}

// instance is one PDFium module instance and the documents open in it.
type instance struct {
	api  pdfium.Pdfium
	docs []*openDoc // most recently used last
}

// openDoc is a document open in one instance.
type openDoc struct {
	doc    *Document
	handle references.FPDF_DOCUMENT
	reader io.ReadSeeker
}

var (
	shared   = &engine{}
	cacheDir struct {
		sync.Mutex
		dir string
	}
)

// SetCacheDir sets the private folder where the engine keeps the native code
// that wazero compiles from PDFium, so later runs start in milliseconds. The
// folder must be private to the user: it holds code, not documents. Call it
// before the first document opens; later calls do nothing.
func SetCacheDir(dir string) {
	cacheDir.Lock()
	if cacheDir.dir == "" {
		cacheDir.dir = dir
	}
	cacheDir.Unlock()
}

// Workers returns how many calls can run at the same time: one for each
// PDFium instance. Callers that keep a queue of work start this many
// goroutines.
func Workers() int { return shared.workers() }

func (e *engine) workers() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.size == 0 {
		// Leave one processor for the UI goroutine; more than three
		// instances only add memory.
		e.size = min(3, max(1, runtime.GOMAXPROCS(0)-1))
		e.free = make(chan *instance, e.size)
		for range e.size {
			e.free <- nil
		}
	}
	return e.size
}

// Warm prepares PDFium without opening a file or allocating a document
// instance. A concurrent open joins the same compilation.
func Warm(ctx context.Context) error { return shared.start(ctx) }

func (e *engine) start(ctx context.Context) error {
	cacheDir.Lock()
	dir := cacheDir.dir
	cacheDir.Unlock()
	err := e.slot.Load(ctx, dir, func(ctx context.Context, cache wazero.CompilationCache) error {
		size := e.workers()
		rc := wasmcompile.Config(memoryPages, cache).
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
		// PDFium retains its initialization context for every worker.
		// Forward cancellation only while compiling; no request values,
		// credentials or deadlines belong to the process-wide pool.
		life, cancel := context.WithCancel(context.Background())
		stop := context.AfterFunc(ctx, cancel)
		pool, err := webassembly.Init(webassembly.Config{
			Context: experimental.WithCompilationWorkers(life, experimental.GetCompilationWorkers(ctx)),
			MinIdle: 0, MaxIdle: size, MaxTotal: size, RuntimeConfig: rc,
			FSConfig: wazero.NewFSConfig(), Stdout: io.Discard, Stderr: io.Discard,
		})
		if !stop() || err != nil {
			cancel()
			if pool != nil {
				_ = pool.Close()
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		e.pool = pool
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrEngine
	}
	return nil
}

// Each slot is either busy, ready or empty (nil). A failed creation or trap
// must wake the next waiter even when no healthy instance remains.
func (e *engine) acquire(ctx context.Context) (*instance, error) {
	if err := e.start(ctx); err != nil {
		return nil, err
	}
	select {
	case inst := <-e.free:
		if inst != nil {
			return inst, nil
		}
		api, err := e.pool.GetInstanceWithContext(ctx)
		if err != nil {
			e.free <- nil
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, ErrEngine
		}
		return &instance{api: api}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// opened counts an open document and cancels the idle release.
func (e *engine) opened() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.documents++
	if e.idle != nil {
		e.idle.Stop()
		e.idle = nil
	}
}

// closed counts a closed document. After the last one, the instances close
// when no document opens for idleRelease.
func (e *engine) closed() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.documents--
	if e.documents > 0 {
		return
	}
	if e.idle != nil {
		e.idle.Stop()
	}
	e.idle = time.AfterFunc(idleRelease, e.releaseIdle)
}

// releaseIdle closes the free instances when no document is open.
func (e *engine) releaseIdle() {
	e.mu.Lock()
	if e.documents > 0 {
		e.mu.Unlock()
		return
	}
	e.idle = nil
	e.mu.Unlock()
	for range e.size {
		select {
		case inst := <-e.free:
			if inst != nil {
				_ = inst.api.Close()
			}
			e.free <- nil
		default:
			return
		}
	}
}

// open returns doc's handle in inst, opening it there when needed. It also
// closes the handles of documents that were closed since the last call.
func (inst *instance) open(doc *Document) (*openDoc, error) {
	kept := inst.docs[:0]
	var found *openDoc
	for _, d := range inst.docs {
		switch {
		case d.doc.Snapshot == doc.Snapshot:
			d.doc = doc
			found = d
		case d.doc.isClosed():
			d.close(inst)
		default:
			kept = append(kept, d)
		}
	}
	clear(inst.docs[len(kept):])
	inst.docs = kept
	if found != nil {
		inst.docs = append(inst.docs, found)
		return found, nil
	}
	if doc.isClosed() {
		return nil, ErrClosed
	}
	if len(inst.docs) >= docsPerInstance {
		inst.docs[0].close(inst)
		inst.docs[0] = nil
		inst.docs = inst.docs[1:]
	}
	reader := io.NewSectionReader(doc.src, 0, doc.src.Size())
	req := &requests.FPDF_LoadCustomDocument{Reader: reader, Size: doc.src.Size()}
	if doc.password != "" {
		password := doc.password
		req.Password = &password
	}
	res, err := inst.api.FPDF_LoadCustomDocument(req)
	if err != nil {
		return nil, err
	}
	d := &openDoc{doc: doc, handle: res.Document, reader: reader}
	inst.docs = append(inst.docs, d)
	return d, nil
}

func (d *openDoc) close(inst *instance) {
	_, _ = inst.api.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: d.handle})
}
