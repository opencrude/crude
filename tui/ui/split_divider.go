package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
)

// SplitDivider is the hit-tested resize handle for a SplitModel. Host pointer
// capture keeps motion routed here after the pointer leaves the 1-cell (or
// N-cell) handle, matching ScrollbarControl.
type SplitDivider struct {
	Base
	model        *SplitModel
	tokens       *TokenSet
	colorRole    SemanticColor
	fgOverride   cell.Color
	fill         bool
	transparent  bool
	surfaceRole  SemanticColor
	surfaceSet   bool
	fixed        bool
	firstOnly    bool
	currentFirst int // first-pane size from layout or the latest active drag
	mainTotal    int // positive when placed by LayoutSplit
	visibleAt    func(offset int) bool
	paintedAt    func(offset int) bool
	wheelTarget  ComponentID
}

// NewSplitDivider creates a divider bound to model. A nil model uses a
// horizontal split with default sizes.
func NewSplitDivider(id ComponentID, model *SplitModel) *SplitDivider {
	if model == nil {
		model = NewSplitModel(Horizontal)
	}
	return &SplitDivider{
		Base:      NewBase(id),
		model:     model,
		colorRole: ColorBorder,
	}
}

// SetTokens updates theme tokens.
func (d *SplitDivider) SetTokens(ts *TokenSet) { d.tokens = ts }

// SetFirstOnly gives a fixed tool strip one disclosure control. The content
// side is never hidden or resized by this divider.
func (d *SplitDivider) SetFirstOnly() {
	d.firstOnly = true
	d.model.SetCollapsible(true)
	d.SetResizable(false)
}

// SetResizable controls whether the divider takes input and exposes resize
// actions. A fixed divider paints the same themed rule without taking focus.
func (d *SplitDivider) SetResizable(resizable bool) {
	d.fixed = !resizable
	if d.fixed {
		d.CancelPointerCapture()
	}
}

func (d *SplitDivider) resizable() bool { return !d.fixed && d.model != nil }

// SetColorRole selects the idle glyph color. Hover and drag use ColorAccent.
func (d *SplitDivider) SetColorRole(role SemanticColor) { d.colorRole = role }

// SetForeground overrides the idle glyph color (e.g. tree BorderFg). NoColor
// falls back to ColorRole.
func (d *SplitDivider) SetForeground(c cell.Color) { d.fgOverride = c }

// SetFill paints blank cells across the handle so a 3-cell gap can look like
// " │ " instead of a single centered glyph.
func (d *SplitDivider) SetFill(fill bool) { d.fill = fill }

// SetTransparent uses a default (inherit) background so the handle sits on
// the parent fill.
func (d *SplitDivider) SetTransparent(v bool) { d.transparent = v }

// SetSurfaceBackground selects the token role that fills the handle's cells,
// mirroring ScrollbarControl. Use it when the divider sits on a floating
// window body: its rule then carries the popup fill explicitly instead of
// relying on inherited-cell transparency, which a direct paint path may not
// resolve. NoColor falls back to the popup fill when tokens are present.
func (d *SplitDivider) SetSurfaceBackground(role SemanticColor) {
	d.surfaceRole = role
	d.surfaceSet = true
}

// SetCurrentFirst supplies an externally laid-out size for the next drag.
// During a drag, the parent can still lay out its last presented slot. That
// stale size must not replace the divider's most recent resize.
func (d *SplitDivider) SetCurrentFirst(n int) {
	d.mainTotal = 0
	if !d.model.Dragging() {
		d.currentFirst = n
	}
}

// Model returns the bound split model.
func (d *SplitDivider) Model() *SplitModel { return d.model }

// LayoutSplit divides a parent-local rectangle, lays out the handle, and
// returns the two content rectangles. Resizing uses the same extent and limits.
func (d *SplitDivider) LayoutSplit(ctx LayoutContext, area Rect) (first, second Rect) {
	first, handle, second := d.model.ResolveRects(area)
	d.currentFirst = d.model.PointerMain(first.W, first.H)
	d.mainTotal = d.model.PointerMain(area.W, area.H)
	d.Layout(ctx, handle)
	return first, second
}

// Nudge moves this mounted split by delta cells using the same limits as drag.
// The caller must invalidate its layout if the returned result requests it.
func (d *SplitDivider) Nudge(delta int) EventResult {
	return d.resizeTo(d.currentFirst + delta)
}

// SetVisibleAt limits both paint and pointer hits to the indicated offsets
// along the handle. Use it when full-width rows interrupt a split document.
func (d *SplitDivider) SetVisibleAt(visible func(offset int) bool) { d.visibleAt = visible }

// SetPaintedAt leaves the offsets that it refuses to what lies below. They stay
// part of the handle. Hover and drag reveal the full resize track without
// intercepting controls excluded by SetVisibleAt.
func (d *SplitDivider) SetPaintedAt(painted func(offset int) bool) { d.paintedAt = painted }

