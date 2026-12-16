package notebookview

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/mathtext"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// htmlState is an HTML output that a worker parses or parsed.
type htmlState struct {
	pending bool
	doc     *htmlDoc
}

// htmlMsg is a worker's parsed HTML output.
type htmlMsg struct {
	id  ui.ComponentID
	key uint64
	doc *htmlDoc
}

// maxHTMLDocs bounds the parsed HTML outputs that the screen keeps. A full
// cache drops the finished ones; the cells in view parse theirs again.
const maxHTMLDocs = 128

// htmlKey names the text of an HTML output.
func htmlKey(text string) uint64 { return hashString(text)*31 + uint64(len(text)) }

// htmlFor returns the parsed form of an HTML output. A short output is
// parsed at once; a longer one goes to a worker the first time.
func (s *Screen) htmlFor(text string) *htmlState {
	key := htmlKey(text)
	if st := s.htmlDocs[key]; st != nil {
		return st
	}
	if len(s.htmlDocs) >= maxHTMLDocs {
		for k, old := range s.htmlDocs {
			if !old.pending {
				delete(s.htmlDocs, k)
			}
		}
	}
	if len(text) <= htmlInlineBytes {
		st := &htmlState{doc: parseHTML(text)}
		s.htmlDocs[key] = st
		return st
	}
	st := &htmlState{pending: true}
	s.htmlDocs[key] = st
	slots, post, id := s.picSlots, s.post, s.ID()
	go func() {
		slots <- struct{}{}
		defer func() { <-slots }()
		post(htmlMsg{id: id, key: key, doc: parseHTML(text)})
	}()
	return st
}

func (s *Screen) applyHTML(msg htmlMsg) {
	st := s.htmlDocs[msg.key]
	if st == nil || !st.pending {
		return
	}
	st.pending, st.doc = false, msg.doc
	s.mediaGen++
	s.dirty = true
}

// Table layout.
const (
	// maxColumnWidth is the widest a table column grows; longer cell text
	// ends with an ellipsis.
	maxColumnWidth = 40
	columnGap      = 2
)

// htmlRows lays out a parsed HTML output for width columns. pending
// reports a picture that a worker still draws.
func (s *Screen) htmlRows(doc *htmlDoc, width int) ([]paintRow, bool) {
	var rows []paintRow
	pending := false
	var prev *htmlBlock
	for i := range doc.blocks {
		b := &doc.blocks[i]
		if prev != nil && !sameList(prev, b) {
			rows = append(rows, paintRow{line: blankLine()})
		}
		prev = b
		switch b.kind {
		case blockPara:
			rows = append(rows, spanRows(b.spans, width, b.indent, b.hang, b.marker, 0, ui.ColorFg)...)
		case blockHeading:
			role := ui.ColorFg
			if b.level <= 2 {
				role = ui.ColorAccent
			}
			rows = append(rows, spanRows(b.spans, width, b.indent, b.hang, b.marker, cell.AttrBold, role)...)
		case blockPre:
			rows = append(rows, preRows(b.text, width, b.indent)...)
		case blockTable:
			rows = append(rows, tableRows(b.table, width, b.indent)...)
		case blockRule:
			rows = append(rows, paintRow{line: textLine(strings.Repeat("─", max(1, width-b.indent)), ui.ColorMuted),
				x: b.indent})
		case blockImage:
			imgRows, wait := s.htmlImageRows(b.image, width, b.indent)
			pending = pending || wait
			rows = append(rows, imgRows...)
		}
		if len(rows) > maxOutputRows {
			rows = rows[:maxOutputRows]
			doc = &htmlDoc{cut: true}
			break
		}
	}
	if doc.cut {
		rows = append(rows, noteRows("Some parts of this HTML output are hidden.", width)...)
	}
	return rows, pending
}

// sameList reports that two paragraphs are items of one list, which show
// with no blank row between them.
func sameList(a, b *htmlBlock) bool {
	return b.list != 0 && b.list == a.list && a.kind == blockPara && b.kind == blockPara
}

// htmlImageRows shows a picture of an HTML output, or its description.
func (s *Screen) htmlImageRows(img htmlImage, width, indent int) ([]paintRow, bool) {
	room := max(1, width-indent)
	if img.data != "" && s.pictures != nil {
		st := s.pictureFor(img.data, img.mime, room)
		if st.pending {
			return noteRows("Drawing the image…", width), true
		}
		if st.picture != nil && st.picture.Cols <= room {
			var rows []paintRow
			for _, pl := range chatprojection.PictureRows(st.picture, img.alt, nil, indent, width) {
				rows = append(rows, paintRow{line: pl})
			}
			return rows, false
		}
	}
	label := "Image"
	if img.alt != "" {
		label += ": " + img.alt
	}
	return []paintRow{{line: textLine(truncate(label, room), ui.ColorMuted), x: indent}}, false
}

