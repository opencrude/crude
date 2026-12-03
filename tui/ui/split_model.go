package ui

import "math"

// ActionSplitResize is emitted by SplitDivider after a drag or keyboard
// nudge so parents that own outer geometry (the shell sidebar) can apply
// the new first-pane size.
const ActionSplitResize = "split.resize"

// SplitResize is the payload of ActionSplitResize.
type SplitResize struct {
	ID    ComponentID
	First int
}

// SplitModel is the shared size + drag state for a two-pane split. SplitPane
// uses it to lay out two children; product screens with custom multi-child
// columns bind a SplitDivider to the same model and read FirstSize/Resolve
// from Layout.
type SplitModel struct {
	dir          Direction // Horizontal = side-by-side, Vertical = stacked
	fraction     float64
	first        int // -1 = derive from fraction
	defaultSize  func(total int) int
	proportional bool
	dividerSize  int
	minFirst     int
	minSecond    int
	maxFirst     int // 0 = no extra cap beyond minSecond
	dragging     bool
	dragPointer  int
	dragFirst    int
	collapsible  bool
	collapsed    SplitSide
}

// SplitSide names one pane of a split.
type SplitSide uint8

const (
	SplitNone SplitSide = iota
	SplitFirst
	SplitSecond
)

// SetCollapsible lets the divider hide either pane. Splits that own their
// visibility elsewhere (the shell sidebar) leave it off.
func (m *SplitModel) SetCollapsible(v bool) {
	if m != nil {
		m.collapsible = v
		if !v {
			m.collapsed = SplitNone
		}
	}
}

func (m *SplitModel) Collapsible() bool { return m != nil && m.collapsible }

// Collapsed reports the hidden pane, if any.
func (m *SplitModel) Collapsed() SplitSide {
	if m == nil {
		return SplitNone
	}
	return m.collapsed
}

// ToggleCollapsed hides side, or restores it when it is the hidden one.
// Hiding one side while the other is hidden restores the other first.
func (m *SplitModel) ToggleCollapsed(side SplitSide) {
	if m == nil || !m.collapsible {
		return
	}
	if m.collapsed == side {
		m.collapsed = SplitNone
		return
	}
	if m.collapsed != SplitNone {
		m.collapsed = SplitNone
		return
	}
	m.collapsed = side
}

// NewSplitModel creates a split model with a 0.5 fraction and 1-cell divider.
func NewSplitModel(dir Direction) *SplitModel {
	return &SplitModel{
		dir:         dir,
		fraction:    0.5,
		first:       -1,
		dividerSize: 1,
	}
}

// Clone retains layout preferences without sharing pointer-drag state. It is
// used to resolve a non-mutating prospective pane layout before a tab drop.
func (m *SplitModel) Clone() *SplitModel {
	if m == nil {
		return nil
	}
	copy := *m
	copy.CancelDrag()
	return &copy
}

// SetDirection changes the split axis across responsive layouts. A size
// measured on the old axis is no longer a valid divider position.
func (m *SplitModel) SetDirection(d Direction) {
	if m.dir != d {
		m.CancelDrag()
		m.dir = d
		m.first = -1
	}
}

// Dir reports the split axis.
func (m *SplitModel) Dir() Direction {
	if m == nil {
		return Horizontal
	}
	return m.dir
}

// Fraction reports the divider position as a fraction of the main axis.
func (m *SplitModel) Fraction() float64 {
	if m == nil {
		return 0.5
	}
	return m.fraction
}

// SetFraction sets the initial position as a fraction and clears the previous size.
func (m *SplitModel) SetFraction(f float64) {
	if m == nil {
		return
	}
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	m.fraction = f
	m.defaultSize = nil
	m.first = -1
}

// SetDefaultSize supplies the layout's initial first-pane size for the available
// extent. An explicit size or fraction takes precedence.
func (m *SplitModel) SetDefaultSize(size func(total int) int) { m.defaultSize = size }

// SetProportionalResize keeps a dragged position proportional when the parent
// changes size. Explicit cell-count control operations still pin the width.
func (m *SplitModel) SetProportionalResize(enabled bool) { m.proportional = enabled }

// SetFirstSize pins the first pane to an absolute cell count. Drag and
// keyboard resize use this path.
func (m *SplitModel) SetFirstSize(n int) {
	if m == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	m.first = n
}

// HasFirstSize reports whether an absolute first-pane size is set (as
// opposed to a fraction that tracks container size).
func (m *SplitModel) HasFirstSize() bool {
	return m != nil && m.first >= 0
}

