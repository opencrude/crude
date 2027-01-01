package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ListItem is a row in a List.
type ListItem struct {
	ID          string
	Label       string
	LabelSuffix string // optional quiet continuation on the same row in resource lists
	Detail      string
	DetailTone  SemanticColor // optional ink of a detail that is a state
	Busy        bool          // the detail is the mark of running work and turns
	model       *modelChoice
	Subtitle    string // optional secondary text below the label in resource lists
	SearchText  string // optional unabridged search text, never painted
	SearchName  string // another name of the row, found by its letters as the label is
	Tooltip     string // optional full resource label or detail for hover
	Trailing    RowBadges
	Icon        string
	IconMark    string        // a small mark in the gap after the icon, for where the row comes from
	FilePath    string        // typed file identity for the default row's file icon
	IconTone    SemanticColor // optional icon color in touch rows and feature-owned row painters
	Disabled    bool          // not activatable; skipped by keyboard nav
	Header      bool          // section label; not selectable
	Separator   bool          // divider row; not selectable
	RuleAbove   bool          // the first touch row of a new group: a hairline stands on its top edge
	Spacer      bool          // empty gap row; not selectable
	Command     bool          // button-like row: activates on a single click, not a double
	Active      bool          // resource currently open; independent of the browsing cursor
	Depth       int           // optional hierarchy depth for feature-specific row painters
	TreeLast    bool          // final sibling at Depth (feature-specific tree connector)
	Foldable    bool          // row owns a subtree the owner can hide (feature-specific row painters)
	Folded      bool          // the owned subtree is currently hidden
	Prose       bool          // text is prose: the subtitle keeps its start; search matches words
	Payload     any           // optional feature data (e.g. menu section/item index)

	RegularLabel  bool   // Keep a touch label at normal weight even above a detail.
	CompactDetail string // Short detail to preserve when both columns do not fit.
}

// RowBadges are a small group of whole, non-interactive badges. Their order is
// also their priority: narrow rows omit badges that cannot fit rather than
// clipping an icon or its count.
type RowBadges [3]string

func (badges RowBadges) Fit(width int) (string, int) {
	if width <= 0 {
		return "", 0
	}
	var parts [len(badges)]string
	w, count := 0, 0
	for _, badge := range badges {
		if badge == "" {
			continue
		}
		delta := rendering.VisibleWidth(badge)
		if count > 0 {
			delta++
		}
		if w+delta <= width {
			parts[count], count, w = badge, count+1, w+delta
		}
	}
	return strings.Join(parts[:count], " "), w
}

// Selectable reports whether the item can receive cursor/activation.
func (it ListItem) Selectable() bool {
	return !it.Disabled && !it.Header && !it.Separator && !it.Spacer
}

// ListRowPainter paints one row after the list has resolved and filled its state background.
type ListRowPainter func(buf *surface.CellBuffer, x, y, width int, item ListItem, state ControlState, ctx PaintContext, tokens *TokenSet)

// List is a uniform-height selectable list with shared Selection + Scroll models.
type List struct {
	Base
	wheel            WheelRest
	modelLayout      modelLayout
	compact          bool
	items            []ListItem
	marks            RowMarks
	context          string
	sel              *SelectionModel
	scroll           *ScrollModel
	pinnedBottomRows int // trailing items stay visible when the viewport can fit them
	// rowStride is the lines each item takes (SetRowStride); 0 means 1, or
	// touch rows for a finger.
	rowStride int
	// touch gives a finger native rows (LayoutContext.Touch): one touch
	// target per item with the label centred and the detail below it.
	touch            bool
	touchFlush       bool // the list already stands on the phone margins
	withDetail       bool
	inlineDetail     bool
	tokens           *TokenSet
	activate         string // action ID on Enter/click
	hoverIdx         int
	keyed            bool // a key moved the cursor last, so a touch list shows it
	followPointer    bool
	activateOnClick  bool
	itemsPublication uint64
	noTextSelection  bool
	rowPainter       ListRowPainter
	regularWeight    bool
	headerInset      int  // where context menu section titles start
	reveal           bool // the selection came before the list had a size
	revealed         int  // the offset that brought it in sight
	flatRows         bool
	flushRows        bool
	bleed            int // columns of a filled row in the margin beside the list
	// centredRows paints each label on the middle line of its stride, so
	// a touch row's press area is centred on its label (a phone sheet).
	centredRows     bool
	markStyle       RowMarkStyle
	markable        int
	defaultBgRole   SemanticColor
	defaultBgSet    bool
	inset           int          // SetInset
	leads           bool         // the keys act on the selected row while a query has the focus
	idleCursor      ControlState // SetIdleCursor
	idleCursorSet   bool
	contentWidth    int
	widthGeneration uint64
	metricVersion   uint64
	measured        bool
	detailColumn    bool
	details         detailColumns
	detailProfile   uint64
}

// NewList creates a list (clamp navigation, not wrap).
func NewList(id ComponentID, tokens *TokenSet) *List {
	return &List{
		Base:     NewBase(id),
		sel:      NewSelectionModel(false),
		scroll:   NewScrollModel(),
		tokens:   tokens,
		activate: "list.activate",
		hoverIdx: -1,
	}
}

