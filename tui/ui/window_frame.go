package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// FrameRole selects chrome behavior for WindowFrame.
type FrameRole uint8

const (
	// FrameDialog: modal chrome, content padding, optional footer.
	FrameDialog FrameRole = iota
	// FramePopover: non-modal chrome, content padding.
	FramePopover
	// FrameWindow: full frame with title/close; content fills body.
	FrameWindow
	// FrameSheet is an edge sheet such as the phone navigation drawer. It has
	// no title row and one border on its open (right) side; content fills
	// the rest.
	FrameSheet
)

// WindowFrame paints a single unified chrome around child content.
// Phase 9 foundation: product surfaces migrate off PopupChrome / WM decoration
// / hand-drawn borders onto this frame.
type WindowFrame struct {
	Base
	role       FrameRole
	title      string
	icon       string
	tokens     *TokenSet
	content    Component
	actions    *ActionBar
	keepsTab   bool
	closable   bool
	closeGlyph string
	// Optional severity accents for the border and title. They are roles,
	// resolved from the frame's tokens at paint, so a theme switch recolors
	// an open dialog.
	borderAccent, titleAccent       SemanticColor
	hasBorderAccent, hasTitleAccent bool
	tabStatus                       TabStatus
	// Optional title-bar buttons left of close, rightmost first (JetBrains
	// tool-window style). A click emits "window.titleaction" with the
	// button's ID as payload.
	titleActions []TitleAction
	// fill is the frame's background role: popup chrome by default; a window
	// hosting main content uses the shell background so its elements match
	// the same elements in the main area.
	fill    SemanticColor
	fillSet bool
	// Content rect relative to frame bounds (after layout).
	contentR Rect
	// Close button hit region relative to frame bounds.
	closeR Rect
	// Title-action hit regions relative to frame bounds, parallel to
	// titleActions; titleActionR is their union.
	titleActionRs []Rect
	titleActionR  Rect
	// hoverEdge is the resize edge under the mouse pointer. The frame paints
	// that edge with the accent color so the user sees which border a press
	// will drag (the WM feeds this from FloatingWindow.HoverEdge).
	hoverEdge wm.Edge
	// reveal is the content-reveal progress in [0,1]. At 0 the content
	// area has zero height (the frame chrome shows an empty body); at 1
	// the content is fully visible. Product code ramps this over a few
	// frames for a top-to-bottom slide-in on open (see OverlayHost).
	reveal float64
	// sheet presents a dialog or menu as a phone bottom sheet: rounded top
	// corners, a grab handle, the title on the phone margin and no box
	// border. The shell asks for it (SetSheet) when it places the window
	// at the bottom of a phone screen.
	sheet bool
	// edgeless drops the edge line of a FrameSheet: for a finger, or always
	// for a bare one (SetBare).
	edgeless, bare bool
	// quietTitle keeps the title for accessibility and does not paint it: the
	// content says at once what the window is.
	quietTitle bool
	// sheetTitle is the first line of the body, such as the question of a
	// confirmation. A phone sheet has it as its title, whole, in place of the
	// name of the window.
	sheetTitle string
	// sheetSpaced is content that starts with a blank row of its own, so a
	// phone sheet adds none under the title.
	sheetSpaced bool
	// flush gives the content the whole width inside the border (SetFlush).
	flush bool
}

// Bottom-sheet geometry: the grab handle row, then the title row, then one
// blank row before the content; one blank row below the content.
const (
	sheetHandleRow = 0
	sheetTitleRow  = 1
	sheetTitleMax  = 4 // rows of a long question
	sheetBottom    = 1
)

// sheetTitleLines are the title rows of a sheet width columns wide.
func (f *WindowFrame) sheetTitleLines(width int) []string {
	room := width - 2*PhoneMargin
	if f.closable {
		room = width - PhoneMargin - f.sheetCloseCols() - 1
	}
	if f.icon != "" {
		room -= PhoneLabelCol - PhoneMargin
	}
	room = max(1, room)
	if f.sheetTitle == "" {
		return []string{rendering.TruncateVisual(f.title, room, "…")}
	}
	lines := WrapText(f.sheetTitle, room)
	if len(lines) > sheetTitleMax {
		lines = lines[:sheetTitleMax]
		lines[sheetTitleMax-1] = rendering.TruncateVisual(lines[sheetTitleMax-1]+"…", room, "…")
	}
	return lines
}

