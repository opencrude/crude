package imagepreview

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// typstWorker owns idle, exclusively leased compilers. The vector cache
// bounds compilation. The extra inline lane does not increase idle capacity.
// Retention expires and never creates workers or starts speculative work.
type typstWorker struct {
	mu     sync.Mutex
	idle   []*idlePart
	bytes  uint32
	closed bool
}
type idlePart struct {
	scope string
	doc   *svgDocument
	size  uint32
	timer *time.Timer
}

const typstIdleBytes = 112 << 20
const typstIdleTime = 20 * time.Second

// remove takes a compiler out of the idle set. Caller owns mu.
func (w *typstWorker) remove(i int) *svgDocument {
	p := w.idle[i]
	w.idle = slices.Delete(w.idle, i, i+1)
	w.bytes -= p.size
	p.timer.Stop()
	return p.doc
}

func (w *typstWorker) take(scope string) *svgDocument {
	w.mu.Lock()
	for i, p := range slices.Backward(w.idle) {
		if p.scope == scope {
			doc := w.remove(i)
			w.mu.Unlock()
			return doc
		}
	}
	// Do not hold an obsolete scope's idle heap alongside a cold compiler.
	var old *svgDocument
	if len(w.idle) > 0 {
		old = w.remove(0)
	}
	w.mu.Unlock()
	if old != nil {
		_ = old.module.Close(context.Background())
	}
	return nil
}

func (w *typstWorker) keep(scope string, doc *svgDocument) bool {
	size := doc.module.Memory().Size()
	if size > typstIdleBytes {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || len(w.idle) >= cacheWorkers || size > typstIdleBytes-w.bytes {
		return false
	}
	doc.cancel()
	doc.cancel = nil
	doc.ctx = nil
	p := &idlePart{scope: scope, doc: doc, size: size}
	w.bytes += size
	w.idle = append(w.idle, p)
	p.timer = time.AfterFunc(typstIdleTime, func() {
		w.mu.Lock()
		i := slices.Index(w.idle, p)
		if i < 0 {
			w.mu.Unlock()
			return
		}
		w.remove(i)
		w.mu.Unlock()
		_ = doc.module.Close(context.Background())
	})
	return true
}

func (w *typstWorker) close() {
	w.mu.Lock()
	w.closed = true
	retired := w.idle
	w.idle = nil
	w.bytes = 0
	w.mu.Unlock()
	for _, p := range retired {
		p.timer.Stop()
		_ = p.doc.module.Close(context.Background())
	}
}

func (s *Sources) partCompiler(ctx context.Context, scope string) (*svgDocument, error) {
	timeout := errors.New("the Typst part took too long to draw")
	if s != nil && scope != "" {
		if doc := s.worker.take(scope); doc != nil {
			doc.ctx, doc.cancel = context.WithTimeoutCause(ctx, drawTimeout, timeout)
			if _, err := doc.call("begin_part"); err != nil {
				doc.close()
				return nil, err
			}
			return doc, nil
		}
	}
	return instantiate(ctx, typstCompiler.engine, timeout)
}