// PointerHitAt restricts input to the painted parts of a resizable divider.
func (d *SplitDivider) PointerHitAt(x, y int) bool {
	return (!d.fixed || d.firstOnly && d.crossAxis(x, y) == 0) && (d.visibleAt == nil || d.visibleAt(d.crossAxis(x, y)))
}

// SetWheelTarget passes wheel gestures over the divider to a scrolling ancestor.
func (d *SplitDivider) SetWheelTarget(id ComponentID) { d.wheelTarget = id }

// WheelTarget returns the scroll owner for wheel gestures.
func (d *SplitDivider) WheelTarget() ComponentID { return d.wheelTarget }

func (d *SplitDivider) crossAxis(x, y int) int {
	if d.model.Dir() == Vertical {
		return x
	}
	return y
}

// Measure is the divider thickness along the main axis, stretching on the
// cross axis.
func (d *SplitDivider) Measure(_ LayoutContext, cs Constraints) Size {
	thick := 1
	if d.model != nil {
		thick = max(d.model.DividerSize(), 1)
	}
	if d.model != nil && d.model.Dir() == Vertical {
		return cs.ClampSize(Size{W: cs.MaxW, H: thick})
	}
	return cs.ClampSize(Size{W: thick, H: cs.MaxH})
}

// Layout stores bounds.
func (d *SplitDivider) Layout(_ LayoutContext, r Rect) { d.SetBounds(r) }

// Paint draws the resize glyph. Horizontal splits use BorderV; vertical
// splits use BorderH. A multi-cell handle centers the glyph.
func (d *SplitDivider) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := d.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	ox, oy := originX+r.X, originY+r.Y
	fg, bg := d.paintColors(ctx)
	glyph := d.glyph()
	vertical := d.model.Dir() == Horizontal
	main, cross := r.W, r.H
	if !vertical {
		main, cross = r.H, r.W
	}
	mid := main / 2
	start, end := mid, mid+1
	if d.fill {
		start, end = 0, main
	}
	reveal := d.resizable() && (ctx.Hovered || d.model.Dragging())
	for offset := 0; offset < cross; offset++ {
		if d.visibleAt != nil && !d.visibleAt(offset) || !reveal && d.paintedAt != nil && !d.paintedAt(offset) {
			continue
		}
		for i := start; i < end; i++ {
			ch := glyph
			if i != mid {
				ch = ' '
			}
			x, y := i, offset
			if !vertical {
				x, y = offset, i
			}
			buf.Set(ox+x, oy+y, cell.NewCell(ch, fg, bg, 0))
		}
	}
	d.paintCollapseControls(buf, ox, oy, r, bg)
}

// dividerChevrons are the chevrons of the icon font for the plain marks.
var dividerChevrons = map[rune]rune{'◂': '\ueab5', '▸': '\ueab6', '▴': '\ueab7', '▾': '\ueab4'}

// collapseControls lists the clickable collapse glyphs at the start of the
// handle: which pane each hides (or restores) and its offset on the cross axis.
func (d *SplitDivider) collapseControls() []struct {
	side   SplitSide
	glyph  rune
	offset int
} {
	if d.model == nil || !d.model.Collapsible() {
		return nil
	}
	horizontal := d.model.Dir() == Horizontal
	pick := func(h, v rune) rune {
		mark := v
		if horizontal {
			mark = h
		}
		if d.tokens.NerdFont() {
			return dividerChevrons[mark]
		}
		return mark
	}
	type control = struct {
		side   SplitSide
		glyph  rune
		offset int
	}
	switch d.model.Collapsed() {
	case SplitFirst:
		return []control{{SplitFirst, pick('▸', '▾'), 0}}
	case SplitSecond:
		return []control{{SplitSecond, pick('◂', '▴'), 0}}
	}
	if d.firstOnly {
		return []control{{SplitFirst, pick('◂', '▴'), 0}}
	}
	return []control{{SplitFirst, pick('◂', '▴'), 0}, {SplitSecond, pick('▸', '▾'), 1}}
}

func (d *SplitDivider) paintCollapseControls(buf *surface.CellBuffer, ox, oy int, r Rect, bg cell.Color) {
	fg := cell.NoColor
	if d.tokens != nil {
		fg = d.tokens.Color(ColorMuted)
	}
	for _, control := range d.collapseControls() {
		x, y := r.W/2, control.offset
		if d.model.Dir() == Vertical {
			x, y = control.offset, r.H/2
		}
		if x < r.W && y < r.H && d.PointerHitAt(x, y) {
			buf.Set(ox+x, oy+y, cell.NewCell(control.glyph, fg, bg, 0))
		}
	}
}

// collapseAt returns the pane the control at a local position toggles.
func (d *SplitDivider) collapseAt(localX, localY int) SplitSide {
	r := d.Bounds()
	if d.model.PointerMain(localX, localY) != d.model.PointerMain(r.W, r.H)/2 {
		return SplitNone
	}
	for _, control := range d.collapseControls() {
		if control.offset == d.crossAxis(localX, localY) {
			return control.side
		}
	}
	return SplitNone
}