// sheetCloseCols is the width of the close target in the corner of a sheet.
func (f *WindowFrame) sheetCloseCols() int { return 2*PhoneMargin + 2 }

// sheetTop is the first content row of a sheet: under the title and a blank row.
func (f *WindowFrame) sheetTop(width int) int {
	top := sheetTitleRow + max(1, len(f.sheetTitleLines(width)))
	if f.sheetSpaced {
		return top
	}
	return top + 1
}

// SetSheetSpaced says that the content starts with a blank row of its own.
func (f *WindowFrame) SetSheetSpaced() { f.sheetSpaced = true }

// IsSheet reports whether the frame is laid out as a phone bottom sheet.
func (f *WindowFrame) IsSheet() bool { return f.sheet }

// SetSheet presents the frame as a phone bottom sheet, or as a window
// again. The shell decides, because only it knows where it placed the
// window: a wide touch screen keeps centred windows.
func (f *WindowFrame) SetSheet(on bool) { f.sheet = on }

// NewWindowFrame creates a framed container. Content starts fully revealed;
// SetReveal(0) collapses it for a slide-in animation.
func NewWindowFrame(id ComponentID, role FrameRole, tokens *TokenSet) *WindowFrame {
	return &WindowFrame{
		Base:     NewBase(id),
		role:     role,
		tokens:   tokens,
		closable: true,
		reveal:   1,
	}
}

// Role reports the frame's chrome role.
func (f *WindowFrame) Role() FrameRole { return f.role }

// SetTitle sets the title text.
func (f *WindowFrame) SetTitle(s string) { f.title = s }
func (f *WindowFrame) Title() string     { return f.title }

// SetIcon sets an optional leading icon in the title bar.
func (f *WindowFrame) SetIcon(s string) { f.icon = s }

// SetContent sets the body component.
func (f *WindowFrame) SetContent(c Component) { f.content = c }

// Content returns the body component, or nil.
func (f *WindowFrame) Content() Component { return f.content }

// KeepTab leaves Tab to the content: a pane or a terminal has its own order.
func (f *WindowFrame) KeepTab() { f.keepsTab = true }

// SetActions puts a row of buttons below the content. Tab moves between the
// content and the buttons.
func (f *WindowFrame) SetActions(bar *ActionBar) {
	bar.SetExitActions(actionFrameContent, actionFrameContent)
	f.actions = bar
}

const actionFrameContent = "window.content"

// HandleAction moves the focus from the buttons back to the content.
func (f *WindowFrame) HandleAction(_ EventContext, action Action) EventResult {
	if action.ID != actionFrameContent || f.content == nil {
		return EventResult{}
	}
	return EventResult{Handled: true, Action: &Action{ID: "ui.focus", Payload: f.content.ID()}, Invalidate: InvalidateFocus | InvalidatePaint}
}

// FrameActionRows are the rows of the buttons that SetActions adds.
const FrameActionRows = 2

// SetTabStatus decorates the title when it replaces a single tab.
func (f *WindowFrame) SetTabStatus(status TabStatus) { f.tabStatus = status }

// SetClosable toggles the close button.
func (f *WindowFrame) SetClosable(v bool) { f.closable = v }

// SetCloseGlyph identifies a destructive resource action instead of dismissal.
func (f *WindowFrame) SetCloseGlyph(glyph string) { f.closeGlyph = glyph }

// closeMark is the frame's close glyph: its own, else the theme's, else a
// plain x.
func (f *WindowFrame) closeMark(theme string) string {
	switch {
	case f.closeGlyph != "":
		return f.closeGlyph
	case theme != "":
		return theme
	}
	return "x"
}

// SetBorderAccent tints the border with a severity role, for example the
// error color of a delete dialog.
func (f *WindowFrame) SetBorderAccent(role SemanticColor) {
	f.borderAccent, f.hasBorderAccent = role, true
}

// SetTitleAccent tints the title with a severity role.
func (f *WindowFrame) SetTitleAccent(role SemanticColor) {
	f.titleAccent, f.hasTitleAccent = role, true
}

// SetReveal sets the content-reveal progress in [0,1]. At 0 the content
// area collapses to zero height (top-to-bottom slide-in start); at 1 the
// content is fully shown. Values outside [0,1] are clamped. A frame with
// reveal < 1 still paints its full chrome; only the body grows.
func (f *WindowFrame) SetReveal(progress float64) {
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	f.reveal = progress
}

