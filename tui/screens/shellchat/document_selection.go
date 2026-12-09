package shellchat

import (
	"sort"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
)

// A reader's shifted navigation extends the same range a drag would select.
// Without a range, it starts at the top of the current viewport.
func (s *Screen) extendDocumentSelection(key tea.KeyPressMsg) bool {
	if key.Mod != tea.ModShift || len(s.paintState.globalStart) != len(s.rows) || s.ScrollModel().Content() == 0 {
		return false
	}
	switch key.Code {
	case tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd:
	default:
		return false
	}
	ts := &s.selection
	if !ts.HasActive() {
		ts.Clear()
		ts.selAnchorLine = s.ScrollModel().Offset()
		ts.selEndLine = ts.selAnchorLine
		ts.sourceID = s.rowsSourceID
	}
	y, x := ts.selEndLine, ts.selEndCol
	last := s.ScrollModel().Content() - 1
	width := s.documentLineWidth(y)
	switch key.Code {
	case tea.KeyLeft:
		if x > 0 {
			x, _ = s.pressedUnit(y, x-1)
		} else if y > 0 {
			y--
			x = s.documentLineWidth(y)
		}
	case tea.KeyRight:
		if x < width {
			_, end := s.pressedUnit(y, x)
			x = max(end, x+1)
		} else if y < last {
			y++
			x = 0
		}
	case tea.KeyHome:
		x = 0
	case tea.KeyEnd:
		x = width
	case tea.KeyUp, tea.KeyDown:
		delta := 1
		if key.Code == tea.KeyUp {
			delta = -1
		}
		y = max(0, min(last, y+delta))
		x = min(x, s.documentLineWidth(y))
		x, _ = s.pressedUnit(y, x)
	}
	ts.selEndLine, ts.selEndCol = y, x
	s.ScrollModel().EnsureVisible(y)
	s.syncDocumentSelection()
	return true
}

func (s *Screen) documentLineWidth(line int) int {
	starts := s.paintState.globalStart
	i := sort.Search(len(starts), func(i int) bool { return starts[i] > line }) - 1
	if i >= 0 && line-starts[i] < len(s.rows[i].Lines) {
		return rendering.VisibleWidth(s.rows[i].Lines[line-starts[i]])
	}
	return 0
}
