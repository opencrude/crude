package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// ComponentWidget bridges a Component tree into wm.WindowContent so product
// FloatingWindows can host WindowFrame and other ui components.
//
// Keyboard/mouse for product dialogs may still be routed by viewmodel until
// full Host event cutover; this adapter is primarily the paint path.
type ComponentWidget struct {
	host    *Host
	preferW int
	preferH int
	// markContentDirty is invoked by MarkContentDirty; wired by the WM when
	// the widget becomes window content so in-place visual changes (focus,
	// hover) reach the compositor's cached-surface check.
	markContentDirty func()
	lastFrame        int
	frameKnown       bool
}

// NewComponentWidget wraps root for use as FloatingWindow content.
func NewComponentWidget(th *theme.Theme, root Component, preferW, preferH int) *ComponentWidget {
	h := NewHost(th, root)
	if root != nil {
		applyTokenSet(root, h.Tokens())
		h.RegisterTree(root)
	}
	return &ComponentWidget{host: h, preferW: preferW, preferH: preferH}
}

// Host returns the underlying host (focus, theme).
func (c *ComponentWidget) Host() *Host { return c.host }

// Root returns the root component.
func (c *ComponentWidget) Root() Component {
	if c.host == nil {
		return nil
	}
	return c.host.Root()
}

// SetRoot replaces the component tree.
func (c *ComponentWidget) SetRoot(root Component) {
	if c.host == nil {
		return
	}
	c.host.SetRoot(root)
	if root != nil {
		applyTokenSet(root, c.host.Tokens())
		c.host.RegisterTree(root)
	}
}

// Focus focuses a component by ID.
func (c *ComponentWidget) Focus(id ComponentID) {
	if c.host != nil {
		c.host.Focus(id)
	}
}

// MarkContentDirty forwards a visual change to the owning FloatingWindow.
// Without this, the WM composites the stale cached surface because Host paint
// flags never cross the window boundary. No-op before WM wiring.
func (c *ComponentWidget) MarkContentDirty() {
	if c != nil && c.markContentDirty != nil {
		c.markContentDirty()
	}
}

func (c *ComponentWidget) NeedsFrame() bool {
	if c == nil || c.host == nil {
		return false
	}
	component := c.host.registry[c.host.Focused()]
	sensitive, ok := component.(FrameSensitive)
	return ok && sensitive.NeedsFrame()
}

// SetMarkContentDirty installs the compositor dirty bridge (WM-side wiring).
func (c *ComponentWidget) SetMarkContentDirty(fn func()) {
	if c != nil {
		c.markContentDirty = fn
	}
}

// MeasureTouch reports the size the content needs at width w for a finger:
// a phone sheet is as wide as the screen and as tall as its content, at
// most maxH rows.
func (c *ComponentWidget) MeasureTouch(w, maxH int) (int, int) {
	if c == nil || c.host == nil || c.host.Root() == nil {
		return w, maxH
	}
	ctx := LayoutContext{Theme: c.host.Theme(), Compact: true, Touch: true}
	size := c.host.Root().Measure(ctx, Constraints{MaxW: w, MaxH: maxH})
	return w, min(maxH, max(1, size.H))
}

// HeightAt is the rows that the content needs at width w, at most maxH.
func (c *ComponentWidget) HeightAt(w, maxH int) int {
	if c == nil || c.host == nil || c.host.Root() == nil {
		return 0
	}
	return c.host.Root().Measure(c.host.LayoutContext(), Constraints{MinW: w, MaxW: w, MaxH: maxH}).H
}

// Measure reports the preferred size (preferW/preferH clamped to available).
func (c *ComponentWidget) Measure(availW, availH int) (int, int) {
	w, h := c.preferW, c.preferH
	if w <= 0 {
		w = availW
	}
	if h <= 0 {
		h = availH
	}
	if w > availW {
		w = availW
	}
	if h > availH {
		h = availH
	}
	return w, h
}

// Render paints the component tree into the surface buffer. It first feeds
// the WM's resize-edge hover state into the frame so the border highlight
// matches the edge under the mouse pointer.
func (w *WindowFrameWidget) Render(surf *surface.Surface, ctx *wm.RenderContext) {
	if w == nil || w.frame == nil {
		return
	}
	if w.host == nil {
		return
	}
	w.frame.SetHoverEdge(w.hoverEdge)
	w.ComponentWidget.Render(surf, ctx)
}

