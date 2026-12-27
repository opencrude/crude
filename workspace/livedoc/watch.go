package livedoc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"crude/agent/worktree"
	"crude/workspace/docsave"
	"crude/workspace/document"
	"crude/workspace/fileio"
)

// One directory watcher follows atomic replacement as well as in-place writes.
type documentWatch struct {
	s          *Service
	watcher    *fsnotify.Watcher
	mu         sync.Mutex
	wake       chan struct{}
	stop, done chan struct{}
	once       sync.Once
	// inbox holds what the watcher reported until run takes it. A pump
	// drains the watcher at once: fsnotify's Windows backend serves Add and
	// Remove on the goroutine that delivers events, so a reader that waits
	// for the service lock, which New holds while it adds watches, would
	// stop every later Add for good.
	inboxMu sync.Mutex
	inbox   map[string]fsnotify.Op // by path: a burst on one file is one report
	lost    bool                   // reports are missing: read every document
	ready   chan struct{}
}

const (
	// maxWatchReports bounds the inbox. A larger burst reads the open files
	// once instead.
	maxWatchReports = 1024
	// folderWatchBuffer is the memory that Windows needs for each folder.
	folderWatchBuffer = 16 << 10
	// Open files are compared with the disk on a short clock, because a
	// notification can get lost and some disks send none. The checks take one
	// part in documentLookShare of the time.
	documentLook        = 2 * time.Second
	documentLookShare   = 100
	documentLookLongest = 30 * time.Second
)

func newDocumentWatch(s *Service) *documentWatch {
	w := &documentWatch{s: s, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), ready: make(chan struct{}, 1)}
	go w.run()
	return w
}
func (w *documentWatch) add(dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.stop:
		return context.Canceled
	default:
	}
	if w.watcher == nil {
		watcher, err := fsnotify.NewWatcher()
		if err != nil {
			return err
		}
		w.watcher = watcher
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	return w.walkDirectories(dir, func(dir string) error {
		return w.watcher.AddWith(dir, fsnotify.WithBufferSize(folderWatchBuffer))
	})
}

func (w *documentWatch) walkDirectories(dir string, visit func(string) error) error {
	// Watch ancestors as well: ReadDirectoryChangesW reports a directory rename
	// to its parent, not to a handle watching only the directory's contents.
	// fsnotify owns registration identity and repeated Add is idempotent.
	root := w.s.root
	if !PathUnder(root, dir) {
		root = filepath.Dir(dir)
	}
	for {
		if err := visit(dir); err != nil {
			return err
		}
		parent := filepath.Dir(dir)
		if parent == dir || dir == root {
			return nil
		}
		dir = parent
	}
}

// pruneLocked releases directories no retained document needs. The caller
// holds the service lock, including across shared ancestor registration.
func (w *documentWatch) pruneLocked() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watcher == nil {
		return
	}
	needed := make(map[string]bool)
	for _, d := range w.s.docs {
		if d.snapshot.Path != "" {
			_ = w.walkDirectories(filepath.Dir(d.snapshot.Path), func(dir string) error {
				needed[dir] = true
				return nil
			})
		}
	}
	for _, dir := range w.watcher.WatchList() {
		if !needed[dir] {
			_ = w.watcher.Remove(dir)
		}
	}
}

// Removed/renamed directories no longer own a watch, even on platforms that
// silently remove it. Reopening a recreated path must register a fresh watch.
func (w *documentWatch) forget(path string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watcher == nil {
		return
	}
	for _, dir := range w.watcher.WatchList() {
		if PathUnder(path, dir) {
			_ = w.watcher.Remove(dir)
		}
	}
}

