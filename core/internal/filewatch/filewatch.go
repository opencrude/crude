// Package filewatch observes workspace folders and reports coverage and changes.
package filewatch

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"crude/core/coreprotocol"
	"crude/internal/retry"
)

const queueSize = 1024

// subtreeLimit bounds what a new directory may already hold when its
// watch is added. Up to this many entries become ordinary create events; a
// larger subtree (an unpacked archive, a package install) is a gap and the
// producers reindex instead.
const subtreeLimit = queueSize / 2

// Every loss of events makes the watch and all its readers read the project
// again. The first loss is repaired at once. While events keep getting lost,
// repairs wait lostRest times the last one, within these limits.
const (
	lostRest    = 10
	lostLeast   = time.Second
	lostLongest = 30 * time.Second
)

type watchNotification struct {
	path string
	kind int
}

// Watch is retained once per workspace, independently of shell count.
// Its ordered notification queue is independent of actor and shell delivery.
type Watch struct {
	anchor                  *os.File
	scope                   *directoryScope
	cancel                  context.CancelFunc
	done, ready, notifyDone chan struct{}
	once                    sync.Once
}

// Change is one ordered project file event. Kind is the LSP change type:
// 1 created, 2 changed, 3 deleted.
type Change struct {
	Path string
	Kind int
}

// Feed separates shell publication from ordered project notifications.
// Coverage is required. Scoped observation also requires Publish.
type Feed struct {
	Publish func(coreprotocol.FileChange)
	// Listings hears of each publication before the shells do, and asks for
	// recovery when the system lost one. It names the folders that a shell
	// shows. Nil leaves both out.
	Listings *Listings
	// Documents attaches to a native subtree watch before project filtering.
	// Its sink only queues reports; the zero event signals a native gap.
	Documents func(root string) func(fsnotify.Event)
	// Notify receives every event already queued for one watch generation
	// at once, in order. Nothing waits for more events: a burst arrives in
	// a few large batches because the queue fills while Notify works. Notify
	// stops at the first event after its context ends.
	Notify func(context.Context, []Change)
	// Observe records the source-version change before ordered delivery.
	// It must only invalidate retained evidence; it does not read or send files.
	Observe  func(context.Context, string) [2]string
	Coverage func(Coverage)
}

// Promotion describes when a listing-only watch must cover the whole tree.
// OnDemandReady runs when Demand has arrived and readable coverage is ready.
type Promotion struct {
	Analysis, Demand <-chan struct{}
	OnDemandReady    func()
}

// Start pins the folder and starts either a recursive watch (nil promotion)
// or a listing-only watch that promotes on demand.
func (f Feed) Start(path string, promotion *Promotion) (*Watch, error) {
	f.Coverage(Coverage{})
	if publish := f.Publish; publish != nil {
		f.Publish = func(change coreprotocol.FileChange) {
			if change.Resync {
				f.Listings.ToldAll()
			} else {
				change.Path = f.Listings.Told(change.Path)
			}
			publish(change)
		}
	}
	root, err := pinWatchRoot(path)
	if err != nil {
		return nil, err
	}
	var w *Watch
	if promotion != nil {
		w, err = f.startScope(root, *promotion)
	} else {
		w, err = f.startRecursive(root, nil)
	}
	if err != nil {
		_ = root.handle.Close()
		return nil, err
	}
	w.anchor = root.handle
	return w, nil
}

