package ui

import (
	tea "charm.land/bubbletea/v2"
	"time"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// Host owns the root component tree, focus, hover, pointer capture, and layout
// geometry. Product screens (shellchat, shelltree, launcher, shelleditor, …)
// mount under viewmodel-owned Host instances.
type Host struct {
	theme         *theme.Theme
	tokens        *TokenSet
	root          Component
	width         int
	height        int
	viewportWidth int
	// viewportHeight is the height of the shell around a window (SetViewportHeight).
	viewportHeight int
	phone          bool // SetPhoneScreen
	focused        ComponentID
	hovered        ComponentID
	// inactive suppresses focus paint while a parent window or terminal owns
	// input elsewhere. The remembered focus remains available on return.
	inactive bool
	// scopes is the active focus-scope stack (LIFO), pushed/popped by overlay
	// open/close paths (see OverlayHost). Modal scopes trap keyboard focus
	// within their subtree.
	scopes []FocusScope
	// captured is the resolved pointer dispatch target (post-passthrough) that
	// owns an active left-button press until release.
	captured   ComponentID
	captureBtn tea.MouseButton
	// registry maps ID -> component for hit testing and focus.
	registry map[ComponentID]Component
	// screen bounds per component after last layout
	screen map[ComponentID]Rect
	// depth per component (root = 0) for hit-test preference
	depth                   map[ComponentID]int
	parent                  map[ComponentID]ComponentID
	registryScratch         map[ComponentID]Component
	screenScratch           map[ComponentID]Rect
	parentScratch           map[ComponentID]ComponentID
	needsLay                bool
	paintGeneration         uint64
	paintedGeneration       uint64
	fullPaintGeneration     uint64
	images                  ImageGraphics
	imagePlacers            []ImagePlacer
	touchSurfaces           []TouchSurface
	scrollTracks            []scrollTrack
	aheadPainters           []AheadPainter
	dividers                []*SplitDivider
	componentPaint          map[ComponentID]uint64
	paintBuffer             *surface.CellBuffer
	paintBackground         cell.Cell
	paintWidth, paintHeight int
	lastPaint               PaintStats
	frame                   int
	wheel                   WheelGesture
	effort                  WheelEffort
	wheelTarget             Component
	wheelBounds             Rect
	wheelModifiers          tea.KeyMod
	controls                map[ComponentID]*controlMount
	controlScratch          map[ComponentID]*controlMount
	controlEpoch            uint64
	// coarse is true while the person points with a finger: presses near a
	// TouchTarget reach it (touchSlop).
	coarse      bool
	viewer      bool // a browser page draws scroll positions itself
	caretHidden bool // SetCaretHidden
	// pointerText enables painted-text drag selection; textDrag is its gesture.
	pointerText bool
	textDrag    hostTextDrag
	textBuffer  *surface.CellBuffer
	copyText    func(string) tea.Cmd
}

// NewHost creates a host with the given theme and optional root.
func NewHost(th *theme.Theme, root Component) *Host {
	h := &Host{
		theme:               th,
		tokens:              NewTokenSet(th),
		root:                root,
		registry:            make(map[ComponentID]Component),
		screen:              make(map[ComponentID]Rect),
		depth:               make(map[ComponentID]int),
		parent:              make(map[ComponentID]ComponentID),
		needsLay:            true,
		paintGeneration:     1,
		fullPaintGeneration: 1,
	}
	if root != nil {
		h.registry[root.ID()] = root
	}
	return h
}

// Tokens returns the resolved token set.
func (h *Host) Tokens() *TokenSet { return h.tokens }

// SetCoarsePointer records whether presses come from a finger. Layout
// follows it: hint rows give their room to content (LayoutContext.Touch).
func (h *Host) SetCoarsePointer(coarse bool) {
	if h.coarse != coarse {
		h.coarse = coarse
		h.MarkLayout()
	}
}

// SetViewer tells the host that a browser page draws what ScrollAreas has.
func (h *Host) SetViewer(viewer bool) {
	if h.viewer != viewer {
		h.viewer = viewer
		h.MarkLayout()
	}
}

// SetCaretHidden hides the text caret of every control in the host. A phone
// shows it only while the on-screen keyboard is up, as native text fields do:
// before the first tap, a focused field is quiet and shows its placeholder.
func (h *Host) SetCaretHidden(hidden bool) {
	if h.caretHidden != hidden {
		h.caretHidden = hidden
		h.MarkPaint()
	}
}

// SetPhoneScreen tells the host that its screen is a phone, also when a phone
// on its side is wide (PhoneScreen).
func (h *Host) SetPhoneScreen(phone bool) {
	if h.phone != phone {
		h.phone = phone
		h.MarkLayout()
	}
}

// LayoutContext is the context of the host's layout pass. An owner that
// arranges a component before the pass uses it, so both agree.
func (h *Host) LayoutContext() LayoutContext {
	width := h.viewportWidth
	if width <= 0 {
		width = h.width
	}
	height := h.viewportHeight
	if height <= 0 {
		height = h.height
	}
	return LayoutContext{Theme: h.theme, Compact: h.phone || CompactWidth(width), Short: height > 0 && height < shortHeightLimit, Touch: h.coarse, Viewer: h.viewer}
}

// FocusAcceptsText reports whether the focused control takes typed text.
func (h *Host) FocusAcceptsText() bool {
	if h == nil {
		return false
	}
	return TakesText(h.registry[h.focused])
}

// FocusKeyboard is the on-screen keyboard for the focused control.
func (h *Host) FocusKeyboard() SoftKeyboard {
	if h == nil {
		return KeyboardProse
	}
	if entry, ok := h.registry[h.focused].(KeyboardEntry); ok && entry.AcceptsText() {
		return entry.SoftKeyboard()
	}
	return KeyboardProse
}

// TextAt reports whether a press at screen (x, y) lands in a control that
// takes typed text, or in a passive part of one, such as a composer's text
// row. A touch viewer shows its keyboard only for such a press. A button,
// list or scroll bar inside a text control, such as a composer's Send or
// Attach, acts without the keyboard.
func (h *Host) TextAt(x, y int) bool {
	if h == nil {
		return false
	}
	id := h.HitTest(x, y)
	for range len(h.parent) + 1 {
		if id == "" || id == RootID {
			return false
		}
		c := h.registry[id]
		if TakesText(c) {
			return true
		}
		// A form keeps its fields to itself. It answers for the field that has
		// the focus, but this press can go to another one.
		if form, ok := c.(TextControlAtProvider); ok {
			if r, shown := h.ScreenRect(id); shown && TakesText(form.TextControlAt(x-r.X, y-r.Y)) {
				return true
			}
		}
		if s, ok := c.(interface{ Semantics() Semantics }); ok {
			switch s.Semantics().Role {
			case RoleButton, RoleMenuItem, RoleList, RoleListItem, RoleTree, RoleScrollBar, RoleDialog:
				return false
			}
		}
		parent, ok := h.parent[id]
		if !ok || parent == id {
			return false
		}
		id = parent
	}
	return false
}

// Touch reach: how far a finger press may miss a control, in cells.
const (
	TouchReachX = 2
	TouchReachY = 1
)

// touchSlop sends a finger press that landed in a container's empty space
// to the nearest enabled control of that container within touch reach.
// A press on another control, or on a component that is not an ancestor of
// the control, keeps its exact target: text and editors keep their cells.
func (h *Host) touchSlop(hit ComponentID, x, y int) ComponentID {
	if _, text := h.registry[hit].(TextEntry); text {
		return hit // never turn a caret placement into a press on Send
	}
	if target, ok := h.registry[hit].(TouchTarget); ok && target.TouchTarget() {
		return hit
	}
	best, bestDistance := hit, -1
	var bestRect Rect
	for id, r := range h.screen {
		target, ok := h.registry[id].(TouchTarget)
		if !ok || r.Empty() || !target.TouchTarget() || !h.descendsFrom(id, hit) {
			continue
		}
		dx := max(r.X-x, 0, x-(r.X+r.W-1))
		dy := max(r.Y-y, 0, y-(r.Y+r.H-1))
		if dx > TouchReachX || dy > TouchReachY {
			continue
		}
		// A row away weighs more than a column away: cells are taller than wide.
		distance := dx*dx + 4*dy*dy
		if bestDistance < 0 || distance < bestDistance ||
			distance == bestDistance && (r.Y < bestRect.Y || r.Y == bestRect.Y && r.X < bestRect.X) {
			best, bestDistance, bestRect = id, distance, r
		}
	}
	return best
}

// descendsFrom reports whether id is a strict descendant of ancestor.
func (h *Host) descendsFrom(id, ancestor ComponentID) bool {
	for id != ancestor {
		parent, ok := h.parent[id]
		if !ok || parent == id {
			return false
		}
		id = parent
		if id == ancestor {
			return true
		}
	}
	return false
}

// Theme returns the host's current theme pointer.
func (h *Host) Theme() *theme.Theme {
	if h == nil {
		return nil
	}
	return h.theme
}

// SetTheme rebuilds tokens and invalidates paint. Layout is invalidated when
// measurements, spacing or glyph choices change; palette-only changes repaint.
func (h *Host) SetTheme(th *theme.Theme) {
	h.theme = th
	prevMetric := uint64(0)
	if h.tokens == nil {
		h.tokens = NewTokenSet(th)
	} else {
		prevMetric = h.tokens.MetricVersion
		h.tokens.Rebuild(th)
	}
	applyTokenSet(h.root, h.tokens)
	if h.tokens.MetricsChangedSince(prevMetric) {
		h.needsLay = true
	}
	h.MarkPaint()
}

// SetRoot replaces the root component.
func (h *Host) SetRoot(root Component) {
	h.ResetWheelGesture()
	h.CancelPointerCapture()
	h.endTextDrag()
	h.textBuffer = nil
	h.controls = nil
	h.controlScratch = nil
	h.root = root
	h.registry = make(map[ComponentID]Component)
	h.screen = make(map[ComponentID]Rect)
	h.depth = make(map[ComponentID]int)
	h.parent = make(map[ComponentID]ComponentID)
	h.registryScratch, h.screenScratch, h.parentScratch = nil, nil, nil
	if root != nil {
		h.registry[root.ID()] = root
	}
	h.needsLay = true
	h.MarkPaint()
	h.focused = RootID
	h.hovered = RootID
	h.scopes = nil
}

// Root returns the root component.
func (h *Host) Root() Component { return h.root }

// SetViewportWidth gives embedded and floating hosts the shell's usable
// width. A standalone host uses its own grid until given an outer viewport.
func (h *Host) SetViewportWidth(width int) {
	if h.viewportWidth != width {
		h.viewportWidth = width
		h.MarkLayout()
	}
}

// SetViewportHeight gives a floating host the height of the shell, so that its
// layout does not change with the height of its own window.
func (h *Host) SetViewportHeight(height int) {
	if h.viewportHeight != height {
		h.viewportHeight = height
		h.MarkLayout()
	}
}

// Resize updates host viewport size.
func (h *Host) Resize(w, hgt int) {
	if w == h.width && hgt == h.height {
		return
	}
	h.ResetWheelGesture()
	h.width = w
	h.height = hgt
	h.needsLay = true
	h.MarkPaint()
}

// SetImageGraphics sets how the terminal draws pictures. A change repaints
// the whole tree, so placeholders and placements change together.
func (h *Host) SetImageGraphics(images ImageGraphics) {
	if h.images != images {
		h.images = images
		h.MarkPaint()
	}
}

// SetFrame sets the animation frame counter exposed to components in PaintContext.
func (h *Host) SetFrame(frame int) { h.frame = frame }

// SetFocusActive applies the containing input owner's focus without changing
// this Host's remembered keyboard target.
func (h *Host) SetFocusActive(active bool) {
	if h == nil || h.inactive == !active {
		return
	}
	h.inactive = !active
	// A drag that began without the keyboard, such as a divider, goes on.
	if !active && h.dragOwnsFocus() {
		h.CancelPointerCapture()
	}
	h.MarkComponentPaint(h.focused)
}

// FocusDrag is a component whose press or drag ends when it loses the keyboard,
// such as a tree that moves files. The drag of a divider goes on.
type FocusDrag interface{ DragNeedsFocus() }

// dragOwnsFocus reports a drag that ends with the focus of its component.
func (h *Host) dragOwnsFocus() bool {
	if h.captured == RootID || h.captured != h.focused {
		return h.textDrag.active
	}
	_, bound := h.registry[h.captured].(FocusDrag)
	return bound || h.textDrag.active
}

// Focus sets keyboard focus to id if registered. While a modal focus scope is
// active, focus is trapped: it may not move to a component outside the
// topmost modal scope's subtree (see FocusWithinScope).
func (h *Host) Focus(id ComponentID) bool {
	if id != RootID {
		if _, ok := h.registry[id]; !ok {
			return false
		}
	}
	if h.FocusScopeModal() && !h.FocusWithinScope(id) {
		return false
	}
	if h.focused == id {
		return true
	}
	if h.dragOwnsFocus() {
		h.CancelPointerCapture()
	} else {
		h.endTextDrag()
	}
	h.MarkComponentPaint(h.focused)
	h.focused = id
	h.MarkComponentPaint(id)
	return true
}

// Focused returns the focused component ID.
func (h *Host) Focused() ComponentID { return h.focused }

// Component returns the mounted component registered for id, if any. Hosts
// (viewmodel context menus) inspect the control under the pointer for
// capabilities such as TextClipboardTarget.
func (h *Host) Component(id ComponentID) Component {
	if h.registry == nil {
		return nil
	}
	return h.registry[id]
}

// Hovered returns the hovered component ID.
func (h *Host) Hovered() ComponentID { return h.hovered }

// SetHovered sets the hovered component (popup hover routing path where the
// WM delivers motion to overlay handlers instead of Host.Handle). Marks a
// repaint when the hover target changed.
func (h *Host) SetHovered(id ComponentID) {
	if h == nil || h.hovered == id {
		return
	}
	if previous, ok := h.Component(h.hovered).(interface{ PointerLeft() }); ok {
		previous.PointerLeft()
	}
	h.MarkComponentPaint(h.hovered)
	h.hovered = id
	h.MarkComponentPaint(id)
}

// HasPointerCapture reports whether a pointer capture is active.
func (h *Host) HasPointerCapture() bool { return h.captured != RootID }

// CapturedPointer reports the current capture owner and button, if any.
func (h *Host) CapturedPointer() (ComponentID, tea.MouseButton, bool) {
	return h.captured, h.captureBtn, h.captured != RootID
}

// CapturePointer explicitly captures pointer events for id. While captured,
// MouseMotion and MouseRelease messages route to id regardless of the pointer
// position (EventContext locals are computed against id's screen rect, so the
// component sees negative/out-of-range locals when the pointer is outside),
// so a drag continues outside the component's original bounds and ends
// reliably on release. A new MouseClick is NOT captured; it hit-tests a
// fresh interaction. When capture moves to a different owner, the previous
// owner's PointerCaptureCanceller is invoked: it lost the pointer without a
// matching release. Returns false and leaves capture unchanged when id is not
// mounted.
func (h *Host) CapturePointer(id ComponentID, btn tea.MouseButton) bool {
	if id == RootID {
		return false
	}
	if _, ok := h.registry[id]; !ok {
		return false
	}
	if h.captured != RootID && h.captured != id {
		h.MarkComponentPaint(h.captured)
		if c, ok := h.registry[h.captured]; ok {
			if cc, ok := c.(PointerCaptureCanceller); ok {
				cc.CancelPointerCapture()
			}
		}
	}
	h.captured = id
	h.captureBtn = btn
	h.MarkComponentPaint(id)
	return true
}

// ReleasePointer ends an active capture for btn without invoking the
// PointerCaptureCanceller hook. The normal end of a drag is the matching
// MouseRelease routed to the captured component; components can call
// ReleasePointer to end a drag early (e.g. Esc-cancel without a commit).
func (h *Host) ReleasePointer(btn tea.MouseButton) {
	if h.captured != RootID && btn == h.captureBtn {
		h.clearPointerCapture()
	}
}

// CancelPointerCapture clears Host capture and resets drag/selection state on
// the captured component when it implements PointerCaptureCanceller.
func (h *Host) CancelPointerCapture() {
	if h.captured == RootID {
		return
	}
	if c, ok := h.registry[h.captured]; ok {
		if cc, ok := c.(PointerCaptureCanceller); ok {
			cc.CancelPointerCapture()
		}
	}
	h.clearPointerCapture()
	h.MarkPaint()
}

// Register adds a component to the hit/focus registry (for composites).
func (h *Host) Register(c Component) {
	if c == nil {
		return
	}
	h.registry[c.ID()] = c
}

// Layout runs measure+layout if dirty.
func (h *Host) Layout() {
	if h.root == nil || h.width <= 0 || h.height <= 0 {
		return
	}
	if !h.needsLay {
		return
	}
	capturedID := h.captured
	var capturedComp Component
	if capturedID != RootID {
		capturedComp = h.registry[capturedID]
	}
	lctx := h.LayoutContext()
	cs := Tight(h.width, h.height)
	_ = h.root.Measure(lctx, cs)
	h.root.Layout(lctx, Rect{X: 0, Y: 0, W: h.width, H: h.height})
	oldScreen, oldRegistry, oldParent := h.screen, h.registry, h.parent
	// The current and previous layouts are two owned generations, not new
	// registries on every presentation. Compare against the old maps before
	// clearing them for reuse; no component/hit/focus identity escapes them.
	h.screen, h.screenScratch = h.screenScratch, oldScreen
	h.registry, h.registryScratch = h.registryScratch, oldRegistry
	h.parent, h.parentScratch = h.parentScratch, oldParent
	if h.screen == nil {
		h.screen = make(map[ComponentID]Rect, len(oldScreen))
		h.registry = make(map[ComponentID]Component, len(oldRegistry))
		h.parent = make(map[ComponentID]ComponentID, len(oldParent))
	}
	clear(h.depth)
	clear(h.imagePlacers)
	h.imagePlacers = h.imagePlacers[:0]
	clear(h.touchSurfaces)
	h.touchSurfaces = h.touchSurfaces[:0]
	clear(h.scrollTracks)
	h.scrollTracks = h.scrollTracks[:0]
	clear(h.aheadPainters)
	h.aheadPainters = h.aheadPainters[:0]
	clear(h.dividers)
	h.dividers = h.dividers[:0]
	h.registry[h.root.ID()] = h.root
	h.collectScreen(h.root, RootID, 0, 0, 0)
	// Geometry and mounted identity, not the fact that Layout ran, invalidate
	// the retained grid. A topology change clears vacated cells by full paint.
	if len(oldScreen) != len(h.screen) {
		h.MarkPaint()
	} else {
		for id, r := range h.screen {
			if oldScreen[id] != r || oldRegistry[id] != h.registry[id] || oldParent[id] != h.parent[id] {
				h.MarkPaint()
				break
			}
		}
	}
	clear(h.screenScratch)
	clear(h.registryScratch)
	clear(h.parentScratch)
	if h.focused != RootID {
		if _, ok := h.screen[h.focused]; !ok {
			h.focused = h.root.ID()
		}
	}
	h.validatePointerCapture(capturedComp)
	if d := &h.textDrag; d.owner != nil && (h.registry[d.target] != d.owner || h.textClip(d.target) != d.clip) {
		if d.active {
			h.clearPointerCapture()
		} else {
			h.endTextDrag()
		}
	}
	if h.wheelTarget != nil {
		id := h.wheelTarget.ID()
		if h.registry[id] != h.wheelTarget || h.screen[id] != h.wheelBounds {
			h.ResetWheelGesture()
		}
	}
	// Semantic discovery is on demand, never another per-frame tree export.
	// Once observed, keep its lifetime fences current across unmount/replacement.
	if h.controls != nil {
		h.syncControlMounts(false)
	}
	h.needsLay = false
}

func (h *Host) clearPointerCapture() {
	if h.textDrag.active {
		h.endTextDrag()
	}
	h.MarkComponentPaint(h.captured)
	h.captured = RootID
	h.captureBtn = 0
}

func (h *Host) validatePointerCapture(prevComp Component) {
	if h.captured == RootID {
		return
	}
	if _, ok := h.registry[h.captured]; ok {
		return
	}
	if prevComp != nil {
		if cc, ok := prevComp.(PointerCaptureCanceller); ok {
			cc.CancelPointerCapture()
		}
	}
	h.clearPointerCapture()
	h.MarkPaint()
}

func (h *Host) collectScreen(c Component, parent ComponentID, ox, oy, depth int) {
	b := c.Bounds()
	h.screen[c.ID()] = Rect{X: ox + b.X, Y: oy + b.Y, W: b.W, H: b.H}
	h.depth[c.ID()] = depth
	if placer, ok := c.(ImagePlacer); ok && !b.Empty() {
		h.imagePlacers = append(h.imagePlacers, placer)
	}
	if surface, ok := c.(TouchSurface); ok && !b.Empty() {
		h.touchSurfaces = append(h.touchSurfaces, surface)
	}
	if track, ok := c.(scrollTrack); ok && !b.Empty() {
		h.scrollTracks = append(h.scrollTracks, track)
	}
	if painter, ok := c.(AheadPainter); ok && !b.Empty() {
		h.aheadPainters = append(h.aheadPainters, painter)
	}
	if divider, ok := c.(*SplitDivider); ok && !b.Empty() {
		h.dividers = append(h.dividers, divider)
	}
	if parent != RootID {
		h.parent[c.ID()] = parent
	}
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			h.Register(ch)
			// Child bounds are parent-local; screen = parent origin + child bounds
			h.collectScreen(ch, c.ID(), ox+b.X, oy+b.Y, depth+1)
		}
	}
}