// SetWrap enables wrap-around navigation (menus) vs clamp (lists).
func (l *List) SetWrap(wrap bool) {
	if l.sel != nil {
		l.sel.SetWrap(wrap)
	}
}

// SetFollowPointer makes the selection follow the pointer, as in a menu: the
// row under the mouse is the row Enter opens. Popup choice lists use it so
// they behave like every context menu.
func (l *List) SetFollowPointer(follow bool) { l.followPointer = follow }

// SetActivateOnClick enables immediate single-click activation for action menus
// and choice controls. Detail lists leave this false so a first click selects
// and focuses, and a later click on the already-focused selection activates.
func (l *List) SetActivateOnClick(activate bool) { l.activateOnClick = activate }

// SetTokens updates theme tokens.
func (l *List) SetTokens(ts *TokenSet) { l.tokens, l.measured = ts, false }

// SetDefaultRowBackground overrides the background role for rows in the
// default/disabled states (and for empty cells, headers, and separators).
// Interactive states (focused/selected/hovered) keep their token colors.
// Used to give an open select dropdown a raised panel look distinct from the
// surrounding form surface.
func (l *List) SetDefaultRowBackground(role SemanticColor) {
	l.defaultBgRole = role
	l.defaultBgSet = true
}

// SetSelectionMarker is retained for callers. Lists never paint a prompt
// glyph; selection is background + bold only.
func (l *List) SetSelectionMarker(_ bool) {}

// SetItems replaces items and selects the first selectable row if needed.
func (l *List) SetItems(items []ListItem) {
	l.replaceItems(items)
	if n := l.firstSelectable(); n >= 0 {
		l.sel.SetIndex(n)
	} else {
		l.sel.ClearSelection()
	}
	l.ensureVisible(l.sel.Index())
}

// SetItemsStable replaces items while preserving the user's view: the
// previously selected item stays selected (matched by ID) and the viewport
// offset is re-anchored instead of snapping back toward the first row. Use
// this for live resyncs of an effectively unchanged collection (spinner
// ticks, status refreshes) where SetItems' reset-to-first-row behavior
// clobbers the reader's scroll position several times per second. When the
// previous selection no longer exists (filtering, removal), behavior falls
// back to SetItems semantics.
func (l *List) SetItemsStable(items []ListItem) {
	prevID := ""
	if cur, ok := l.Selected(); ok && cur.Selectable() {
		prevID = cur.ID
	}
	prevOffset := l.scroll.Offset()

	l.replaceItems(items)

	if prevID != "" {
		for i := range l.items {
			if l.items[i].ID == prevID && l.items[i].Selectable() {
				l.sel.SetIndex(i)
				l.scroll.ScrollTo(prevOffset)
				return
			}
		}
	}
	if n := l.firstSelectable(); n >= 0 {
		l.sel.SetIndex(n)
	} else {
		l.sel.ClearSelection()
	}
	l.ensureVisible(l.sel.Index())
}

// AppendItems adds rows without searching the retained list or moving the view.
// The caller replaces any empty-state rows before appending.
func (l *List) AppendItems(items []ListItem) {
	if len(items) == 0 {
		return
	}
	if len(l.items) == 0 {
		l.SetItems(items)
		return
	}
	l.replaceItems(append(l.items, items...))
}

// replaceItems updates the contents without changing a caller's viewport.
// A list with fixed rows fits them in its next layout.
func (l *List) replaceItems(items []ListItem) {
	l.measured, l.details = false, detailColumns{}
	l.itemsPublication++
	l.items = items
	l.withDetail = false
	for _, item := range items {
		if item.Detail != "" && !item.Header {
			l.withDetail = true
			break
		}
	}
	l.markable = -1
	l.marks.Retain(len(items), l.rowID)
	l.sel.SetCount(len(items))
	if l.pinnedBottomRows > 0 {
		l.syncScrollGeometry()
	} else {
		l.scroll.SetContent(len(items))
	}
}

// firstSelectable returns the first selectable index, or -1.
func (l *List) firstSelectable() int {
	for i, it := range l.items {
		if it.Selectable() {
			return i
		}
	}
	return -1
}

// moveToSelectable steps from idx in dir (+1/-1) to the next selectable row.
func (l *List) moveToSelectable(from, dir int) int {
	if len(l.items) == 0 || dir == 0 {
		return -1
	}
	n := len(l.items)
	wrap := l.sel != nil && l.sel.wrap
	i := from
	for range n {
		i += dir
		if i < 0 {
			if !wrap {
				// clamp: walk forward from 0
				for j := range n {
					if l.items[j].Selectable() {
						return j
					}
				}
				return -1
			}
			i = n - 1
		} else if i >= n {
			if !wrap {
				for j := n - 1; j >= 0; j-- {
					if l.items[j].Selectable() {
						return j
					}
				}
				return -1
			}
			i = 0
		}
		if l.items[i].Selectable() {
			return i
		}
	}
	return -1
}

// SelectIndex selects idx if selectable.
func (l *List) SelectIndex(idx int) bool {
	if idx < 0 || idx >= len(l.items) || !l.items[idx].Selectable() {
		return false
	}
	l.sel.SetIndex(idx)
	l.ensureVisible(idx)
	l.reveal, l.revealed = l.Bounds().Empty(), l.scroll.Offset()
	return true
}

