package ui

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// Snackbar is a short notice on a phone: at most two lines of text on a
// rounded raised bar, floating above the bars at the bottom of
// the screen. It does not take a row from the content or the tab bar. The
// shell puts it away when the notice expires or the person taps it. A
// desktop shows the same notices in its footer.
type Snackbar struct {
	Base
	text   string
	tokens *TokenSet
}

// snackbarPad is the space between the bar's edge and its text.
const snackbarPad = 2

// snackbarMaxLines is the most lines of text a snackbar shows.
const snackbarMaxLines = 2

// NewSnackbar returns an empty snackbar.
func NewSnackbar(id ComponentID) *Snackbar { return &Snackbar{Base: NewBase(id)} }

// SetText sets the notice. It reports whether the text changed.
func (s *Snackbar) SetText(text string) bool {
	if s.text == text {
		return false
	}
	s.text = text
	return true
}

// Text is the notice the snackbar shows.
func (s *Snackbar) Text() string { return s.text }

// SetTokens sets the colors.
func (s *Snackbar) SetTokens(tokens *TokenSet) { s.tokens = tokens }

// SnackbarHeight is the height of a snackbar of width cells that shows
// text: one touch target for one line, a row more for two.
func SnackbarHeight(text string, width int) int {
	return PhoneTargetRows - 1 + len(snackbarLines(text, width))
}

func snackbarLines(text string, width int) []string {
	room := max(1, width-2*snackbarPad)
	lines := WrapText(strings.Join(strings.Fields(text), " "), room)
	if len(lines) == 0 {
		return []string{""}
	}
	if len(lines) > snackbarMaxLines {
		lines = lines[:snackbarMaxLines]
		lines[snackbarMaxLines-1] = rendering.TruncateVisual(lines[snackbarMaxLines-1]+"…", room, "…")
	}
	return lines
}

// Measure reports the bar's height for its text at the width of cs.
func (s *Snackbar) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: SnackbarHeight(s.text, cs.MaxW)})
}

// Layout places the bar in r.
func (s *Snackbar) Layout(_ LayoutContext, r Rect) { s.SetBounds(r) }

// floatingBarFill is the fill of a bar that floats over the content of a phone:
// a notice or the commands for selected text. It is one clear step above the
// fill of windows and fields.
func floatingBarFill(tokens *TokenSet) cell.Color {
	return tokens.Color(ColorPopupBg).Blend(tokens.Color(ColorFg), .16)
}

// Paint draws the bar with its lines in the middle.
func (s *Snackbar) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := s.Bounds()
	if r.Empty() || s.tokens == nil {
		return
	}
	ink, behind := s.tokens.Color(ColorFg), s.tokens.Color(ColorBg)
	fill := floatingBarFill(s.tokens)
	PaintRoundedRect(buf, ox, oy, r, fill, behind, s.tokens)
	lines := snackbarLines(s.text, r.W)
	top := oy + r.Y + max(0, (r.H-len(lines))/2)
	for i, line := range lines {
		buf.WriteString(ox+r.X+snackbarPad, top+i, line, ink, fill, 0)
	}
}

// Handle does nothing: the window that shows the snackbar takes its taps.
func (s *Snackbar) Handle(EventContext, Event) EventResult { return EventResult{} }

// Semantics names the bar a notice with its text.
func (s *Snackbar) Semantics() Semantics {
	return Semantics{Role: RoleLabel, Label: "Notice", Value: s.text}
}
