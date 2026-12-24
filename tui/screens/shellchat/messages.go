package shellchat

import (
	"sort"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/surface"
	"crude/tui/ui"
)

// PaintParams carries per-frame compose/selection state for message RowPainter.
type PaintParams struct {
	// SourceID scopes Generation to one retained chatprojection.Renderer.
	// A source switch always rebuilds the shared VirtualList, even when the
	// incoming renderer has the same local generation and row count.
	SourceID   uint64
	Generation uint64
	// BaseGeneration is the export ChangedIndices/StructureChanged describe
	// changes from. The delta applies only on top of exactly that export.
	BaseGeneration    uint64
	ChangedIndices    []int
	StructureChanged  bool
	Compose           ComposeParams
	PaneLineMap       []chatprojection.PaneLineInfo
	HasSelection      bool
	SelStartLine      int
	SelStartCol       int
	SelEndLine        int
	SelEndCol         int
	OnPaneScroll      func(string)
	OnPaneScrollChain func([]string)
	// PaneRows returns every row of a thinking pane shown in this chat. Its
	// window shows a slice of them; a drag that starts in the pane selects
	// and copies the pane's rows, also those its window scrolled away.
	PaneRows func(paneID string) ([]chatprojection.MessageRow, bool)
}

type messagePaintState struct {
	compose     ComposeParams
	paneLineMap []chatprojection.PaneLineInfo
	globalStart []int
	hasSel      bool
	selSL       int
	selSC       int
	selEL       int
	selEC       int
}

// SetMessages installs message-level VirtItems (Height = len(Lines)) and paint
// context for RowPainter compose + selection. ScrollModel content height follows
// the sum of item heights.
// Rows are borrowed on the UI goroutine. Item indices resolve against the current
// snapshot, never boxed row copies or pointers into replaced snapshot storage.
func (s *Screen) SetMessages(rows []chatprojection.MessageRow, paint PaintParams) {
	if s == nil {
		return
	}
	rebuilt := s.installMessages(rows, paint)
	s.observeFind(paint.SourceID, rebuilt)
}

type historyAnchor struct {
	id   string
	line int
}

// PreserveHistoryAnchor retains the first visible message while a committed
// older page is inserted before it. It applies to the next row publication only.
func (s *Screen) PreserveHistoryAnchor() {
	scroll := s.list.Scroll()
	starts := s.paintState.globalStart
	if scroll.AutoScroll() || len(starts) == 0 || len(starts) != len(s.rows) {
		return
	}
	offset := scroll.Offset()
	index := sort.Search(len(starts), func(i int) bool { return starts[i] > offset }) - 1
	if index >= 0 {
		s.historyAnchor = &historyAnchor{id: s.rows[index].ID, line: offset - starts[index]}
	}
}

