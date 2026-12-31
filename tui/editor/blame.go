package editor

import (
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// BlameClick identifies the committed source line displayed at press time.
// A blank line in the lane has an empty hash and can only hide the lane.
type BlameClick struct {
	Editor   *Editor
	Revision uint64
	GitBlameLine
}

// HasGitAnnotation includes tracked files without any working changes.
func (e *Editor) HasGitAnnotation() bool { return e.Primary().gitLoaded }

// BlameShown reports the view's choice, including while its pane is too narrow.
func (e *Editor) BlameShown() bool { return e.blameColumn }

// SetBlameShown changes only this view. The document and its Git facts are shared.
func (e *Editor) SetBlameShown(show bool) {
	if e.blameColumn == show {
		return
	}
	e.CancelPointerCapture()
	e.ClearHover()
	e.ClearPointerTarget()
	e.pendingReveal = e.pendingReveal || e.inlayCaretVisible()
	e.blameColumn, e.blameHoverRow = show, 0
}

// The lane is an age and, with room, a short name before it. The exact time
// and the full name are in the tooltip.
const (
	blameAuthorW = 10
	blameAgeLane = 1 + ui.ShortAgeWidth + 1
	blameLane    = 1 + blameAuthorW + blameAgeLane
	// minBlameView is the narrowest view with a lane, and minBlameNames the
	// narrowest one that also shows the names.
	minBlameView  = 40
	minBlameNames = 88
)

func (e *Editor) blameWidth() int {
	switch {
	case !e.blameColumn || e.inline || e.viewW < minBlameView:
		return 0
	case e.viewW < minBlameNames || e.phone:
		return blameAgeLane
	}
	return blameLane
}

// BlameAtPoint maps editor-local cells with the same visual rows as the source.
func (e *Editor) BlameAtPoint(x, y int) (BlameClick, bool) {
	if !e.open || x < 0 || x >= e.blameWidth() || y < 0 || y >= e.bodyHeight() {
		return BlameClick{}, false
	}
	hit := BlameClick{Editor: e, Revision: e.Revision()}
	row := e.rowAt(e.scrollRow() + y)
	if row.ghostRow == 0 && row.reviewRow == 0 && row.line < e.LineCount() {
		if b, ok := e.BlameAtLine(row.line); ok && !b.Uncommitted {
			hit.GitBlameLine = b
		}
	}
	return hit, true
}

// BlameHover resolves the pointer again after a scroll or an annotation update.
func (e *Editor) BlameHover() (GitBlameLine, ui.Rect) {
	if e.blameHoverRow == 0 {
		return GitBlameLine{}, ui.Rect{}
	}
	hit, _ := e.BlameAtPoint(0, e.blameHoverRow-1)
	return hit.GitBlameLine, ui.Rect{Y: e.blameHoverRow - 1, W: e.blameWidth(), H: 1}
}

// Tooltip says why the line changed, then who changed it and when.
func (b GitBlameLine) Tooltip() string {
	var details []string
	if b.Subject != "" {
		details = append(details, b.Subject, "")
	}
	author := b.Author
	if b.Email != "" {
		author += " <" + b.Email + ">"
	}
	commit := b.ShortHash
	if !b.When.IsZero() {
		commit = b.When.Local().Format("Jan 2, 2006 15:04") + " · " + commit
	}
	return rendering.SanitizeForTerminal(strings.Join(append(details, author, commit), "\n"))
}

// blamePaint is what the lane needs to know about the whole view.
type blamePaint struct {
	now      time.Time
	previous string // the commit of the row above
	hover    string // the commit under the pointer
	caret    string // the commit of the caret line
}

func (e *Editor) newBlamePaint() blamePaint {
	paint := blamePaint{now: time.Now()}
	hover, _ := e.BlameHover()
	paint.hover = hover.Hash
	if b, ok := e.BlameAtLine(e.cursor.Line); ok && !b.Uncommitted {
		paint.caret = b.Hash
	}
	return paint
}

// blameTint is the fill behind code of the commit under the pointer.
const blameTint = 0.07

// paintBlame names a commit on its first visible row, also when the view
// starts inside its lines. A quiet tint, stronger for newer commits, joins the
// rows below. Names stay muted so that the code leads; the commit of the caret
// line has full ink, as its line number has.
func (e *Editor) paintBlame(buf *surface.CellBuffer, y, width, line int, paint *blamePaint, bg cell.Color) {
	b, ok := e.BlameAtLine(line)
	if !ok || b.Uncommitted || b.Hash == "" || line >= e.LineCount() {
		buf.FillRect(surface.Rect{Y: y, W: width, H: 1}, cell.BlankCell(bg))
		paint.previous = ""
		return
	}
	accent := e.tokens.Color(ui.ColorAccent)
	tint := 0.02 + 0.09*b.Recency
	if b.Hash == paint.hover {
		tint = 0.18
	}
	fill := bg.Blend(accent, tint)
	buf.FillRect(surface.Rect{Y: y, W: width, H: 1}, cell.BlankCell(fill))
	if b.Hash == paint.previous {
		return
	}
	paint.previous = b.Hash
	ink := e.cellColor(e.th.Colors.Muted)
	age := ink.Blend(accent, 0.7*b.Recency)
	if b.Hash == paint.caret || b.Hash == paint.hover {
		ink = e.cellColor(e.th.Colors.Fg)
		age = ink
	}
	if width > blameAgeLane {
		author := b.Author
		if rendering.VisibleWidth(author) > blameAuthorW {
			author, _, _ = strings.Cut(author, " ") // the first name, before a cut one
			author = rendering.TruncateVisual(author, blameAuthorW, "…")
		}
		buf.WriteString(1, y, author, ink, fill, 0)
	}
	if text := ui.ShortAge(b.When, paint.now); text != "" {
		buf.WriteString(max(0, width-1-len(text)), y, text, age, fill, 0)
	}
}
