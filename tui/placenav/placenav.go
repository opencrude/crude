// Package placenav retains the shell's Back and Forward places. It has no
// shell, filesystem, or async ownership; the caller restores chosen places.
package placenav

import (
	"crude/tui/editor"
	"crude/tui/textsource"
	"crude/tui/window"
	"slices"
)

const jumpLines = 10
const limit = 64

// Location is a tab and, for documents, its exact caret and scroll position.
type Location struct {
	Tab     window.TabID
	Group   window.GroupID
	Record  string // an item inside a collection tab, never draft values
	Section string // the item's selected subpage
	Path    string
	Caret   editor.SourcePosition
	ScrollY int
	Window  textsource.Place
}

// History coalesces nearby places and retains bounded Back and Forward paths.
// Its zero value is an empty history; keep it on the owning shell loop.
type History struct {
	back, forward []Location
	current       Location
	observed      bool
}

// Observe records tab changes and large caret jumps during ordinary input.
func (h *History) Observe(loc Location) {
	if !h.observed {
		h.Arrive(loc)
		return
	}
	cur := h.current
	switch {
	case cur.Tab == loc.Tab && cur.Record == loc.Record && cur.Section == loc.Section || cur.Tab == 0 && cur.Path != "" && cur.Path == loc.Path:
		if loc.Path != "" && lineDistance(loc.Caret.Line, cur.Caret.Line) >= jumpLines {
			h.push(cur)
		}
	default:
		h.push(cur)
	}
	h.current = loc
}

// BeforeLeaving updates the last position in the file before a tab switch.
func (h *History) BeforeLeaving(loc Location, exists func(window.TabID) bool) {
	if h.observed && h.current.Tab != loc.Tab && h.current.Tab != 0 && exists(h.current.Tab) {
		h.push(h.current)
	}
	h.Arrive(loc)
}

// RecordOrigin keeps this place even for an explicit jump within the same line.
func (h *History) RecordOrigin(loc Location) { h.push(loc); h.Arrive(loc) }

// Arrive updates the current place without changing either navigation stack.
func (h *History) Arrive(loc Location) { h.current, h.observed = loc, true }

// Ascend records a return to the parent of the current record. Forward can
// reopen that record, but sibling visits are not intermediate parents.
func (h *History) Ascend(parent Location) {
	for len(h.back) > 0 && h.back[len(h.back)-1].Tab == parent.Tab {
		h.back[len(h.back)-1] = Location{}
		h.back = h.back[:len(h.back)-1]
	}
	h.forward = appendBounded(h.forward, h.current)
	h.Arrive(parent)
}

// RecentPaths lists the files of the visited places, the last one first. The
// file of the current place is not one of them.
func (h *History) RecentPaths() []string {
	seen := map[string]bool{"": true, h.current.Path: true}
	var paths []string
	for _, stack := range [][]Location{h.back, h.forward} {
		for _, loc := range slices.Backward(stack) {
			if !seen[loc.Path] {
				seen[loc.Path] = true
				paths = append(paths, loc.Path)
			}
		}
	}
	return paths
}

func (h *History) push(loc Location) {
	n := len(h.back)
	if n > 0 && same(h.back[n-1], loc) {
		h.back[n-1] = loc
	} else {
		h.back = appendBounded(h.back, loc)
	}
	clear(h.forward)
	h.forward = h.forward[:0]
}

func appendBounded(stack []Location, loc Location) []Location {
	if len(stack) >= limit {
		copy(stack, stack[1:])
		stack = stack[:len(stack)-1]
	}
	return append(stack, loc)
}

func same(l, o Location) bool {
	return l.Tab == o.Tab && l.Record == o.Record && l.Section == o.Section && l.Path == o.Path && l.Window == o.Window && lineDistance(l.Caret.Line, o.Caret.Line) < jumpLines
}

func lineDistance(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

func (h *History) stacks(back bool) (src, dst *[]Location) {
	if back {
		return &h.back, &h.forward
	}
	return &h.forward, &h.back
}

// CanMove reports whether a path contains at least one reachable place.
func (h *History) CanMove(back bool, reachable func(Location) bool) bool {
	src, _ := h.stacks(back)
	for i := range slices.Backward(*src) {
		if reachable((*src)[i]) {
			return true
		}
	}
	return false
}

// Move transfers to the next reachable place without reopening it on behalf
// of the shell. Closed places that cannot reopen are discarded.
func (h *History) Move(back bool, current Location, hasCurrent bool, reachable func(Location) bool) (Location, bool) {
	src, dst := h.stacks(back)
	for len(*src) > 0 {
		i := len(*src) - 1
		loc := (*src)[i]
		(*src)[i] = Location{}
		*src = (*src)[:i]
		if !reachable(loc) {
			continue
		}
		if hasCurrent {
			*dst = appendBounded(*dst, current)
		}
		h.Arrive(loc)
		return loc, true
	}
	return Location{}, false
}
