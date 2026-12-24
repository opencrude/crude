package wm

// homePlace is where a window belongs, on the screen that it was put on.
type homePlace struct {
	x, y, w, h       int
	screenW, screenH int // 0 when the screen is not known
}

// remember keeps the current place as the home of the window, once: a second
// smaller screen does not make a home of the first one.
func (fw *FloatingWindow) remember(screenW, screenH int) {
	if fw.home == nil {
		fw.home = &homePlace{x: fw.x, y: fw.y, w: fw.w, h: fw.h, screenW: screenW, screenH: screenH}
	}
}

// fitHome places the window on a screen as near to its home as the screen
// allows. A dialog keeps its part of the free space on each side, so that one
// in the middle stays there. Another window moves only when it must.
func (fw *FloatingWindow) fitHome(screenW, screenH int) bool {
	home := fw.home
	w, h := min(home.w, screenW), min(home.h, screenH)
	if text, ok := fw.Content.(interface{ HeightAt(w, maxH int) int }); ok && fw.modal && w < home.w {
		h = min(max(h, text.HeightAt(w, screenH)), screenH) // the text wraps to more rows
	}
	x, y := min(home.x, screenW-w), min(home.y, screenH-h)
	if fw.modal {
		x, y = spread(home.x, home.screenW-home.w, screenW-w), spread(home.y, home.screenH-home.h, screenH-h)
	}
	x, y = max(0, x), max(0, y)
	if w == fw.w && h == fw.h && x == fw.x && y == fw.y {
		return false
	}
	// Terminal bounds take priority over the window's preferred minimum.
	// Keep that minimum for subsequent pointer resizing.
	fw.w, fw.h, fw.x, fw.y = w, h, x, y
	fw.computeContentArea()
	fw.MarkContentDirty()
	fw.SetDragging(false)
	fw.SetResizing(false, EdgeNone)
	return true
}

// spread is the start of a window that had free cells beside it and now has
// room of them.
func spread(start, free, room int) int {
	if free <= 0 || start < 0 || start > free {
		return min(start, room)
	}
	return (start*room + free/2) / free
}

// Pin puts the window where the screen wants it, such as a phone sheet at the
// bottom edge. The size limits of the window do not apply, and a pointer does
// not move or resize it. Unpin takes the window home.
func (fw *FloatingWindow) Pin(x, y, w, h, screenW, screenH int) {
	fw.remember(screenW, screenH)
	fw.pinned = true
	fw.x, fw.y, fw.w, fw.h = x, y, max(1, w), max(1, h)
	fw.computeContentArea()
	fw.MarkContentDirty()
}

// Pinned reports that the screen controls the place of the window.
func (fw *FloatingWindow) Pinned() bool { return fw.pinned }

// Unpin takes a pinned window back to its home.
func (fw *FloatingWindow) Unpin(screenW, screenH int) {
	if !fw.pinned {
		return
	}
	fw.pinned = false
	if fw.home != nil {
		fw.fitHome(screenW, screenH)
	}
	ClampSize(fw)
	fw.computeContentArea()
	fw.MarkContentDirty()
}
