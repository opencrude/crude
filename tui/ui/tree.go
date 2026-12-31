package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/types/insight"
)

// TreeItem is one hierarchical row for the Tree control (payload-based painter path).
type TreeItem struct {
	ID      string
	Label   string
	Depth   int
	Payload any
}

// TreeRow is a fully resolved presentation row for default shell painting.
type TreeRow struct {
	ID           string
	Label        string
	Depth        int
	IsDir        bool
	Expanded     bool
	Loading      bool
	Icon         string
	IconFG       cell.Color
	GitGlyph     string
	GitFG        cell.Color
	DiagErrors   int
	DiagWarnings int
	DiagHints    int
	Selected     bool
	Cursor       bool
	Hovered      bool
}

// TreeRowState is the interactive state for a painted tree row.
type TreeRowState struct {
	CheckIcon  bool // replace the leading icon with a check
	DropTarget bool // receiving folder, without changing the label ink
	Muted      bool // drag source
	Cursor     bool
	Hovered    bool
	Selected   bool
}

// TreeRowPainter paints one tree row into a cell buffer.
type TreeRowPainter func(buf *surface.CellBuffer, ox, oy, rowY, width int, item TreeItem, st TreeRowState, tokens *TokenSet)

// Tree is a scrollable hierarchical list with optional custom row painting.
type Tree struct {
	Base
	items            []TreeItem
	itemsPrepared    bool
	rows             []TreeRow
	sel              *SelectionModel
	scroll           *ScrollModel
	tokens           *TokenSet
	hoverIdx         int
	painter          TreeRowPainter
	activate         string
	toggle           string
	useRows          bool
	selectionCleared bool
	surfaceRole      SemanticColor
	// pitch is the rows one item takes (SetPitch); 0 and 1 mean one.
	pitch   int
	painted treeViewport
	press   treePointer
	wheel   WheelRest
}

// SetPitch gives every item rows rows, one touch target on a phone. The
// row painter draws the item's line on the middle row; scrolling, hit
// testing and the viewport count items.
func (t *Tree) SetPitch(rows int) {
	t.pitch = max(1, rows)
	t.scroll.SetStep(t.pitch)
}

// Pitch reports the rows one item takes.
func (t *Tree) Pitch() int { return max(1, t.pitch) }

// NewTree creates a tree control.
func NewTree(id ComponentID, tokens *TokenSet) *Tree {
	return &Tree{
		Base:        NewBase(id),
		sel:         NewSelectionModel(false),
		scroll:      NewScrollModel(),
		tokens:      tokens,
		hoverIdx:    -1,
		activate:    "tree.activate",
		toggle:      "tree.toggle",
		surfaceRole: ColorBg,
	}
}

func (t *Tree) SetTokens(ts *TokenSet) { t.tokens = ts }

// SetSurfaceBackground selects the background painted behind rows. Shell trees
// keep ColorBg; popup trees use ColorPopupBg so empty rows and reserved gutter
// cells match the WindowFrame body.
func (t *Tree) SetSurfaceBackground(role SemanticColor) { t.surfaceRole = role }

// SetRowPainter installs a custom row painter (file-tree icons/git/diags).
func (t *Tree) SetRowPainter(p TreeRowPainter) { t.painter = p }

// SetItems replaces visible items (painter path).
func (t *Tree) SetItems(items []TreeItem) {
	if t.itemsPrepared {
		t.items = nil
		t.itemsPrepared = false
	}
	t.installItems(append(t.items[:0], items...))
}

// SetPreparedItems displays an immutable item slice prepared off the UI
// goroutine. Neither the tree nor its caller may modify the slice.
func (t *Tree) SetPreparedItems(items []TreeItem) {
	t.itemsPrepared = true
	t.installItems(items)
}

func (t *Tree) installItems(items []TreeItem) {
	t.useRows = false
	t.rows = nil
	t.items = items
	t.sel.SetCount(len(items))
	if t.selectionCleared {
		t.sel.ClearSelection()
	}
	t.scroll.SetContent(len(items))
	if len(items) > 0 && t.sel.Index() < 0 && !t.selectionCleared {
		t.sel.SetIndex(0)
	}
	t.scroll.EnsureVisible(t.sel.Index())
}

