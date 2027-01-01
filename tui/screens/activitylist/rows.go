package activitylist

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
)

// sidebarList wraps ui.VirtualList with sidebar policy: file-tree row styling,
// picker or navigation activation, hover tracking gated on host hover, and a
// viewport that survives the shell's per-frame relayout (no EnsureVisible
// re-anchoring in Layout). It is the panel's one focusable collection.
type sidebarList struct {
	ui.Base
	filterID        ui.ComponentID
	above           ui.ComponentID // the control over the rows, when it is not the search
	tokens          *ui.TokenSet
	inner           *ui.VirtualList
	scrollbar       *ui.ScrollbarControl
	published       []ui.ListItem
	source          []ui.ListItem
	empty           ui.EmptyState
	hint            ui.EmptyState // SetHint
	filtering       bool
	loading         bool
	activateOnClick bool
	pickerFocus     bool
	hoverID         string
	hoverY          int
	hoverFold       bool
	lastClickID     string
	lastClickAt     time.Time
	// openedAt and openedX, openedY record the last click that opened a row
	// in a list that opens on one click. The second click of a double click
	// must not open the row that moved under the pointer meanwhile.
	openedAt         time.Time
	openedX, openedY int
	rowActions       bool
	// inset is the leading blank of every row: panelchrome.PadLeft beside
	// the activity rail, none in a panel page, ui.PhoneMargin on a phone.
	// end is the blank at the end of a phone's rows.
	inset, end int
	phone      bool // rows for a finger, on the phone grid
	busy       bool // a visible row shows that it works
	walk       ui.TitleWalk
}

func newSidebarList(root ui.ComponentID, tokens *ui.TokenSet) *sidebarList {
	l := &sidebarList{Base: ui.NewBase(ui.NewID(root, "list")), tokens: tokens, inset: panelchrome.PadLeft, empty: ui.EmptyState{Title: "No items"}}
	l.filterID = ui.NewID(root, "filter")
	l.inner = ui.NewVirtualList(l.ID()+"/inner", tokens)
	l.inner.SetActivateAction(ActionActivate)
	l.inner.SetSelectionAnchorsScroll(false)
	l.inner.SetOpaqueRowFill(false)
	l.inner.SetRowPainter(l.paintRow)
	l.inner.SetRoundRows(ui.ColorBg)
	l.scrollbar = ui.NewScrollbarControl(ui.NewID(root, "scrollbar"), l.inner.Scroll(), tokens)
	l.scrollbar.SetPointerTargetSize(ui.ScrollbarWidth)
	return l
}

// setSource retains a snapshot of the unfiltered rows and reports whether
// they changed. Publishing the same slice again, or rows with the same visible
// content, is a no-op, so a per-frame publication costs nothing when the
// owner keeps its rows. Owners never change a published slice in place.
func (l *sidebarList) setSource(items []ui.ListItem) bool {
	if len(l.published) == len(items) && (len(items) == 0 || &l.published[0] == &items[0]) {
		return false
	}
	l.published = items
	if SameRows(l.source, items) {
		return false
	}
	l.source = append([]ui.ListItem(nil), items...)
	return true
}

func (l *sidebarList) firstSelectable() int {
	for index, item := range l.inner.Items() {
		if !item.Disabled {
			return index
		}
	}
	return -1
}

func (l *sidebarList) SetTokens(tokens *ui.TokenSet) {
	l.tokens = tokens
	l.inner.SetTokens(tokens)
	l.scrollbar.SetTokens(tokens)
}