// Items returns the items.
func (l *List) Items() []ListItem { return l.items }

// SetRowBadges changes only a row's presentation. It does not retarget
// activation, pointer hover, selection, or the scroll window.
func (l *List) SetRowBadges(index int, badges RowBadges) bool {
	if index < 0 || index >= len(l.items) || l.items[index].Trailing == badges {
		return false
	}
	l.items[index].Trailing = badges
	l.measured, l.details = false, detailColumns{}
	return true
}

// SelectedIndex returns the selection index.
func (l *List) SelectedIndex() int { return l.sel.Index() }

// Selected returns the selected item and ok.
func (l *List) Selected() (ListItem, bool) {
	i := l.sel.Index()
	if i < 0 || i >= len(l.items) {
		return ListItem{}, false
	}
	return l.items[i], true
}

// HoveredID is the ID of the row under the pointer, or empty.
func (l *List) HoveredID() string {
	if l.hoverIdx < 0 || l.hoverIdx >= len(l.items) {
		return ""
	}
	return l.items[l.hoverIdx].ID
}

// SetActivateAction sets the action ID for activation.
func (l *List) SetActivateAction(id string) { l.activate = id }

// SetMarkStyle sets how the collection displays an explicit selection.
func (l *List) SetMarkStyle(style RowMarkStyle) { l.markStyle = style }

// SetFlatRows keeps selection ink on the default surface for custom row painters.
func (l *List) SetFlatRows(flat bool) { l.flatRows = flat }

// SetRegularWeight uses the row background alone to indicate selection.
func (l *List) SetRegularWeight(regular bool) { l.regularWeight = regular }

// SetInlineTouchDetail keeps a wide, short list at one touch target per
// item. Its secondary text shares the label row instead of a line below it.
func (l *List) SetInlineTouchDetail(on bool) { l.inlineDetail = on }

// SetDetailColumn starts every detail in one column after the labels instead of
// at the right edge, for a list where each detail explains its label.
func (l *List) SetDetailColumn(on bool) { l.detailColumn = on }

// The longest label and the longest description can be on different rows.
// Measure them separately for both the popup and the list it contains.
type detailColumns struct {
	label, detail int
	// compact: a row has a short detail, which says more than a cut one.
	compact bool
}

func (c *detailColumns) include(label, detail string) {
	c.label = max(c.label, rendering.VisibleWidth(label))
	c.detail = max(c.detail, rendering.VisibleWidth(detail))
}

func (c detailColumns) width() int {
	if c.detail == 0 {
		return 0
	}
	return c.label + TableMinGap + c.detail
}

func (l *List) detailStart(width int) int {
	if !l.detailColumn || !l.withDetail {
		return 0
	}
	if profile := rendering.WidthProfileGeneration(); l.details.detail == 0 || profile != l.detailProfile {
		l.details, l.detailProfile = detailColumns{}, profile
		for i := range l.items {
			if item := &l.items[i]; item.Detail != "" && !item.Header {
				l.details.include(item.Label, item.Detail)
				l.details.compact = l.details.compact || item.CompactDetail != ""
			}
		}
	}
	start := l.details.label + TableMinGap
	if l.details.width() <= width {
		return min(start+TableMinGap, width-l.details.detail)
	}
	if l.details.compact {
		return 0 // each row then fits its own two texts
	}
	// Only split the space when both columns cannot fit at full width.
	return min(start, width/2)
}

// SetFlushRows aligns item labels with the list edge instead of indenting
// them below a form section title.
func (l *List) SetFlushRows(flush bool) {
	if l.flushRows != flush {
		l.flushRows, l.measured = flush, false
	}
}

// touchRowStride is the lines a list row takes for a finger: about 30 CSS
// pixels in the browser, twice the mouse row.
const touchRowStride = 2

// SetRowStride gives each item rows lines. The label paints on the first
// line and the row's background, selection and press area cover them all,
// so a finger gets a taller target. Scrolling still moves by items.
func (l *List) SetRowStride(rows int) {
	if rows = max(1, rows); rows != l.stride() {
		l.rowStride, l.measured = rows, false
	}
}

// ClearRowStride gives the rows their own height again: one line, or a touch
// target for a finger.
func (l *List) ClearRowStride() {
	if l.rowStride != 0 {
		l.rowStride, l.measured = 0, false
	}
}

// stride is the lines each item takes. Without an explicit stride a finger
// gets one touch target per item: three lines, or four when items carry a
// detail line.
func (l *List) stride() int {
	switch {
	case l.rowStride > 0:
		return l.rowStride
	case l.touchRows() && l.withDetail && !l.inlineDetail:
		return PhoneNotedRows
	case l.touchRows():
		return PhoneTargetRows
	}
	return 1
}

// touchRows reports native touch rows: a finger and no explicit stride.
func (l *List) touchRows() bool { return l.touch && l.rowStride == 0 }

// lineOf is the line of its item that a viewport row shows.
func (l *List) lineOf(row int) int {
	stride := l.stride()
	if viewport := l.scroll.Viewport() * stride; row >= viewport {
		return (row - viewport) % stride
	}
	return row % stride
}