// SetRows replaces presentation rows (default paint path used by shelltree).
func (t *Tree) SetRows(rows []TreeRow) {
	t.useRows = true
	t.itemsPrepared = false
	t.items = nil
	t.rows = append(t.rows[:0], rows...)
	t.sel.SetCount(len(rows))
	t.scroll.SetContent(len(rows))
	cursor := -1
	for i, r := range rows {
		if r.Cursor {
			cursor = i
			break
		}
	}
	if cursor >= 0 {
		t.selectionCleared = false
		t.sel.SetIndex(cursor)
	} else if t.selectionCleared {
		t.sel.ClearSelection()
	} else if len(rows) > 0 && t.sel.Index() < 0 {
		t.sel.SetIndex(0)
	}
	t.scroll.EnsureVisible(t.sel.Index())
}

// SelectIndex selects a row by index.
func (t *Tree) SelectIndex(idx int) {
	if t.sel.SetIndex(idx) {
		t.selectionCleared = false
	}
	t.scroll.EnsureVisible(idx)
}

// ClearSelection removes the row cursor without changing rows or scroll.
func (t *Tree) ClearSelection() {
	t.selectionCleared = true
	t.sel.ClearSelection()
}

// SyncHover sets the hovered row index for paint ( -1 clears ).
// Call this when hover is owned by an external model (filetree) rather than Tree.Handle.
func (t *Tree) SyncHover(idx int) {
	if idx < -1 {
		idx = -1
	}
	if n := t.count(); idx >= n {
		idx = -1
	}
	t.hoverIdx = idx
}

// HoverIndex returns the hovered row index (-1 if none).
func (t *Tree) HoverIndex() int { return t.hoverIdx }

func (t *Tree) Scroll() *ScrollModel       { return t.scroll }
func (t *Tree) Selection() *SelectionModel { return t.sel }
func (t *Tree) Items() []TreeItem          { return t.items }

func (t *Tree) ActiveID() string {
	return t.rowID(t.sel.Index())
}

func (t *Tree) rowID(i int) string {
	if t.useRows {
		if i < 0 || i >= len(t.rows) {
			return ""
		}
		return t.rows[i].ID
	}
	if i < 0 || i >= len(t.items) {
		return ""
	}
	return t.items[i].ID
}

func (t *Tree) count() int {
	if t.useRows {
		return len(t.rows)
	}
	return len(t.items)
}

func (t *Tree) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

func (t *Tree) Layout(_ LayoutContext, r Rect) {
	if r != t.Bounds() {
		t.CancelPointerCapture()
		t.painted = treeViewport{}
	}
	t.SetBounds(r)
	vp := r.H
	t.scroll.SetViewport(max(1, vp/t.Pitch()))
	t.scroll.EnsureVisible(t.sel.Index())
}

func (t *Tree) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := t.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	bg := t.color(t.surfaceRole)
	FillRect(buf, ox, oy, r, cell.BlankCell(bg))

	if t.Pitch() == 1 {
		defer roundRows(buf, Rect{X: ox + r.X, Y: oy + r.Y, W: r.W, H: r.H}, nil, bg, t.tokens)
	}
	start := t.scroll.Offset()
	pitch := t.Pitch()
	visH := r.H / pitch
	n := t.count()
	end := min(n, start+visH)
	t.painted = treeViewport{start, end, pitch}
	for i := start; i < end; i++ {
		rowY := (i-start)*pitch + pitch/2
		cursor := ctx.Focused && (i == t.sel.Index() || (t.useRows && t.rows[i].Cursor))
		hovered := i == t.hoverIdx || (t.useRows && t.rows[i].Hovered)
		if t.useRows {
			t.paintTreeRow(buf, ox+r.X, oy+r.Y+rowY, r.W, t.rows[i], cursor, hovered)
			continue
		}
		item := t.items[i]
		st := TreeRowState{
			Cursor:  cursor,
			Hovered: hovered,
		}
		if t.painter != nil {
			t.painter(buf, ox+r.X, oy+r.Y, rowY, r.W, item, st, t.tokens)
			continue
		}
		t.paintDefaultRow(buf, ox+r.X, oy+r.Y+rowY, r.W, item, st)
	}
}