// installMessages replaces the shown rows and reports whether any row changed.
func (s *Screen) installMessages(rows []chatprojection.MessageRow, paint PaintParams) bool {
	oldLen := len(s.rows)
	s.rows = rows
	s.onPaneScroll = paint.OnPaneScroll
	s.onPaneScrollChain = paint.OnPaneScrollChain
	s.paneRows = paint.PaneRows
	s.layout.padLR = paint.Compose.PadLR
	s.layout.mainSBVisible = paint.Compose.MainSBVisible
	s.layout.sbInMargin = paint.Compose.SBInMargin
	sourceChanged := s.rowsSourceID != paint.SourceID
	if sourceChanged {
		s.ResetWheelGesture()
		s.selection.Clear()
		s.historyAnchor = nil
	}
	sameRows := !sourceChanged && paint.Generation != 0 && s.rowsGeneration == paint.Generation
	if !sourceChanged && !sameRows {
		s.reflowSelection()
	}
	starts := s.paintState.globalStart
	if sameRows {
		s.paintState = messagePaintState{compose: paint.Compose, paneLineMap: paint.PaneLineMap, globalStart: starts}
		s.paintSelection(paint)
		return false
	}
	// The delta describes changes from exactly BaseGeneration. A screen that
	// installed another export (it was hidden, or a frame exported twice)
	// missed height changes and rebuilds below; offsets are integer work.
	if !sourceChanged && paint.Generation != 0 && s.rowsGeneration != 0 && s.rowsGeneration == paint.BaseGeneration && !paint.StructureChanged && oldLen == len(rows) {
		s.paintState = messagePaintState{compose: paint.Compose, paneLineMap: paint.PaneLineMap, globalStart: starts}
		s.paintSelection(paint)
		for _, i := range paint.ChangedIndices {
			if i < 0 || i >= len(rows) {
				continue
			}
			row := rows[i]
			s.list.UpdateItem(i, ui.VirtItem{ID: row.ID, Height: max(1, len(row.Lines)), Payload: i})
		}
		s.rowsSourceID = paint.SourceID
		s.rowsGeneration = paint.Generation
		return true
	}
	items := s.list.Items()
	if cap(items) < len(rows) {
		items = make([]ui.VirtItem, len(rows))
	} else {
		if len(items) > len(rows) {
			clear(items[len(rows):]) // release removed source IDs and payloads
		}
		items = items[:len(rows)]
	}
	if cap(starts) < len(rows) {
		starts = make([]int, len(rows))
	} else {
		starts = starts[:len(rows)]
	}
	// Offsets are integer work; a retained item whose identity and index are
	// unchanged keeps its boxed payload, so a height change in a dense
	// transcript does not allocate per row.
	global := 0
	for i, row := range rows {
		starts[i] = global
		h := max(len(row.Lines), 1)
		if index, ok := items[i].Payload.(int); ok && index == i && items[i].ID == row.ID {
			items[i].Height = h
		} else {
			items[i] = ui.VirtItem{ID: row.ID, Height: h, Payload: i}
		}
		global += h
	}
	s.paintState = messagePaintState{compose: paint.Compose, paneLineMap: paint.PaneLineMap, globalStart: starts}
	s.paintSelection(paint)
	s.list.SetItems(items)
	if anchor := s.historyAnchor; anchor != nil {
		s.historyAnchor = nil
		if !s.list.Scroll().AutoScroll() {
			for i, row := range rows {
				if row.ID == anchor.id {
					line := min(anchor.line, max(0, len(row.Lines)-1))
					s.list.Scroll().ScrollTo(starts[i] + line)
					break
				}
			}
		}
	}
	s.rowsSourceID = paint.SourceID
	s.rowsGeneration = paint.Generation
	if s.list.Scroll().AutoScroll() {
		s.list.StickToBottom()
	}
	return true
}

func (s *Screen) MessageAtLocalY(localY int) (chatprojection.MessageRow, bool) {
	if s == nil || s.list == nil {
		return chatprojection.MessageRow{}, false
	}
	item, ok := s.list.ItemAtViewportRow(localY)
	if !ok {
		return chatprojection.MessageRow{}, false
	}
	index, ok := item.Payload.(int)
	if !ok || index < 0 || index >= len(s.rows) {
		return chatprojection.MessageRow{}, false
	}
	return s.rows[index], true
}