func (l *List) paintGroupRules(buf *surface.CellBuffer, x, y int) {
	if l.tokens == nil {
		return
	}
	r := l.Bounds()
	for row := 1; row < r.H; row++ {
		if i := l.indexAtRow(row); i < 0 || i >= len(l.items) || !l.items[i].RuleAbove || l.lineOf(row) != 0 {
			continue
		}
		for col := range r.W {
			buf.WriteString(x+col, y+row, ruleTop, l.tokens.Color(ColorPopupDivider), buf.Get(x+col, y+row).BG, 0)
		}
	}
}

// SetRowPainter replaces the default label/detail painter for selectable rows.
func (l *List) SetRowPainter(fn ListRowPainter) { l.rowPainter = fn }

// rowBg resolves the background for non-interactive rows, honoring the
// SetDefaultRowBackground override when configured.
func (l *List) rowBg() cell.Color {
	if l.tokens == nil {
		return cell.NoColor
	}
	if l.defaultBgSet {
		return l.tokens.Color(l.defaultBgRole)
	}
	return l.tokens.Color(ColorPopupBg)
}

// SetInset keeps cols columns free on both sides of the rows' text. The fill of
// a row and the separators still use the whole width: a window's list reaches
// from edge to edge (WindowFrame.SetFlush). Touch rows have their own margins.
func (l *List) SetInset(cols int) {
	if l.inset != cols {
		l.inset, l.measured = cols, false
	}
}

// rowWidth is the width of the text of a row. The text of a docked list keeps
// one column free before the scrollbar that stands beside it.
func (l *List) rowWidth() int {
	width := l.Bounds().W - 2*l.inset
	if l.besideScrollbar() {
		width--
	}
	return max(0, width)
}

// besideScrollbar reports a docked list that scrolls.
func (l *List) besideScrollbar() bool {
	return l.bleed > 0 && l.scroll.Content() > l.scroll.Viewport()
}

// fillRow is the place of the fill of a row: with its round ends it takes the
// margin of the panel at each side, or ends before the scrollbar.
func (l *List) fillRow(x, y int) Rect {
	r := Rect{X: x - l.bleed, Y: y, W: l.Bounds().W + 2*l.bleed, H: 1}
	if l.besideScrollbar() {
		r.W -= l.bleed
	}
	return r
}

// SetIdleCursor sets how the row of the cursor looks while another control has
// the keys. It is StateSelected at first: the list shows where it was left.
func (l *List) SetIdleCursor(state ControlState) { l.idleCursor, l.idleCursorSet = state, true }

// separatorRows are the viewport rows that show a separator.
func (l *List) separatorRows() []int {
	var rows []int
	for row := range l.Bounds().H {
		if i := l.indexAtRow(row); i >= 0 && i < len(l.items) && l.items[i].Separator && !l.continuesRow(row) {
			rows = append(rows, row)
		}
	}
	return rows
}

// iconGap is the space between an icon and its label. A Nerd Font draws an icon
// wider than its column, so the label starts one column later.
func iconGap(tokens *TokenSet) string {
	if tokens.NerdFont() {
		return "  "
	}
	return " "
}

func (l *List) itemIndent() int {
	if l.flushRows {
		return 0
	}
	if l.tokens == nil {
		return 1
	}
	return max(0, l.tokens.FormIndent())
}

// Selection returns the selection model.
func (l *List) Selection() *SelectionModel { return l.sel }

// Scroll returns the scroll model.
func (l *List) Scroll() *ScrollModel { return l.scroll }

// ClearHover forgets the row under the pointer, for an owner that paints the
// list after the pointer left it.
func (l *List) ClearHover() { l.hoverIdx = -1 }

// ItemAtRow returns the painted item at a local viewport row without moving selection.
func (l *List) ItemAtRow(row int) (ListItem, bool) {
	index := l.indexAtRow(row)
	if index < 0 || index >= len(l.items) {
		return ListItem{}, false
	}
	return l.items[index], true
}

func (l *List) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

// ContentSize is an opt-in intrinsic size for compact pickers. Ordinary lists
// still fill their parent through Measure. Width is derived once per item/theme
// change, not once per frame; Selection and Scroll remain the only row owners.
func (l *List) ContentSize(cs Constraints, maxRows int) Size {
	generation := rendering.WidthProfileGeneration()
	var metricVersion uint64
	if l.tokens != nil {
		metricVersion = l.tokens.MetricVersion
	}
	if !l.measured || l.widthGeneration != generation || l.metricVersion != metricVersion {
		l.contentWidth = 0
		for _, item := range l.items {
			width := rendering.VisibleWidth(item.Label)
			if item.Header {
				width += l.headerInset
			} else {
				width += l.itemIndent()
			}
			if item.Icon != "" {
				width += rendering.VisibleWidth(item.Icon + iconGap(l.tokens))
			} else {
				width += l.tokens.FileIconWidth(item.FilePath)
			}
			if item.Detail != "" {
				width += TableMinGap + rendering.VisibleWidth(item.Detail)
			}
			l.contentWidth = max(l.contentWidth, width)
		}
		l.contentWidth += 2 * l.inset
		l.measured, l.widthGeneration = true, generation
		l.metricVersion = metricVersion
	}
	stride := l.stride()
	height := min(min(len(l.items), max(0, maxRows))*stride, max(0, cs.MaxH))
	width := l.contentWidth
	if len(l.items)*stride > height {
		width++
	}
	return cs.ClampSize(Size{W: max(32, width), H: height})
}