// Parent is implemented by components that own children.
type Parent interface {
	Children() []Component
}

// Paint renders the tree into buf at (0,0).
func (h *Host) Paint(buf *surface.CellBuffer) {
	if h.root == nil {
		return
	}
	h.Layout()
	pctx := PaintContext{
		CaretHidden: h.caretHidden,

		Images:  h.images,
		Theme:   h.theme,
		Focused: !h.inactive && h.focused == h.root.ID(),
		Hovered: h.hovered == h.root.ID(),
		Frame:   h.frame,
	}
	h.paintNode(h.root, buf, 0, 0, pctx)
	h.joinLines(buf)
	h.paintTextSelection(buf)
	if h.pointerText {
		h.textBuffer = buf
	}
	h.paintBuffer = nil // full Paint may target a diagnostic buffer, not the retained surface
	h.paintedGeneration = h.paintGeneration
}

func (h *Host) paintNode(c Component, buf *surface.CellBuffer, ox, oy int, base PaintContext) {
	h.lastPaint.Components++
	pctx := base
	pctx.Focused = !h.inactive && h.focused == c.ID()
	pctx.Hovered = h.hovered == c.ID()
	pctx.Frame = h.frame
	c.Paint(buf, ox, oy, pctx)
	if p, ok := c.(Parent); ok {
		b := c.Bounds()
		for _, ch := range p.Children() {
			h.paintNode(ch, buf, ox+b.X, oy+b.Y, base)
		}
	}
}