func (s *Screen) paintMessageRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, localRow int, _ ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	if buf == nil || item.Height < 1 {
		return
	}
	index, ok := item.Payload.(int)
	if !ok || index < 0 || index >= len(s.rows) || index >= len(s.paintState.globalStart) {
		return
	}
	row := s.rows[index]
	if localRow < 0 || localRow >= len(row.Lines) {
		return
	}

	globalLine := s.paintState.globalStart[index] + localRow

	var paneInfo chatprojection.PaneLineInfo
	if globalLine >= 0 && globalLine < len(s.paintState.paneLineMap) {
		paneInfo = s.paintState.paneLineMap[globalLine]
	}

	// The second row of a large heading shows the marks of its text line.
	textRow := chatprojection.TextLine(row, localRow)
	textLine := globalLine - localRow + textRow
	selStart, selEnd := selectionCols(s.paintState, textLine)

	// A row lacking a native entry paints a plain body line from its text.
	var pl chatprojection.PaintLine
	if localRow < len(row.Native) {
		pl = row.Native[localRow]
	} else {
		pl = chatprojection.PaintLine{Spans: []chatprojection.RowSpan{{Text: row.Lines[localRow], Role: ui.ColorFg}}}
	}
	var selectionBuf [4]bidi.ColumnRange
	selection := selectionBuf[:0]
	if source, ok := s.selection.sourceRange(); ok {
		text := pl
		if textRow != localRow {
			text = row.Native[textRow]
		}
		selection = chatprojection.SourceSelectionRanges(selection, text, source)
		// Source ranges never own row padding or chrome.
		selStart, selEnd = 0, 0
	} else if selStart < selEnd {
		selection = append(selection, bidi.ColumnRange{Start: selStart, End: selEnd})
	}
	// A divider drag may deliberately retain the old reflow width. Painting
	// still belongs to today's viewport: clip content/gutters to its real cells.
	compose := s.paintState.compose
	compose.InnerW = min(compose.InnerW, max(0, s.width-2*compose.PadLR))
	layout := buildComposeCtx(compose).row(paneInfo.PaneID != "")
	lineX := x + layout.PadLeft
	if row.ContextBoundary && localRow >= row.ContextBoundaryStart {
		bg := tokens.Color(ui.ColorBg)
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
		if localRow == row.ContextBoundaryStart || localRow == len(row.Lines)-1 {
			fg := tokens.Color(ui.ColorAccent)
			rule := ui.FirstRune(ui.DefaultGlyphsFromTokens(tokens).BorderH, '─')
			for col := range width {
				cellFG, cellBG := fg, bg
				contentCol := col - layout.PadLeft
				if selStart < selEnd && contentCol >= selStart && contentCol < selEnd {
					cellFG, cellBG = tokens.TextSelectionColors(cellFG)
				}
				buf.Set(x+col, y, cell.NewCell(rule, cellFG, cellBG, 0))
			}
			return
		}
		chatprojection.PaintLineLogicalRanges(buf, lineX, y, layout.ContentMax, pl, tokens, selection, bg)
		buf.ApplyLine(lineX, y, chatprojection.ArrangedLine(pl, layout.ContentMax))
		return
	}
	bg := cell.NoColor
	if pl.PaneBackground {
		bg = tokens.Color(ui.ColorSubPaneBg)
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	}
	var hovered *ui.Action
	if ctx.Hovered && s.transcriptHover.line == textLine && !s.selection.selecting {
		hovered = s.transcriptHover.action
		if s.transcriptHover.disclosure != "" && transcriptDisclosure(row, localRow) == s.transcriptHover.disclosure {
			_, bg, _ = ui.LinkStateColors(tokens, cell.NoColor, bg, 0, ui.StateHovered)
		}
	}
	chatprojection.PaintLineControls(buf, lineX, y, layout.ContentMax, pl, tokens, selection, bg, hovered)
	if s.find.querying() {
		s.paintFindMatches(buf, lineX, y, layout.ContentMax, index, row, textRow, selection, tokens)
	}
	// The row, its padding, selection and find marks were painted at logical
	// columns; arranging right-to-left text moves them with their characters
	// and puts a right-to-left paragraph's padding on the left.
	buf.ApplyLine(lineX, y, chatprojection.ArrangedLine(pl, layout.ContentMax))
	if media := pl.Media(); media != nil {
		s.loading = s.loading || media.Loading()
		s.images = ctx.Images
		surface := bg
		if surface.IsDefault() {
			surface = tokens.Color(s.surface)
		}
		media.Paint(buf, lineX, y, layout.ContentMax, ctx, tokens, surface)
	} else if picture, pictureRow, px := pl.Picture(); picture != nil {
		s.images = ctx.Images
		surface := bg
		if surface.IsDefault() {
			surface = tokens.Color(s.surface)
		}
		picture = picture.Visible()
		native := s.images.Native(picture)
		picture.PaintRow(buf, lineX+px, y, pictureRow, layout.ContentMax-px, native, surface)
	}
	if pl.HeaderRule && !s.touch {
		// A phone keeps its margins clear, as every phone screen does.
		// Only the margins are outside PaintLineAt's selection columns. The
		// label, faint rule, and timestamp inside the content use native spans.
		fg := tokens.Color(ui.ColorBorder)
		bg := tokens.Color(ui.ColorBg)
		rule := ui.FirstRune(ui.DefaultGlyphsFromTokens(tokens).BorderH, '─')
		for edge := x; edge < lineX && edge < x+width; edge++ {
			buf.Set(edge, y, cell.NewCell(rule, fg, bg, 0))
		}
		for edge := lineX + layout.ContentMax; edge < x+width; edge++ {
			buf.Set(edge, y, cell.NewCell(rule, fg, bg, 0))
		}
	}

	gx := NestedGutterX(compose, width)
	if gx >= 0 && paneInfo.PaneID != "" {
		s.paintNestedGutter(buf, x+gx, y, paneInfo, bg)
	}
	if gx >= 0 && layout.GutterCols > ui.ScrollbarWidth {
		// The separator remains blank and routes input to the outer chat, but
		// shares the row's background so the pane band is full width.
		for col := ui.ScrollbarWidth; col < layout.GutterCols; col++ {
			buf.WriteLogical(x+gx+col, y, " ", cell.NoColor, bg, 0)
		}
	}
}

// visibleLines is the first and last global line in view.
func (s *Screen) visibleLines() (int, int) {
	scroll := s.list.Scroll()
	view, content := scroll.Viewport(), scroll.Content()
	if content <= view {
		return 0, content - 1
	}
	return scroll.Offset(), scroll.Offset() + view - 1
}

