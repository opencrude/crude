package filewatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"

	"crude/core/coreprotocol"
	"crude/internal/retry"
)

// directoryScope observes only the folders that a shell shows (Listings),
// including collapsed rows, until the shell detaches. On Windows the root
// already covers the tree; select listed folders without opening descendants.
type directoryScope struct {
	root     watchRoot
	listings *Listings
	requests chan directoryInterest
	prune    chan struct{}
	promoted chan struct{}
	done     <-chan struct{}
}

type directoryInterest struct {
	path  string
	reply chan error
}

// observe runs on the directory read worker. Install the watch before the
// listing so an outside edit cannot fall between the read and observation.
func (s *directoryScope) observe(ctx context.Context, path string) error {
	req := directoryInterest{path, make(chan error, 1)}
	select {
	case <-s.promoted:
		return s.root.check()
	case <-s.done:
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	case s.requests <- req:
	}
	select {
	case <-s.done:
		return context.Canceled
	case <-ctx.Done():
		return ctx.Err()
	case err := <-req.reply:
		return err
	}
}

// Keep the loaded listings live until the recursive observer has installed
// its watches on every readable directory. Resync once at the handoff.
func (f Feed) startScope(pin watchRoot, promotion Promotion) (*Watch, error) {
	root, publish := pin.path, f.Publish
	native, err := f.newNativeWatcher(pin)
	if err != nil {
		return nil, err
	}
	err = native.Add(root)
	if err == nil {
		err = pin.check()
	}
	if err != nil {
		_ = native.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &Watch{cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}), notifyDone: make(chan struct{})}
	close(w.notifyDone)
	s := &directoryScope{root: pin, listings: f.Listings, requests: make(chan directoryInterest), prune: make(chan struct{}, 1), promoted: make(chan struct{}), done: w.done}
	w.scope = s
	go func() {
		defer close(w.done)
		var whole *Watch
		defer func() {
			if native != nil && (!nativeSubtree || whole == nil) {
				_ = native.Close()
			}
		}()
		close(w.ready)
		paths := map[string]bool{PathKey(root): true}
		analysis, query := promotion.Analysis, promotion.Demand
		defer func() { cancel(); whole.Close() }()
		// Coverage reports are synchronous with the walk. The worker cannot
		// send ordinary changes before the scope has finished the handoff.
		reports := make(chan Coverage)
		ack := make(chan struct{})
		var usable bool
		events, watchErrors := notifications(native.Events, native.Errors)
		requests, prune := s.requests, s.prune
		var retryAt <-chan time.Time
		var timer *time.Timer
		var attempts int
		defer func() {
			if timer != nil {
				timer.Stop()
			}
		}()
		candidate := f
		candidate.Coverage = func(c Coverage) {
			select {
			case reports <- c:
			case <-ctx.Done():
				return
			}
			select {
			case <-ack:
			case <-ctx.Done():
			}
		}
		lost := func() { f.Coverage(Coverage{RootLost: true}); publish(coreprotocol.FileChange{Resync: true}) }
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-reports:
				if c.RootLost {
					lost()
					return
				}
				// The recursive worker waits for this acknowledgement before
				// reading reports. A native subtree transfers even on a gap:
				// its new owner is responsible for repairing the same source.
				if native != nil && (c.Usable || nativeSubtree) {
					if !nativeSubtree {
						_ = native.Close()
					}
					if err := pin.check(); err != nil {
						lost()
						return
					}
					native = nil
					events, watchErrors = nil, nil
					requests, prune = nil, nil
					close(s.promoted)
					publish(coreprotocol.FileChange{Resync: true})
				}
				usable = c.Usable
				f.Coverage(c)
				if usable && query == nil && promotion.OnDemandReady != nil {
					promotion.OnDemandReady()
				}
				select {
				case ack <- struct{}{}:
				case <-ctx.Done():
					return
				}
			case req := <-requests:
				if err := pin.check(); err != nil {
					req.reply <- err
					continue
				}
				// A folder can have a watch of an earlier folder with the same
				// name. Adding again is free when it is the same folder.
				if err := native.Add(req.path); err != nil {
					req.reply <- err
					continue
				}
				paths[PathKey(req.path)] = true
				req.reply <- nil
			case <-prune:
				for path := range paths {
					if path != PathKey(root) && !s.listings.Wanted(path) {
						_ = native.Remove(path)
						delete(paths, path)
					}
				}
			case evt, ok := <-events:
				if !ok {
					return
				}
				path := filepath.Clean(evt.Name)
				if nativeSubtree && !paths[PathKey(filepath.Dir(path))] && !paths[PathKey(path)] {
					continue
				}
				removed := evt.Has(fsnotify.Remove) || evt.Has(fsnotify.Rename)
				if removed {
					if PathKey(path) == PathKey(root) {
						lost()
						return
					}
					delete(paths, PathKey(path))
					_ = native.Remove(path) // a folder that takes the name gets its own watch
				}
				if skipPath(root, path) {
					continue
				}
				rel, _ := filepath.Rel(root, path)
				git := isGit(rel)
				publish(coreprotocol.FileChange{Path: path, Removed: removed, Created: evt.Has(fsnotify.Create), Git: git})
			case _, ok := <-watchErrors:
				if !ok {
					return
				}
				publish(coreprotocol.FileChange{Resync: true})
			case <-retryAt:
				retryAt = nil
				goto promote
			case <-analysis:
				analysis = nil
				goto promote
			case <-query:
				query = nil
				if usable && promotion.OnDemandReady != nil {
					if err := pin.check(); err != nil {
						lost()
						return
					}
					promotion.OnDemandReady()
				}
				goto promote
			}
			continue
		promote:
			if whole != nil || retryAt != nil {
				continue
			}
			var source *nativeWatcher
			if nativeSubtree {
				source = native // transfer close ownership; keep reading until the report
			}
			whole, err = candidate.startRecursive(pin, source)
			if err != nil {
				if os.IsNotExist(err) || errors.Is(err, errWatchRootChanged) {
					lost()
					return
				}
				attempts++
				if timer != nil {
					timer.Stop()
				}
				timer = time.NewTimer(retry.Exponential(attempts, 250*time.Millisecond, 30*time.Second))
				retryAt = timer.C
				publish(coreprotocol.FileChange{Resync: true})
				continue
			}
		}
	}()
	return w, nil
}

// Scoped reports whether directory reads must register observation before a listing.
func (w *Watch) Scoped() bool { return w != nil && w.scope != nil }

// Prune releases the watches of folders that no shell shows any longer.
func (w *Watch) Prune() {
	if w.Scoped() {
		select {
		case w.scope.prune <- struct{}{}:
		default:
		}
	}
}

// Observe installs the watch of one folder that a shell is about to read. The
// caller validates the path. A watch of the whole project needs none.
func (w *Watch) Observe(ctx context.Context, path string) error {
	if !w.Scoped() {
		return nil
	}
	return w.scope.observe(ctx, path)
}