func (l *sidebarList) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the rows. Only keyboard movement reveals the selection:
// per-frame layout and wheel browsing keep the row-based viewport, including a
// clipped second line.
func (l *sidebarList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.inner.SetChecksInside(l.inset > 0 && !l.phone)
	l.inner.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

// rowAt is the row under a list-local row, if any.
func (l *sidebarList) rowAt(localY int) (ui.VirtItem, bool) {
	if localY < 0 || localY >= l.Bounds().H {
		return ui.VirtItem{}, false
	}
	return l.inner.ItemAtViewportRow(localY)
}

func (l *sidebarList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	ctx.Focused = ctx.Focused || l.pickerFocus
	r := l.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	l.busy = false
	l.walk.Begin()
	if len(l.inner.Items()) == 0 {
		state := l.empty
		switch {
		case l.filtering:
			state = ui.NoMatches
		case l.loading:
			return
		}
		state.Paint(buf, ox+r.X, oy+r.Y, ui.Rect{X: l.inset, W: r.W - l.inset - max(l.end, l.inset), H: r.H}, l.tokens, l.tokens.Color(ui.ColorBg), l.phone)
		return
	}
	rows := ctx
	rows.Hovered = ctx.Hovered && l.hoverID != ""
	l.inner.PaintWithHover(buf, ox+r.X, oy+r.Y, rows, l.hoverY)
	l.paintHint(buf, ox+r.X, oy+r.Y)
}

// paintHint writes the hint in the free rows, if all of it fits there.
func (l *sidebarList) paintHint(buf *surface.CellBuffer, x, y int) {
	r, used := l.Bounds(), l.inner.Scroll().Content()+1
	place := ui.Rect{X: l.inset, Y: used, W: r.W - l.inset - max(l.end, l.inset), H: r.H - used}
	if l.hint.Title == "" || l.filtering || place.W < 20 || l.hint.Rows(place.W, l.phone)+2 > place.H {
		return
	}
	l.hint.Paint(buf, x, y, place, l.tokens, l.tokens.Color(ui.ColorBg), l.phone)
}

// RowAnchor is the row that the keys act on.
func (l *sidebarList) RowAnchor() (ui.Rect, bool) { return l.inner.RowAnchor() }

func (l *sidebarList) paintRow(buf *surface.CellBuffer, x, y, w int, row ui.VirtItem, localRow int, cursor ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	item := row.Payload.(ui.ListItem)
	if item.Spacer {
		return
	}
	if l.phone {
		item = phoneRow(item)
		var ok bool
		if localRow, ok = l.phoneLine(buf, x, y, w, row, item, localRow, cursor, tokens); !ok {
			return
		}
		// A finger has no focus ring and no hover: the row keeps its own
		// look, and the page answers a press with a ripple.
		if cursor == ui.StateFocused && !l.pickerFocus {
			cursor = ui.StateDefault
		}
		ctx.Hovered = false
	}
	if item.Separator {
		line := strings.Repeat(string(ui.FirstRune(tokens.Glyphs().BorderH, '─')), max(0, w))
		buf.WriteString(x, y, line, tokens.Color(ui.ColorBorder), cell.NoColor, 0)
		return
	}
	if item.Header {
		// The blank row above it divides the groups. A line would only repeat it.
		label := rendering.TruncateLine(item.Label, max(1, w-2))
		buf.WriteString(x+l.inset, y, label, tokens.Color(ui.ColorMuted), cell.NoColor, 0)
		return
	}
	state := ui.StateDefault
	switch {
	case item.Disabled:
		state = ui.StateDisabled
	case cursor == ui.StateFocused:
		state = ui.StateFocused
	case item.ID == l.hoverID && ctx.Hovered:
		state = ui.StateHovered
	}
	fg, bg, attr := panelchrome.RowColors(tokens, state)
	if tokens.Chips() {
		attr = 0 // the fill says it
	}
	if item.Active && state == ui.StateDefault {
		bg = tokens.Color(ui.ColorSelection)
	}
	if row.Marked() {
		bg = tokens.Color(ui.ColorSelection)
		if !tokens.Chips() {
			attr = cell.AttrBold
		}
	}
	if mark, ink, ok := l.inner.RowMark(row); ok {
		item.Icon, item.IconTone, item.Active = mark, ink, false
	}
	// Commands remain recognizable as controls after focus/hover moves to a
	// resource or the main pane. They are not a selected-resource highlight.
	if item.Command && state != ui.StateFocused && state != ui.StateHovered {
		bg = tokens.Color(ui.ColorSubPaneBg)
	}
	if l.phone {
		// phoneLine painted the row's card; the text sits on it.
		bg = l.phoneFill(item, row, state, tokens)
	} else if !bg.IsDefault() {
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(bg))
	}
	if item.Busy {
		l.busy = true
		item.Detail = ui.ActivityArc(ctx.Frame)
	}
	parts := l.rowParts(item, w)
	if localRow > 0 {
		indent, end := parts.labelX, 1
		if l.phone {
			end = l.end
		}
		if item.Prose {
			// A sentence reads from its start: it sits under the label and
			// loses its end, where a path keeps both of its ends.
			text := rendering.TruncateVisual(item.Subtitle, max(0, w-indent-end), "…")
			buf.WriteString(x+indent, y, text, tokens.Color(ui.ColorMuted), bg, 0)
		} else {
			path := rendering.TruncateMiddleVisual(item.Subtitle, max(0, w-indent-end), "…")
			buf.WriteString(x+indent, y, path, tokens.Color(ui.ColorMuted), bg, 0)
		}
		if l.phone {
			tokens.OffsetLine(buf, x+indent, y, x+w-end, ui.LeadNote)
		}
		return
	}
	if parts.prefix != "" && !l.phone {
		buf.WriteString(x+l.inset, y, parts.prefix, tokens.TreeIndentFg(), bg, 0)
	}
	// A status glyph keeps its own tone. Only a destination icon carries
	// the open state; without one, put that emphasis on the label.
	hasIcon := parts.iconX >= 0
	if item.Active && (!hasIcon || strings.TrimSpace(item.Icon) == "" || item.IconTone != ui.ColorFg) && !item.Disabled {
		if !tokens.Chips() {
			fg, attr = tokens.ResourceLabel(fg, l.pickerFocus && state == ui.StateFocused)
		}
	}
	if hasIcon {
		role := item.IconTone
		if role == ui.ColorFg {
			role = ui.ColorMuted
			if item.Active || item.Command {
				role = ui.ColorAccent
			}
		}
		iconFG := tokens.Color(role)
		if item.Disabled {
			iconFG = fg
		}
		// A phone row draws its icon large, centred beside both lines of
		// a two-line row.
		ui.PaintIcon(buf, x+parts.iconX, y, item.Icon, iconFG, bg, l.phone, item.Subtitle != "")
		if end := parts.iconX + rendering.VisibleWidth(item.Icon); item.IconMark != "" && end < parts.labelX {
			buf.WriteString(x+end, y, item.IconMark, iconFG.Blend(tokens.Color(ui.ColorBg), .2), bg, 0)
		}
	}
	if parts.labelW <= 0 {
		return
	}
	cx := x + parts.labelX
	var end int
	if ctx.Hovered && item.ID == l.hoverID {
		end = l.walk.Write(buf, cx, y, max(1, parts.labelW), item.Label, fg, bg, attr, tokens, ctx.Frame)
	} else {
		end = ui.WriteTitle(buf, cx, y, max(1, parts.labelW), item.Label, fg, bg, attr, tokens)
	}
	if item.LabelSuffix != "" && cx+parts.labelW-end > 3 {
		ink := tokens.Color(ui.ColorMuted)
		if state == ui.StateFocused {
			ink = fg
		}
		suffix := rendering.TruncateVisual(" · "+item.LabelSuffix, cx+parts.labelW-end, "…")
		buf.WriteString(end, y, suffix, ink, bg, 0)
	}
	if parts.detail != "" {
		buf.WriteString(x+parts.detailX, y, parts.detail, detailColor(item, tokens), bg, 0)
	}
	if parts.badges != "" {
		buf.WriteString(x+parts.badgeX, y, parts.badges, tokens.Color(ui.ColorMuted), bg, 0)
	}
	if !parts.fold.Empty() {
		ink := tokens.Color(ui.ColorMuted)
		if !item.Disabled && ctx.Hovered && item.ID == l.hoverID && l.hoverFold {
			ink = tokens.Color(ui.ColorAccent)
		}
		buf.WriteString(x+parts.fold.X, y, ui.AccordionChevron(tokens, !item.Folded), ink, bg, 0)
	}
	if l.phone && item.Subtitle != "" {
		tokens.OffsetLine(buf, cx, y, x+w-l.end, ui.LeadTitle)
	}
}

