package ui

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// Label is a non-interactive text primitive.
type Label struct {
	Base
	text          string
	fg            cell.Color
	bg            cell.Color
	attr          cell.Attrs
	role          SemanticRole
	label         string // a11y label override
	tokens        *TokenSet
	colorRole     SemanticColor
	semanticColor bool
	// wrap breaks the text into lines at the label's width (wrapDetailLines);
	// maxLines caps them, with "…" as the last line. 0 means no cap.
	wrap     bool
	maxLines int
	// keyHint marks keyboard guidance: a finger takes no rows for it.
	keyHint bool
	lines   []string
}

// ColorRole is the ink of the label (SetColorRole).
func (l *Label) ColorRole() SemanticColor { return l.colorRole }

// NewLabel creates a label with theme foreground.
func NewLabel(id ComponentID, text string, th *theme.Theme) *Label {
	l := &Label{
		Base: NewBase(id),
		text: text,
		fg:   cell.NoColor,
		bg:   cell.NoColor,
		role: RoleLabel,
	}
	if th != nil {
		l.tokens = NewTokenSet(th)
		l.colorRole = ColorFg
		l.semanticColor = true
	}
	return l
}

// SetText updates label text.
func (l *Label) SetText(s string) { l.text = s }

// Text returns the label text.
func (l *Label) Text() string { return l.text }

// SetStyle sets fg/bg/attr.
func (l *Label) SetStyle(fg, bg cell.Color, attr cell.Attrs) {
	l.fg = fg
	l.bg = bg
	l.attr = attr
	l.semanticColor = false
}

// SetTokens updates the active runtime theme tokens.
func (l *Label) SetTokens(tokens *TokenSet) { l.tokens = tokens }

// SetColorRole makes the label resolve its foreground from a semantic token.
func (l *Label) SetColorRole(role SemanticColor) {
	l.colorRole = role
	l.semanticColor = true
}

// SetWrap breaks the text into lines at the label's width, at most
// maxLines (0 for no cap). Paths break after a separator.
func (l *Label) SetWrap(on bool, maxLines int) { l.wrap, l.maxLines = on, maxLines }

// SetKeyHint marks keyboard guidance such as "Enter OK · Esc back". A touch
// layout gives its row to content, as it does for Hint.
func (l *Label) SetKeyHint(on bool) { l.keyHint = on }

// Measure prefers text width x 1 row, clamped. A wrapping label is as tall
// as its lines at the widest width it may take.
func (l *Label) Measure(ctx LayoutContext, cs Constraints) Size {
	if l.keyHint && ctx.Touch {
		return cs.ClampSize(Size{})
	}
	w := max(0, rendering.VisibleWidth(l.text))
	if l.wrap && cs.MaxW > 0 && l.breaks(cs.MaxW) {
		lines := wrapDetailLines(l.text, cs.MaxW, l.maxLines)
		widest := 0
		for _, line := range lines {
			widest = max(widest, rendering.VisibleWidth(line))
		}
		return cs.ClampSize(Size{W: widest, H: max(1, len(lines))})
	}
	return cs.ClampSize(Size{W: w, H: 1})
}

// breaks reports that the text takes more than one line at width.
func (l *Label) breaks(width int) bool {
	return strings.Contains(l.text, "\n") || rendering.VisibleWidth(l.text) > width
}

// Layout stores bounds.
func (l *Label) Layout(ctx LayoutContext, r Rect) {
	if l.keyHint && ctx.Touch {
		r = Rect{}
	}
	l.SetBounds(r)
	l.lines = l.lines[:0]
	if l.wrap && r.W > 0 && l.breaks(r.W) {
		l.lines = wrapDetailLines(l.text, r.W, l.maxLines)
	}
}

// Paint writes text into the buffer at origin + bounds.
func (l *Label) Paint(buf *surface.CellBuffer, originX, originY int, _ PaintContext) {
	b := l.Bounds()
	if b.Empty() {
		return
	}
	// Optional background fill
	if !l.bg.IsDefault() {
		FillRect(buf, originX, originY, b, cell.BlankCell(l.bg))
	}
	x := originX + b.X
	y := originY + b.Y
	maxW := b.W
	fg := l.fg
	if l.semanticColor && l.tokens != nil {
		fg = l.tokens.Color(l.colorRole)
	}
	if len(l.lines) > 0 {
		for i, line := range l.lines {
			if i >= b.H {
				break
			}
			buf.WriteString(x, y+i, rendering.TruncateLine(line, maxW), fg, l.bg, l.attr)
		}
		return
	}
	// Truncate with ellipsis if needed
	text := rendering.TruncateLine(l.text, maxW)
	buf.WriteString(x, y, text, fg, l.bg, l.attr)
}

// PointerTextSelectable lets a drag select the label's painted text.
func (l *Label) PointerTextSelectable(int, int) bool { return true }

// Semantics returns label semantics.
func (l *Label) Semantics() Semantics {
	lab := l.label
	if lab == "" {
		lab = l.text
	}
	return Semantics{Role: RoleLabel, Label: lab, Value: l.text}
}