// Layout sets the scrollable row count and reserves room for pinned actions.
func (l *List) Layout(ctx LayoutContext, r Rect) {
	l.compact = ctx.Compact && !ctx.Touch // a finger long-presses a row for its menu
	l.touch, l.touchFlush = ctx.Touch, ctx.Phone() && ctx.DockInset > 0
	l.bleed = 0
	if l.flushRows && l.inset == 0 && !ctx.Phone() {
		l.bleed = min(tableBleed, ctx.DockInset)
	}
	l.SetBounds(r)
	if l.pinnedBottomRows > 0 {
		l.syncScrollGeometry()
	} else {
		l.scroll.SetViewport(r.H / l.stride())
		l.scroll.SetStep(l.stride())
	}
	if l.reveal = l.reveal && l.scroll.Offset() == l.revealed; l.reveal {
		l.ensureVisible(l.sel.Index())
		l.revealed = l.scroll.Offset()
	}
}

// scrollableHeight is the lines of height that scroll; pinned items keep
// the rest.
func (l *List) scrollableHeight(height int) int {
	// Keep room for a scrollable resource, not just its section label. In
	// a very short list the same rows all scroll, so no command is clipped.
	stride := l.stride()
	if l.pinnedBottomRows > 0 && height >= (l.pinnedBottomRows+2)*stride {
		return height - l.pinnedBottomRows*stride
	}
	return height
}

func (l *List) syncScrollGeometry() {
	height := l.Bounds().H
	viewport := l.scrollableHeight(height)
	stride := l.stride()
	l.scroll.SetStep(stride)
	SyncScrollModel(l.scroll, len(l.items)-(height-viewport)/stride, viewport/stride, l.scroll.Offset())
}

func (l *List) ensureVisible(index int) {
	if index < l.scroll.Content() {
		l.scroll.EnsureVisible(index)
	}
}

// RowAnchor is a component whose keys act on one of its rows. What a key opens
// belongs to that row, not to the whole list.
type RowAnchor interface {
	// RowAnchor is the place of the row inside the component, if it shows.
	RowAnchor() (Rect, bool)
}

// RowAnchor is the row of the selection.
func (l *List) RowAnchor() (Rect, bool) {
	for row := range l.Bounds().H {
		if index := l.indexAtRow(row); index >= 0 && index == l.sel.Index() {
			return Rect{X: l.itemIndent(), Y: row, W: 1, H: 1}, true
		}
	}
	return Rect{}, false
}

// indexAtRow is the single paint and hit map for both list regions.
func (l *List) indexAtRow(row int) int {
	if row < 0 || row >= l.Bounds().H {
		return -1
	}
	stride := l.stride()
	if viewport := l.scroll.Viewport() * stride; row >= viewport {
		if l.pinnedBottomRows == 0 {
			return -1
		}
		return l.scroll.Content() + (row-viewport)/stride
	}
	if index := l.scroll.Offset() + row/stride; index < l.scroll.Content() {
		return index
	}
	return -1
}

// continuesRow reports a line below the first line of its item.
func (l *List) continuesRow(row int) bool {
	if l.stride() == 1 {
		return false
	}
	return l.lineOf(row) != l.labelLine()
}

// labelLine is the line of an item's stride that carries its label: the
// first, or the middle one with centred rows. A model row keeps its own
// lines from the first.
func (l *List) labelLine() int {
	if l.centredRows && l.modelLayout.height == 0 {
		return (l.stride() - 1) / 2
	}
	return 0
}

// headingLine is the line of a heading's stride that shows it. A touch row
// puts it last, close to the rows it names.
func (l *List) headingLine() int {
	if l.touchRows() {
		return l.stride() - 1
	}
	return l.labelLine()
}