// PaintStats counts actual component calls and cleared cells, not requested
// invalidations. It describes the last PaintRegions call.
type PaintStats struct {
	Full       bool
	Components int
	Cells      int
}

func (h *Host) LastPaintStats() PaintStats { return h.lastPaint }

// MarkComponentPaint advances the source generation of the root-child region
// containing id. The Host alone owns damage; controls do not retain frame
// caches. Unmounted identities are ignored (mounting itself invalidates layout).
func (h *Host) MarkComponentPaint(id ComponentID) {
	if h.root == nil || id == RootID {
		return
	}
	if id == h.root.ID() {
		h.MarkPaint()
		return
	}
	if h.registry[id] == nil {
		return
	}
	for parent := h.parent[id]; parent != RootID && parent != h.root.ID(); parent = h.parent[id] {
		id = parent
	}
	if h.componentPaint == nil {
		h.componentPaint = make(map[ComponentID]uint64)
	}
	h.paintGeneration++
	h.componentPaint[id] = h.paintGeneration
}

// MarkSubtreePaint invalidates a subtree that owns all background and ink in
// its bounds. Unlike MarkComponentPaint it need not repaint the containing
// root-child region. Callers must use it only for self-contained paint owners,
// not transparent controls that rely on an ancestor's ink. PaintRegions checks
// containment and sibling overlap after layout and falls back to full paint
// when independent painting is not geometrically safe.
func (h *Host) MarkSubtreePaint(id ComponentID) {
	if h.root == nil || h.registry[id] == nil {
		return
	}
	if id == h.root.ID() {
		h.MarkPaint()
		return
	}
	if h.componentPaint == nil {
		h.componentPaint = make(map[ComponentID]uint64)
	}
	h.paintGeneration++
	h.componentPaint[id] = h.paintGeneration
}