// Render paints the component tree into the surface buffer.
func (c *ComponentWidget) Render(surf *surface.Surface, ctx *wm.RenderContext) {
	if c == nil || c.host == nil || surf == nil {
		return
	}
	w, h := surf.Width(), surf.Height()
	if w < 1 || h < 1 {
		return
	}
	if ctx != nil && ctx.Theme != nil && c.host.Theme() != ctx.Theme {
		c.host.SetTheme(ctx.Theme)
		applyTokenSet(c.host.Root(), c.host.Tokens())
	}
	if ctx != nil {
		c.host.SetViewportWidth(ctx.ViewportWidth)
		c.host.SetViewportHeight(ctx.ViewportHeight)
		c.host.SetCoarsePointer(ctx.Touch)
		c.host.SetPhoneScreen(ctx.Phone)
		c.host.SetCaretHidden(ctx.CaretHidden)
		c.host.SetImageGraphics(ImageGraphics{Protocol: ctx.ImageProtocol, CellWidth: ctx.ImageCellWidth, CellHeight: ctx.ImageCellHeight})
		c.host.SetFocusActive(ctx.Focused)
		if !c.frameKnown || c.lastFrame != ctx.SpinFrame {
			c.host.SetFrame(ctx.SpinFrame)
			c.host.MarkPaint()
			c.lastFrame = ctx.SpinFrame
			c.frameKnown = true
		}
	}
	c.host.Resize(w, h)
	c.host.Layout()
	// Clear to the frame's fill (popup background unless the frame says
	// otherwise) so transparent cells do not punch holes.
	bg := cell.NoColor
	if c.host.Tokens() != nil {
		role := ColorPopupBg
		if frame, ok := c.host.Root().(*WindowFrame); ok {
			role = frame.Fill()
		}
		bg = c.host.Tokens().Color(role)
	}
	buf := surf.Buffer()
	if !bg.IsDefault() {
		for y := range h {
			for x := range w {
				buf.Set(x, y, cell.BlankCell(bg))
			}
		}
	} else {
		buf.Clear()
	}
	// Host.Paint walks Parent children; WindowFrame chrome + Stack body paint.
	c.host.Paint(buf)
	if _, framed := c.host.Root().(*WindowFrame); framed && (ctx == nil || !ctx.Phone) {
		standOnWindow(buf, c.host.Tokens().Color(ColorBg), bg)
	}
}

// standOnWindow gives the page in a window the fill of the window. A panel, a
// chat or an editor paints on the page color wherever it stands, and knows
// nothing of the window around it. The ink covers half blocks and round ends,
// which draw the page with their glyph.
func standOnWindow(buf *surface.CellBuffer, page, window cell.Color) {
	if page.IsDefault() || window.IsDefault() || page.Equal(window) {
		return
	}
	cells := buf.Cells()
	for i := range cells {
		if cells[i].BG.Equal(page) {
			cells[i].BG = window
		}
		if cells[i].FG.Equal(page) {
			cells[i].FG = window
		}
	}
}

type tokenConsumer interface {
	SetTokens(*TokenSet)
}

func applyTokenSet(c Component, tokens *TokenSet) {
	if c == nil {
		return
	}
	if consumer, ok := c.(tokenConsumer); ok {
		consumer.SetTokens(tokens)
	}
	if parent, ok := c.(Parent); ok {
		for _, child := range parent.Children() {
			applyTokenSet(child, tokens)
		}
	}
}

// WindowEventTarget is implemented by legacy window bodies that still own
// their internal event loop while their visual frame is supplied by WindowFrame.
type WindowEventTarget interface {
	HandleEvent(tea.Msg) tea.Cmd
}

// WindowFrameWidget is the single bridge between a FloatingWindow and unified
// WindowFrame chrome. It paints a component frame over the full WM surface and,
// for legacy bodies, translates events into the frame's content rectangle.
type WindowFrameWidget struct {
	*ComponentWidget
	frame       *WindowFrame
	eventTarget WindowEventTarget
	// hoverEdge is the resize edge currently under the mouse pointer,
	// fed from the WM each render so the frame border highlight tracks it.
	hoverEdge wm.Edge
}

// SetHoverEdge records the resize edge under the mouse pointer for the
// frame's border highlight. The WM calls this on mouse motion.
func (w *WindowFrameWidget) SetHoverEdge(edge wm.Edge) {
	if w == nil {
		return
	}
	w.hoverEdge = edge
	if w.frame != nil {
		w.frame.SetHoverEdge(edge)
	}
}

// NewWindowFrameWidget builds a framed widget suitable for FloatingWindow
// Content. body is laid out inside WindowFrame; eventTarget may be nil when the
// body is a native component or events are routed by the screen.
func NewWindowFrameWidget(
	th *theme.Theme,
	id ComponentID,
	role FrameRole,
	title string,
	body Component,
	eventTarget WindowEventTarget,
	closable bool,
	preferW, preferH int,
) *WindowFrameWidget {
	tokens := NewTokenSet(th)
	frame := NewWindowFrame(id, role, tokens)
	frame.SetTitle(title)
	frame.SetClosable(closable)
	frame.SetContent(body)
	component := NewComponentWidget(th, frame, preferW, preferH)
	// Native window content routes release actions, so painted text in its
	// reading controls is selectable by drag.
	component.host.SetPointerTextSelection(true)
	component.host.Resize(preferW, preferH)
	component.host.Layout()
	return &WindowFrameWidget{
		ComponentWidget: component,
		frame:           frame,
		eventTarget:     eventTarget,
	}
}

