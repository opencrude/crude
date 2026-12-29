package filewatch

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/retry"
)

const (
	// lookInterval is the time between two looks at the shown folders.
	lookInterval = time.Second
	// lookShare bounds the time that looks take: one part in lookShare.
	lookShare = 100
	// wakeShare is the same bound for looks that a change by Crude asks for.
	wakeShare = 10
	// lookLongest is the longest time between two looks at a slow disk.
	lookLongest = 30 * time.Second
	// noticeGrace is how long a notification may come after the change that a
	// look found.
	noticeGrace = 3 * time.Second
	// goneGrace keeps the interest in a deleted folder that can come back.
	goneGrace = time.Minute
	// maxChanges bounds what one look reports. More than this tells the shells
	// to read their folders once.
	maxChanges = 256
	// maxHeard bounds the memory of the last notifications.
	maxHeard = 4096
	// maxUnseen bounds the changes that wait for a notification. One that
	// never comes is enough to recover.
	maxUnseen = 64
)

// Listings is the only record of which folders the shells show and of what
// the shells were told about them. The disk owns the truth: Listings reads the
// folders again on a short clock and after each change that Crude makes, and
// tells the shells what is different. A notification of the operating system
// makes a look come sooner. A lost one delays a row by one look at most, on
// every disk, also where the system sends none.
type Listings struct {
	root    string
	read    func(path string) ([]coreprotocol.ClientDirectoryEntry, error)
	publish func(...coreprotocol.FileChange)

	mu     sync.Mutex
	owners map[coreprotocol.Owner]map[string]bool // folder keys
	shown  map[string]*listing                    // by folder key
	unseen map[string]time.Time                   // found by a look, not yet reported by the system
	heard  map[string]time.Time                   // reported by the system a moment ago
	storm  time.Time                              // when heard was too small
	// gitTold says that the shells read the Git status again already.
	gitTold bool

	git [len(gitState)]row // of the last look; only the clock uses it

	wake, stop, done chan struct{}
	once             sync.Once
	// missed asks the native watch to recover, because a look found a change
	// that the system never reported. The watch that observes the whole
	// project receives from it.
	missed chan struct{}
}

// gitState are the files that git changes when it stages, commits, switches
// branches, fetches or merges. Their size and time show that it did.
var gitState = [...]string{"HEAD", "index", "logs/HEAD", "packed-refs", "FETCH_HEAD", "MERGE_HEAD"}

// row is what a shell can see of an entry, and no more: the record of a large
// folder stays small. The time of a folder changes with each file in it, so it
// is not part of its own row.
type row struct {
	kind uint8
	size int64
	time int64
}

func rowOf(entry coreprotocol.ClientDirectoryEntry) row {
	var r row
	if entry.IsSymlink {
		r.kind = 1
	}
	if entry.IsDir {
		r.kind |= 2
		return r
	}
	r.size, r.time = entry.Size, entry.ModTime.UnixNano()
	return r
}

// listing is one folder. Its lock covers a read together with its record, so
// an older read never replaces a newer one.
type listing struct {
	mu   sync.Mutex
	path string         // as the shells spell it
	rows map[string]row // what the shells know, or nil
	gone time.Time
	told atomic.Bool // the shells were told to read it again
}

// NewListings starts the clock. read lists one folder as the shells show it.
// publish tells every shell about changes; it can wait, and is never called
// with a lock that Attach, Detach or Told takes.
func NewListings(root string, read func(string) ([]coreprotocol.ClientDirectoryEntry, error), publish func(...coreprotocol.FileChange)) *Listings {
	l := &Listings{root: root, read: read, publish: publish,
		owners: make(map[coreprotocol.Owner]map[string]bool), shown: make(map[string]*listing), unseen: make(map[string]time.Time), heard: make(map[string]time.Time),
		wake: make(chan struct{}, 1), missed: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	go l.run()
	return l
}

// Close ends the clock and joins it.
func (l *Listings) Close() {
	if l != nil {
		l.once.Do(func() { close(l.stop) })
		<-l.done
	}
}

// Attach records a shell that can show folders.
func (l *Listings) Attach(owner coreprotocol.Owner) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.owners[owner] == nil {
		l.owners[owner] = make(map[string]bool)
	}
}