func (w *documentWatch) close() {
	w.once.Do(func() {
		close(w.stop)
		w.mu.Lock()
		if w.watcher != nil {
			_ = w.watcher.Close()
		}
		w.mu.Unlock()
		<-w.done
	})
}
func (w *documentWatch) run() {
	defer close(w.done)
	// An in-place save can notify twice: first O_TRUNC, then the write.
	// Confirm only apparent whole-file erasures. The worker owns a single
	// timer and rereads the file without sleeping under the document lock.
	truncations := make(map[string]pendingTruncation)
	var confirm <-chan time.Time
	seen := make(map[string]fileStamp)
	look := time.NewTimer(documentLook)
	defer look.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-confirm:
			confirm = w.confirmTruncations(truncations)
		case <-w.ready:
			w.inboxMu.Lock()
			reports, lost := w.inbox, w.lost
			w.inbox, w.lost = nil, false
			w.inboxMu.Unlock()
			for path, op := range reports {
				if op&(fsnotify.Remove|fsnotify.Rename) != 0 {
					w.forget(path)
				}
				w.s.reconcilePath(path, truncations)
			}
			if lost {
				w.reconcileAll()
			}
			if confirm == nil && len(truncations) != 0 {
				confirm = time.After(truncationWindow)
			}
		case <-look.C:
			began := time.Now()
			w.lookAtDocuments(seen, truncations)
			if confirm == nil && len(truncations) != 0 {
				confirm = time.After(truncationWindow)
			}
			look.Reset(min(max(documentLook, time.Since(began)*documentLookShare), documentLookLongest))
		case <-w.wake:
			w.mu.Lock()
			if w.watcher != nil {
				go w.pump(w.watcher)
			}
			w.mu.Unlock()
		}
	}
}

// pump moves every report of one watcher into the inbox without waiting
// for the service. It ends when the watcher closes.
func (w *documentWatch) pump(watcher *fsnotify.Watcher) {
	events, failures := watcher.Events, watcher.Errors
	muted := fileio.IgnoreNotifications()
	for events != nil || failures != nil {
		var path string
		var op fsnotify.Op
		select {
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			path, op = filepath.Clean(event.Name), event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename|fsnotify.Chmod)
			if op == 0 {
				continue
			}
		case _, ok := <-failures:
			if !ok {
				failures = nil
				continue
			}
		}
		if muted {
			continue
		}
		w.inboxMu.Lock()
		if _, known := w.inbox[path]; path == "" || !known && len(w.inbox) >= maxWatchReports {
			w.inbox, w.lost = nil, true
		} else if !w.lost {
			if w.inbox == nil {
				w.inbox = make(map[string]fsnotify.Op)
			}
			w.inbox[path] |= op
		}
		w.inboxMu.Unlock()
		select {
		case w.ready <- struct{}{}:
		default:
		}
	}
}

// fileStamp is what a cheap look at a file can tell.
type fileStamp struct {
	path string
	size int64
	time time.Time
	gone bool
}

// lookAtDocuments compares the open files with the disk and reads only those
// whose stamp changed since the last look.
func (w *documentWatch) lookAtDocuments(seen map[string]fileStamp, truncations map[string]pendingTruncation) {
	w.s.mu.Lock()
	paths := make(map[string]string, len(w.s.docs))
	for id, d := range w.s.docs {
		if d.snapshot.Path != "" {
			paths[id] = d.snapshot.Path
		}
	}
	w.s.mu.Unlock()
	for id := range seen {
		if _, open := paths[id]; !open {
			delete(seen, id)
		}
	}
	for id, path := range paths {
		stamp := fileStamp{path: path}
		if info, err := os.Stat(path); err == nil {
			stamp.size, stamp.time = info.Size(), info.ModTime()
		} else if stamp.gone = errors.Is(err, os.ErrNotExist); !stamp.gone {
			continue // it cannot be read now
		}
		if old, known := seen[id]; known && old == stamp {
			continue
		}
		seen[id] = stamp
		w.s.reconcilePath(path, truncations)
	}
}

// reconcileAll rereads every document after the watcher lost events.
// Overflow means any retained disk preimage may have changed.
func (w *documentWatch) reconcileAll() {
	w.s.mu.Lock()
	ids := make([]string, 0, len(w.s.docs))
	for id := range w.s.docs {
		ids = append(ids, id)
	}
	w.s.mu.Unlock()
	for _, id := range ids {
		w.s.reconcile(id)
	}
}