// spanRows wraps styled text at width, after indent columns. The marker
// starts the first row; every row of the text starts hang columns after
// the indent.
func spanRows(spans []htmlSpan, width, indent, hang int, marker string, attr cell.Attrs, role ui.SemanticColor) []paintRow {
	var text strings.Builder
	type bound struct{ start, end int }
	bounds := make([]bound, len(spans))
	links := make([]*cell.Link, len(spans))
	actions := make([]*ui.Action, len(spans))
	for i, sp := range spans {
		bounds[i].start = text.Len()
		text.WriteString(sp.text)
		bounds[i].end = text.Len()
		if sp.href != "" {
			links[i] = cell.NewLink(sp.href, "")
			actions[i] = ui.LinkAction(links[i])
		}
	}
	full := text.String()
	avail := max(1, width-indent-hang)
	var rows []paintRow
	first := true
	lineStart := 0
	for line := range strings.SplitSeq(full, "\n") {
		for _, r := range rendering.WordWrapRanges(line, avail) {
			start, end := lineStart+r.Start, lineStart+r.End
			var out []chatprojection.RowSpan
			prefix := strings.Repeat(" ", hang)
			if first && marker != "" {
				prefix = marker + strings.Repeat(" ", max(1, hang-rendering.VisibleWidth(marker)))
			}
			if prefix != "" {
				out = append(out, chatprojection.RowSpan{Text: prefix, Role: ui.ColorMuted})
			}
			first = false
			for i, sp := range spans {
				lo, hi := max(start, bounds[i].start), min(end, bounds[i].end)
				if lo >= hi {
					continue
				}
				span := chatprojection.RowSpan{Text: full[lo:hi], Role: role, Attr: attr}
				if sp.bold {
					span.Attr |= cell.AttrBold
				}
				if sp.italic {
					span.Attr |= cell.AttrItalic
				}
				if sp.strike {
					span.Attr |= cell.AttrStrikethrough
				}
				if sp.code {
					span.Role = ui.ColorAccent
				}
				if links[i] != nil {
					span.Role, span.Link, span.Action = ui.LinkRole, links[i], actions[i]
					span.Attr |= ui.LinkAttr
				}
				out = append(out, span)
			}
			if len(out) == 0 {
				out = []chatprojection.RowSpan{{Text: "", Role: role}}
			}
			rows = append(rows, paintRow{line: chatprojection.PaintLine{Spans: out}, x: indent})
		}
		lineStart += len(line) + 1
	}
	return rows
}

// preRows shows preformatted text with its spaces, wrapped at width.
func preRows(text string, width, indent int) []paintRow {
	lines := strings.Split(text, "\n")
	hidden := 0
	if len(lines) > maxOutputLines {
		hidden = len(lines) - maxOutputLines
		lines = lines[:maxOutputLines]
	}
	var rows []paintRow
	for _, line := range lines {
		line = expandTabs(line)
		for _, part := range rendering.WrapCode(line, max(1, width-indent)) {
			rows = append(rows, paintRow{line: textLine(part, ui.ColorFg), x: indent})
		}
	}
	if hidden > 0 {
		rows = append(rows, noteRows(count(hidden, "more line")+" "+isAre(hidden)+" hidden.", width)...)
	}
	return rows
}

// numericCell reports text that reads as a number, as pandas writes them.
func numericCell(text string) bool {
	t := strings.TrimSpace(text)
	t = strings.TrimSuffix(t, "%")
	t = strings.ReplaceAll(t, ",", "")
	t = strings.TrimPrefix(strings.TrimPrefix(t, "$"), "−")
	switch strings.ToLower(t) {
	case "nan", "inf", "-inf", "none", "<na>", "nat", "true", "false":
		return true
	}
	_, err := strconv.ParseFloat(t, 64)
	return err == nil
}