// Paint draws the rows, then the hairlines between groups of touch rows.
func (l *List) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	l.reveal = false
	r := l.Bounds()
	if r.Empty() {
		return
	}
	defer l.paintGroupRules(buf, originX+r.X, originY+r.Y)
	scroll := l.Scroll()
	if l.inset == 0 {
		scroll = nil // its bar stands beside it
	}
	rows := l.fillRow(originX+r.X, originY+r.Y)
	rows.H = r.H
	defer roundRows(buf, rows, scroll, l.rowBg(), l.tokens)
	for row := range r.H {
		idx := l.indexAtRow(row)
		y := originY + r.Y + row
		x := originX + r.X
		if idx < 0 || idx >= len(l.items) {
			// clear remaining
			if l.tokens != nil {
				FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(l.rowBg()))
			}
			continue
		}
		item := l.items[idx]
		continued := l.continuesRow(row)
		if item.Header {
			continued = l.stride() > 1 && l.lineOf(row) != l.headingLine()
		}
		if continued && (item.Spacer || item.Separator || item.Header) {
			if l.tokens != nil {
				FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(l.rowBg()))
			}
			continue
		}
		if item.Spacer {
			if l.tokens != nil {
				FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(l.rowBg()))
			}
			continue
		}
		if item.Separator {
			fg, bg := cell.NoColor, cell.NoColor
			if l.tokens != nil {
				fg = l.tokens.Color(ColorPopupDivider)
				bg = l.rowBg()
			}
			if !bg.IsDefault() {
				FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(bg))
			}
			line := strings.Repeat(string(FirstRune(l.tokens.Glyphs().BorderH, '─')), max(0, r.W))
			buf.WriteString(x, y, line, fg, bg, 0)
			continue
		}
		if item.Header {
			fg, bg := cell.NoColor, cell.NoColor
			if l.tokens != nil {
				fg = l.tokens.Color(ColorMuted)
				bg = l.rowBg()
			}
			if !bg.IsDefault() {
				FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(bg))
			}
			inset, attr := min(l.inset+l.headerInset, max(0, r.W-1)), cell.Attrs(0)
			if l.touchRows() {
				attr = cell.AttrBold // a phone section title
				inset = 1
				if l.touchFlush {
					inset = 0
				}
			}
			label := item.Label
			if l.touchRows() {
				label = strings.TrimSpace(label) // the margin of a phone is the only inset
			}
			if count := rendering.VisibleWidth(item.Detail); count > 0 && l.touchRows() {
				// A phone has the count at the end, as its other lists do.
				buf.WriteString(x+r.W-inset-count, y, item.Detail, fg, bg, 0)
			} else if count > 0 {
				label += " (" + item.Detail + ")"
			}
			buf.WriteString(x+inset, y, rendering.TruncateVisual(label, r.W-inset, "…"), fg, bg, attr)
			continue
		}
		st := StateDefault
		if item.Disabled {
			st = StateDisabled
		} else if idx == l.sel.Index() {
			switch {
			case ctx.Focused || l.leads:
				st = StateFocused
			case l.idleCursorSet:
				if st = l.idleCursor; st == StateDefault && idx == l.hoverIdx {
					st = StateHovered // a cursor that does not show is a row as any other
				}
			default:
				st = StateSelected
			}
		} else if l.marks.Has(item.ID) {
			st = StateSelected
		} else if idx == l.hoverIdx {
			st = StateHovered
		}
		if l.touchRows() {
			l.paintTouchLine(buf, x, y, r.W, l.lineOf(row), item, st)
			continue
		}
		if l.touch && !l.keyed && st != StateDisabled && !l.marks.Has(item.ID) {
			st = StateDefault // a finger has no cursor to show
		}
		fg, bg := cell.NoColor, cell.NoColor
		muted := cell.NoColor
		if l.tokens != nil {
			fg, bg = l.tokens.ListRowColors(st)
			if l.flatRows && !l.marks.Has(item.ID) || st == StateDefault || st == StateDisabled {
				bg = l.rowBg()
			}
			if l.flatRows && l.marks.Has(item.ID) {
				bg = l.tokens.Color(ColorSelection)
			}
			fg, muted = l.tokens.MenuInk(st, fg)
		}
		if !bg.IsDefault() {
			FillRect(buf, 0, 0, l.fillRow(x, y), cell.BlankCell(bg))
		}
		if continued {
			if item.model != nil {
				l.modelLayout.paint(buf, x+l.inset+l.itemIndent()+l.modelLayout.inset, y, row%l.stride(), item.model, item.Label, fg, muted, bg, 0)
			}
			continue
		}
		x += l.inset
		rowW := l.rowWidth()
		width := l.RowContentWidth(rowW)
		if width != rowW && l.rowID(idx) != "" {
			g := l.RowGutters(rowW)
			g.Paint(buf, l.tokens, x, y, rowW, l.marks.Has(item.ID), idx == menuRow(ctx, l.sel.Index(), l.hoverIdx), bg)
			x += g.Left
		} else {
			width = rowW
		}
		if l.rowPainter != nil {
			l.rowPainter(buf, x, y, width, item, st, ctx, l.tokens)
			continue
		}
		// Only form subsections indent. A docked list can align with its header.
		prefix := strings.Repeat(" ", l.itemIndent())
		if item.Icon != "" {
			prefix += item.Icon + iconGap(l.tokens)
		}
		attr := cell.Attrs(0)
		if !l.regularWeight && idx == l.sel.Index() && item.Selectable() {
			attr = cell.AttrBold
		}
		if prefix != "" {
			buf.WriteString(x, y, prefix, fg, bg, 0)
		}
		prefixW := rendering.VisibleWidth(prefix)
		if item.Icon == "" && item.FilePath != "" {
			ink := cell.NoColor
			if st == StateFocused || st == StateDisabled {
				ink = fg
			}
			prefixW += l.tokens.PaintFileIcon(buf, x+prefixW, y, width-prefixW, item.FilePath, ink, bg)
		}
		available := width - prefixW
		const minLabel = 5
		if badges, badgeW := item.Trailing.Fit(available - minLabel - TableMinGap); badgeW > 0 {
			buf.WriteString(x+width-badgeW, y, badges, muted, bg, 0)
			available -= badgeW + TableMinGap
		}
		if item.model != nil {
			if l.touch {
				attr = 0
				if item.Active {
					fg, attr = l.tokens.ResourceLabel(fg, false)
				}
			}
			l.modelLayout.paint(buf, x+prefixW, y, 0, item.model, item.Label, fg, muted, bg, attr)
		} else {
			if start := l.detailStart(available); item.Detail != "" && start > TableMinGap {
				buf.WriteString(x+prefixW, y, rendering.TruncateVisual(item.Label, start-TableMinGap, "…"), fg, bg, attr)
				buf.WriteString(x+prefixW+start, y, rendering.TruncateVisual(item.Detail, available-start, "…"), muted, bg, 0)
				continue
			}
			label, detail := item.menuText(available)
			paintMenuDetail(buf, x+prefixW, y, available, label, detail, fg, muted, bg, attr)
		}
	}
}