// Reveal returns the current content-reveal progress in [0,1].
func (f *WindowFrame) Reveal() float64 { return f.reveal }

// SetBare makes a FrameSheet a plain surface without an edge line, such as a
// strip above a document.
func (f *WindowFrame) SetBare() { f.bare, f.edgeless = true, true }

// showsTitle reports that the first row of the frame is a title bar.
func (f *WindowFrame) showsTitle() bool {
	return !f.quietTitle && (f.title != "" || f.icon != "") || f.closable || len(f.titleActions) > 0
}

// titleRow is the row of the title and its buttons. It stands below the line on
// the rim of the window, like the first line of a dialog. A window with drawn
// borders, and one that needs its rows, has them in the top row itself.
func (f *WindowFrame) titleRow(height int) int {
	if f.showsTitle() && !f.sheet && f.role != FrameSheet && height >= 7 && f.tokens != nil && !f.tokens.Lines() {
		return 1
	}
	return 0
}

// TitleChrome tells the window manager where the title and its buttons are.
func (f *WindowFrame) TitleChrome() wm.TitleChrome {
	return wm.TitleChrome{
		Row: f.titleRow(f.Bounds().H), Width: f.Bounds().W,
		CloseX: f.closeR.X, CloseW: f.closeR.W,
		ActionX: f.titleActionR.X, ActionW: f.titleActionR.W,
	}
}

// WindowTitleFill is the fill of a title bar on a window with fill role.
func WindowTitleFill(tokens *TokenSet, role SemanticColor) cell.Color {
	return tokens.Color(role).Blend(tokens.Color(ColorFg), .07)
}

// SetTitleInBody leaves the title out of the border: the first line of the
// content says it. The frame keeps the title for accessibility and a phone.
func (f *WindowFrame) SetTitleInBody() { f.quietTitle = true }

// spacedTitle reports a blank row between the title and the content. A low
// window needs its rows for the content.
func (f *WindowFrame) spacedTitle(height int) bool {
	return f.showsTitle() && (f.role == FrameDialog || f.role == FramePopover || f.ruled()) && height >= 18 && f.tokens != nil && !f.tokens.Lines()
}

// SetFlush gives the content of a dialog or popover the whole width inside the
// border, so that its hairlines and selected rows reach from edge to edge. The
// content keeps WindowInset columns beside its text.
func (f *WindowFrame) SetFlush(on bool) { f.flush = on }

// padX is the columns that the frame keeps between its border and the content.
// Content with lines of its own (WindowRuler) always uses the whole width.
func (f *WindowFrame) padX() int {
	if !f.flush && !f.ruled() && (f.role == FrameDialog || f.role == FramePopover) {
		return WindowInset
	}
	return 0
}

// ruled reports content with lines of its own from edge to edge.
func (f *WindowFrame) ruled() bool {
	_, ok := f.content.(WindowRuler)
	return ok
}

// textInset is the first column of the text in the window. The body of a dialog
// has its border and then WindowInset columns; another body counts from the edge.
func (f *WindowFrame) textInset() int {
	if f.role == FrameDialog || f.role == FramePopover || f.ruled() {
		return 1 + WindowInset
	}
	return WindowInset
}

// note is the content's text for the title row.
func (f *WindowFrame) note() (string, SemanticColor) {
	if noter, ok := f.content.(WindowNoter); ok {
		return noter.WindowNote()
	}
	return "", ColorMuted
}

// SetTokens updates theme tokens.
func (f *WindowFrame) SetTokens(ts *TokenSet) { f.tokens = ts }

// SetHoverEdge records which resize edge the mouse is over. The frame
// paints that edge with the accent color (matching split dividers) so the
// user can see exactly which border a press will drag. Pass wm.EdgeNone to
// clear.
func (f *WindowFrame) SetHoverEdge(edge wm.Edge) { f.hoverEdge = edge }

// HoverEdge returns the resize edge currently under the mouse pointer.
func (f *WindowFrame) HoverEdge() wm.Edge { return f.hoverEdge }

// ContentBounds returns the content rectangle in parent-local coords.
func (f *WindowFrame) ContentBounds() Rect { return f.contentR }

// CloseBounds returns the close-button rectangle in parent-local coords.
func (f *WindowFrame) CloseBounds() Rect { return f.closeR }

// TitleAction is one title-bar button: a one-column glyph, a hint for
// semantics/tooltips, and the ID its click carries.
type TitleAction struct {
	Glyph, Hint, ID string
}

