// Package pdfdoc reads PDF files with PDFium, built for WebAssembly and run
// by wazero, so it needs no C library. It opens a document from a Source that
// reads it a part at a time, measures its pages, draws any part of a page at
// any scale, and reads each page's text with the box of every character, its
// links and the document's outline. It has no UI state.
//
// A small set of PDFium instances serves every open document. Each call
// takes a free instance, opens the document there when it is not open yet,
// and gives the instance back when it returns. Calls block, so callers run
// them on their own goroutines, never on the UI goroutine.
package pdfdoc

import (
	"context"
	"io"
	"runtime"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
)

const (
	// memoryPages bounds the memory of one PDFium instance: 1 GiB in
	// 64 KiB WebAssembly pages.
	memoryPages = (1 << 30) / (64 << 10)
	// docsPerInstance is how many documents one instance keeps open. A
	// document that it closed opens again on its next call, in a few
	// milliseconds.
	docsPerInstance = 6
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
	initOnce sync.Once
	pool     pdfium.Pool
	initErr  error

	mu        sync.Mutex
	size      int
	free      chan *instance
	created   int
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
	}
	return e.size
}

// start compiles the module once, with the cache when there is one.
func (e *engine) start() error {
	e.initOnce.Do(func() {
		cacheDir.Lock()
		dir := cacheDir.dir
		cacheDir.Unlock()
		size := e.workers()
		config := func(cache wazero.CompilationCache) webassembly.Config {
			rc := wazero.NewRuntimeConfig().WithMemoryLimitPages(memoryPages)
			if cache != nil {
				rc = rc.WithCompilationCache(cache)
			}
			// No folder mounts: PDFium reads the document only through
			// the Source. Its output never reaches the terminal.
			return webassembly.Config{MinIdle: 0, MaxIdle: size, MaxTotal: size, RuntimeConfig: rc,
				FSConfig: wazero.NewFSConfig(), Stdout: io.Discard, Stderr: io.Discard}
		}
		if dir != "" {
			if cache, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
				if e.pool, e.initErr = webassembly.Init(config(cache)); e.initErr == nil {
					return
				}
				_ = cache.Close(context.Background())
			}
		}
		e.pool, e.initErr = webassembly.Init(config(nil))
	})
	if e.initErr != nil {
		return ErrEngine
	}
	return nil
}

// acquire takes a free instance, starting one when fewer than size exist.
func (e *engine) acquire(ctx context.Context) (*instance, error) {
	if err := e.start(); err != nil {
		return nil, err
	}
	select {
	case inst := <-e.free:
		return inst, nil
	default:
	}
	e.mu.Lock()
	if e.created < e.size {
		e.created++
		e.mu.Unlock()
		api, err := e.pool.GetInstanceWithContext(ctx)
		if err != nil {
			e.mu.Lock()
			e.created--
			e.mu.Unlock()
			return nil, ErrEngine
		}
		return &instance{api: api}, nil
	}
	e.mu.Unlock()
	select {
	case inst := <-e.free:
		return inst, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// release gives an instance back. A broken instance is closed instead; the
// next acquire starts a new one.
func (e *engine) release(inst *instance, broken bool) {
	if broken {
		_ = inst.api.Kill()
		e.mu.Lock()
		e.created--
		e.mu.Unlock()
		return
	}
	e.free <- inst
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
	for {
		select {
		case inst := <-e.free:
			for _, d := range inst.docs {
				d.close(inst)
			}
			_ = inst.api.Close()
			e.mu.Lock()
			e.created--
			e.mu.Unlock()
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
		case d.doc.isClosed():
			d.close(inst)
		case d.doc == doc:
			found = d
		default:
			kept = append(kept, d)
		}
	}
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
