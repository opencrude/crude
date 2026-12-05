package configfile

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const watchDebounce = 150 * time.Millisecond

// Watch reports settled writes on the exact file path. Stop is idempotent and
// joins any callback already admitted to the watcher worker.
func Watch(path string, changed func()) (stop func(), err error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := watcher.Add(dir); err != nil {
		_ = watcher.Close()
		return nil, err
	}

	done := make(chan struct{})
	joined := make(chan struct{})
	var stopOnce sync.Once
	go func() {
		defer close(joined)
		defer func() { _ = watcher.Close() }()
		base := filepath.Base(path)
		var debounce *time.Timer
		var debounceC <-chan time.Time

		stopDebounce := func() {
			if debounce == nil {
				return
			}
			if !debounce.Stop() {
				select {
				case <-debounce.C:
				default:
				}
			}
			debounce = nil
			debounceC = nil
		}

		scheduleReload := func() {
			stopDebounce()
			debounce = time.NewTimer(watchDebounce)
			debounceC = debounce.C
		}

		emitReload := func() {
			select {
			case <-done:
				return
			default:
			}
			if changed != nil {
				changed()
			}
		}

		for {
			select {
			case <-done:
				stopDebounce()
				return
			case event, ok := <-watcher.Events:
				if !ok {
					stopDebounce()
					return
				}
				if filepath.Base(event.Name) != base {
					continue
				}
				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
					continue
				}
				scheduleReload()
			case <-debounceC:
				debounce = nil
				debounceC = nil
				emitReload()
			case _, ok := <-watcher.Errors:
				if !ok {
					stopDebounce()
					return
				}
			}
		}
	}()

	return func() {
		stopOnce.Do(func() { close(done) })
		<-joined
	}, nil
}