// isolatedPaintSubtree checks the mounted tree, not just the requested leaf:
// overflowing descendants or overlapping siblings at any depth require the
// ordinary complete traversal to preserve paint order.
func (h *Host) isolatedPaintSubtree(id ComponentID) bool {
	if h.registry[id] == nil {
		return false
	}
	r := h.screen[id]
	var contained func(Component) bool
	contained = func(c Component) bool {
		bounds := h.screen[c.ID()]
		if !bounds.Empty() && intersectRect(r, bounds) != bounds {
			return false
		}
		if p, ok := c.(Parent); ok {
			for _, child := range p.Children() {
				if !contained(child) {
					return false
				}
			}
		}
		return true
	}
	if !contained(h.registry[id]) {
		return false
	}
	for node := id; node != h.root.ID(); {
		parent := h.parent[node]
		bounds, exists := h.screen[parent]
		if !exists || intersectRect(r, bounds) != r {
			return false
		}
		if p, ok := h.registry[parent].(Parent); ok {
			for _, sibling := range p.Children() {
				if sibling.ID() != node && !intersectRect(r, h.screen[sibling.ID()]).Empty() {
					return false
				}
			}
		}
		node = parent
	}
	return true
}

// RefreshLayout re-derives geometry without declaring content changed. Layout
// compares mounted identity and bounds and invalidates only on an actual change.
// MarkLayout remains the conservative API for component layout/content edits.
func (h *Host) RefreshLayout() { h.needsLay = true }