// The scope and its replacement share the same pinned root. Coverage is
// reported before the worker accepts ordinary native events.
func (f Feed) startRecursive(pin watchRoot, watcher *nativeWatcher) (*Watch, error) {
	root, publish, notify := pin.path, f.Publish, f.Notify
	if err := pin.check(); err != nil {
		return nil, err
	}
	var err error
	if watcher == nil {
		watcher, err = f.newNativeWatcher(pin)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &Watch{cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}), notifyDone: make(chan struct{})}
	type queuedNotification struct {
		watchNotification
		ctx context.Context
	}
	queue := make(chan queuedNotification, queueSize)
	go func() {
		defer close(w.notifyDone)
		var held *queuedNotification
		for {
			var first queuedNotification
			if held != nil {
				first, held = *held, nil
			} else {
				select {
				case <-ctx.Done():
					return
				case first = <-queue:
				}
			}
			if ctx.Err() != nil {
				return
			}
			batch := []Change{{first.path, first.kind}}
		drain:
			for len(batch) < queueSize {
				select {
				case item := <-queue:
					if item.ctx != first.ctx {
						held = &item
						break drain
					}
					batch = append(batch, Change{item.path, item.kind})
				default:
					break drain
				}
			}
			if notify != nil {
				notify(first.ctx, batch)
			}
		}
	}()
	go func() {
		defer close(w.done)
		defer cancel()
		defer func() {
			if watcher != nil {
				_ = watcher.Close()
			}
		}()
		generation, cancelGeneration := context.WithCancel(ctx)
		defer func() { cancelGeneration() }()
		admissionFailed := false
		excluded := make(map[string]bool)
		rootLost := false
		admittedOnce := false
		events, watchErrors := notifications(watcher.Events, watcher.Errors)
		var recoveryTimer *time.Timer
		var recoverAt <-chan time.Time
		recoveryAttempt := 0
		defer func() {
			if recoveryTimer != nil {
				recoveryTimer.Stop()
			}
		}()
		scheduleRecovery := func() {
			if rootLost || ctx.Err() != nil || recoverAt != nil {
				return
			}
			recoveryAttempt++
			recoveryTimer = time.NewTimer(retry.Exponential(recoveryAttempt, 250*time.Millisecond, 30*time.Second))
			recoverAt = recoveryTimer.C
		}
		gap := func() {
			// Cancellation is visible under the manager lock before a new
			// producer can be admitted, including callbacks already dequeued.
			cancelGeneration()
			f.Coverage(Coverage{})
			generation, cancelGeneration = context.WithCancel(ctx)
			// The producer must reindex instead of consuming a partial queue.
			for len(queue) > 0 {
				select {
				case <-queue:
				default:
				}
			}
			if ctx.Err() == nil && publish != nil {
				publish(coreprotocol.FileChange{Resync: true})
			}
		}
		recoverObservation := func() {
			if err := pin.check(); err != nil {
				admissionFailed = true
				rootLost = rootLost || os.IsNotExist(err) || errors.Is(err, errWatchRootChanged)
			}
			if rootLost {
				cancelGeneration()
				f.Coverage(Coverage{RootLost: true})
				return
			}
			if admissionFailed {
				scheduleRecovery()
				return
			}
			var sample string
			for path := range excluded {
				if sample == "" || path < sample {
					sample = path
				}
			}
			if sample != "" {
				scheduleRecovery()
			} else {
				recoveryAttempt = 0
			}
			if ctx.Err() == nil {
				f.Coverage(Coverage{Usable: true, Excluded: sample})
				admittedOnce = true
			}
		}
		dirs := make(map[string]bool)
		// add watches path and every directory below it. With found, it also
		// lists what the subtree already holds: entries created before their
		// directory had a watch produced no event, so they become create
		// events. complete is false when the subtree exceeds the bound.
		add := func(path string, found *[]watchNotification) (admitted, complete bool) {
			// A denied descendant is one missing branch, not a failed walk.
			// An entry that vanished before admission has nothing to watch.
			skipError := func(path string, entry fs.DirEntry, err error) error {
				if path == root {
					return err
				}
				err = watchEntryError(path, err)
				if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if errors.Is(err, fs.ErrPermission) {
					excluded[path] = true
				}
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			complete = true
			err := walk(path, func(entryPath string, entry fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					return skipError(entryPath, entry, err)
				}
				if entryPath == root && !entry.IsDir() {
					return errWatchRootChanged
				}
				if skipPath(root, entryPath) {
					if entry.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if found != nil && entryPath != path {
					if len(*found) >= subtreeLimit {
						complete = false
					} else {
						*found = append(*found, watchNotification{entryPath, 1})
					}
				}
				if !entry.IsDir() {
					return nil
				}
				if err := watcher.Add(entryPath); err != nil {
					return skipError(entryPath, entry, err)
				}
				dirs[PathKey(entryPath)] = true
				return nil
			})
			return err == nil, complete
		}
		// lost repairs the watch after lost events: every producer reads the
		// project again. With folders, some can have no watch yet. Losses that
		// come before the repair join it.
		var repairAt <-chan time.Time
		var repairTimer *time.Timer
		var rested time.Time // no repair before
		addFolders := false
		defer func() {
			if repairTimer != nil {
				repairTimer.Stop()
			}
		}()
		repair := func() {
			repairAt = nil
			began := time.Now()
			if addFolders {
				addFolders = false
				clear(excluded)
				if admitted, _ := add(root, nil); !admitted {
					admissionFailed = true
				}
			}
			recoverObservation()
			rested = time.Now().Add(min(max(time.Since(began)*lostRest, lostLeast), lostLongest))
		}
		lost := func(folders bool) {
			addFolders = addFolders || folders
			if repairAt != nil {
				return
			}
			gap()
			if wait := time.Until(rested); wait > 0 {
				repairTimer = time.NewTimer(wait)
				repairAt = repairTimer.C
				return
			}
			repair()
		}
		start := time.Now()
		// The initial traversal cannot observe files in directories not yet
		// admitted. Fence producers until the entire traversal completes.
		if ctx.Err() == nil && publish != nil {
			publish(coreprotocol.FileChange{Resync: true})
		}

		if !addNativeParent(watcher, root) {
			admissionFailed = true
			gap()
		}
		if admitted, _ := add(root, nil); !admitted && ctx.Err() == nil {
			admissionFailed = true
			gap()
		}
		recoverObservation()
		fileWatchStart.Since(start)
		close(w.ready)
		for !rootLost {
			select {
			case <-ctx.Done():
				return
			case <-repairAt:
				repair()
			case <-recoverAt:
				recoverAt = nil
				// Never recover into another workspace at the same path.
				if err := pin.check(); err != nil {
					recoverObservation()
					continue
				}
				if !admissionFailed {
					// Retry only excluded branches. An unchanged denial does not
					// invalidate readable content or restart project producers.
					changed := false
					for path := range maps.Clone(excluded) {
						delete(excluded, path)
						admitted, _ := add(path, nil)
						if !admitted {
							admissionFailed = true
							break
						}
						changed = changed || !excluded[path]
					}
					if changed || admissionFailed {
						gap()
						recoverObservation()
					} else if len(excluded) != 0 {
						scheduleRecovery()
					}
					continue
				}
				// A backend failure, unlike a denied branch, needs a new observer.
				gap()
				events, watchErrors = nil, nil
				if watcher != nil {
					if closeErr := watcher.Close(); closeErr != nil {
						scheduleRecovery()
						continue
					}
					watcher = nil
				}
				watcher, err = f.newNativeWatcher(pin)
				if err != nil {
					scheduleRecovery()
					continue
				}
				events, watchErrors = notifications(watcher.Events, watcher.Errors)
				dirs = make(map[string]bool)
				clear(excluded)
				repairAt, addFolders = nil, false // this is the repair
				admitted, _ := add(root, nil)
				admissionFailed = !addNativeParent(watcher, root) || !admitted
				recoverObservation()
			case event, ok := <-events:
				if !ok {
					if ctx.Err() == nil {
						gap()
						admissionFailed = true
						events, watchErrors = nil, nil
						recoverObservation()
					}
					continue
				}
				path := filepath.Clean(event.Name)
				rel, err := filepath.Rel(root, path)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				if skipPath(root, path) {
					continue
				}
				fileEvents.Inc()
				key := PathKey(path)
				git := isGit(rel)
				// A new directory is observed without a gap: its watch is added
				// and what it already holds is reported as created, in order.
				// Builds, interpreters and package managers create directories
				// all the time; a gap would recheck the whole project and restart
				// its servers each time. Only lost events are a gap.
				var existing []watchNotification
				if event.Op&fsnotify.Create != 0 && key != PathKey(root) {
					info, err := os.Lstat(path)
					err = watchEntryError(path, err)
					if err == nil && info.IsDir() {
						var found *[]watchNotification
						if !git {
							found = &existing
						}
						previousExcluded := len(excluded)
						admitted, complete := add(path, found)
						switch {
						case ctx.Err() != nil:
						case !admitted:
							// A directory that vanished again holds nothing to observe.
							if _, err := os.Lstat(path); !os.IsNotExist(err) {
								admissionFailed = true
								gap()
								recoverObservation()
							}
						case !complete:
							existing = nil
							lost(false)
						case len(excluded) != previousExcluded:
							existing = nil
							gap()
							recoverObservation()
						}
					} else if os.IsPermission(err) {
						if !excluded[path] {
							excluded[path] = true
							gap()
							recoverObservation()
						}
					} else if err != nil && !os.IsNotExist(err) {
						admissionFailed = true
						gap()
						recoverObservation()
					}
				}
				if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 && dirs[key] {
					// A removed directory is reported as one delete below. Only the
					// root itself cannot be readmitted: stay fenced until restart.
					if key == PathKey(root) {
						gap()
						admissionFailed = true
						rootLost = true
						recoverObservation()
					}
					for dir := range dirs {
						if dir == key || strings.HasPrefix(dir, key+string(filepath.Separator)) {
							delete(dirs, dir)
						}
					}
				}
				// Directory metadata changes do not modify every source below it.
				var retired [2]string
				// Producers read everything at the repair, so events before it need no place.
				if admittedOnce && !rootLost && repairAt == nil && !git && notify != nil && (!dirs[key] || event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0) {
					kind := 2
					if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
						kind = 3
					} else if event.Op&fsnotify.Create != 0 {
						kind = 1
					}
					for _, item := range append([]watchNotification{{path, kind}}, existing...) {
						if f.Observe != nil {
							ids := f.Observe(generation, item.path)
							if item.path == path {
								retired = ids
							}
						}
						select {
						case queue <- queuedNotification{item, generation}:
							continue
						default:
							lost(false)
						}
						break
					}
				}
				if admittedOnce && ctx.Err() == nil && publish != nil {
					publish(coreprotocol.FileChange{Path: path, Removed: event.Op&(fsnotify.Remove|fsnotify.Rename) != 0, Created: event.Op&fsnotify.Create != 0, Git: git,
						RetiredDiagnosticIDs: retired})
				}
			case <-f.Listings.Missed():
				lost(true)
			case watchErr, ok := <-watchErrors:
				if ctx.Err() == nil {
					if ok && watchErr == fsnotify.ErrEventOverflow {
						lost(true)
					} else {
						gap()
						admissionFailed = true
						events, watchErrors = nil, nil
						recoverObservation()
					}
				}
			}
		}
	}()
	return w, nil
}

func skipPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return true
	}
	parts := strings.Split(PathKey(rel), string(filepath.Separator))
	for i, part := range parts {
		if part == ".claude" && i+1 < len(parts) && parts[i+1] == "worktrees" {
			return true
		}
	}
	return false
}

// isGit reports whether the watched path rel is part of the repo's
// git metadata. The recursive watcher and the scope watcher (used while the
// recursive watcher is still being promoted) must agree, so a consumer never
// sees the same .git change with a different Git flag as the watch matures.
// rel is the path relative to root; .git itself and everything nested under
// it (.git/refs/heads/main, .git/objects/pack, .git/logs/HEAD) counts.
func isGit(rel string) bool {
	relKey := PathKey(rel)
	return relKey == ".git" || strings.HasPrefix(relKey, ".git"+string(filepath.Separator))
}

// Ready closes after initial admission finishes, even when coverage is incomplete.
func (w *Watch) Ready() <-chan struct{} { return w.ready }

// ProjectPathKey returns a notification key only for project paths the watcher
// can report. Git metadata and excluded folders produce no project notification.
func ProjectPathKey(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || skipPath(root, path) || isGit(rel) {
		return "", false
	}
	return PathKey(path), true
}

// Close cancels traversal and joins both workers. Callbacks must cooperate.
func (w *Watch) Close() {
	if w != nil {
		w.once.Do(func() {
			w.cancel()
			<-w.done
			<-w.notifyDone
			if w.anchor != nil {
				_ = w.anchor.Close()
			}
		})
	}
}