func (s *Service) reconcile(id string) {
	s.mu.Lock()
	_ = s.reconcileLocked(id) // Watcher ingress preserves a visible conflict fence.
	s.mu.Unlock()
	s.changed(id)
}

// reconcileLocked is shared by watcher ingress and checked file transactions.
func (s *Service) reconcileLocked(id string) error {
	return s.reconcileObservedLocked(id, nil)
}

// Limit confirmation to one presentation interval. Explicit disk barriers
// and transactions always reconcile the bytes they read immediately.
const truncationWindow = 16 * time.Millisecond

type pendingTruncation struct {
	doc  *liveDocument
	path string
	due  time.Time
}

// A rename or close can retire the file before this observation is due.
// Never carry its notification to a new owner or read a replacement path.
func (w *documentWatch) confirmTruncations(pending map[string]pendingTruncation) <-chan time.Time {
	now := time.Now()
	var next time.Time
	for id, check := range pending {
		if now.Before(check.due) {
			if next.IsZero() || check.due.Before(next) {
				next = check.due
			}
			continue
		}
		delete(pending, id)
		w.s.mu.Lock()
		current := !w.s.closed && w.s.docs[id] == check.doc && check.doc.snapshot.Path == check.path
		if current {
			_ = w.s.reconcileLocked(id)
		}
		w.s.mu.Unlock()
		if current {
			w.s.changed(id)
		}
	}
	if next.IsZero() {
		return nil
	}
	return time.After(time.Until(next))
}