// PaintRegions paints into a retained buffer whose background and exclusive
// root-child regions belong to this Host. Its root must be a paint-free layout
// container; regions must contain their descendants' ink. Overlapping regions
// conservatively use a full paint. Ordinary arbitrary trees use Paint instead.
// Geometry, mount, theme and target-buffer changes always clear the whole grid,
// including cells vacated by removed regions. Presentation never invalidates a
// source generation.
func (h *Host) PaintRegions(buf *surface.CellBuffer, background cell.Cell) {
	h.Layout()
	h.lastPaint = PaintStats{}
	if h.root == nil || buf == nil {
		return
	}
	full := h.paintBuffer != buf || h.paintWidth != buf.Width() || h.paintHeight != buf.Height() ||
		h.paintBackground != background || h.fullPaintGeneration > h.paintedGeneration
	p, ok := h.root.(Parent)
	var children []Component
	if ok {
		children = p.Children()
	} else {
		full = true
	}
	for i, a := range children {
		for _, b := range children[:i] {
			if !intersectRect(h.screen[a.ID()], h.screen[b.ID()]).Empty() {
				full = true
			}
		}
	}
	for id, generation := range h.componentPaint {
		if generation <= h.paintedGeneration {
			continue
		}
		if !h.isolatedPaintSubtree(id) {
			full = true
		}
		if d := &h.textDrag; d.selecting {
			if overlap := intersectRect(h.screen[id], d.clip); !overlap.Empty() && overlap != d.clip {
				full = true // clear all previous selection marks together
			}
		}
	}
	ctx := PaintContext{Theme: h.theme, Frame: h.frame, Images: h.images, CaretHidden: h.caretHidden}
	textRepainted := full
	if full {
		buf.Fill(background)
		h.lastPaint.Full = true
		h.lastPaint.Cells = buf.Width() * buf.Height()
		h.paintNode(h.root, buf, 0, 0, ctx)
	} else {
		var paintDamage func(Component)
		paintDamage = func(c Component) {
			if h.componentPaint[c.ID()] > h.paintedGeneration {
				r := h.screen[c.ID()]
				if !r.Empty() {
					textRepainted = textRepainted || h.textDrag.selecting && !intersectRect(r, h.textDrag.clip).Empty()
					buf.FillRect(r.ToSurfaceRect(), background)
					h.lastPaint.Cells += r.W * r.H
					bounds := c.Bounds()
					h.paintNode(c, buf, r.X-bounds.X, r.Y-bounds.Y, ctx)
				}
				return // an ancestor's repaint includes all descendant damage
			}
			if p, ok := c.(Parent); ok {
				for _, child := range p.Children() {
					paintDamage(child)
				}
			}
		}
		paintDamage(h.root)
	}
	h.joinLines(buf)
	if textRepainted {
		h.paintTextSelection(buf)
	}
	if h.pointerText {
		h.textBuffer = buf
	}
	h.paintBuffer, h.paintBackground = buf, background
	h.paintWidth, h.paintHeight = buf.Width(), buf.Height()
	h.paintedGeneration = h.paintGeneration
	clear(h.componentPaint)
}