func (t *Tree) paintTreeRow(buf *surface.CellBuffer, x, y, width int, row TreeRow, cursor, hovered bool) {
	bg := t.color(t.surfaceRole)
	fg := t.color(ColorFg)
	muted := t.color(ColorMuted)
	attr := cell.Attrs(0)
	if cursor || row.Selected {
		if t.tokens != nil {
			bg = t.tokens.TreeCursorBg()
			fg = t.tokens.TreeCursorFg()
		} else {
			bg = t.color(ColorSelection)
		}
		attr = cell.AttrBold
	} else if hovered {
		if t.tokens != nil {
			bg = t.tokens.TreeHoverBg()
		} else {
			bg = t.color(ColorHover)
		}
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	cx, remain := x, width
	indent := min(row.Depth*2, remain)
	if indent > 0 {
		buf.WriteString(cx, y, stringsRepeat(" ", indent), muted, bg, 0)
		cx += indent
		remain -= indent
	}
	if row.IsDir && remain > DisclosureMarkWidth {
		mark := DisclosureMark{W: DisclosureMarkWidth, H: 1, Expanded: row.Expanded, Loading: row.Loading}
		mark.Paint(buf, cx, y, t.tokens, muted, bg, StateDefault)
		cx += DisclosureMarkWidth
		remain -= DisclosureMarkWidth
	}
	if row.Icon != "" && remain > 2 {
		iconFG := row.IconFG
		if iconFG.IsDefault() {
			iconFG = muted
		}
		icon := row.Icon + " "
		buf.WriteString(cx, y, rendering.TruncateLine(icon, remain), iconFG, bg, 0)
		iw := rendering.VisibleWidth(icon)
		cx += iw
		remain -= iw
	}
	errors := DiagnosticCount(insight.DiagError, row.DiagErrors, t.tokens.NerdFont())
	warnings := DiagnosticCount(insight.DiagWarning, row.DiagWarnings, t.tokens.NerdFont())
	diagW := 0
	for _, badge := range [...]string{errors, warnings} {
		if badge != "" {
			diagW += rendering.VisibleWidth(badge) + 1
		}
	}
	gitW := 0
	if row.GitGlyph != "" {
		gitW = rendering.VisibleWidth(row.GitGlyph) + 1
	}
	labelBudget := max(remain-diagW-gitW, 1)
	label := rendering.TruncateVisual(row.Label, labelBudget, "…")
	buf.WriteString(cx, y, label, fg, bg, attr)
	cx += rendering.VisibleWidth(label)
	remain = x + width - cx
	if row.GitGlyph != "" && remain > 0 {
		gfg := row.GitFG
		if gfg.IsDefault() {
			gfg = muted
		}
		buf.WriteString(cx, y, " "+row.GitGlyph, gfg, bg, 0)
		cx += 1 + rendering.VisibleWidth(row.GitGlyph)
		remain = x + width - cx
	}
	if errors != "" && remain > rendering.VisibleWidth(errors) {
		s := errors
		errC := t.color(ColorError)
		if t.tokens != nil {
			errC = t.tokens.TreeDiagError()
		}
		buf.WriteString(cx, y, " "+s, errC, bg, 0)
		cx += 1 + rendering.VisibleWidth(s)
		remain = x + width - cx
	}
	if warnings != "" && remain > rendering.VisibleWidth(warnings) {
		s := warnings
		warnC := t.color(ColorWarning)
		if t.tokens != nil {
			warnC = t.tokens.TreeDiagWarning()
		}
		buf.WriteString(cx, y, " "+s, warnC, bg, 0)
	}
}

func (t *Tree) paintDefaultRow(buf *surface.CellBuffer, x, y, width int, item TreeItem, st TreeRowState) {
	bg := t.color(t.surfaceRole)
	fg := t.color(ColorFg)
	muted := t.color(ColorMuted)
	attr := cell.Attrs(0)
	if st.Cursor {
		bg = t.color(ColorSelection)
		attr = cell.AttrBold
	} else if st.Hovered {
		bg = t.color(ColorHover)
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	indent := min(item.Depth*2, width)
	if indent > 0 {
		buf.WriteString(x, y, stringsRepeat(" ", indent), muted, bg, 0)
	}
	label := rendering.TruncateVisual(item.Label, max(1, width-indent), "…")
	buf.WriteString(x+indent, y, label, fg, bg, attr)
}

func (t *Tree) Handle(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventKey:
		if t.count() == 0 {
			return EventResult{}
		}
		switch {
		case evt.Key.Code == tea.KeyUp || evt.Key.String() == "k":
			t.selectionCleared = false
			t.sel.MoveUp()
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Action: &Action{ID: "tree.select", Payload: t.ActiveID()}, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyDown || evt.Key.String() == "j":
			t.selectionCleared = false
			t.sel.MoveDown()
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Action: &Action{ID: "tree.select", Payload: t.ActiveID()}, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyEnter:
			return EventResult{Handled: true, Action: &Action{ID: t.activate, Payload: t.ActiveID()}, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyPgUp:
			t.selectionCleared = false
			t.sel.PageUp(t.scroll.Viewport())
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyPgDown:
			t.selectionCleared = false
			t.sel.PageDown(t.scroll.Viewport())
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyHome:
			t.selectionCleared = false
			t.sel.Home()
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case evt.Key.Code == tea.KeyEnd:
			t.selectionCleared = false
			t.sel.End()
			t.scroll.EnsureVisible(t.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
	case EventMouseWheel:
		t.scroll.ScrollBy(t.wheel.Items(evt, t.Pitch()))
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseMotion:
		t.TrackRow(ctx, 0)
		idx := t.RowAt(ctx.LocalY)
		if idx != t.hoverIdx {
			t.hoverIdx = idx
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: true}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		idx := t.PressRow(ctx, evt.MouseClick, 0)
		if idx < 0 {
			return EventResult{Handled: true}
		}
		t.sel.SetIndex(idx)
		t.selectionCleared = false
		t.scroll.EnsureVisible(idx)
		return EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateFocus}
	case EventMouseRelease:
		if evt.MouseRelease.Button != tea.MouseLeft {
			return EventResult{}
		}
		idx, _ := t.ReleaseRow(ctx, 0)
		if idx < 0 {
			return EventResult{Handled: true}
		}
		t.sel.SetIndex(idx)
		return EventResult{Handled: true, Action: &Action{ID: t.activate, Payload: t.ActiveID()}, Invalidate: InvalidateFocus | InvalidatePaint}
	}
	return EventResult{}
}

// RowAnchor is the row of the selection.
func (t *Tree) RowAnchor() (Rect, bool) {
	for row := range t.Bounds().H {
		if index := t.RowAt(row); index >= 0 && index == t.sel.Index() {
			return Rect{X: 2, Y: row, W: 1, H: 1}, true
		}
	}
	return Rect{}, false
}

type treeViewport struct{ first, end, pitch int }

// RowAt resolves only complete items in the presented frame. PaintAhead works
// on a copy, so preparing future rows cannot move the pointer target.
func (t *Tree) RowAt(y int) int {
	v := t.painted
	if v.pitch == 0 { // initial layout before the first frame
		v.pitch = t.Pitch()
		v.first = t.scroll.Offset()
		v.end = v.first + t.Bounds().H/v.pitch
	}
	if y < 0 {
		return -1
	}
	i := v.first + y/v.pitch
	if i >= v.end || i >= t.count() {
		return -1
	}
	return i
}

type treePointer struct {
	path       string
	generation uint64
	click      tea.MouseClickMsg
}

// PressRow remembers the path, not the position of a mutable list item.
func (t *Tree) PressRow(ctx EventContext, click tea.MouseClickMsg, generation uint64) int {
	t.CancelPointerCapture()
	i := t.RowAt(ctx.LocalY)
	if i < 0 || ctx.LocalX < 0 || ctx.LocalX >= t.Bounds().W || click.Button != tea.MouseLeft {
		return -1
	}
	t.press = treePointer{t.rowID(i), generation, click}
	return i
}

// TrackRow disarms a click that left the path or crossed a refresh.
func (t *Tree) TrackRow(ctx EventContext, generation uint64) int {
	i := t.RowAt(ctx.LocalY)
	if t.press.path == "" || t.press.generation != generation || ctx.LocalX < 0 || ctx.LocalX >= t.Bounds().W || t.rowID(i) != t.press.path {
		t.CancelPointerCapture()
		return -1
	}
	return i
}

// ReleaseRow returns the original modifiers only for a matching release.
func (t *Tree) ReleaseRow(ctx EventContext, generation uint64) (int, tea.MouseClickMsg) {
	defer t.CancelPointerCapture()
	return t.TrackRow(ctx, generation), t.press.click
}

// CancelPointerCapture ends the press without activating a row.
func (t *Tree) CancelPointerCapture() { t.press = treePointer{} }

func (t *Tree) color(role SemanticColor) cell.Color {
	if t.tokens == nil {
		return cell.NoColor
	}
	return t.tokens.Color(role)
}

func (t *Tree) Semantics() Semantics {
	return Semantics{Role: RoleTree, Label: "File tree", Value: t.ActiveID(), Selected: t.sel.Index() >= 0}
}

func stringsRepeat(s string, n int) string {
	if n <= 0 {
		return ""
	}
	out := make([]byte, 0, len(s)*n)
	for range n {
		out = append(out, s...)
	}
	return string(out)
}