// Detach forgets the folders that only this shell shows.
func (l *Listings) Detach(owner coreprotocol.Owner) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.owners, owner)
	for key := range l.shown {
		if !l.wantedLocked(key) {
			delete(l.shown, key)
		}
	}
}

func (l *Listings) wantedLocked(key string) bool {
	for _, folders := range l.owners {
		if folders[key] {
			return true
		}
	}
	return false
}

// Wanted reports whether a shell shows the folder.
func (l *Listings) Wanted(path string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wantedLocked(PathKey(path))
}

// Wake looks at the shown folders now. Crude calls it after it changes files,
// whatever part of Crude did it. It never waits.
func (l *Listings) Wake() {
	if l != nil {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// Browse lists a folder for a shell and keeps it current for that shell until
// it detaches. observe installs the native watch of the folder before the
// read, so that no change falls between them; its failure is not an error,
// because the clock sees the same changes a little later.
func (l *Listings) Browse(ctx context.Context, owner coreprotocol.Owner, path string, observe func(context.Context, string) error) ([]coreprotocol.ClientDirectoryEntry, error) {
	path = filepath.Clean(path)
	key := PathKey(path)
	l.mu.Lock()
	folders := l.owners[owner]
	if folders == nil {
		l.mu.Unlock()
		return nil, context.Canceled // the shell left
	}
	folders[key] = true
	item := l.shown[key]
	if item == nil {
		item = &listing{path: path}
		l.shown[key] = item
		l.Wake() // the clock rests while nothing is shown
	}
	l.mu.Unlock()
	if observe != nil {
		if err := observe(ctx, path); err != nil && (ctx.Err() != nil || errors.Is(err, errWatchRootChanged)) {
			return nil, err
		}
	}
	return l.look(item)
}

// look reads one folder, records it and publishes what the shells do not know.
func (l *Listings) look(item *listing) ([]coreprotocol.ClientDirectoryEntry, error) {
	item.mu.Lock()
	if item.told.Swap(false) {
		// Each shell reads the folder after this moment, so this read is what
		// the first of them knows at least.
		item.rows = nil
	}
	entries, err := l.read(item.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		item.mu.Unlock()
		return nil, err // unreadable now; the shells keep what they have
	}
	next := make(map[string]row, len(entries))
	for _, entry := range entries {
		next[entry.Name] = rowOf(entry)
	}
	var changes []coreprotocol.FileChange
	var found []string
	known := item.rows
	if err != nil {
		if item.gone.IsZero() {
			item.gone = time.Now()
			if known != nil {
				changes = append(changes, coreprotocol.FileChange{Path: item.path, Removed: true})
			}
		}
	} else {
		item.gone = time.Time{}
	}
	if known != nil {
		for name, was := range known {
			if len(changes) > maxChanges {
				break
			}
			now, ok := next[name]
			path := filepath.Join(item.path, name)
			switch {
			case !ok:
				changes = append(changes, l.change(path, coreprotocol.FileChange{Removed: true}))
				found = append(found, path)
			case now != was:
				changes = append(changes, l.change(path, coreprotocol.FileChange{Created: now.kind != was.kind}))
			}
		}
		for name := range next {
			if len(changes) > maxChanges {
				break
			}
			if _, ok := known[name]; !ok {
				path := filepath.Join(item.path, name)
				changes = append(changes, l.change(path, coreprotocol.FileChange{Created: true}))
				found = append(found, path)
			}
		}
	}
	item.rows = next
	item.mu.Unlock()

	if len(found) > 0 {
		now := time.Now()
		l.mu.Lock()
		for _, path := range found {
			if len(l.unseen) >= maxUnseen || now.Sub(l.storm) < noticeGrace {
				break
			}
			key := PathKey(path)
			if _, reported := l.heard[key]; !reported && l.unseen[key].IsZero() {
				l.unseen[key] = now
			}
		}
		l.mu.Unlock()
	}
	switch {
	case len(changes) > maxChanges:
		l.publish(coreprotocol.FileChange{Resync: true})
	case len(changes) > 0:
		l.publish(changes...)
	}
	return entries, err
}

func (l *Listings) change(path string, change coreprotocol.FileChange) coreprotocol.FileChange {
	change.Path = path
	if rel, err := filepath.Rel(l.root, path); err == nil {
		change.Git = isGit(rel)
	}
	return change
}

// Missed delivers a request to recover when a look found a change that the
// system never reported.
func (l *Listings) Missed() <-chan struct{} {
	if l == nil {
		return nil
	}
	return l.missed
}

// Told records that the shells are about to hear about path, so the next read
// is what they know. It returns the path as the shells spell its folder: the
// system can report another spelling of the same folder.
func (l *Listings) Told(path string) string {
	if l == nil {
		return path
	}
	dir, name := filepath.Split(path)
	l.mu.Lock()
	if rel, err := filepath.Rel(l.root, path); err == nil && isGit(rel) {
		l.gitTold = true
	}
	item := l.shown[PathKey(dir)]
	if item != nil {
		key := PathKey(path)
		delete(l.unseen, key)
		now := time.Now()
		if len(l.heard) >= maxHeard {
			clear(l.heard)
			l.storm = now
		}
		l.heard[key] = now
		item.told.Store(true)
	}
	l.mu.Unlock()
	if item == nil {
		return path
	}
	return filepath.Join(item.path, name)
}

// ToldAll records that the shells are about to read every folder again.
func (l *Listings) ToldAll() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.unseen)
	l.gitTold = true
	for _, item := range l.shown {
		item.told.Store(true)
	}
}