// rowParts places the parts of a row's first line, in row-local columns:
// tree connectors, the icon, the label, then the count badges, the fold
// chevron and the detail at the end. Paint and pointer hit tests share it,
// so a fold target is exactly where its chevron is drawn. Nothing reserves
// a column at the start for a chevron.
type rowParts struct {
	prefix         string // tree connectors
	iconX          int    // -1 without an icon
	labelX, labelW int
	badges         string
	badgeX         int
	fold           ui.Rect // the chevron; empty when the row cannot fold
	foldHit        ui.Rect // the badges and the chevron, one touch target
	detail         string
	detailX        int
}

// phoneLine paints the parts of a phone row that span its rows: the card of
// a command and the fill of a marked row, rounded at the row's ends, and a
// group title on the row's last line. It returns the text line of localRow
// (0 for the label, 1 for the second line) and false for a padding row.
func (l *sidebarList) phoneLine(buf *surface.CellBuffer, x, y, w int, row ui.VirtItem, item ui.ListItem, localRow int, cursor ui.ControlState, tokens *ui.TokenSet) (int, bool) {
	height := max(1, row.Height)
	switch {
	case item.Separator:
		return 0, false // the spacing alone separates groups
	case item.Header:
		if localRow != height-1 {
			return 0, false
		}
		label := rendering.TruncateVisual(item.Label, max(1, w-2*l.inset), "…")
		buf.WriteString(x+l.inset, y, label, tokens.Color(ui.ColorMuted), cell.NoColor, cell.AttrBold)
		return 0, false
	}
	if fill := l.phoneFill(item, row, cursor, tokens); !fill.Equal(tokens.Color(ui.ColorBg)) {
		ui.PaintRoundedRow(buf, x+l.inset, y, w-2*l.inset, localRow, height, fill, tokens.Color(ui.ColorBg), tokens)
	}
	lines := 1
	if item.Subtitle != "" {
		lines = 2
	}
	line := localRow - (height-lines)/2
	return line, line >= 0 && line < lines
}