// tableRows lays out a table as aligned columns with a line under the
// header rows. Numeric columns align right. A table wider than width is
// cut at the cell's right edge, where a › marks the cut rows.
func tableRows(t *htmlTable, width, indent int) []paintRow {
	room := max(1, width-indent)
	widths := make([]int, t.cols)
	numeric := make([]int, t.cols)
	texts := make([]int, t.cols)
	for r, row := range t.rows {
		for c, cl := range row {
			if cl.kind != gridText {
				continue
			}
			if cl.span == 1 {
				widths[c] = max(widths[c], min(maxColumnWidth, rendering.VisibleWidth(cl.text)))
			}
			if r >= t.head && !cl.header && cl.text != "" {
				texts[c]++
				if numericCell(cl.text) {
					numeric[c]++
				}
			}
		}
	}
	// A cell that spans columns widens the last of them when it needs more
	// room.
	for _, row := range t.rows {
		for c, cl := range row {
			if cl.kind != gridText || cl.span <= 1 {
				continue
			}
			have := columnGap * (cl.span - 1)
			for k := range cl.span {
				have += widths[c+k]
			}
			if need := min(maxColumnWidth, rendering.VisibleWidth(cl.text)); need > have {
				widths[c+cl.span-1] += need - have
			}
		}
	}
	right := make([]bool, t.cols)
	for c := range right {
		right[c] = texts[c] > 0 && numeric[c]*2 >= texts[c]
	}
	total := 0
	for c, w := range widths {
		if c > 0 {
			total += columnGap
		}
		total += w
	}
	cut := total > room
	var rows []paintRow
	if t.caption != "" {
		for _, line := range rendering.WrapText(t.caption, room) {
			rows = append(rows, paintRow{line: chatprojection.PaintLine{Spans: []chatprojection.RowSpan{
				{Text: line, Role: ui.ColorMuted, Attr: cell.AttrItalic}}}, x: indent})
		}
	}
	gap := strings.Repeat(" ", columnGap)
	for r, row := range t.rows {
		var spans []chatprojection.RowSpan
		for c := 0; c < t.cols; {
			cl := row[c]
			if c > 0 {
				spans = append(spans, chatprojection.RowSpan{Text: gap, Role: ui.ColorFg})
			}
			w := widths[c]
			span := 1
			if cl.kind == gridText && cl.span > 1 {
				span = cl.span
				for k := 1; k < span; k++ {
					w += columnGap + widths[c+k]
				}
			}
			text := ""
			if cl.kind == gridText {
				text = rendering.TruncateVisual(cl.text, w, "…")
			}
			how := byte('l')
			switch {
			case span > 1:
				how = 'c'
			case right[c]:
				how = 'r'
			}
			sp := chatprojection.RowSpan{Text: mathtext.AlignText(text, w, how), Role: ui.ColorFg}
			if cl.header || r < t.head {
				sp.Attr = cell.AttrBold
			}
			spans = append(spans, sp)
			c += span
		}
		rows = append(rows, paintRow{line: clipRow(spans, room, cut), x: indent})
		if r == t.head-1 {
			var sep []chatprojection.RowSpan
			for c, w := range widths {
				if c > 0 {
					sep = append(sep, chatprojection.RowSpan{Text: gap, Role: ui.ColorMuted})
				}
				sep = append(sep, chatprojection.RowSpan{Text: strings.Repeat("─", w), Role: ui.ColorMuted})
			}
			rows = append(rows, paintRow{line: clipRow(sep, room, cut), x: indent})
		}
	}
	var notes []string
	if cut {
		hiddenCols, at := 0, 0
		for c, w := range widths {
			if c > 0 {
				at += columnGap
			}
			at += w
			if at > room-1 {
				hiddenCols++
			}
		}
		notes = append(notes, "The table is wider than the cell: "+count(hiddenCols, "column")+" "+isAre(hiddenCols)+
			" cut at the right edge.")
	}
	if t.hiddenRows > 0 {
		notes = append(notes, count(t.hiddenRows, "more row")+" "+isAre(t.hiddenRows)+" hidden.")
	}
	if t.hiddenCols > 0 {
		notes = append(notes, count(t.hiddenCols, "more column")+" "+isAre(t.hiddenCols)+" hidden.")
	}
	for _, note := range notes {
		rows = append(rows, noteRows(note, width)...)
	}
	return rows
}

// clipRow ends a table row at room columns. When the table is cut, every
// row ends one column earlier with a › marker, so the cut is plain to see.
func clipRow(spans []chatprojection.RowSpan, room int, cut bool) chatprojection.PaintLine {
	if !cut {
		return chatprojection.PaintLine{Spans: spans}
	}
	limit := max(0, room-1)
	var out []chatprojection.RowSpan
	used := 0
	for _, sp := range spans {
		w := rendering.VisibleWidth(sp.Text)
		if used+w <= limit {
			out = append(out, sp)
			used += w
			continue
		}
		if left := limit - used; left > 0 {
			sp.Text = rendering.TruncateVisual(sp.Text, left, "")
			out = append(out, sp)
			used += rendering.VisibleWidth(sp.Text)
		}
		break
	}
	if used < limit {
		out = append(out, chatprojection.RowSpan{Text: strings.Repeat(" ", limit-used), Role: ui.ColorFg})
	}
	out = append(out, chatprojection.RowSpan{Text: "›", Role: ui.ColorMuted})
	return chatprojection.PaintLine{Spans: out}
}
