package viewmodel

import (
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	mmap "github.com/edsrzf/mmap-go"

	"crude/tui/imagepreview"
	"crude/tui/window"
	"crude/workspace/fileio"
)

const (
	// Keep a few recent photos ready to revisit. Selected images do not compete with
	// this allowance, and a single large dormant raster can be dropped at once.
	warmPaneImageBytes = 64 << 20
	paneImageLoading   = "Loading image…"
	paneImageError     = "Could not load image. Reopen it."
)

// An image snapshot is a private, process-local copy of the accepted file
// bytes, not a filename on the core. Only the store writes and removes it.
type paneImageSnapshot struct {
	store  *paneImageStore
	path   string
	size   int
	digest [sha256.Size]byte
	taken  atomic.Bool
}

// Exactly one tab or rejected-result cleanup can claim a prepared snapshot.
// Duplicate or reordered open results must not unlink a claimed source.
func (s *paneImageSnapshot) take() bool {
	return s != nil && s.taken.CompareAndSwap(false, true)
}

// The store tracks all prepared snapshots, even if the UI never receives the
// command result. It holds no pixels. The mutex protects the inventory only.
type paneImageStore struct {
	mu     sync.Mutex
	paths  map[string]struct{}
	closed bool
}

func (s *paneImageStore) save(ctx context.Context, data []byte) (*paneImageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "crude-pane-image-*")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return nil, err
	}
	snapshot := &paneImageSnapshot{store: s, path: name, size: len(data), digest: sha256.Sum256(data)}
	return s.retain(ctx, snapshot)
}

func (s *paneImageStore) retain(ctx context.Context, snapshot *paneImageSnapshot) (*paneImageSnapshot, error) {
	name := snapshot.path
	s.mu.Lock()
	if !s.closed && ctx.Err() == nil {
		s.paths[name] = struct{}{}
		s.mu.Unlock()
		return snapshot, nil
	}
	s.mu.Unlock()
	_ = os.Remove(name)
	return nil, context.Canceled
}

// open verifies the private snapshot, not the potentially mutable source.
// A mapped slice is valid only for the lifetime of the decoder call.
func (s *paneImageSnapshot) open(ctx context.Context, mapped bool) ([]byte, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	f, err := fileio.OpenReadSharedDelete(s.path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(s.size) {
		return nil, nil, errors.New("image snapshot changed")
	}
	var data []byte
	release := func() {}
	if mapped || s.size > imagepreview.MaxInputBytes {
		view, err := mmap.Map(f, mmap.RDONLY, 0)
		if err != nil {
			return nil, nil, err
		}
		data = view
		release = func() { _ = view.Unmap() }
	} else {
		data = make([]byte, s.size)
		if _, err = io.ReadFull(f, data); err != nil {
			return nil, nil, err
		}
	}
	if sha256.Sum256(data) != s.digest {
		release()
		return nil, nil, errors.New("image snapshot changed")
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, err
	}
	return data, release, nil
}

func (s *paneImageSnapshot) discard() {
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return // Try again when the owning store is retired.
	}
	s.store.mu.Lock()
	delete(s.store.paths, s.path)
	s.store.mu.Unlock()
}

func (s *paneImageStore) close() {
	s.mu.Lock()
	paths := s.paths
	s.paths, s.closed = nil, true
	s.mu.Unlock()
	for path := range paths {
		_ = os.Remove(path)
	}
}

type paneImageViewState struct {
	file     bool // only file tabs participate in reopen reuse
	tab      window.TabID
	snapshot *paneImageSnapshot
	decoded  imagepreview.Decoded
	warm     *list.Element
	failed   bool
}

// Update owns the selection, cache and single load slot. The lane is shared by
// initial snapshot reads and reloads, including across a workspace boundary.
type imageResidency struct {
	store         *paneImageStore
	lane          chan struct{}
	flight        *paneImageLoad
	visible, next []*mainPaneView
	warm          list.List // most recently hidden view first
	warmBytes     int64
	recent        imagepreview.Decoded // last closed file, charged to the warm budget
	recentDigest  [sha256.Size]byte
	openTabs      int
}

type paneImageLoad struct {
	view       *mainPaneView
	snapshot   *paneImageSnapshot
	win        *window.Window
	generation uint64
	ctx        context.Context
	cancel     context.CancelFunc
}

type paneImageLoadedMsg struct {
	owner   *paneImageLoad
	decoded imagepreview.Decoded
	err     error
}

func (r *imageResidency) snapshotOwner() (*paneImageStore, chan struct{}) {
	if r.store == nil {
		r.store = &paneImageStore{paths: make(map[string]struct{})}
	}
	return r.store, r.workLane()
}

// workLane is the single slot for large viewer reads. Image snapshots,
// image decodes and 3D model reads share it. Large snapshots stay disk-backed.
func (r *imageResidency) workLane() chan struct{} {
	if r.lane == nil {
		r.lane = make(chan struct{}, 1)
	}
	return r.lane
}