// phoneFill is the surface behind a phone row's text: a command's card,
// the selection of a marked row, or the list background.
func (l *sidebarList) phoneFill(item ui.ListItem, row ui.VirtItem, state ui.ControlState, tokens *ui.TokenSet) cell.Color {
	switch {
	case row.Marked():
		return tokens.Color(ui.ColorSelection)
	case l.pickerFocus && state == ui.StateFocused:
		return tokens.TreeCursorBg()
	case item.Command:
		return tokens.Color(ui.ColorSubPaneBg)
	}
	return tokens.Color(ui.ColorBg)
}

func (l *sidebarList) rowParts(item ui.ListItem, w int) rowParts {
	parts := rowParts{iconX: -1}
	iconW := rendering.VisibleWidth(item.Icon)
	// The virtual list has already reserved the checkbox and compact menu.
	pad, iconGap := 1, rendering.VisibleWidth(ui.IconSpace(item.Icon))
	if ui.IsIcon(item.Icon) {
		iconGap = ui.RowIconColumns - iconW // one place for every label
	}
	cx := l.inset
	if l.phone {
		// The phone grid: the icon on the margin and the label in the
		// label column. A card's content is inset by one margin more.
		pad, iconGap = l.end, max(1, ui.PhoneLabelCol-ui.PhoneMargin-iconW)
		if item.Command {
			cx, pad = cx+ui.PhoneMargin, pad+ui.PhoneMargin
		}
	}
	remain := w - cx - pad
	if l.phone && item.Depth > 0 {
		// A child starts in its parent's label column; a phone draws no
		// tree lines.
		indent := min(item.Depth*(ui.PhoneLabelCol-ui.PhoneMargin), max(0, remain-8))
		parts.prefix = strings.Repeat(" ", indent)
		cx += indent
		remain -= indent
	} else if prefixW := treePrefixWidth(item, w, iconW); prefixW > 0 {
		var branch strings.Builder
		for depth := 1; depth < item.Depth && 3*depth < prefixW; depth++ {
			branch.WriteString("│  ")
		}
		if item.TreeLast {
			branch.WriteString("└─ ")
		} else {
			branch.WriteString("├─ ")
		}
		parts.prefix = rendering.TruncateVisual(branch.String(), prefixW, "")
		pw := rendering.VisibleWidth(parts.prefix)
		cx += pw
		remain -= pw
	}
	if iconW > 0 && remain >= iconW {
		parts.iconX = cx
		cx += iconW + iconGap
		remain -= iconW + iconGap
	}
	parts.labelX = cx
	if remain <= 0 {
		return parts
	}
	const minResourceLabel = 5
	labelMin := minResourceLabel
	if item.Prose {
		labelMin = max(labelMin, rendering.VisibleWidth(item.Label))
		if item.Foldable {
			// A long title fades out either way. Without the chevron nobody
			// can open what stands below it.
			labelMin = min(labelMin, max(minResourceLabel, remain/2))
		}
	}
	foldW := 0
	if item.Foldable && !item.Command {
		foldW = rendering.VisibleWidth(ui.AccordionChevron(l.tokens, !item.Folded))
	}
	room := remain - labelMin - ui.TableMinGap
	badges, badgeW := item.Trailing.Fit(room - foldW - 1)
	trailW := badgeW
	if foldW > 0 {
		gap := 0
		if badgeW > 0 {
			gap = 1
		}
		if trailW+gap+foldW <= room {
			trailW += gap + foldW
		} else {
			foldW = 0
		}
	}
	if trailW > 0 {
		remain -= trailW + ui.TableMinGap
	}
	detail := item.Detail
	if l.phone {
		detail = strings.TrimRight(detail, " ") // a phone draws icons in their cells
	}
	detailW := 0
	if detail != "" {
		detailW = rendering.VisibleWidth(detail)
		name := rendering.VisibleWidth(item.Label)
		if detailW+2 > remain || trailW > 0 && detailW+ui.TableMinGap+minResourceLabel > remain ||
			(item.Prose || item.Subtitle != "") && detailW+ui.TableMinGap+name > remain && (name <= remain || remain < 3*detailW+minResourceLabel) {
			// A whole name is worth more than the detail beside it. A long title
			// is cut either way, so its detail keeps its column.
			detail, detailW = "", 0
		}
	}
	parts.labelW = remain
	if detailW > 0 {
		parts.labelW = remain - detailW - ui.TableMinGap
		if item.Prose && item.LabelSuffix != "" && w < 40 {
			parts.labelW++
		}
	}
	right := w - pad
	if detailW > 0 {
		parts.detail, parts.detailX = detail, right-detailW
		right -= detailW + ui.TableMinGap
	}
	if trailW > 0 {
		if badgeW > 0 {
			parts.badges, parts.badgeX = badges, right-trailW
		}
		if foldW > 0 {
			parts.fold = ui.Rect{X: right - foldW, W: foldW, H: 1}
			parts.foldHit = ui.Rect{X: right - trailW, W: trailW, H: 1}
			if detailW == 0 {
				parts.foldHit.W += pad // the blank end of the row belongs to its last control
			}
		}
	}
	return parts
}