// FirstSize returns the last committed absolute first-pane size, or 0 when
// the model is still fraction-driven.
func (m *SplitModel) FirstSize() int {
	if m == nil || m.first < 0 {
		return 0
	}
	return m.first
}

// SetDividerSize sets the divider thickness in cells.
func (m *SplitModel) SetDividerSize(d int) {
	if m == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	m.dividerSize = d
}

// DividerSize returns the configured divider thickness.
func (m *SplitModel) DividerSize() int {
	if m == nil {
		return 1
	}
	return m.dividerSize
}

// SetMinSizes sets the minimum first and second pane sizes. When the
// container is too small to honor both, Resolve shrinks them.
func (m *SplitModel) SetMinSizes(first, second int) {
	if m == nil {
		return
	}
	if first < 0 {
		first = 0
	}
	if second < 0 {
		second = 0
	}
	m.minFirst = first
	m.minSecond = second
}

// SetMaxFirst caps the first pane independently of the second-pane minimum.
// Zero means no extra cap.
func (m *SplitModel) SetMaxFirst(n int) {
	if m == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	m.maxFirst = n
}

// Dragging reports an in-progress pointer drag.
func (m *SplitModel) Dragging() bool {
	return m != nil && m.dragging
}

// beginDrag snapshots the pointer's main-axis position and the current
// first-pane size. pointer is a screen X (horizontal) or Y (vertical).
func (m *SplitModel) beginDrag(pointer, currentFirst int) {
	m.dragging = true
	m.dragPointer = pointer
	m.dragFirst = max(0, currentFirst)
}

func (m *SplitModel) dragSize(pointer int) int { return m.dragFirst + pointer - m.dragPointer }

// CancelDrag ends tracking without reverting the live resize.
func (m *SplitModel) CancelDrag() {
	if m == nil {
		return
	}
	m.dragging = false
	m.dragPointer = 0
	m.dragFirst = 0
}

func (m *SplitModel) clampFirst(first int) int {
	if first < m.minFirst {
		first = m.minFirst
	}
	if m.maxFirst > 0 && first > m.maxFirst {
		first = m.maxFirst
	}
	if first < 0 {
		first = 0
	}
	return first
}

// Resolve distributes mainTotal cells into first pane, divider, and second
// pane. It does not mutate the model (fraction-driven splits keep tracking
// the container). After a drag, the absolute first size is clamped into the
// current container.
func (m *SplitModel) Resolve(mainTotal int) (first, divider, second int) {
	if m == nil {
		return 0, 0, mainTotal
	}
	first = m.first
	if first < 0 {
		if m.defaultSize != nil {
			first = m.defaultSize(max(0, mainTotal))
		} else {
			first = int(float64(mainTotal) * m.fraction)
		}
	}
	return m.resolve(mainTotal, first)
}

// ResolveRects projects the split onto a single parent-local rectangle without
// laying out or mounting a component. Use it for prospective layouts.
func (m *SplitModel) ResolveRects(area Rect) (first, handle, second Rect) {
	first, handle, second = area, area, area
	if m.Dir() == Vertical {
		a, gap, b := m.Resolve(area.H)
		first.H, handle.H, second.H = a, gap, b
		handle.Y += a
		second.Y += a + gap
	} else {
		a, gap, b := m.Resolve(area.W)
		first.W, handle.W, second.W = a, gap, b
		handle.X += a
		second.X += a + gap
	}
	return first, handle, second
}

func (m *SplitModel) commitResize(first, total int) {
	if m.proportional && total > 0 {
		// Avoid floating point round-down to the previous cell at this extent.
		m.SetFraction(math.Nextafter(float64(first)/float64(total), 1))
	} else {
		m.SetFirstSize(first)
	}
}

func (m *SplitModel) resolve(mainTotal, preferred int) (first, divider, second int) {
	divider = min(m.dividerSize, max(0, mainTotal))
	remain := mainTotal - divider
	remain = max(0, remain)
	// A hidden pane keeps the divider at its edge so the restore control
	// stays reachable.
	switch m.collapsed {
	case SplitFirst:
		return 0, divider, remain
	case SplitSecond:
		return remain, divider, 0
	}
	first = max(0, min(remain, preferred))
	if m.minFirst+m.minSecond <= remain {
		first = max(m.minFirst, min(remain-m.minSecond, first))
	}
	if m.maxFirst > 0 {
		first = min(m.maxFirst, first)
	}
	return first, divider, remain - first
}

// PointerMain returns the main-axis screen coordinate for this split.
func (m *SplitModel) PointerMain(screenX, screenY int) int {
	if m != nil && m.dir == Vertical {
		return screenY
	}
	return screenX
}
