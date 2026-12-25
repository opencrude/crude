// Package webhelper calls the helper workers of a shell that runs in a
// browser (app/internal/webpage/static/helper-worker.js). A helper does the
// work that would hold the shell's only thread.
package webhelper

import (
	"context"
	"errors"
	"sync"
	"syscall/js"
)

// ErrStopped reports a helper that ended before it answered.
var ErrStopped = errors.New("the helper stopped")

// Helper is one worker. It starts with its first call, and Stop ends it with
// everything it holds; the next call starts a new one.
type Helper struct {
	mu      sync.Mutex
	worker  js.Value
	message js.Func
	failure js.Func
	ticket  int
	waiting map[int]chan answer
}

type answer struct {
	value js.Value
	err   error
}

func (h *Helper) start() {
	if h.waiting != nil {
		return
	}
	h.waiting = make(map[int]chan answer)
	h.worker = js.Global().Get("Worker").New("helper-worker.js")
	h.message = js.FuncOf(func(_ js.Value, args []js.Value) any {
		data := args[0].Get("data")
		a := answer{value: data.Index(2)}
		if text := data.Index(1); text.Type() == js.TypeString {
			a.err = errors.New(text.String())
		}
		h.mu.Lock()
		reply := h.waiting[data.Index(0).Int()]
		delete(h.waiting, data.Index(0).Int())
		h.mu.Unlock()
		if reply != nil {
			reply <- a
		}
		return nil
	})
	h.failure = js.FuncOf(func(js.Value, []js.Value) any {
		h.Stop()
		return nil
	})
	h.worker.Set("onmessage", h.message)
	h.worker.Set("onerror", h.failure)
}

// Call runs one operation of the helper. A call that outlives ctx stops the
// helper, because a renderer cannot be interrupted another way.
func (h *Helper) Call(ctx context.Context, name string, args ...any) (js.Value, error) {
	if err := ctx.Err(); err != nil {
		return js.Undefined(), err
	}
	h.mu.Lock()
	h.start()
	h.ticket++
	ticket, reply := h.ticket, make(chan answer, 1)
	h.waiting[ticket] = reply
	h.worker.Call("postMessage", []any{ticket, name, args})
	h.mu.Unlock()
	select {
	case a := <-reply:
		return a.value, a.err
	case <-ctx.Done():
		h.Stop()
		return js.Undefined(), ctx.Err()
	}
}

// Stop ends the worker. Calls that wait get ErrStopped.
func (h *Helper) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiting == nil {
		return
	}
	h.worker.Call("terminate")
	h.message.Release()
	h.failure.Release()
	for _, reply := range h.waiting {
		reply <- answer{err: ErrStopped}
	}
	h.waiting = nil
}

// Bytes copies data into the page's memory for a call.
func Bytes(data []byte) js.Value {
	array := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(array, data)
	return array
}

// Copy reads the bytes that a call returned.
func Copy(value js.Value) []byte {
	data := make([]byte, value.Get("length").Int())
	js.CopyBytesToGo(data, value)
	return data
}