// TitleActionWidth is the columns each title-bar button occupies.
const TitleActionWidth = 3

// SetTitleAction installs one title-bar button rendered left of the close
// glyph. Clicking it emits Action{ID: "window.titleaction"}. hint is used for
// semantics/tooltips only.
func (f *WindowFrame) SetTitleAction(glyph, hint string) {
	if glyph == "" {
		f.SetTitleActions(nil)
		return
	}
	f.SetTitleActions([]TitleAction{{Glyph: glyph, Hint: hint}})
}

// SetTitleActions installs title-bar buttons, rightmost first. The hit
// regions are recomputed immediately so callers may install them after the
// widget's initial layout.
func (f *WindowFrame) SetTitleActions(actions []TitleAction) {
	f.titleActions = append([]TitleAction(nil), actions...)
	f.layoutTitleAction(f.Bounds())
}

// SetFill selects the frame's background role (ColorPopupBg by default).
func (f *WindowFrame) SetFill(role SemanticColor) { f.fill, f.fillSet = role, true }

// Fill is the frame's background role.
func (f *WindowFrame) Fill() SemanticColor {
	if !f.fillSet {
		return ColorPopupBg
	}
	return f.fill
}

// TitleActionBounds returns the union of the title-action rectangles in
// parent-local coords.
func (f *WindowFrame) TitleActionBounds() Rect { return f.titleActionR }

func (f *WindowFrame) layoutTitleAction(r Rect) {
	f.titleActionRs, f.titleActionR = f.titleActionRs[:0], Rect{}
	end, titleRow := r.W, f.titleRow(r.H)
	switch {
	case !f.closeR.Empty():
		end = f.closeR.X
	case f.closable && r.W >= 3:
		end = r.W - 3
	case titleRow > 0:
		end -= f.textInset() - 1
	}
	for range f.titleActions {
		x := end - TitleActionWidth
		if x < 3 {
			break
		}
		f.titleActionRs = append(f.titleActionRs, Rect{X: x, Y: titleRow, W: TitleActionWidth, H: 1})
		end = x
	}
	if n := len(f.titleActionRs); n > 0 {
		left := f.titleActionRs[n-1].X
		f.titleActionR = Rect{X: left, Y: titleRow, W: f.titleActionRs[0].X + TitleActionWidth - left, H: 1}
	}
}

// Children implements Parent.
func (f *WindowFrame) Children() []Component {
	if f.content == nil {
		return nil
	}
	if f.actions != nil {
		return []Component{f.content, f.actions}
	}
	return []Component{f.content}
}

// Measure: content + chrome (title row + borders + optional pad).
func (f *WindowFrame) Measure(ctx LayoutContext, cs Constraints) Size {
	if f.sheet {
		inner, sheetTop := Size{}, f.sheetTop(cs.MaxW)
		if f.content != nil {
			inner = f.content.Measure(ctx, Constraints{MaxW: max(1, cs.MaxW-2*PhoneMargin), MaxH: max(1, cs.MaxH-sheetTop-sheetBottom)})
		}
		return cs.ClampSize(Size{W: cs.MaxW, H: inner.H + sheetTop + sheetBottom})
	}
	if f.role == FrameSheet {
		edge := 1
		if f.bare {
			edge = 0
		}
		inner := Size{W: max(1, cs.MaxW-edge), H: cs.MaxH}
		if f.content != nil {
			inner = f.content.Measure(ctx, Constraints{MinW: max(0, cs.MinW-edge), MaxW: inner.W, MinH: cs.MinH, MaxH: cs.MaxH})
		}
		return cs.ClampSize(Size{W: inner.W + edge, H: inner.H})
	}
	// Chrome: top border/title (1) + bottom border (1) + left/right borders (2)
	padX := f.padX()
	innerCS := Constraints{
		MinW: max(0, cs.MinW-2-padX*2),
		MaxW: max(1, cs.MaxW-2-padX*2),
		MinH: max(0, cs.MinH-2),
		MaxH: max(1, cs.MaxH-2),
	}
	inner := Size{W: innerCS.MaxW, H: innerCS.MaxH}
	if f.content != nil {
		inner = f.content.Measure(ctx, innerCS)
	}
	return cs.ClampSize(Size{W: inner.W + 2 + padX*2, H: f.HeightFor(inner.H)})
}