func (l *Listings) run() {
	defer close(l.done)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var rest time.Duration // after a look, before a wake may ask for the next
	var last time.Duration // of the look before
	misses := 0
	var quietUntil time.Time
	for {
		select {
		case <-l.stop:
			return
		case <-l.wake:
			if rest > 0 {
				select {
				case <-l.stop:
					return
				case <-time.After(rest):
				}
				// One look answers every wake that came meanwhile.
				select {
				case <-l.wake:
				default:
				}
			}
		case <-timer.C:
		}
		began := time.Now()
		shown := l.lookAll()
		if shown {
			l.lookGit()
		}
		// A slow disk is slow each time. One slow look is a busy computer, and
		// must not stop the clock for a hundred times as long.
		took := time.Since(began)
		cost := min(took, last)
		last = took
		rest = min(cost*wakeShare, lookLongest)
		if !shown {
			timer.Stop()
			continue
		}
		timer.Reset(min(max(lookInterval, cost*lookShare), lookLongest))
		if now := time.Now(); l.lost(now) && now.After(quietUntil) {
			misses++
			quietUntil = now.Add(retry.Exponential(misses, 30*time.Second, 10*time.Minute))
			select {
			case l.missed <- struct{}{}:
			default:
			}
		} else if misses > 0 && now.Sub(quietUntil) > 10*time.Minute {
			misses = 0
		}
	}
}

// lookAll looks at every shown folder. It reports whether there is one.
func (l *Listings) lookAll() bool {
	l.mu.Lock()
	items := maps.Clone(l.shown)
	l.mu.Unlock()
	for key, item := range items {
		select {
		case <-l.stop:
			return false
		default:
		}
		_, _ = l.look(item)
		item.mu.Lock()
		forgotten := !item.gone.IsZero() && time.Since(item.gone) > goneGrace
		item.mu.Unlock()
		if forgotten {
			l.mu.Lock()
			delete(l.shown, key)
			for _, folders := range l.owners {
				delete(folders, key)
			}
			l.mu.Unlock()
		}
	}
	return len(items) > 0
}

// lookGit tells the shells when another program used git and the system did not
// report it. The first look only remembers.
func (l *Listings) lookGit() {
	var now [len(gitState)]row
	for i, name := range gitState {
		if info, err := os.Stat(filepath.Join(l.root, ".git", filepath.FromSlash(name))); err == nil {
			now[i] = row{kind: 1, size: info.Size(), time: info.ModTime().UnixNano()}
		}
	}
	l.mu.Lock()
	told := l.gitTold
	l.gitTold = false
	l.mu.Unlock()
	changed := l.git != now && l.git != [len(gitState)]row{}
	l.git = now
	if changed && !told {
		l.publish(coreprotocol.FileChange{Path: filepath.Join(l.root, ".git", "HEAD"), Git: true})
	}
}

// lost reports a change that the system had time to report and did not.
func (l *Listings) lost(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, at := range l.heard {
		if now.Sub(at) > noticeGrace {
			delete(l.heard, key)
		}
	}
	late := false
	for key, at := range l.unseen {
		if now.Sub(at) > noticeGrace {
			late = true
			delete(l.unseen, key)
		}
	}
	return late
}