func (s *Service) reconcileObservedLocked(id string, truncations map[string]pendingTruncation) error {
	d := s.docs[id]
	if d == nil || s.closed {
		return nil
	}
	// A watcher overflow may request reconciliation for every document. An
	// unnamed document has no disk preimage to read or conflict with.
	if d.snapshot.Path == "" {
		return nil
	}
	original := d
	check := truncations[id]
	delete(truncations, id)
	if d.relocation != nil {
		if err := s.recoverRelocationsLocked(); err != nil {
			original.snapshot.Conflict = true
			return err
		}
		return nil
	}
	disk, err := readLiveDocument(d.snapshot.Path)
	if truncations != nil && err == nil && disk.Exists && len(disk.Text) == 0 && len(d.snapshot.Saved) > 0 && d.diskIntent == nil {
		if check.doc != d || check.path != d.snapshot.Path {
			check = pendingTruncation{doc: d, path: d.snapshot.Path, due: time.Now().Add(truncationWindow)}
		}
		truncations[id] = check
		return nil
	}
	d = stageDocument(d)
	if err != nil {
		d.snapshot.Conflict = true
		persistErr := s.persistDocument(d)
		if persistErr == nil {
			*original = *d
		} else {
			original.snapshot.Conflict = true
		}
		return errors.Join(err, persistErr)
	}
	text, exists, hash := disk.Text, disk.Exists, disk.Hash
	if !exists && d.snapshot.DiskExists && d.relocation == nil {
		// Removal is not a text edit. Preserve the retained text and history;
		// a save cannot silently recreate a deliberately removed resource.
		d.snapshot.Conflict, d.snapshot.Removed, d.snapshot.DiskSeen = true, true, hash
		persistErr := s.persistDocument(d)
		if persistErr == nil {
			*original = *d
		} else {
			original.snapshot.Conflict = true
		}
		return persistErr
	}
	d.snapshot.Removed = false
	if d.diskIntent != nil && hash == d.diskIntent.Hash && exists == d.diskIntent.Exists {
		d.snapshot.Saved = bytes.Clone(text)
		d.snapshot.DiskHash = hash
		d.snapshot.Encoding = disk.Encoding
		d.snapshot.SavedEncoding = disk.Encoding
		d.snapshot.DiskExists = exists
		d.snapshot.Dirty = d.snapshot.ContentDirty()
		d.snapshot.Conflict = false
		d.diskIntent = nil
	} else if hash == d.snapshot.DiskHash && exists == d.snapshot.DiskExists && d.diskIntent == nil {
		if !d.snapshot.Conflict {
			return nil
		}
		// A removed file can be restored with exactly the saved bytes. The
		// current verified preimage, not a stale watcher flag, owns conflict.
		d.snapshot.Conflict = false
	}
	if d.diskIntent == nil && hash == d.snapshot.DiskHash && exists == d.snapshot.DiskExists {
		// Exact pending disk commit reconciled above.
	} else if d.snapshot.Dirty || d.diskIntent != nil {
		// External changes that touch no unsaved edit join the text, like a
		// clean three-way merge; the file becomes the save baseline and the
		// unsaved edits stay unsaved. Anything else keeps both versions and
		// fails saves closed rather than overwrite external bytes. A save in
		// flight keeps its own precondition and never merges.
		if d.diskIntent != nil || !s.mergeDiskLocked(d, id, disk) {
			d.snapshot.Conflict = true
		}
	} else {
		// The smallest exact edits keep carets, selections and folds outside
		// the changed lines where they were.
		edits, editErr := worktree.TextEdits(d.snapshot.Text, text)
		if editErr != nil {
			edits = []document.Edit{{Start: 0, End: len(d.snapshot.Text), Text: string(text)}}
		}
		if len(edits) > 0 {
			_, err = s.commit(d, document.Change{DocumentID: id, RequestID: document.DiskRequestID, BaseRevision: d.snapshot.Revision, Edits: edits})
		}
		if err != nil {
			d.snapshot.Conflict = true
		} else {
			d.snapshot.Saved = bytes.Clone(text)
			d.snapshot.DiskHash = hash
			d.snapshot.Encoding = disk.Encoding
			d.snapshot.SavedEncoding = disk.Encoding
			d.snapshot.DiskExists = exists
			d.snapshot.Dirty = false
			d.snapshot.Conflict = false
		}
	}
	d.snapshot.DiskSeen = [32]byte{}
	if d.snapshot.Conflict {
		d.snapshot.DiskSeen = hash
	}
	if persistErr := s.persistDocument(d); persistErr != nil {
		// Never install unpersisted text/history, but prevent a stale clean
		// snapshot from authorizing a save or a second history mutation.
		original.snapshot.Conflict = true
		return errors.Join(err, persistErr)
	} else {
		previousRevision := original.snapshot.Revision
		diskChanged := original.snapshot.DiskHash != d.snapshot.DiskHash || original.snapshot.DiskExists != d.snapshot.DiskExists
		*original = *d
		if d.snapshot.Revision != previousRevision {
			// The staged merge was refused by noteRecentEditsLocked; record
			// its persisted operations now, as accepted commands do.
			s.noteAcceptedCommandLocked(original, previousRevision)
			s.observeAnalysisLocked(original)
		}
		if diskChanged && original.lspOpen && s.lsp != nil && original.snapshot.DiskExists &&
			!original.snapshot.Dirty && !original.snapshot.Conflict {
			// The canonical text now matches the committed disk change.
			// Send save after syncing this exact revision, not from an
			// earlier watcher callback with the old overlay.
			s.lsp.NotifyFileSave(context.Background(), original.snapshot.Path, string(original.snapshot.Text), docsave.Manual, false)
		}
	}
	return err
}

// ReconcileDisk is an off-actor explicit reconciliation barrier for callers
// requiring settled disk state, independent of filesystem event timing.
func (s *Service) ReconcileDisk(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	err := s.recoverRelocationsLocked()
	if err == nil {
		err = s.reconcileLocked(id)
	}
	s.mu.Unlock()
	s.changed(id)
	if err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Service) reconcilePath(path string, truncations map[string]pendingTruncation) {
	s.mu.Lock()
	var changed []string
	for id, d := range s.docs {
		// A directory event invalidates every retained descendant, not just a
		// document whose exact path happens to equal the event's name.
		if PathUnder(path, d.snapshot.Path) {
			_ = s.reconcileObservedLocked(id, truncations) // Failure is retained as a conflict fence.
			if _, pending := truncations[id]; pending {
				continue
			}
			changed = append(changed, id)
		}
	}
	s.mu.Unlock()
	for _, id := range changed {
		s.changed(id)
	}
}