// HeightFor is the height of a window that shows rows of content whole.
func (f *WindowFrame) HeightFor(rows int) int {
	h := rows + 2
	h += f.titleRow(h + 1)
	if f.spacedTitle(h + 1) {
		h++
	}
	return h
}

// PopoverHeight is the height of a popover with a title that shows rows whole.
func PopoverHeight(rows int, tokens *TokenSet) int {
	frame := NewWindowFrame("", FramePopover, tokens)
	frame.SetTitle("title")
	return frame.HeightFor(rows)
}

// lines reports that the rim is a line through the middle of the outer cells.
func (f *WindowFrame) lines() bool {
	return f.tokens == nil || f.tokens.Lines() || FirstRune(f.tokens.Glyphs().BorderV, '│') != '│'
}

// Layout assigns chrome and content rectangles.
func (f *WindowFrame) Layout(ctx LayoutContext, r Rect) {
	f.SetBounds(r)
	if f.sheet {
		// Content sits on the phone margin. Close, when the dialog has one,
		// takes the whole top-right corner as its target.
		sheetTop := f.sheetTop(r.W)
		f.contentR = Rect{X: PhoneMargin, Y: sheetTop, W: max(0, r.W-2*PhoneMargin), H: max(0, r.H-sheetTop-sheetBottom)}
		f.closeR = Rect{}
		if f.closable && r.W >= 8 {
			f.closeR = Rect{X: r.W - f.sheetCloseCols(), Y: 0, W: f.sheetCloseCols(), H: sheetTop}
		}
		f.titleActionRs, f.titleActionR = f.titleActionRs[:0], Rect{}
		if f.content != nil {
			ctx.DockInset = PhoneMargin
			f.content.Layout(ctx, f.contentR)
		}
		return
	}
	if f.role == FrameSheet {
		// A finger's drawer has no edge line: the dimmed workspace beside
		// it is the edge, as on a native phone.
		f.edgeless = ctx.Touch || f.bare
		edge := 1
		if f.edgeless {
			edge = 0
		}
		f.contentR = Rect{W: max(0, r.W-edge), H: r.H}
		f.closeR = Rect{}
		f.titleActionRs, f.titleActionR = f.titleActionRs[:0], Rect{}
		if f.content != nil {
			f.content.Layout(ctx, f.contentR)
		}
		return
	}
	padX := f.padX()
	// Title row is y=0 of the frame buffer; content starts at y=1.
	// Borders occupy x=0 and x=w-1, y=h-1 bottom.
	titleRow := f.titleRow(r.H)
	f.contentR = Rect{
		X: 1 + padX,
		Y: 1 + titleRow,
		W: max(0, r.W-2-padX*2),
		H: max(0, r.H-2-titleRow),
	}
	if f.spacedTitle(r.H) {
		f.contentR.Y++
		f.contentR.H--
	}
	if f.closable && r.W >= 3 {
		f.closeR = Rect{X: r.W - 3, Y: titleRow, W: 3, H: 1}
		if titleRow > 0 {
			f.closeR.X = max(0, f.closeR.X-f.textInset()+1) // the mark ends with the content below it
		} else if f.lines() {
			f.closeR.X = max(0, f.closeR.X-1) // the corner of the line stays whole
		}
	} else {
		f.closeR = Rect{}
	}
	f.layoutTitleAction(r)
	if f.content != nil {
		// Content bounds are parent-local so Host paint/hit use contentR offset.
		// Reveal: during a slide-in the body height grows with progress, so
		// the content's Layout/Paint and Host hit-testing all agree on what
		// is visible (the geometry that paints is the geometry that receives
		// input).
		contentH := f.contentR.H
		if f.reveal < 1 {
			contentH = int(float64(contentH) * f.reveal)
		}
		if f.actions != nil {
			row := Rect{X: f.contentR.X, Y: f.contentR.Y + contentH - 1, W: f.contentR.W, H: 1}
			if contentH > FrameActionRows {
				contentH -= FrameActionRows
			} else {
				row = Rect{}
			}
			f.actions.Layout(ctx, row)
		}
		f.content.Layout(ctx, Rect{X: f.contentR.X, Y: f.contentR.Y, W: f.contentR.W, H: contentH})
	}
}

