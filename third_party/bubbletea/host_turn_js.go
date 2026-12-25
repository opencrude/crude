package tea

import (
	"sync"
	"syscall/js"
	"time"
)

// hostTurnEvery is how long the event loop works before the browser gets a
// turn.
const hostTurnEvery = 8 * time.Millisecond

var hostTurn struct {
	once sync.Once
	port js.Value
	done chan struct{}
	last time.Time
}

// giveHostTurn lets the browser handle what waits: keys, fingers and data of the
// network. Go has one thread there and gives it back only when no goroutine can
// run. An animation whose frame takes longer than its tick always has one that
// can, so without this the browser would never get a turn again.
func giveHostTurn() {
	t := &hostTurn
	t.once.Do(func() {
		t.done = make(chan struct{}, 1)
		channel := js.Global().Get("MessageChannel").New()
		channel.Get("port1").Set("onmessage", js.FuncOf(func(js.Value, []js.Value) any {
			t.done <- struct{}{}
			return nil
		}))
		t.port = channel.Get("port2")
	})
	if time.Since(t.last) < hostTurnEvery {
		return
	}
	t.port.Call("postMessage", 0)
	<-t.done
	t.last = time.Now()
}