// Frame returns the unified visual frame.
func (w *WindowFrameWidget) Frame() *WindowFrame {
	if w == nil {
		return nil
	}
	return w.frame
}

// TitleChrome is where the frame has its title and the buttons in that row.
func (w *WindowFrameWidget) TitleChrome() wm.TitleChrome { return w.frame.TitleChrome() }

// SetReveal publishes animated geometry through the frame's Host. Changing only
// WindowFrame's scalar leaves a retained Host laid out at the previous height.
func (w *WindowFrameWidget) SetReveal(progress float64) {
	if w == nil || w.frame == nil {
		return
	}
	before := w.frame.Reveal()
	w.frame.SetReveal(progress)
	if w.host != nil && before != w.frame.Reveal() {
		w.host.MarkLayout()
	}
}

// Body returns the component mounted inside the frame.
// NeedsFrame also honors a frame-sensitive body: a window whose content shows
// indeterminate progress keeps animating while focus rests on any control.
func (w *WindowFrameWidget) NeedsFrame() bool {
	if w == nil {
		return false
	}
	if w.ComponentWidget.NeedsFrame() {
		return true
	}
	body, ok := w.Body().(FrameSensitive)
	return ok && body.NeedsFrame()
}

// Animated is content with continuous motion (an indeterminate progress
// rule), as opposed to a merely blinking caret: while it reports true the
// shell ticks at frame rate instead of the idle cadence.
type Animated interface {
	NeedsAnimation() bool
}

// NeedsAnimation forwards the body's continuous-motion request.
func (w *WindowFrameWidget) NeedsAnimation() bool {
	if w == nil {
		return false
	}
	body, ok := w.Body().(Animated)
	return ok && body.NeedsAnimation()
}

func (w *WindowFrameWidget) Body() Component {
	if w == nil || w.frame == nil {
		return nil
	}
	return w.frame.Content()
}

// EventTargetForTest returns the legacy event target (test helper).
func (w *WindowFrameWidget) EventTargetForTest() WindowEventTarget {
	if w == nil {
		return nil
	}
	return w.eventTarget
}

// Dispatch routes a message through the frame Host and returns the full
// EventResult so callers can honor bubbled actions (window.close, terminal
// float/dock). HandleEvent keeps the WindowContent tea.Cmd contract.
func (w *WindowFrameWidget) Dispatch(msg tea.Msg) EventResult {
	if w == nil || w.ComponentWidget == nil || w.host == nil {
		return EventResult{}
	}
	result := w.host.Handle(msg)
	if result.Handled {
		return result
	}
	if w.eventTarget == nil || w.frame == nil {
		return result
	}
	cmd := w.eventTarget.HandleEvent(translateFrameEvent(msg, w.frame.ContentBounds()))
	if cmd != nil {
		result.Cmd = cmd
		result.Handled = true
	}
	return result
}

// HandleEvent routes native component events first, then delegates unhandled
// events to a legacy body using content-local coordinates.
func (w *WindowFrameWidget) HandleEvent(msg tea.Msg) tea.Cmd {
	return w.Dispatch(msg).Cmd
}

func translateFrameEvent(msg tea.Msg, content Rect) tea.Msg {
	switch m := msg.(type) {
	case tea.MouseClickMsg:
		return tea.MouseClickMsg{X: m.X - content.X, Y: m.Y - content.Y, Button: m.Button, Mod: m.Mod}
	case tea.MouseMotionMsg:
		return tea.MouseMotionMsg{X: m.X - content.X, Y: m.Y - content.Y, Button: m.Button, Mod: m.Mod}
	case tea.MouseReleaseMsg:
		return tea.MouseReleaseMsg{X: m.X - content.X, Y: m.Y - content.Y, Button: m.Button, Mod: m.Mod}
	case tea.MouseWheelMsg:
		return tea.MouseWheelMsg{X: m.X - content.X, Y: m.Y - content.Y, Button: m.Button, Mod: m.Mod}
	default:
		return msg
	}
}

// RegisterTree registers c and all Parent descendants on the host.
func (h *Host) RegisterTree(c Component) {
	if h == nil || c == nil {
		return
	}
	h.Register(c)
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			h.RegisterTree(ch)
		}
	}
}

var _ wm.WindowContent = (*ComponentWidget)(nil)
var _ wm.WindowContent = (*WindowFrameWidget)(nil)