func claimPaneImageWork(ctx context.Context, lane chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case lane <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-lane
			return err
		}
		return nil
	}
}

func (m *App) syncImageResidency() tea.Cmd {
	r := &m.images.residency
	if (r.openTabs == 0 && len(r.visible) == 0) || m.Win == nil || m.panes.layout == nil || m.asyncIOStopped.Load() {
		return nil
	}
	r.next = m.selectedImageViews(r.next[:0])
	if !slices.Equal(r.visible, r.next) {
		// Pin the new selections first, before adding the hidden views to the
		// LRU. A warm tab should never be evicted just as it comes into view.
		for _, v := range r.next {
			if !slices.Contains(r.visible, v) && v.imageState.decoded.Pixels != nil {
				r.removeWarm(v)
				m.presentPaneImage(v)
			}
		}
		for _, v := range r.visible {
			if v.imageState.decoded.Pixels != nil && !slices.Contains(r.next, v) {
				// No hidden screen retains a native placement or placeholders.
				v.image.SetImageResidency(nil, nil, paneImageLoading)
				r.cache(v)
			}
		}
		r.visible, r.next = r.next, r.visible
	}
	clear(r.next)
	r.next = r.next[:0]
	if r.flight != nil {
		if !slices.Contains(r.visible, r.flight.view) {
			m.images.cancelLoad()
		}
		return nil // Keep the slot until the actual reader/decoder returns.
	}
	for _, v := range r.visible {
		if v.imageState.decoded.Pixels == nil && !v.imageState.failed {
			protocol := m.terminals.images.protocol()
			if decoded, ok := r.residentCopy(v.imageState.snapshot, protocol); ok {
				v.imageState.decoded = decoded
				m.presentPaneImage(v)
				continue
			}
			if v.imageState.file && r.recent.Pixels != nil && v.imageState.snapshot.digest == r.recentDigest && (protocol == tea.ImageNone || r.recent.Resource.Supports(protocol)) {
				v.imageState.decoded, r.recent = r.recent, imagepreview.Decoded{}
				m.presentPaneImage(v)
				continue
			}
			return m.loadPaneImage(v)
		}
	}
	return nil
}

// A snapshot digest is computed once on the read worker. The single load
// lane lets another visible or recently hidden view supply the pixels.
func (r *imageResidency) residentCopy(snapshot *paneImageSnapshot, protocol tea.ImageProtocol) (imagepreview.Decoded, bool) {
	match := func(v *mainPaneView) bool {
		s := &v.imageState
		return snapshot != nil && s.snapshot != nil && s.decoded.Pixels != nil && s.snapshot.digest == snapshot.digest &&
			(protocol == tea.ImageNone || s.decoded.Resource.Supports(protocol))
	}
	copyOf := func(v *mainPaneView) imagepreview.Decoded {
		d := v.imageState.decoded
		d.Resource = d.Resource.NewPlacementResource()
		return d
	}
	for _, v := range r.visible {
		if match(v) {
			return copyOf(v), true
		}
	}
	for e := r.warm.Front(); e != nil; e = e.Next() {
		if v := e.Value.(*mainPaneView); match(v) {
			return copyOf(v), true
		}
	}
	return imagepreview.Decoded{}, false
}

func (m *App) selectedImageViews(dst []*mainPaneView) []*mainPaneView {
	add := func(group window.GroupID) {
		if tab := m.Win.GroupActiveTab(group); tab != nil {
			if view := m.panes.layout.views[tab.ID]; view != nil && view.imageState.snapshot != nil {
				dst = append(dst, view)
			}
		}
	}
	root, active := m.Win.PaneRoot(), m.Win.ActiveGroup()
	bounds := m.mainPaneBounds()
	// The focused pane wins the next slot. Other selected docked panes need
	// pixels too, unless the shared layout suppresses them in compact mode.
	if m.Win.IsFloating(active) || !bounds.Empty() {
		add(active)
	}
	if !bounds.Empty() && !compactPaneLayout(root, bounds) {
		var walk func(*window.PaneNode)
		walk = func(n *window.PaneNode) {
			if n.Split == nil {
				if n.Group != active {
					add(n.Group)
				}
				return
			}
			walk(n.First)
			walk(n.Second)
		}
		walk(root)
	}
	for _, group := range m.Win.FloatingGroupIDs() {
		if group != active {
			add(group)
		}
	}
	return dst
}

func (r *imageResidency) removeWarm(v *mainPaneView) {
	state := &v.imageState
	if state.warm != nil {
		r.warm.Remove(state.warm)
		r.warmBytes -= state.decoded.Bytes
		state.warm = nil
	}
}

func (r *imageResidency) cache(v *mainPaneView) {
	state := &v.imageState
	if state.decoded.Bytes > warmPaneImageBytes {
		state.decoded = imagepreview.Decoded{}
		return
	}
	if r.warmBytes+state.decoded.Bytes+r.recent.Bytes > warmPaneImageBytes {
		r.recent = imagepreview.Decoded{}
	}
	for r.warmBytes+state.decoded.Bytes > warmPaneImageBytes {
		old := r.warm.Back().Value.(*mainPaneView)
		r.removeWarm(old)
		old.imageState.decoded = imagepreview.Decoded{}
	}
	state.warm = r.warm.PushFront(v)
	r.warmBytes += state.decoded.Bytes
}