// AppendImagePlacements publishes the pictures in view that the terminal
// draws itself, with the graphics they were painted with.
func (s *Screen) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if s == nil || s.images.Protocol == tea.ImageNone || len(s.rows) == 0 {
		return out
	}
	top, bottom := s.visibleLines()
	starts := s.paintState.globalStart
	index := max(0, sort.Search(len(starts), func(i int) bool { return starts[i] > top })-1)
	for ; index < len(s.rows) && index < len(starts) && starts[index] <= bottom; index++ {
		lines := s.rows[index].Native
		first, end := max(0, top-starts[index]), min(len(lines), bottom-starts[index]+1)
		// A nested pane may itself start partway through a picture. Publish
		// once for each visible run, not only when source row zero survives.
		var previous *ui.Picture
		for local := first; local < end; local++ {
			if media := lines[local].Media(); media != nil {
				media.Pictures(func(p *ui.Picture) {
					if p != previous && s.images.Native(p) {
						out = append(out, s.images.Placement(p))
					}
					previous = p
				})
				continue
			}
			picture, _, px := lines[local].Picture()
			picture = picture.Visible()
			if picture != nil && previous != picture && s.images.Native(picture) && px < s.width {
				out = append(out, s.images.Placement(picture))
			}
			previous = picture
		}
	}
	return out
}

func selectionCols(st messagePaintState, globalLine int) (start, end int) {
	if !st.hasSel || globalLine < st.selSL || globalLine > st.selEL {
		return 0, 0
	}
	start, end = 0, 1<<30
	if globalLine == st.selSL {
		start = st.selSC
	}
	if globalLine == st.selEL {
		end = st.selEC
	}
	return start, end
}

// logicalColumn maps a selection column on a painted row (LocalX - padLR)
// to its column in the row's text order, so dragging over right-to-left
// text selects the characters under the pointer.
func (s *Screen) logicalColumn(globalLine, col, anchor int) int {
	pl, ln, shift := s.arrangedLine(globalLine)
	if ln == nil {
		return col
	}
	visual := col - shift
	if anchor >= shift {
		if boundary, ok := pl.DragBoundary(ln, anchor-shift, visual); ok {
			return boundary + shift
		}
	}
	// Past the edge of a right-to-left row the nearest cell decides: right
	// of the text is where the paragraph starts, as in the editor.
	if ln.RTL() {
		visual = min(max(0, visual), ln.Span()-1)
	}
	if visual >= 0 && visual < ln.Span() {
		return ln.Logical(visual) + shift
	}
	return col
}

// visualColumn is the painted column of a column in the row's text order.
func (s *Screen) visualColumn(globalLine, col int) int {
	if _, ln, shift := s.arrangedLine(globalLine); ln != nil && col >= shift && col-shift < ln.Span() {
		return ln.Visual(col-shift) + shift
	}
	return col
}

// arrangedLine is the arrangement of a line with right-to-left text and the
// column where it starts, or nil for a line that paints as written.
func (s *Screen) arrangedLine(globalLine int) (pl chatprojection.PaintLine, ln *bidi.Line, shift int) {
	if s == nil || globalLine < 0 {
		return pl, nil, 0
	}
	starts := s.paintState.globalStart
	index := sort.Search(len(starts), func(i int) bool { return starts[i] > globalLine }) - 1
	if index < 0 || index >= len(s.rows) {
		return pl, nil, 0
	}
	row := s.rows[index]
	line := globalLine - starts[index]
	switch {
	case line < len(row.Native):
		pl = row.Native[line]
	case line < len(row.Lines):
		pl = chatprojection.PaintLine{Spans: []chatprojection.RowSpan{{Text: row.Lines[line], Role: ui.ColorFg}}}
	default:
		return pl, nil, 0
	}
	var paneInfo chatprojection.PaneLineInfo
	if globalLine < len(s.paintState.paneLineMap) {
		paneInfo = s.paintState.paneLineMap[globalLine]
	}
	compose := s.paintState.compose
	compose.InnerW = min(compose.InnerW, max(0, s.width-2*compose.PadLR))
	layout := buildComposeCtx(compose).row(paneInfo.PaneID != "")
	if ln = chatprojection.ArrangedLine(pl, layout.ContentMax); ln == nil || ln.Span() == 0 {
		return pl, nil, 0
	}
	return pl, ln, layout.PadLeft - s.layout.padLR
}

// NeedsFrame reports a pending picture in the visible transcript.
func (s *Screen) NeedsFrame() bool { return s.loading && !s.Bounds().Empty() }
