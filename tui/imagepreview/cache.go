package imagepreview

import (
	"container/list"
	"context"
	"errors"
	"sync"
)

// cacheEntries bounds the number of images and failures a cache remembers.
const cacheEntries = 512

// cacheWorkers bounds simultaneous preparations in each cache.
const cacheWorkers = 2

// cacheQueued bounds requests waiting for an asynchronous worker.
const cacheQueued = 64

// Cache keeps prepared images that text shows, keyed by the caller: the
// image's identity and how it is fitted. It bounds the memory of finished
// images, prepares at most two images at a time, prepares each key once
// however many callers ask, and remembers failures so a document does not
// retry them on every rendering. It is safe for concurrent use.
type Cache[V any] struct {
	mu      sync.Mutex
	limit   int64
	size    func(V) int64
	bytes   int64
	entries map[string]*cacheEntry[V]
	order   list.List // finished entries, most recently used first
	lane    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	queued  int
}

type cacheEntry[V any] struct {
	key    string
	done   chan struct{}
	value  V
	err    error
	bytes  int64
	elem   *list.Element
	notify func()
	async  bool
}

// NewCache returns a cache that keeps at most limit bytes of finished
// images; size reports the bytes one image keeps.
func NewCache[V any](limit int64, size func(V) int64) *Cache[V] {
	ctx, cancel := context.WithCancel(context.Background())
	return &Cache[V]{limit: limit, size: size, entries: make(map[string]*cacheEntry[V]), lane: make(chan struct{}, cacheWorkers), ctx: ctx, cancel: cancel}
}

// Lookup returns a finished image or failure without waiting. ok is false
// while the image is missing or still being prepared.
func (c *Cache[V]) Lookup(key string) (value V, ok bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil || e.elem == nil {
		return value, false, nil
	}
	c.order.MoveToFront(e.elem)
	return e.value, true, e.err
}

// Load returns the image for key. It prepares the image on the calling
// goroutine when nobody did yet, and otherwise waits for the caller that is
// preparing it. A cancelled preparation is not remembered.
func (c *Cache[V]) Load(ctx context.Context, key string, prepare func(context.Context) (V, error)) (V, error) {
	var zero V
	for {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		c.mu.Lock()
		if c.ctx.Err() != nil {
			c.mu.Unlock()
			return zero, c.ctx.Err()
		}
		e := c.entries[key]
		if e == nil {
			e = &cacheEntry[V]{key: key, done: make(chan struct{})}
			c.entries[key] = e
			c.mu.Unlock()
			return c.run(ctx, e, prepare)
		}
		if e.elem != nil {
			c.order.MoveToFront(e.elem)
		}
		c.mu.Unlock()
		select {
		case <-e.done:
		case <-ctx.Done():
			return zero, ctx.Err()
		}
		if !cancelled(e.err) {
			return e.value, e.err
		}
		// Another caller gave up; prepare it for this one.
	}
}

// Start prepares key on a worker unless it is finished or already being
// prepared, and calls done once per key on a worker when it finishes. The
// consumer retries requests after a notification if the queue was full.
// A finished image needs no notification; Lookup returns it.
func (c *Cache[V]) Start(key string, prepare func(context.Context) (V, error), done func()) {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	if e := c.entries[key]; e != nil {
		if e.elem == nil && e.notify == nil {
			e.notify = done
		}
		c.mu.Unlock()
		return
	}
	// Existing preparations will notify the owner, which can ask again
	// for any image that did not fit in the queue.
	if c.queued >= cacheQueued {
		c.mu.Unlock()
		return
	}
	e := &cacheEntry[V]{key: key, done: make(chan struct{}), notify: done, async: true}
	c.queued++
	c.entries[key] = e
	c.mu.Unlock()
	go func() { _, _ = c.run(c.ctx, e, prepare) }()
}

// Close stops preparations and forgets every image. Later calls prepare
// nothing.
func (c *Cache[V]) Close() {
	c.cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, e := range c.entries {
		if e.elem != nil {
			delete(c.entries, key)
		}
	}
	c.order.Init()
	c.bytes = 0
}

func (c *Cache[V]) run(ctx context.Context, e *cacheEntry[V], prepare func(context.Context) (V, error)) (V, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	var value V
	var err error
	select {
	case c.lane <- struct{}{}:
		value, err = prepare(ctx)
		<-c.lane
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	case <-ctx.Done():
		err = ctx.Err()
	}
	c.finish(e, value, err)
	return value, err
}

func (c *Cache[V]) finish(e *cacheEntry[V], value V, err error) {
	c.mu.Lock()
	e.value, e.err = value, err
	notify := e.notify
	e.notify = nil
	if e.async {
		c.queued--
	}
	if cancelled(err) || c.ctx.Err() != nil {
		if c.entries[e.key] == e {
			delete(c.entries, e.key)
		}
	} else {
		if err == nil && c.size != nil {
			e.bytes = c.size(value)
		}
		// A synchronous caller can consume a result that is too large to
		// retain. An asynchronous caller must be able to pick it up via
		// Lookup, or a redraw would start the same job forever.
		if !e.async && e.bytes > c.limit {
			delete(c.entries, e.key)
		} else {
			e.elem = c.order.PushFront(e)
			c.bytes += e.bytes
			for c.order.Len() > 1 && (c.bytes > c.limit || c.order.Len() > cacheEntries) {
				old := c.order.Remove(c.order.Back()).(*cacheEntry[V])
				delete(c.entries, old.key)
				c.bytes -= old.bytes
			}
		}
	}
	close(e.done)
	c.mu.Unlock()
	if notify != nil && c.ctx.Err() == nil {
		notify()
	}
}

func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// Forget drops a finished key. A preparation in progress still owns its key.
func (c *Cache[V]) Forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil && e.elem != nil {
		c.order.Remove(e.elem)
		delete(c.entries, key)
		c.bytes -= e.bytes
	}
}