func (m *App) loadPaneImage(v *mainPaneView) tea.Cmd {
	r := &m.images.residency
	ctx, cancel := context.WithCancel(context.Background())
	load := &paneImageLoad{view: v, snapshot: v.imageState.snapshot, win: m.Win,
		generation: m.workspaces.switchGen.Load(), ctx: ctx, cancel: cancel}
	r.flight = load
	lane, protocol := r.lane, m.terminals.images.protocol()
	command := m.clientIOCommand(ctx, func(owner context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(owner, 2*time.Minute)
		defer cancel()
		msg := paneImageLoadedMsg{owner: load}
		if err := claimPaneImageWork(ctx, lane); err != nil {
			msg.err = err
			return msg
		}
		defer func() { <-lane }()
		data, release, err := load.snapshot.open(ctx, false)
		if err == nil {
			defer release()
			msg.decoded, err = imagepreview.PrepareFile(ctx, data, protocol)
		}
		msg.err = err
		return msg
	})
	return func() tea.Msg {
		if msg := command(); msg != nil {
			return msg
		}
		return paneImageLoadedMsg{owner: load, err: context.Canceled}
	}
}

func (m *App) applyPaneImageLoaded(msg paneImageLoadedMsg) {
	load, r := msg.owner, &m.images.residency
	if load == nil || r.flight != load {
		return
	}
	r.flight = nil
	defer load.cancel()
	if load.ctx.Err() != nil || m.asyncIOStopped.Load() || load.win != m.Win ||
		load.generation != m.workspaces.switchGen.Load() || m.panes.layout == nil {
		return
	}
	v := load.view
	if m.panes.layout.views[v.imageState.tab] != v || v.imageState.snapshot != load.snapshot ||
		!slices.Contains(r.visible, v) || errors.Is(msg.err, context.Canceled) {
		return
	}
	if msg.err != nil {
		m.ws.Logger().Debug("UI", "image_snapshot_load", "error", msg.err.Error())
		v.imageState.failed = true
	}
	v.imageState.decoded = msg.decoded
	m.presentPaneImage(v)
}

func (m *App) presentPaneImage(v *mainPaneView) {
	state := &v.imageState
	status := ""
	if state.failed {
		status = paneImageError
	}
	m.configureImageGraphics(v.image)
	v.image.SetImageResidency(state.decoded.Pixels, state.decoded.Resource, status)
	m.forceFrame()
}

func (m *App) discardPaneImageSnapshot(s *paneImageSnapshot) {
	m.runDetachedAsyncCmd(func() tea.Msg {
		s.discard()
		return nil
	})
}

func (m *App) releaseImageTab(id window.TabID) {
	if m.panes.layout == nil {
		return
	}
	v := m.panes.layout.views[id]
	if v == nil || v.imageState.snapshot == nil {
		return
	}
	r, state := &m.images.residency, &v.imageState
	if r.flight != nil && r.flight.view == v {
		m.images.cancelLoad()
	}
	r.removeWarm(v)
	if state.file && state.decoded.Pixels != nil && state.decoded.Bytes+r.warmBytes <= warmPaneImageBytes {
		r.recentDigest, r.recent = state.snapshot.digest, state.decoded
	}
	r.openTabs--
	v.image.SetImageResidency(nil, nil, "")
	m.discardPaneImageSnapshot(state.snapshot)
	*state = paneImageViewState{}
	delete(m.panes.layout.views, id)
}

func (i *imagesFeature) cancelLoad() {
	if load := i.residency.flight; load != nil {
		load.cancel()
	}
}

func (i *imagesFeature) detachResidency() *paneImageStore {
	r := &i.residency
	i.cancelLoad()
	for _, v := range r.visible {
		v.image.SetImageResidency(nil, nil, "")
		v.imageState.decoded = imagepreview.Decoded{}
	}
	for next := r.warm.Front(); next != nil; next = next.Next() {
		v := next.Value.(*mainPaneView)
		v.imageState.decoded = imagepreview.Decoded{}
		v.imageState.warm = nil
	}
	r.warm.Init()
	r.warmBytes, r.openTabs = 0, 0
	r.recent = imagepreview.Decoded{}
	r.visible, r.next = nil, nil
	store := r.store
	r.store = nil
	return store
}

func (m *App) resetImageResidency() {
	if store := m.images.detachResidency(); store != nil {
		m.runDetachedAsyncCmd(func() tea.Msg {
			store.close()
			return nil
		})
	}
}

// Stop runs after both the client I/O and detached command bodies have joined.
func (i *imagesFeature) stopResidency() {
	if store := i.detachResidency(); store != nil {
		store.close()
	}
	i.residency.flight = nil
	clear(i.placements)
	i.placements = nil
}