// Paint draws border, title, close, background, then content.
func (f *WindowFrame) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := f.Bounds()
	if r.Empty() {
		return
	}
	borderFG := cell.NoColor
	titleFG := cell.NoColor
	bg := cell.NoColor
	if f.tokens != nil {
		if ctx.Focused {
			borderFG = f.tokens.Color(ColorPopupBorderFocused)
			titleFG = f.tokens.Color(ColorPopupTitleFocused)
		} else {
			borderFG = f.tokens.Color(ColorPopupBorder)
			titleFG = f.tokens.Color(ColorPopupTitle)
		}
		bg = f.tokens.Color(f.Fill())
		// Apply severity accent overrides
		if f.hasBorderAccent {
			borderFG = f.tokens.Color(f.borderAccent)
		}
		if f.hasTitleAccent {
			titleFG = f.tokens.Color(f.titleAccent)
		}
	}
	ox, oy := originX+r.X, originY+r.Y
	// Background fill
	if !bg.IsDefault() {
		FillRect(buf, 0, 0, Rect{X: ox, Y: oy, W: r.W, H: r.H}, cell.BlankCell(bg))
	}
	g := DefaultGlyphsFromTokens(f.tokens)
	if f.sheet {
		f.paintSheet(buf, ox, oy, r, bg)
		return
	}
	if f.role == FrameSheet {
		if f.edgeless {
			return
		}
		edge := FirstRune(g.BorderV, '│')
		for y := range r.H {
			buf.Set(ox+r.W-1, oy+y, cell.NewCell(edge, borderFG, bg, 0))
		}
		return
	}
	// The rim of a window is a thin line on its outer cells (PaintEdge): the
	// frame of the shell has the fill of a window too. A theme with lines, and a
	// terminal with plain characters, draw the line through the middle of those
	// cells. They keep the color below the window then: a fill there would show
	// as a square edge outside the round border.
	lines := f.lines()
	titleBG, titleRow := bg, f.titleRow(r.H)
	strip := !lines && titleRow == 0 && f.showsTitle()
	if lines {
		bg, titleBG = cell.NoColor, cell.NoColor
	} else if strip {
		titleBG = WindowTitleFill(f.tokens, f.Fill())
		FillRect(buf, 0, 0, Rect{X: ox, Y: oy, W: r.W, H: 1}, cell.BlankCell(titleBG))
	}
	// top-left, top-right, bottom-left, bottom-right
	hoverFG := borderFG
	if f.hoverEdge != wm.EdgeNone && f.tokens != nil {
		hoverFG = f.tokens.Color(ColorAccent)
	}
	setRune := func(x, y int, ch rune) {
		if lines {
			buf.Set(ox+x, oy+y, cell.NewCell(ch, borderFG, bg, 0))
		}
	}
	setHover := func(x, y int, ch rune) {
		if !lines {
			c := buf.Get(ox+x, oy+y) // its own thin line, in the color of the pointer
			if c.Char == ' ' {
				c.Char = WindowEdgeTop // the title row has no line at rest
			}
			ch, bg = c.Char, c.BG
		}
		buf.Set(ox+x, oy+y, cell.NewCell(ch, hoverFG, bg, 0))
	}
	if !lines {
		PaintEdge(buf, Rect{X: ox, Y: oy, W: r.W, H: r.H}, f.tokens.Color(ColorPopupBorder), bg, strip)
	}
	if r.W >= 2 && r.H >= 2 {
		hBorder := FirstRune(g.BorderH, '─')
		vBorder := FirstRune(g.BorderV, '│')
		setRune(0, 0, FirstRune(g.CornerTL, '┌'))
		setRune(r.W-1, 0, FirstRune(g.CornerTR, '┐'))
		setRune(0, r.H-1, FirstRune(g.CornerBL, '└'))
		setRune(r.W-1, r.H-1, FirstRune(g.CornerBR, '┘'))
		for x := 1; x < r.W-1; x++ {
			setRune(x, 0, hBorder)
			setRune(x, r.H-1, hBorder)
		}
		for y := 1; y < r.H-1; y++ {
			setRune(0, y, vBorder)
			setRune(r.W-1, y, vBorder)
		}
		// Edge hover highlight: paint every hovered border (and the corners it
		// touches) with the accent color so the resizable border reads clearly,
		// matching split-divider hover. Painted after the base borders so the
		// highlight wins. A corner cell joins a horizontal and a vertical run,
		// so its glyph is resolved from BOTH adjacent borders and always stays
		// a corner glyph: hovering a corner focuses two borders at once,
		// and painting either run straight across/down the corner used to
		// flatten the far corners of those runs to ─ or │. The title row still
		// paints the title/close chrome over the top edge afterwards.
		var hoverLeft, hoverRight, hoverTop, hoverBottom bool
		switch f.hoverEdge {
		case wm.EdgeTop:
			hoverTop = true
		case wm.EdgeBottom:
			hoverBottom = true
		case wm.EdgeLeft:
			hoverLeft = true
		case wm.EdgeRight:
			hoverRight = true
		case wm.EdgeTopLeft:
			hoverLeft, hoverTop = true, true
		case wm.EdgeTopRight:
			hoverRight, hoverTop = true, true
		case wm.EdgeBottomLeft:
			hoverLeft, hoverBottom = true, true
		case wm.EdgeBottomRight:
			hoverRight, hoverBottom = true, true
		}
		if hoverTop || hoverBottom {
			for _, y := range []int{0, r.H - 1} {
				if y == 0 && !hoverTop || y == r.H-1 && !hoverBottom {
					continue
				}
				for x := 1; x < r.W-1; x++ {
					setHover(x, y, hBorder)
				}
			}
		}
		if hoverLeft || hoverRight {
			for _, x := range []int{0, r.W - 1} {
				if x == 0 && !hoverLeft || x == r.W-1 && !hoverRight {
					continue
				}
				for y := 1; y < r.H-1; y++ {
					setHover(x, y, vBorder)
				}
			}
		}
		// Corners: recolor (never reshape). The base glyph was already painted;
		// participation of either adjacent border lifts the corner to accent.
		setCornerHover := func(x, y int, base rune, horiz, vert bool) {
			if horiz || vert {
				setHover(x, y, base)
			}
		}
		setCornerHover(0, 0, FirstRune(g.CornerTL, '┌'), hoverTop, hoverLeft)
		setCornerHover(r.W-1, 0, FirstRune(g.CornerTR, '┐'), hoverTop, hoverRight)
		setCornerHover(0, r.H-1, FirstRune(g.CornerBL, '└'), hoverBottom, hoverLeft)
		setCornerHover(r.W-1, r.H-1, FirstRune(g.CornerBR, '┘'), hoverBottom, hoverRight)
	}
	f.paintJoints(buf, ox, oy, borderFG, bg, lines)
	// Title in top border
	title := f.title
	if f.quietTitle {
		title = "" // the row still moves the window
	} else if prefix := f.tabStatus.prefix(f.tokens); prefix != "" {
		title = prefix + title
	} else if f.icon != "" {
		title = f.icon + iconGap(f.tokens) + title
	}
	if title != "" {
		// "─ Title ─" style: start after corner + space
		tx := 2
		if f.tokens != nil && !f.tokens.Lines() {
			tx = f.textInset() - 1 // the text starts with the text below it
		}
		// Protect the first title-bar control, or the right border when no
		// control is mounted. The rendered label adds one space on each side,
		// so only the columns strictly between those spaces belong to title.
		titleEnd := r.W - 1
		if !f.closeR.Empty() {
			titleEnd = min(titleEnd, f.closeR.X)
		}
		if !f.titleActionR.Empty() {
			titleEnd = min(titleEnd, f.titleActionR.X)
		}
		avail := titleEnd - tx - 2
		if avail > 0 {
			// Titles are measured and truncated in terminal columns, preserving
			// complete CJK/emoji grapheme clusters and the close/action regions.
			note, noteRole := f.note()
			room := avail
			if note != "" {
				room = max(0, avail-rendering.VisibleWidth(note)-2)
			}
			title = rendering.TruncateVisual(title, room, "…")
			end := buf.WriteString(ox+tx, oy+titleRow, " "+title+" ", titleFG, titleBG, cell.AttrBold)
			if note != "" && f.tokens != nil {
				note = rendering.TruncateVisual(note, avail-(end-ox-tx-2)-1, "…")
				buf.WriteString(end, oy+titleRow, " "+note+" ", f.tokens.Color(noteRole), titleBG, 0)
			}
			if f.icon != "" && f.hasBorderAccent && !lines {
				// The icon shows the severity that the border has with lines.
				buf.WriteString(ox+tx+1, oy+titleRow, f.icon+" ", borderFG, titleBG, cell.AttrBold)
			}
			f.tabStatus.paint(buf, ox+tx+1, oy+titleRow, title, titleBG, cell.AttrBold, f.tokens, ctx.Frame)
		}
	}
	// Close button
	if f.closable && !f.closeR.Empty() {
		cx := ox + f.closeR.X
		buf.WriteString(cx, oy+titleRow, " "+f.closeMark(g.Close)+" ", titleFG, titleBG, 0)
	}
	// Title-bar buttons (left of close).
	for index, rect := range f.titleActionRs {
		buf.WriteString(ox+rect.X, oy+titleRow, " "+f.titleActions[index].Glyph+" ", titleFG, titleBG, 0)
	}
	// Content is painted by Host via Children(); frame only draws chrome.
	// When used without Host, callers should PaintTree(frame) or use ComponentWidget.
}