func (d *SplitDivider) paintColors(ctx PaintContext) (fg, bg cell.Color) {
	hovered := !d.fixed && (ctx.Hovered || ctx.Focused || d.model.Dragging())
	if d.tokens != nil {
		if d.surfaceSet {
			bg = d.tokens.Color(d.surfaceRole)
		} else if !d.transparent {
			bg = d.tokens.Color(ColorBg)
		}
		if hovered {
			fg = d.tokens.Color(ColorAccent)
		} else if !d.fgOverride.IsDefault() {
			fg = d.fgOverride
		} else {
			fg = d.tokens.Color(d.colorRole)
		}
		return fg, bg
	}
	if hovered {
		return cell.NoColor, bg
	}
	if !d.fgOverride.IsDefault() {
		return d.fgOverride, bg
	}
	return cell.NoColor, bg
}

func (d *SplitDivider) glyph() rune {
	g := DefaultGlyphsFromTokens(d.tokens)
	if d.model != nil && d.model.Dir() == Vertical {
		return FirstRune(g.BorderH, '─')
	}
	return FirstRune(g.BorderV, '│')
}

// CancelPointerCapture ends an in-progress drag without reverting the size.
func (d *SplitDivider) CancelPointerCapture() {
	if d.model != nil {
		d.model.CancelDrag()
	}
}

// Handle starts, updates, and ends a resize drag. Keyboard arrows nudge the
// first pane when the divider is focused.
func (d *SplitDivider) Handle(ctx EventContext, evt Event) EventResult {
	if d.firstOnly {
		if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && d.collapseAt(ctx.LocalX, ctx.LocalY) == SplitFirst || evt.Kind == EventKey && (evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace) {
			d.model.ToggleCollapsed(SplitFirst)
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint | InvalidateFocus}
		}
		return EventResult{}
	}
	if !d.resizable() {
		return EventResult{}
	}
	switch evt.Kind {
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		if side := d.collapseAt(ctx.LocalX, ctx.LocalY); side != SplitNone {
			d.model.ToggleCollapsed(side)
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		if d.model.Collapsed() != SplitNone {
			// A collapsed split has nothing to drag; its control restores it.
			return EventResult{Handled: true}
		}
		d.model.beginDrag(d.model.PointerMain(ctx.ScreenX, ctx.ScreenY), d.currentFirst)
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseMotion:
		if !d.model.Dragging() {
			return EventResult{}
		}
		return d.resizeTo(d.model.dragSize(d.model.PointerMain(ctx.ScreenX, ctx.ScreenY)))
	case EventMouseRelease:
		if !d.model.Dragging() {
			return EventResult{}
		}
		result := d.resizeTo(d.model.dragSize(d.model.PointerMain(ctx.ScreenX, ctx.ScreenY)))
		d.model.CancelDrag()
		result.Invalidate |= InvalidatePaint
		return result
	case EventKey:
		delta := 0
		if d.model.Dir() == Vertical {
			switch evt.Key.Code {
			case tea.KeyUp:
				delta = -1
			case tea.KeyDown:
				delta = 1
			}
		} else {
			switch evt.Key.Code {
			case tea.KeyLeft:
				delta = -1
			case tea.KeyRight:
				delta = 1
			}
		}
		if delta == 0 {
			return EventResult{}
		}
		return d.Nudge(delta)
	}
	return EventResult{}
}

func (d *SplitDivider) resizeTo(first int) EventResult {
	if !d.resizable() {
		return EventResult{}
	}
	if d.model.Collapsed() != SplitNone {
		return EventResult{Handled: true}
	}
	if d.mainTotal > 0 {
		first, _, _ = d.model.resolve(d.mainTotal, first)
	} else {
		first = d.model.clampFirst(first)
	}
	if first == d.currentFirst {
		return EventResult{Handled: true}
	}
	d.model.commitResize(first, d.mainTotal)
	d.currentFirst = first
	return d.resizeResult(first)
}

func (d *SplitDivider) resizeResult(first int) EventResult {
	return EventResult{
		Handled:    true,
		Invalidate: InvalidateLayout | InvalidatePaint,
		Action:     &Action{ID: ActionSplitResize, Payload: SplitResize{ID: d.ID(), First: first}},
	}
}

// Semantics reports a separator role for an interactive divider only.
func (d *SplitDivider) Semantics() Semantics {
	if d.firstOnly {
		label := "Hide tools"
		if d.model.Collapsed() == SplitFirst {
			label = "Show tools"
		}
		return Semantics{Role: RoleButton, Label: label}
	}
	if d.fixed {
		return Semantics{}
	}
	return Semantics{Role: RoleSeparator, Label: "resize"}
}

var _ Component = (*SplitDivider)(nil)
var _ PointerCaptureCanceller = (*SplitDivider)(nil)