// detailColor maps well-known status details to semantic colors: git status
// letters use the file tree's git palette so the Git view matches tree
// badges; agent/terminal lifecycle states use success/error.
func detailColor(item ui.ListItem, tokens *ui.TokenSet) cell.Color {
	if item.DetailTone != ui.ColorFg {
		return tokens.Color(item.DetailTone)
	}
	if strings.HasPrefix(item.ID, "git:") {
		switch item.Detail {
		case "A":
			return tokens.TreeGitAdded()
		case "D", "!":
			return tokens.TreeGitDeleted()
		case "U":
			return tokens.TreeGitUntracked()
		case "M", "R":
			return tokens.TreeGitModified()
		}
	}
	switch item.Detail {
	case "running":
		return tokens.Color(ui.ColorSuccess)
	case "exited":
		return tokens.Color(ui.ColorError)
	}
	return tokens.Color(ui.ColorMuted)
}

func (l *sidebarList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventMouseMotion:
		l.hoverY = ctx.LocalY
		id, fold := "", false
		if row, ok := l.rowAt(ctx.LocalY); ok && !row.Disabled {
			id = row.ID
			_, fold = l.foldItemAt(ctx.LocalX, ctx.LocalY)
		}
		if id != l.hoverID || fold != l.hoverFold {
			l.hoverID, l.hoverFold = id, fold
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		res := l.inner.Handle(ctx, evt)
		l.inner.Scroll().SetAutoScroll(false)
		l.hoverID, l.hoverFold = "", false
		if row, ok := l.rowAt(ctx.LocalY); ok && !row.Disabled {
			l.hoverID = row.ID
			_, l.hoverFold = l.foldItemAt(ctx.LocalX, ctx.LocalY)
		}
		return res
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		return l.click(ctx, evt)
	case ui.EventKey:
		return l.key(ctx, evt)
	}
	return l.inner.Handle(ctx, evt)
}