// paintSheet draws the bottom-sheet chrome: the fill with rounded top
// corners over the dimmed screen, a centred grab handle, the icon and title
// on the phone margin and a close mark in its corner target.
func (f *WindowFrame) paintSheet(buf *surface.CellBuffer, ox, oy int, r Rect, bg cell.Color) {
	if f.tokens == nil {
		return
	}
	PaintTopRounded(buf, 0, 0, Rect{X: ox, Y: oy, W: r.W, H: r.H}, bg, f.tokens.Color(ColorBg), f.tokens)
	handleW := min(6, max(0, r.W-4))
	buf.WriteString(ox+(r.W-handleW)/2, oy+sheetHandleRow, strings.Repeat("━", handleW), f.tokens.Color(ColorPopupBorder), bg, 0)
	x := ox + PhoneMargin
	if f.icon != "" {
		accent := f.tokens.Color(ColorAccent)
		if f.hasBorderAccent {
			accent = f.tokens.Color(f.borderAccent)
		}
		PaintIcon(buf, x, oy+sheetTitleRow, f.icon, accent, bg, true, false)
		x += PhoneLabelCol - PhoneMargin // the column of the labels below
	}
	for i, line := range f.sheetTitleLines(r.W) {
		buf.WriteString(x, oy+sheetTitleRow+i, line, f.tokens.Color(ColorFg), bg, cell.AttrBold)
	}
	if !f.closeR.Empty() {
		mark := f.closeGlyph
		if mark == "" {
			mark = CloseIcon.ForFont(f.tokens.NerdFont())
		}
		w := rendering.VisibleWidth(mark)
		if IsLargeIcon(mark) {
			w = LargeIconCols
		}
		PaintIcon(buf, ox+r.W-PhoneMargin-w, oy+sheetTitleRow, mark, f.tokens.Color(ColorMuted), bg, true, false)
	}
}

