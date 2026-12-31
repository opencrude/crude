package ui

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

const TitleBreadcrumbSeparator = " · "

// TitleBreadcrumb joins hierarchy labels for dock and form titles.
// Always uses a middle-dot, never a chevron or prompt glyph. Empty parts
// are dropped so any depth of page stack can share one helper.
func TitleBreadcrumb(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := strings.TrimSpace(part); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, TitleBreadcrumbSeparator)
}

// BreadcrumbIndex resolves a painted label in terminal columns. Separators,
// empty labels, and columns outside the clipped breadcrumb are not targets.
func BreadcrumbIndex(parts []string, separator string, x, width int) int {
	if x < 0 || x >= width {
		return -1
	}
	column, count := 0, 0
	for index, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if count > 0 {
			column += rendering.VisibleWidth(separator)
		}
		end := column + rendering.VisibleWidth(part)
		if x >= column && x < min(end, width) {
			return index
		}
		column, count = end, count+1
	}
	return -1
}

// Breadcrumbs mounts each navigable ancestor as a shared action. The current
// page and separators are labels, not controls.
type Breadcrumbs struct {
	Base
	actions     ActionSpans
	tokens      *TokenSet
	parts       []string
	sep         string
	action      string
	parents     int
	skip        int
	bg          SemanticColor
	ink         SemanticColor
	muted       bool
	labels      []breadcrumbLabel
	width       int
	wheelTarget ComponentID
}

type breadcrumbLabel struct {
	x    int
	text string
	ink  SemanticColor
	bold bool
}

// NewBreadcrumbs creates a one-row breadcrumb control.
func NewBreadcrumbs(id ComponentID) *Breadcrumbs { return &Breadcrumbs{Base: NewBase(id)} }

// SetTrail sets the visible labels and the number of leading navigable labels.
func (b *Breadcrumbs) SetTrail(parts []string, separator, action string, parents int) {
	b.parts, b.sep, b.action, b.parents, b.skip = parts, separator, action, parents, 0
}

// SkipParents leaves the leading labels passive, for example an elision mark.
func (b *Breadcrumbs) SkipParents(n int) { b.skip = n }

// SetWheelTarget lets a sticky trail scroll the same content as its rows.
func (b *Breadcrumbs) SetWheelTarget(id ComponentID) { b.wheelTarget = id }

// WheelTarget applies to the background and separators between actions.
func (b *Breadcrumbs) WheelTarget() ComponentID { return b.wheelTarget }

// SetAppearance sets the background and title color. Quiet parents use muted
// ink and the ordinary title keeps its color and weight.
func (b *Breadcrumbs) SetAppearance(tokens *TokenSet, bg, ink SemanticColor, quietParents bool) {
	b.tokens, b.bg, b.ink, b.muted = tokens, bg, ink, quietParents
}

// Children returns the displayed, navigable ancestors.
func (b *Breadcrumbs) Children() []Component { return b.actions.Children() }

// Measure reports the breadcrumb's one-row size.
func (b *Breadcrumbs) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: 1})
}

// Layout places labels and their matching navigation controls.
func (b *Breadcrumbs) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	b.actions.Begin(b.ID(), b.tokens)
	defer b.actions.End()
	b.labels, b.width = b.labels[:0], 0
	if r.Empty() {
		return
	}
	for i, part := range b.parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if b.width > 0 {
			sep := rendering.TruncateVisual(b.sep, r.W-b.width, "")
			b.labels = append(b.labels, breadcrumbLabel{x: b.width, text: sep, ink: b.ink, bold: !b.muted})
			if b.muted {
				b.labels[len(b.labels)-1].ink = ColorMuted
			}
			b.width += rendering.VisibleWidth(sep)
		}
		text := rendering.TruncateVisual(part, r.W-b.width, "")
		w := rendering.VisibleWidth(text)
		ink, bold := b.ink, true
		if b.muted && i != len(b.parts)-1 {
			ink, bold = ColorMuted, false
		}
		if b.action != "" && i >= b.skip && i < b.parents {
			b.actions.Place(ctx, Rect{X: b.width, W: w, H: 1}, text, b.action, strconv.Itoa(i), SpanStyle{Ink: ink, Surface: b.bg, Bold: bold})
		} else {
			b.labels = append(b.labels, breadcrumbLabel{x: b.width, text: text, ink: ink, bold: bold})
		}
		b.width += w
		if text != part {
			break
		}
	}
	for _, control := range b.actions.all {
		control.SetWheelTarget(b.wheelTarget)
	}
}

// TextWidth returns the fitted title width to align trailing metadata.
func (b *Breadcrumbs) TextWidth() int { return b.width }

// Paint draws the non-interactive labels and separators.
func (b *Breadcrumbs) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := b.Bounds()
	if r.Empty() || b.tokens == nil {
		return
	}
	bg := b.tokens.Color(b.bg)
	for _, l := range b.labels {
		var attrs cell.Attrs
		if l.bold {
			attrs = cell.AttrBold
		}
		buf.WriteString(ox+r.X+l.x, oy+r.Y, l.text, b.tokens.Color(l.ink), bg, attrs)
	}
}

// HandleAction passes the selected ancestor index to the owner.
func (b *Breadcrumbs) HandleAction(_ EventContext, action Action) EventResult {
	target, ok := action.Payload.(string)
	if !ok || action.ID != b.action {
		return EventResult{}
	}
	index, err := strconv.Atoi(target)
	if err != nil {
		return EventResult{}
	}
	return EventResult{Handled: true, Action: &Action{ID: action.ID, Payload: index}}
}

// PartAt identifies the painted link at a local column, excluding separators.
func (b *Breadcrumbs) PartAt(x int) int {
	return BreadcrumbIndex(b.parts, b.sep, x, min(b.Bounds().W, b.width))
}