func (l *sidebarList) click(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	// The chevron is a control of its own: one click folds, never
	// selects or opens the resource behind the row.
	if item, ok := l.foldItemAt(ctx.LocalX, ctx.LocalY); ok {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint, Action: &ui.Action{ID: ActionToggleFold, Payload: item}}
	}
	if l.activateOnClick && !l.openedAt.IsZero() && ctx.LocalX == l.openedX && ctx.LocalY == l.openedY &&
		time.Since(l.openedAt) <= doubleClickWindow {
		// A double click on a list that opens on one click: the first
		// click opened the row. Opening the row now under the pointer
		// could start a different resource.
		l.openedAt = time.Time{}
		return ui.EventResult{Handled: true}
	}
	res := l.inner.Handle(ctx, evt)
	if l.activateOnClick && res.Action != nil && res.Action.ID == ActionActivate {
		l.openedAt, l.openedX, l.openedY = time.Now(), ctx.LocalX, ctx.LocalY
	}
	if !l.activateOnClick && res.Action != nil && res.Action.ID == ActionActivate && !activateIsCommand(res.Action) {
		// Rows of a picker arm on the first click and open on the second.
		// Command rows are buttons and must fire immediately.
		id := activateID(res.Action)
		now := time.Now()
		if id == "" || l.lastClickID != id || now.Sub(l.lastClickAt) > doubleClickWindow {
			l.lastClickID, l.lastClickAt = id, now
			res.Action = nil
		} else {
			l.lastClickID, l.lastClickAt = "", time.Time{}
		}
	}
	return sidebarAction(res)
}