// HitTest returns the topmost registered component containing screen (x,y).
// Preference order: greater tree depth, then smaller area (more specific).
func (h *Host) HitTest(x, y int) ComponentID {
	h.Layout()
	if h.root == nil || !h.root.Bounds().Contains(x, y) {
		return RootID
	}
	var best ComponentID
	bestPriority := -1
	bestDepth := -1
	bestArea := int(^uint(0) >> 1)
	for id, r := range h.screen {
		hitRect := r
		priority := 0
		if c := h.registry[id]; c != nil {
			if provider, ok := c.(PointerHitBoundsProvider); ok {
				hitRect = provider.PointerHitBounds(r)
				if hitRect != r {
					priority = 1
				}
				if parentID, ok := h.parent[id]; ok {
					hitRect = intersectRect(hitRect, h.screen[parentID])
				} else {
					hitRect = intersectRect(hitRect, Rect{W: h.width, H: h.height})
				}
			}
		}
		if !hitRect.Contains(x, y) {
			continue
		}
		if filter, ok := h.registry[id].(PointerHitFilter); ok && !filter.PointerHitAt(x-r.X, y-r.Y) {
			continue
		}
		d := h.depth[id]
		area := hitRect.W * hitRect.H
		if priority > bestPriority ||
			(priority == bestPriority && (d > bestDepth || (d == bestDepth && area < bestArea))) {
			bestPriority = priority
			bestDepth = d
			bestArea = area
			best = id
		}
	}
	return best
}

