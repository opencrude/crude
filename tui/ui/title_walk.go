package ui

import (
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TitleWalk lets a person read a title that does not fit: while the pointer
// rests on its row, the title walks slowly to its end, waits there, and starts
// again. An owner has one for its list, because the pointer is on one row. It
// calls Begin at the start of each paint and Write for the title under the
// pointer. While Walking, the owner paints again after NextStep.
type TitleWalk struct {
	title   string
	width   int
	since   int // the frame of the first paint with this title
	hidden  int // the columns that do not fit
	walking bool
}

// The pace of a walk, in milliseconds. It is slow enough to read along, and a
// pointer that only passes moves nothing.
const (
	walkRest = 700  // before the first step
	walkStep = 130  // for each column
	walkEnd  = 1800 // at the end of the title
)

// Begin starts a paint. Without a Write after it, the walk ends.
func (w *TitleWalk) Begin() { w.walking = false }

// Walking reports whether the last paint showed a title that walks.
func (w *TitleWalk) Walking() bool { return w.walking }

// NextStep is the time until the title moves.
func (w *TitleWalk) NextStep(frame int) time.Duration {
	at, moment := w.place(frame)
	wait := walkStep - (moment-walkRest)%walkStep
	switch {
	case moment < walkRest:
		wait = walkRest - moment
	case at == w.hidden:
		wait = w.round() - moment
	}
	return time.Duration(max(1, wait)) * time.Millisecond
}

func (w *TitleWalk) round() int { return walkRest + w.hidden*walkStep + walkEnd }

// place is the first column on show and the moment in this round.
func (w *TitleWalk) place(frame int) (column, moment int) {
	moment = max(0, frame-w.since) % w.round()
	if moment < walkRest {
		return 0, moment
	}
	return min(w.hidden, (moment-walkRest)/walkStep+1), moment
}

// Write is WriteTitle for the title under the pointer.
func (w *TitleWalk) Write(buf *surface.CellBuffer, x, y, width int, text string, ink, fill cell.Color, attr cell.Attrs, tokens *TokenSet, frame int) int {
	hidden := rendering.VisibleWidth(text) - width
	if hidden <= 0 || width < 8 {
		return WriteTitle(buf, x, y, width, text, ink, fill, attr, tokens)
	}
	if text != w.title || width != w.width || frame < w.since {
		*w = TitleWalk{title: text, width: width, since: frame}
	}
	w.hidden, w.walking = hidden, true
	column, _ := w.place(frame)
	if column == 0 {
		return WriteTitle(buf, x, y, width, text, ink, fill, attr, tokens)
	}
	rest := rendering.SkipVisualPrefix(text, column)
	// A wide character at the start leaves a blank column, so the text does not
	// jump by two.
	lead := rendering.VisibleWidth(rest) - (rendering.VisibleWidth(text) - column)
	lead = max(0, -lead)
	end := WriteTitle(buf, x+lead, y, width-lead, rest, ink, fill, attr, tokens)
	if tokens.Chips() && ink.Type == cell.ColorTrueColor && fill.Type == cell.ColorTrueColor {
		fadeStart(buf, x, y, end, ink, fill)
	}
	return end
}

// fadeStart fades the first characters of a title that goes on to the left.
func fadeStart(buf *surface.CellBuffer, x, y, end int, ink, fill cell.Color) {
	if y < 0 || y >= buf.Height() {
		return
	}
	row := buf.Row(y)
	for part, at := 0, max(0, x); at < min(end, len(row)) && part < len(fadeParts); at++ {
		row[at].FG = ink.Blend(fill, fadeParts[part])
		if at+1 < len(row) && row[at+1].Width != 0 {
			part++
		}
	}
}