func (l *sidebarList) key(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	first := l.firstSelectable()
	if l.filtering && evt.Key.Code == tea.KeyTab && (evt.Key.Mod == 0 || evt.Key.Mod == tea.ModShift) {
		return focusTarget(l.filterID)
	}
	if evt.Key.Code == tea.KeyUp && evt.Key.Mod == 0 && l.inner.SelectedIndex() <= first {
		if l.filtering || l.above == "" {
			return focusTarget(l.filterID)
		}
		return focusTarget(l.above)
	}
	// Page movement is in terminal rows, not resource indices: a two-row
	// resource must not cause a page key to jump twice as far.
	if evt.Key.Code == tea.KeyPgUp || evt.Key.Code == tea.KeyPgDown {
		before := l.inner.SelectedIndex()
		direction := 1
		if evt.Key.Code == tea.KeyPgUp {
			direction = -1
		}
		row := l.inner.ItemStartRow(before) + direction*l.inner.Scroll().Viewport()
		index := l.inner.ItemIndexAtRow(max(0, min(row, l.inner.Scroll().Content()-1)))
		for index >= 0 && index < len(l.inner.Items()) && !l.inner.SelectIndex(index) {
			index += direction
		}
		l.inner.EnsureSelectedVisible()
		l.inner.Scroll().SetAutoScroll(false)
		if evt.Key.Mod.Contains(tea.ModShift) {
			l.inner.ExtendGroup(before)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	// Left folds and Right unfolds the selected subtree owner, as in the
	// file tree. Rows that cannot fold leave the keys to the list.
	if evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight {
		if row, ok := l.inner.Selected(); ok {
			if item, ok := row.Payload.(ui.ListItem); ok && item.Foldable && !item.Disabled && item.Folded == (evt.Key.Code == tea.KeyRight) {
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint, Action: &ui.Action{ID: ActionToggleFold, Payload: item}}
			}
		}
	}
	res := l.inner.Handle(ctx, evt)
	if res.Handled {
		l.inner.Scroll().SetAutoScroll(false)
		l.inner.EnsureSelectedVisible()
		if l.inner.SelectedIndex() == first {
			l.inner.Scroll().ScrollTo(0) // the title above the first row too
		}
	}
	return sidebarAction(res)
}

func (l *sidebarList) foldItemAt(x, y int) (ui.ListItem, bool) {
	index := l.inner.ItemIndexAtRow(l.inner.Scroll().Offset() + y)
	// A phone row is one touch target over all its rows.
	if y < 0 || y >= l.Bounds().H || index < 0 || !l.phone && y+l.inner.Scroll().Offset() != l.inner.ItemStartRow(index) {
		return ui.ListItem{}, false
	}
	item, ok := l.inner.Items()[index].Payload.(ui.ListItem)
	if !ok || item.Disabled {
		return ui.ListItem{}, false
	}
	g := l.inner.RowGutters()
	return item, item.Foldable && l.rowParts(item, l.inner.Bounds().W-g.Left-g.Right).foldHit.Contains(x-g.Left, 0)
}

// forgetPointer drops what the pointer did to rows that are no longer there.
func (l *sidebarList) forgetPointer() {
	l.lastClickID, l.lastClickAt, l.hoverID, l.openedAt = "", time.Time{}, "", time.Time{}
}

func focusTarget(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

// enterFirst puts the cursor on the first row that can be chosen.
func (l *sidebarList) enterFirst() bool {
	first := l.firstSelectable()
	if first < 0 {
		return false
	}
	l.inner.SelectIndex(first)
	l.inner.Scroll().SetAutoScroll(false)
	l.inner.Scroll().ScrollTo(0)
	return true
}

// Only activation carries resource data. Native resize/scroll actions retain
// their original typed payloads all the way to their owning shell handler.
func sidebarAction(result ui.EventResult) ui.EventResult {
	if result.Action != nil && (result.Action.ID == ActionActivate || result.Action.ID == ActionRowMenu) {
		result.Action.Payload = result.Action.Payload.(ui.VirtItem).Payload.(ui.ListItem)
	}
	return result
}

func activateID(a *ui.Action) string {
	row, ok := a.Payload.(ui.VirtItem)
	if !ok {
		return ""
	}
	item, ok := row.Payload.(ui.ListItem)
	if !ok {
		return ""
	}
	return item.ID
}

func activateIsCommand(a *ui.Action) bool {
	row, ok := a.Payload.(ui.VirtItem)
	if !ok {
		return false
	}
	item, ok := row.Payload.(ui.ListItem)
	return ok && item.Command
}

func (l *sidebarList) Tooltip() (string, ui.Rect, bool) {
	r := l.Bounds()
	if l.hoverID == "" {
		return "", ui.Rect{}, false
	}
	row, ok := l.rowAt(l.hoverY)
	if !ok || row.ID != l.hoverID || row.Disabled {
		return "", ui.Rect{}, false
	}
	item := row.Payload.(ui.ListItem)
	offset := l.inner.Scroll().Offset()
	first := l.inner.ItemStartRow(l.inner.ItemIndexAtRow(offset+l.hoverY)) - offset
	last := min(r.H, first+row.Height)
	first = max(first, 0)
	return item.Tooltip, ui.Rect{Y: first, W: r.W, H: last - first}, item.Tooltip != ""
}

func (l *sidebarList) Semantics() ui.Semantics { return l.inner.Semantics() }