func intersectRect(a, b Rect) Rect {
	x0 := max(a.X, b.X)
	y0 := max(a.Y, b.Y)
	x1 := min(a.X+a.W, b.X+b.W)
	y1 := min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// ScreenRect returns the screen-absolute bounds of a registered component
// after the latest layout, or false if the component is not mounted. This is
// the single geometry source for pointer hit coordinates (Host.Handle builds
// EventContext.Locals from these same rects).
func (h *Host) ScreenRect(id ComponentID) (Rect, bool) {
	h.Layout()
	r, ok := h.screen[id]
	return r, ok
}

// Handle dispatches a message to the focused component, with pointer
// messages first updating hover and targeting the hit component.
func (h *Host) Handle(msg tea.Msg) EventResult {
	if h.root == nil {
		return EventResult{}
	}
	h.Layout()

	switch m := msg.(type) {
	case tea.MouseMotionMsg:
		if h.textDrag.active {
			return h.moveTextDrag(m)
		}
		hit := h.HitTest(m.X, m.Y)
		if hit != h.hovered {
			h.SetHovered(hit)
		}
		id := h.pointerDispatchTarget(hit, m.Button, false)
		return h.dispatchTo(id, m.X, m.Y, msg)
	case tea.MouseClickMsg:
		if m.Button == tea.MouseLeft && !h.textDrag.active {
			h.endTextDrag()
		}
		if h.beginTextDrag(m) {
			return EventResult{Handled: true, Invalidate: InvalidateFocus}
		}
		h.ResetWheelGesture()
		hit := h.HitTest(m.X, m.Y)
		if h.coarse {
			hit = h.touchSlop(hit, m.X, m.Y)
		}
		id := h.resolvePointerTarget(hit)
		return h.dispatchPointerPress(id, m, !h.inactive && h.focused == id)
	case tea.MouseReleaseMsg:
		if h.textDrag.active && m.Button == tea.MouseLeft {
			return h.releaseTextDrag(m)
		}
		return h.dispatchPointerRelease(m)
	case tea.MouseWheelMsg:
		if m.Mod != h.wheelModifiers {
			h.ResetWheelGesture()
			h.wheelModifiers = m.Mod
		}
		hit := h.HitTest(m.X, m.Y)
		id := h.resolvePointerTarget(hit)
		if target, ok := h.registry[id].(WheelTargetProvider); ok {
			requested := target.WheelTarget()
			for ancestor := id; ancestor != RootID; ancestor = h.parent[ancestor] {
				if ancestor == requested {
					id = requested
					break
				}
			}
		}
		if h.FocusScopeModal() && !h.FocusWithinScope(id) {
			h.ResetWheelGesture()
			return EventResult{Handled: true}
		}
		// Native scroll phase markers are not exposed by terminal protocols.
		// Keep the first exact mounted target while its content moves under a
		// stationary pointer; deliberate movement/idle starts a fresh route.
		owner, fresh := h.wheel.ResolveScope(time.Now(), m.X, m.Y, string(id), string(id), false)
		if fresh {
			if target, ok := h.wheelTarget.(WheelTargetResetter); ok {
				target.ResetWheelGesture()
			}
			h.wheelTarget = h.registry[id]
			h.wheelBounds = h.screen[id]
		} else {
			id = ComponentID(owner)
		}
		return h.dispatchTo(id, m.X, m.Y, msg)
	default:
		switch m := msg.(type) {
		case tea.KeyPressMsg:
			h.ResetWheelGesture()
			if result := h.HandlePointerTextSelectionKey(m); result.Handled {
				return result
			}
		case tea.BlurMsg:
			h.ResetWheelGesture()
		}
		id := h.focused
		if id == RootID {
			id = h.root.ID()
		}
		result := h.dispatchTo(id, 0, 0, msg)
		if key, ok := msg.(tea.KeyPressMsg); ok {
			return h.moveTabFocus(key, result)
		}
		return result
	}
}

// ResetWheelGesture releases only wheel ownership, never pointer capture.
func (h *Host) ResetWheelGesture() {
	if target, ok := h.wheelTarget.(WheelTargetResetter); ok {
		target.ResetWheelGesture()
	}
	h.wheel.Reset()
	h.wheelTarget = nil
	h.wheelBounds = Rect{}
	h.wheelModifiers = 0
}

// Deliver dispatches a non-pointer message to one mounted component
// regardless of focus. Owner-keyed asynchronous results (a Ctrl+V clipboard
// read) re-enter through the exact component that requested them, so
// composite controls see the paste in their own Handle like a bracketed paste.
func (h *Host) Deliver(id ComponentID, msg tea.Msg) EventResult {
	if h.root == nil || h.registry[id] == nil {
		return EventResult{}
	}
	h.Layout()
	return h.dispatchTo(id, 0, 0, msg)
}

func (h *Host) pointerDispatchTarget(hit ComponentID, btn tea.MouseButton, isRelease bool) ComponentID {
	if h.captured != RootID && (!isRelease || btn == h.captureBtn) {
		if _, ok := h.registry[h.captured]; ok {
			return h.captured
		}
		h.CancelPointerCapture()
	}
	return h.resolvePointerTarget(hit)
}

// resolvePointerTarget walks from the hit component toward the root while
// descendants declare PointerPolicyPassthrough, returning the component that
// should receive pointer messages (deepest non-passthrough ancestor).
func (h *Host) resolvePointerTarget(hit ComponentID) ComponentID {
	id := hit
	for id != RootID {
		c, ok := h.registry[id]
		if !ok {
			break
		}
		pp, ok := c.(PointerPolicyProvider)
		if !ok || pp.PointerPolicy() != PointerPolicyPassthrough {
			return id
		}
		parentID, ok := h.parent[id]
		if !ok {
			return id
		}
		id = parentID
	}
	if id == RootID && h.root != nil {
		return h.root.ID()
	}
	return id
}

// Focus redirects are restricted to mounted ancestors in this Host.
func (h *Host) focusPointerTarget(id ComponentID) {
	if redirect, ok := h.registry[id].(PointerFocusRedirect); ok {
		wanted := redirect.PointerFocusTarget()
		for owner := h.parent[id]; owner != RootID; owner = h.parent[owner] {
			if owner == wanted {
				h.Focus(owner)
				return
			}
		}
	}
	h.Focus(id)
}

func (h *Host) dispatchPointerPress(id ComponentID, msg tea.MouseClickMsg, wasFocused bool) EventResult {
	if id != RootID {
		h.focusPointerTarget(id)
	}
	res := h.dispatchToWithPressFocus(id, msg.X, msg.Y, msg, wasFocused)
	if msg.Button == tea.MouseLeft && res.Handled {
		h.CapturePointer(id, msg.Button)
	}
	return res
}

func (h *Host) dispatchPointerRelease(msg tea.MouseReleaseMsg) EventResult {
	hit := h.HitTest(msg.X, msg.Y)
	id := h.pointerDispatchTarget(hit, msg.Button, true)
	res := h.dispatchTo(id, msg.X, msg.Y, msg)
	h.ReleasePointer(msg.Button)
	return res
}

func (h *Host) dispatchTo(id ComponentID, sx, sy int, msg tea.Msg) EventResult {
	return h.dispatchToWithPressFocus(id, sx, sy, msg, false)
}

func (h *Host) dispatchToWithPressFocus(id ComponentID, sx, sy int, msg tea.Msg, wasFocused bool) EventResult {
	c, ok := h.registry[id]
	if !ok || c == nil {
		if h.root != nil {
			c = h.root
			id = h.root.ID()
		} else {
			return EventResult{}
		}
	}
	r := h.screen[id]
	ectx := EventContext{
		clipboardCopy:      h.copyText,
		Theme:              h.theme,
		Focused:            h.focused == id,
		FocusedBeforePress: wasFocused,
		LocalX:             sx - r.X,
		LocalY:             sy - r.Y,
		ScreenX:            sx,
		ScreenY:            sy,
	}
	evt := NormalizeEvent(msg)
	if evt.Kind == EventMouseWheel {
		if evt.Finger = h.coarse; !evt.Finger {
			evt.rows = h.effort.Rows(time.Now(), evt.MouseWheel.Button)
		}
	}
	res := c.Handle(ectx, evt)
	res = h.bubbleAction(id, sx, sy, res)
	// Unhandled key presses bubble to ancestors. Pointer/paste stay leaf-only
	// so hit-tested targets and text editors keep exclusive ownership of those
	// events. Bubbling stops at the first ancestor that handles the key and
	// never leaves this Host; modal overlays stay contained by viewmodel
	// routing keys only into the focused floating-window Host.
	if !res.Handled {
		if evt.IsKey() {
			res = h.bubbleUnhandledKey(id, sx, sy, evt, res)
		}
	}
	if res.Invalidate&InvalidateLayout != 0 {
		h.MarkLayout()
	}
	if res.Invalidate&InvalidatePaint != 0 || res.Invalidate&InvalidateLayout != 0 {
		h.MarkComponentPaint(id)
	}
	if res.Invalidate&InvalidateFocus != 0 {
		h.MarkComponentPaint(id)
	}
	if res.Action != nil && res.Action.ID == "ui.focus" {
		if h.needsLay {
			h.Layout()
		}
		if focusID, ok := res.Action.Payload.(ComponentID); ok && h.Focus(focusID) {
			res.Action = nil
			res.Handled = true
			res.Invalidate |= InvalidateFocus | InvalidatePaint
		}
	}
	if res.Action != nil && res.Action.ID == "ui.capture" {
		var btn tea.MouseButton
		switch m := msg.(type) {
		case tea.MouseClickMsg:
			btn = m.Button
		case tea.MouseMotionMsg:
			btn = m.Button
		}
		if btn != tea.MouseNone {
			captureID := id
			if pid, ok := res.Action.Payload.(ComponentID); ok {
				captureID = pid
			}
			if h.CapturePointer(captureID, btn) {
				res.Action = nil
				res.Handled = true
			}
		}
	}
	return res
}

// bubbleUnhandledKey walks from the focused leaf toward the root, offering
// each ancestor a chance to Handle the key. Stops at the first Handled result.
func (h *Host) bubbleUnhandledKey(source ComponentID, sx, sy int, evt Event, result EventResult) EventResult {
	current := source
	for {
		parentID, ok := h.parent[current]
		if !ok {
			break
		}
		parent := h.registry[parentID]
		if parent == nil {
			break
		}
		r := h.screen[parentID]
		ectx := EventContext{
			clipboardCopy: h.copyText,
			Theme:         h.theme,
			Focused:       h.focused == parentID,
			LocalX:        sx - r.X,
			LocalY:        sy - r.Y,
			ScreenX:       sx,
			ScreenY:       sy,
		}
		childRes := parent.Handle(ectx, evt)
		if childRes.Invalidate != 0 {
			h.MarkComponentPaint(parentID)
		}
		result = result.Merge(childRes)
		result = h.bubbleAction(parentID, sx, sy, result)
		if childRes.Handled {
			break
		}
		current = parentID
	}
	return result
}

// RunAction runs action as if a control inside the component id had sent it:
// the component answers first, then its parents. A command that stands
// outside the component, such as one in a phone's app bar, uses it.
func (h *Host) RunAction(id ComponentID, action Action) EventResult {
	result := EventResult{Handled: true, Action: &action}
	owner, ok := h.registry[id]
	if !ok {
		return EventResult{}
	}
	if handler, ok := owner.(ActionHandler); ok {
		r := h.screen[id]
		response := handler.HandleAction(EventContext{clipboardCopy: h.copyText, Theme: h.theme, Focused: h.focused == id, LocalX: -r.X, LocalY: -r.Y}, action)
		if response.Handled {
			if response.Invalidate != 0 {
				h.MarkComponentPaint(id)
			}
			action := response.Action
			result = result.Merge(response)
			result.Action = action
		}
	}
	return h.bubbleAction(id, 0, 0, result)
}

func (h *Host) bubbleAction(source ComponentID, sx, sy int, result EventResult) EventResult {
	action := result.Action
	if action != nil && (action.ID == FileLinkActionID || action.ID == WebLinkActionID || action.ID == ImageLinkActionID) {
		// Links belong to the shell (see link.go): no container in between
		// may consume one, so a link opens the same way on every surface.
		return result
	}
	current := source
	for action != nil {
		parentID, ok := h.parent[current]
		if !ok {
			break
		}
		parent := h.registry[parentID]
		handler, ok := parent.(ActionHandler)
		if !ok {
			current = parentID
			continue
		}
		r := h.screen[parentID]
		response := handler.HandleAction(EventContext{
			clipboardCopy: h.copyText,
			Theme:         h.theme, Focused: h.focused == parentID,
			LocalX: sx - r.X, LocalY: sy - r.Y, ScreenX: sx, ScreenY: sy,
		}, *action)
		if !response.Handled {
			current = parentID
			continue
		}
		if response.Invalidate != 0 {
			h.MarkComponentPaint(parentID)
		}
		result = result.Merge(response)
		result.Action = response.Action
		action = response.Action
		current = parentID
	}
	return result
}

// NeedsPaint reports whether a repaint is pending.
func (h *Host) NeedsPaint() bool { return h.paintGeneration != h.paintedGeneration || h.needsLay }

// MarkPaint requests a repaint.
func (h *Host) MarkPaint() {
	h.paintGeneration++
	h.fullPaintGeneration = h.paintGeneration
}

// MarkLayout requests relayout.
func (h *Host) MarkLayout() {
	h.needsLay = true
	h.MarkPaint()
}

// FillRect is a paint helper: fills a rect in buf with a cell.
func FillRect(buf *surface.CellBuffer, originX, originY int, r Rect, c cell.Cell) {
	if c.Width == 1 {
		// The surface handles clipping and repairs wide cells at both edges.
		// Repeat ordinary backgrounds by row, not by individual cell writes.
		r.X += originX
		r.Y += originY
		buf.FillRect(r.ToSurfaceRect(), c)
		return
	}
	for y := 0; y < r.H; y++ {
		for x := 0; x < r.W; x++ {
			buf.Set(originX+r.X+x, originY+r.Y+y, c)
		}
	}
}