// Handle: close click emits action; otherwise forwards to content.
func (f *WindowFrame) Handle(ctx EventContext, evt Event) EventResult {
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		if f.IsOnClose(ctx.LocalX, ctx.LocalY) {
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: "window.close"},
				Invalidate: InvalidatePaint,
			}
		}
		for index, rect := range f.titleActionRs {
			if rect.Contains(ctx.LocalX, ctx.LocalY) {
				return EventResult{
					Handled:    true,
					Action:     &Action{ID: "window.titleaction", Payload: f.titleActions[index].ID},
					Invalidate: InvalidatePaint,
				}
			}
		}
	}
	if f.content == nil {
		return EventResult{}
	}
	if f.actions != nil && evt.IsKey() && evt.Key.Code == tea.KeyTab {
		f.actions.FocusFirst()
		return EventResult{Handled: true, Action: &Action{ID: "ui.focus", Payload: f.actions.ID()}, Invalidate: InvalidateFocus | InvalidatePaint}
	}
	cctx := ctx
	cctx.LocalX = ctx.LocalX - f.contentR.X
	cctx.LocalY = ctx.LocalY - f.contentR.Y
	return f.content.Handle(cctx, evt)
}

// Semantics for the frame.
func (f *WindowFrame) Semantics() Semantics {
	return Semantics{
		Role:  RoleDialog,
		Label: f.title,
	}
}

// IsOnClose reports whether local (lx,ly) is on the close button.
func (f *WindowFrame) IsOnClose(lx, ly int) bool {
	return f.closable && f.closeR.Contains(lx, ly)
}

func DefaultGlyphsFromTokens(ts *TokenSet) theme.Glyphs {
	if ts != nil {
		return ts.Glyphs()
	}
	return theme.DefaultGlyphs()
}

// FirstRune returns the first rune of s, or fallback when s is empty.
func FirstRune(s string, fallback rune) rune {
	if s == "" {
		return fallback
	}
	for _, r := range s {
		return r
	}
	return fallback
}