// A short fact such as an address is ambiguous if clipped. Prefer the
// compact fact and keep both ends of a long name to distinguish similar rows.
func (it *ListItem) menuText(width int) (string, string) {
	if it.CompactDetail == "" || rendering.VisibleWidth(it.Label)+TableMinGap+rendering.VisibleWidth(it.Detail) <= width {
		return it.Label, it.Detail
	}
	room := width - TableMinGap - rendering.VisibleWidth(it.CompactDetail)
	if room < 5 {
		return it.Label, it.Detail
	}
	return rendering.TruncateMiddleVisual(it.Label, room, "…"), it.CompactDetail
}

// paintTouchLine paints one line of a touch row. The item is one touch
// target: a rounded fill when marked, its label centred on the second line
// and its detail, muted, on the third. A finger has no focus ring, so the
// keyboard selection is not painted; marks still are.
func (l *List) paintTouchLine(buf *surface.CellBuffer, x, y, w, line int, item ListItem, st ControlState) {
	if l.tokens == nil {
		return
	}
	behind := l.rowBg()
	bg := behind
	if st == StateSelected && l.marks.Has(item.ID) {
		bg = l.tokens.Color(ColorSelection)
	}
	stride := l.stride()
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(behind))
	if bg != behind {
		PaintRoundedRow(buf, x, y, w, line, stride, bg, behind, l.tokens)
	}
	fg, muted := l.tokens.Color(ColorFg), l.tokens.Color(ColorMuted)
	if st == StateDisabled {
		fg = muted
	}
	textX, textW := x+1, max(0, w-2)
	if l.touchFlush {
		textX, textW = x, w
	}
	icon, ink := item.Icon, muted
	if icon == "" && item.FilePath != "" {
		icon, ink = l.tokens.FileIcon(item.FilePath)
	} else if item.IconTone != ColorFg {
		ink = l.tokens.Color(item.IconTone)
	}
	prefixW := 0
	if icon != "" {
		prefixW = max(LargeIconCols, rendering.VisibleWidth(icon)) + 2 // the phone label column
	}
	explained := item.Detail != "" && stride > PhoneTargetRows
	switch line {
	case 1:
		if icon != "" {
			PaintIcon(buf, textX, y, icon, ink, bg, true, explained)
		}
		available := textW - prefixW
		if badges, badgeW := item.Trailing.Fit(available - 5 - TableMinGap); badgeW > 0 {
			buf.WriteString(textX+textW-badgeW, y, badges, muted, bg, 0)
			available -= badgeW + TableMinGap
		}
		if l.inlineDetail && item.Detail != "" && available > 2*TableMinGap {
			detail := rendering.TruncateVisual(item.Detail, available/2, "…")
			available -= rendering.VisibleWidth(detail)
			buf.WriteString(textX+prefixW+available, y, detail, muted, bg, 0)
			available -= TableMinGap
		}
		attr := cell.Attrs(0)
		if item.Detail != "" && !item.RegularLabel {
			attr = cell.AttrBold
		}
		if item.Active {
			fg, attr = l.tokens.ResourceLabel(fg, false)
		}
		buf.WriteString(textX+prefixW, y, rendering.TruncateVisual(item.Label, max(0, available), "…"), fg, bg, attr)
		if explained {
			l.tokens.OffsetLine(buf, textX+prefixW, y, textX+textW, LeadTitle)
		}
	case 2:
		if explained {
			detail := item.Detail
			if item.CompactDetail != "" && rendering.VisibleWidth(detail) > textW-prefixW {
				detail = item.CompactDetail
			}
			buf.WriteString(textX+prefixW, y, rendering.TruncateVisual(detail, max(0, textW-prefixW), "…"), muted, bg, 0)
			l.tokens.OffsetLine(buf, textX+prefixW, y, textX+textW, LeadNote)
		}
	}
}

// Handle processes the checks and the menu of a row first (SetRowActions),
// then the browsing cursor.
func (l *List) Handle(ctx EventContext, evt Event) EventResult {
	if result, ok := l.HandleGroup(ctx, evt); ok {
		return result
	}
	before := l.sel.Index()
	if evt.IsKey() {
		l.keyed = true
	} else if evt.Kind == EventMouseClick {
		l.keyed = false
	}
	result := l.handleRow(ctx, evt)
	if l.context != "" && evt.IsKey() && evt.Key.Mod.Contains(tea.ModShift) && before != l.sel.Index() {
		l.ExtendGroup(before)
		result.Invalidate |= InvalidateLayout
	}
	return result
}

