package chatprojection

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// RowSpan is one styled text run within a PaintLine. Colors normally resolve
// through ui.SemanticColor at paint time, with no ANSI in the projection path. For bridged ANSI content that carries explicit colours
// that do not correspond to a theme role (e.g. Chroma syntax-highlight
// 24-bit colours), FGColor/BGColor provide an optional direct override that
// is painted verbatim; when FGSet/BGSet is false, the Role/BgRole is resolved
// through TokenSet as usual. Known theme colours are mapped back to their
// SemanticColor role by the bridge so they follow theme preset switches.
type RowSpan struct {
	Text   string
	Link   *cell.Link
	Copy   rendering.CopyRange
	Role   ui.SemanticColor
	BgRole ui.SemanticColor
	BgSet  bool
	Attr   cell.Attrs
	// FGColor, when FGSet is true, overrides Role at paint time.
	FGColor cell.Color
	FGSet   bool
	// BGColor, when BGSet is true, overrides BgRole at paint time.
	BGColor cell.Color
	BGSet   bool
	// Action is an optional inline action. Shellchat activates it only on a
	// no-drag click; the same text remains selectable and copyable.
	Action *ui.Action
}

// PaintLine is a single terminal row of semantic spans with optional subpane
// background applied at compose/paint time (not stored as ANSI). An empty
// spacer uses Spans with empty text (see buildPlainBodyLine).
type PaintLine struct {
	Spans []RowSpan
	// Only structured text needs per-row layout. Keep its geometry off
	// ordinary transcript rows, which are retained in potentially huge slices.
	prose          *proseLine
	SourceAware    bool // Unattributed spans are layout, not copyable source.
	code           bool // Mapped Markdown code, arranged left to right.
	mappedMarkdown bool // Source-free Markdown decoration has no bidi paragraph.
	// PaneBackground fills the whole transcript row, including its margins,
	// with ColorSubPaneBg. It follows content through wrapping and grouping;
	// transcript-owned leading spacers never carry it.
	PaneBackground bool
	HeaderRule     bool // Extend the faint message header rule through the chat margins.
	// picture is the picture this row shows (see PictureRows); nil on text rows.
	picture *pictureRow
}

// pictureRow is one row of a picture: which row, and the content column of
// its first cell.
type pictureRow struct {
	media   *markdownlive.ReadMedia
	picture *ui.Picture
	row, x  int
}

// Media returns read-only document graphics, including scaled text.
func (pl PaintLine) Media() *markdownlive.ReadMedia {
	if pl.picture == nil {
		return nil
	}
	return pl.picture.media
}

// LowerHalf reports the second row of a large heading, which the row above
// owns (see TextLine).
func (pl PaintLine) LowerHalf() bool {
	media := pl.Media()
	return media != nil && media.LowerHalf()
}

// TextLine returns the line that owns what line shows. A large heading takes
// two rows of the screen but is one line of text, so its second row belongs to
// the first. Pointer hits and every highlight go through it.
func TextLine(row MessageRow, line int) int {
	if line > 0 && line < len(row.Native) && row.Native[line].LowerHalf() {
		return line - 1
	}
	return line
}

// Picture returns the picture this row shows, the row of the picture and the
// content column where it starts. Painters draw it over the row's blank cells.
func (pl PaintLine) Picture() (*ui.Picture, int, int) {
	if pl.picture == nil {
		return nil, 0, 0
	}
	return pl.picture.picture, pl.picture.row, pl.picture.x
}

// setBlockWidth applies during source projection, before rows are shared.
func (pl PaintLine) setBlockWidth(width int) {
	if pl.prose != nil {
		pl.prose.blockWidth = width
	}
}

// PlainText returns visible text without styling for selection and width math.
func (pl PaintLine) PlainText() string {
	if len(pl.Spans) == 0 {
		return ""
	}
	if len(pl.Spans) == 1 {
		return pl.Spans[0].Text
	}
	var b strings.Builder
	for _, s := range pl.Spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// VisibleWidth returns the grapheme width of PlainText().
func (pl PaintLine) VisibleWidth() int {
	return rendering.VisibleWidth(pl.PlainText())
}

// IsZero reports whether the line carries no paintable spans. Blank native
// spacers are non-zero (empty-text span).
func (pl PaintLine) IsZero() bool {
	return len(pl.Spans) == 0
}

// SubPaneLine is one row emitted by subpane projection. Native lines paint
// directly into CellBuffer; Text holds the plain-text mirror (set by
// NativeLine) used by selection/copy.
type SubPaneLine struct {
	Native         *PaintLine
	Text           string
	FrameSensitive bool
	// Pending marks a pane whose content still renders within per-frame
	// budgets: the embedding row renders again on the next frame.
	Pending bool
	// PaneInfo is the exact ancestry of this row, including its emitting pane.
	// Headers/summaries use LineIdx -1 so only ancestors own their wheel input.
	PaneInfo PaneLineInfo
}

// PlainText returns selection/plain text for this row.
func (sl SubPaneLine) PlainText() string {
	if sl.Native != nil {
		return sl.Native.PlainText()
	}
	return sl.Text
}

// NativeLine wraps a PaintLine for subpane callbacks. Text is set to the
// plain-text mirror for selection/copy consumers.
func NativeLine(pl PaintLine) SubPaneLine {
	t := pl.PlainText()
	return SubPaneLine{Native: &pl, Text: t}
}

// Slice retains source identity when a layout or style consumer splits a span.
// An expanded source unit (such as a tab) remains atomic for selection.
func (s RowSpan) Slice(start, end int) RowSpan {
	start = max(0, min(start, len(s.Text)))
	end = max(start, min(end, len(s.Text)))
	if s.Copy.Valid() && s.Copy.End-s.Copy.Start == len(s.Text) {
		s.Copy.Start += start
		s.Copy.End = s.Copy.Start + end - start
	}
	s.Text = s.Text[start:end]
	return s
}