// HandleGroup lets an owner that moves the cursor itself process the checks
// and the row menu first.
func (l *List) HandleGroup(ctx EventContext, evt Event) (EventResult, bool) {
	if l.context == "" {
		return EventResult{}, false
	}
	ctx.LocalX -= l.inset
	width := l.rowWidth()
	return RowGroup[ListItem]{Marks: &l.marks, Action: l.context, Width: width, Gutters: l.RowGutters(width), Index: l.sel.Index(), Rows: l.items, Key: l.rowID, At: l.indexAtRow, Select: l.SelectIndex}.Handle(ctx, evt)
}

// ExtendGroup applies Shift navigation from the row before to the cursor.
func (l *List) ExtendGroup(before int) {
	if l.context != "" {
		l.marks.Extend(len(l.items), before, l.sel.Index(), l.rowID)
	}
}

func (l *List) handleRow(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventKey:
		switch evt.Key.Code {
		case tea.KeyUp:
			next := l.moveToSelectable(l.sel.Index(), -1)
			if next >= 0 {
				l.sel.SetIndex(next)
				l.ensureVisible(next)
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyDown:
			next := l.moveToSelectable(l.sel.Index(), 1)
			if next >= 0 {
				l.sel.SetIndex(next)
				l.ensureVisible(next)
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyPgUp:
			l.sel.PageUp(l.scroll.Viewport())
			// snap to nearest selectable at or above
			if idx := l.sel.Index(); idx >= 0 && idx < len(l.items) && !l.items[idx].Selectable() {
				if n := l.moveToSelectable(idx, -1); n >= 0 {
					l.sel.SetIndex(n)
				}
			}
			l.ensureVisible(l.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyPgDown:
			l.sel.PageDown(l.scroll.Viewport())
			if idx := l.sel.Index(); idx >= 0 && idx < len(l.items) && !l.items[idx].Selectable() {
				if n := l.moveToSelectable(idx, 1); n >= 0 {
					l.sel.SetIndex(n)
				}
			}
			l.ensureVisible(l.sel.Index())
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyHome:
			if n := l.firstSelectable(); n >= 0 {
				l.sel.SetIndex(n)
				l.ensureVisible(n)
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyEnd:
			for i, v := range slices.Backward(l.items) {
				if v.Selectable() {
					l.sel.SetIndex(i)
					l.ensureVisible(i)
					break
				}
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyEnter:
			item, ok := l.Selected()
			if !ok || !item.Selectable() {
				return EventResult{Handled: true}
			}
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: l.activate, Payload: item},
				Invalidate: InvalidatePaint,
			}
		}
	case EventMouseMotion:
		idx := l.indexAtRow(ctx.LocalY)
		if idx < 0 || idx >= len(l.items) {
			if l.hoverIdx != -1 {
				l.hoverIdx = -1
			}
			return EventResult{Handled: true}
		}
		if l.followPointer && l.items[idx].Selectable() && l.sel.Index() != idx {
			l.sel.SetIndex(idx)
			l.hoverIdx = idx
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		if l.hoverIdx != idx {
			l.hoverIdx = idx
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: true}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		idx := l.indexAtRow(ctx.LocalY)
		if idx >= 0 && idx < len(l.items) {
			item := l.items[idx]
			if !item.Selectable() {
				return EventResult{Handled: true}
			}
			wasSelected := l.sel.Index() == idx
			l.sel.SetIndex(idx)
			l.ensureVisible(idx)
			if l.activateOnClick || l.followPointer || item.Command || (ctx.FocusedBeforePress && wasSelected) {
				return EventResult{
					Handled:    true,
					Action:     &Action{ID: l.activate, Payload: item},
					Invalidate: InvalidatePaint | InvalidateFocus,
				}
			}
			return EventResult{
				Handled:    true,
				Invalidate: InvalidatePaint | InvalidateFocus,
			}
		}
	case EventMouseWheel:
		l.scroll.wheelBy(l.wheel.Items(evt, l.stride()))
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	return EventResult{}
}

// SetPointerTextSelectable controls whether a drag selects painted row text.
func (l *List) SetPointerTextSelectable(selectable bool) { l.noTextSelection = !selectable }

// PointerTextSelectable lets a drag select painted rows. A menu-style list
// that follows the pointer keeps press-drag-release choosing.
func (l *List) PointerTextSelectable(int, int) bool { return !l.followPointer && !l.noTextSelection }

func (l *List) pointerTextRowAt(y int) pointerTextRow {
	i := l.indexAtRow(y)
	if i < 0 || i >= len(l.items) {
		return pointerTextRow{}
	}
	item := l.items[i]
	row := pointerTextRow{id: item.ID, selectable: item.Selectable(), selected: l.sel.Index() == i}
	if item.ID == "" {
		row.ordinal, row.publication = i, l.itemsPublication
	}
	return row
}

func (l *List) Semantics() Semantics {
	item, _ := l.Selected()
	return Semantics{
		Role:     RoleList,
		Label:    string(l.ID()),
		Value:    item.Label,
		Selected: l.sel.Index() >= 0,
	}
}
