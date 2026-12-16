package markdownlive

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/workspace/document"
)

// pathAt returns the blocks that hold offset, outermost first.
func (v *View) pathAt(offset int) []*mdsyntax.Node {
	i := v.blockOf(offset)
	if i >= v.tree.Len() || v.tree.Start(i) > offset {
		return nil
	}
	n := v.tree.Block(i)
	path := []*mdsyntax.Node{n}
	for {
		// Sibling blocks are in source order. The context strip also needs
		// this path on movement, so never walk every preceding list item.
		j := sort.Search(len(n.Children), func(j int) bool { return n.Children[j].Start > offset })
		if j == 0 {
			return path
		}
		next := n.Children[j-1]
		if !next.Kind.IsBlock() || offset > lineEnd(v.src, next.End) {
			return path
		}
		path = append(path, next)
		n = next
	}
}

// innermost returns the deepest node of a kind in path and its index.
func innermost(path []*mdsyntax.Node, kinds ...mdsyntax.Kind) (*mdsyntax.Node, int) {
	for i, n := range slices.Backward(path) {
		if slices.Contains(kinds, n.Kind) {
			return n, i
		}
	}
	return nil, -1
}

// structural makes the edits that Markdown structure needs: Enter
// continues a list, a quote or a table; Backspace at the start of an item
// removes its marker; Tab moves through table cells and indents list
// items; Ctrl+Enter checks a task.
func (v *View) structural(key string, caret, anchor int) (bool, tea.Cmd) {
	if v.ed.ReadOnly() {
		return false, nil
	}
	if anchor != caret && key != "tab" && key != "shift+tab" {
		return false, nil
	}
	path := v.pathAt(caret)
	if (key == "backspace" || key == "delete") && v.syntax == Markdown {
		if table, _ := innermost(path, mdsyntax.Table); table != nil {
			start := caret
			if key == "backspace" {
				start -= 2
			}
			if start >= table.Start && start+2 <= table.End && v.src[start:start+2] == `\|` {
				v.replace(start, start+2, "", start)
				return true, nil
			}
		}
	}
	switch key {
	case "enter":
		return v.enter(path, caret), nil
	case "backspace":
		return v.backspace(path, caret), nil
	case "tab", "shift+tab":
		return v.tab(path, caret, key == "shift+tab"), nil
	case "ctrl+enter":
		if item, _ := innermost(path, mdsyntax.ListItem); item != nil && item.Task != 0 {
			v.toggleTask(item.TaskBox.Start, ui.EventResult{})
			return true, nil
		}
	case "|":
		if cellNode, _ := innermost(path, mdsyntax.TableCell, mdsyntax.Table); cellNode != nil {
			v.replace(caret, caret, `\|`, caret+2)
			return true, nil
		}
	}
	return false, nil
}

// replace makes one edit and places the caret.
func (v *View) replace(start, end int, text string, caret int) {
	v.edits([]document.Edit{{Start: start, End: end, Text: text}}, caret)
}

// edits makes edits as one undo step and places the caret after them.
func (v *View) edits(edits []document.Edit, caret int) {
	if err := v.ed.ReplaceSources(edits, caret); err == nil {
		v.goal = -1
		v.blink.MarkActivity()
		v.prepare()
	}
}

// linePrefix is the container markup before the content of the line that
// holds offset, with list markers turned into spaces: what a new line in
// the same containers starts with.
func (v *View) linePrefix(path []*mdsyntax.Node, offset, content int) string {
	ls := lineStart(v.src, offset)
	content = max(ls, min(content, lineEnd(v.src, offset)))
	b := []byte(v.src[ls:content])
	for _, n := range path {
		if n.Kind != mdsyntax.ListItem || n.Marker.Start < ls || n.Marker.Start >= content {
			continue
		}
		end := n.Marker.End
		if n.TaskBox.End > 0 && n.TaskBox.Start < content {
			end = n.TaskBox.End
		}
		for i := n.Marker.Start - ls; i < end-ls && i < len(b); i++ {
			if b[i] != '\t' {
				b[i] = ' '
			}
		}
	}
	return string(b)
}

// contentStart is where the text of the line that holds offset starts
// inside the innermost block with lines.
func (v *View) contentStart(path []*mdsyntax.Node, offset int) (int, bool) {
	for _, n := range slices.Backward(path) {
		for _, ln := range n.Lines {
			if lineStart(v.src, ln.Start) <= offset && offset <= ln.End {
				return ln.Start, true
			}
		}
	}
	return 0, false
}

// enter continues the list item, quote or table that holds the caret.
func (v *View) enter(path []*mdsyntax.Node, caret int) bool {
	if row, _ := innermost(path, mdsyntax.Table); row != nil {
		return v.tableEnter(row, caret)
	}
	item, ii := innermost(path, mdsyntax.ListItem)
	quote, qi := innermost(path, mdsyntax.BlockQuote)
	if code, _ := innermost(path, mdsyntax.CodeBlock); code != nil {
		// A new fence needs both a body and a matching closer. Continue
		// quote markers but turn enclosing list markers into indentation.
		ls := lineStart(v.src, caret)
		if v.syntax == Markdown && code.Fenced && lineStart(v.src, code.Marker.Start) == ls && caret == lineEnd(v.src, caret) {
			prefix := v.linePrefix(path, caret, code.Marker.Start)
			body := "\n" + prefix
			insert := body
			if code.Closer.Len() == 0 && strings.TrimSpace(v.src[caret:]) == "" {
				insert += body + v.src[code.Marker.Start:code.Marker.End]
			}
			v.replace(caret, caret, insert, caret+len(body))
			return true
		}
		// Inside code, keep the line's indent and containers.
		indent := ls
		for indent < caret && (v.src[indent] == ' ' || v.src[indent] == '\t' || v.src[indent] == '>') {
			indent++
		}
		prefix := v.linePrefix(path, caret, indent)
		v.replace(caret, caret, "\n"+prefix, caret+1+len(prefix))
		return true
	}
	if item != nil && ii > qi {
		return v.listEnter(path, item, caret)
	}
	if quote != nil {
		cs, ok := v.contentStart(path, caret)
		if !ok {
			cs = caret
		}
		ls, le := lineStart(v.src, caret), lineEnd(v.src, caret)
		if strings.TrimSpace(v.src[cs:le]) == "" && caret == le {
			// Enter on an empty quote line leaves the quote.
			keep := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(v.src[ls:le], " "), ">"), " ")
			v.replace(ls, le, keep, ls+len(keep))
			return true
		}
		prefix := v.linePrefix(path, caret, cs)
		v.replace(caret, caret, "\n"+prefix, caret+1+len(prefix))
		return true
	}
	return false
}

// listEnter starts a new list item after the caret's, or leaves the list
// from an empty item.
func (v *View) listEnter(path []*mdsyntax.Node, item *mdsyntax.Node, caret int) bool {
	list := item.Parent
	ml := lineStart(v.src, item.Marker.Start)
	body := item.Marker.End
	if item.TaskBox.End > 0 {
		body = item.TaskBox.End
	}
	le := lineEnd(v.src, caret)
	empty := len(item.Children) == 0 || item.End <= body || strings.TrimSpace(v.src[min(body, item.End):item.End]) == ""
	if empty && caret >= body {
		// Enter leaves one level at a time. A nested item becomes a
		// sibling of its parent, preserving any surrounding quote.
		if parent := list.Parent; parent != nil && parent.Kind == mdsyntax.ListItem {
			outer := v.linePrefix(path, parent.Marker.Start, parent.Marker.Start)
			mark := v.src[parent.Marker.Start:parent.Marker.End]
			if parent.Ordered {
				mark = strconv.Itoa(parent.Number+1) + string(parent.Delimiter)
			}
			outer += mark + " "
			if parent.Task != 0 {
				outer += "[ ] "
			}
			v.replace(ml, le, outer, ml+len(outer))
			return true
		}
		outer := v.linePrefix(path[:len(path)-1], ml, item.Marker.Start)
		outer = strings.TrimRight(outer, " ")
		v.replace(ml, le, outer, ml+len(outer))
		return true
	}
	if caret < body {
		// Enter before the marker opens a line above.
		return false
	}
	outer := v.linePrefix(path, ml, item.Marker.Start)
	marker := v.src[item.Marker.Start:item.Marker.End]
	var edits []document.Edit
	delimiter := string(list.Delimiter)
	if list.Delimiter == '+' {
		// A Typst numbered list: "+" items count themselves, and an
		// item with its own number ends with a dot.
		delimiter = "."
	}
	if list.Ordered && marker != "+" {
		num := item.Number + 1
		marker = strconv.Itoa(num) + delimiter
		// Number the items after it again.
		after := false
		for _, sib := range list.Children {
			if sib == item {
				after = true
				continue
			}
			if after {
				num++
				if v.src[sib.Marker.Start:sib.Marker.End] == "+" {
					continue
				}
				edits = append(edits, document.Edit{Start: sib.Marker.Start, End: sib.Marker.End, Text: strconv.Itoa(num) + delimiter})
			}
		}
	}
	space := " "
	if gap := v.src[item.Marker.End:min(body, len(v.src))]; item.TaskBox.End == 0 && strings.Trim(gap, " ") == "" && len(gap) > 1 && len(gap) < 5 {
		space = gap
	}
	text := "\n" + outer + marker + space
	if item.Task != 0 {
		text += "[ ] "
	}
	// Trailing spaces before the caret stay with the old item.
	start := caret
	for start > body && v.src[start-1] == ' ' {
		start--
	}
	edits = append([]document.Edit{{Start: start, End: caret, Text: text}}, edits...)
	v.edits(edits, start+len(text))
	return true
}

// backspace at the start of a list item removes its marker, and at the
// start of a quote line removes one quote marker.
func (v *View) backspace(path []*mdsyntax.Node, caret int) bool {
	item, ii := innermost(path, mdsyntax.ListItem)
	quote, qi := innermost(path, mdsyntax.BlockQuote)
	if item != nil && ii > qi {
		body := item.Marker.End
		for body < len(v.src) && v.src[body] == ' ' && body-item.Marker.End < 4 {
			body++
		}
		if item.TaskBox.End > 0 {
			body = item.TaskBox.End
			for body < len(v.src) && v.src[body] == ' ' {
				body++
			}
		}
		if caret == body || caret == item.Marker.End {
			v.replace(item.Marker.Start, body, "", item.Marker.Start)
			return true
		}
		return false
	}
	if quote != nil {
		ls := lineStart(v.src, caret)
		pre := v.src[ls:caret]
		if strings.Trim(pre, "> ") == "" && strings.Contains(pre, ">") {
			i := strings.LastIndexByte(pre, '>')
			v.replace(ls+i, caret, "", ls+i)
			return true
		}
	}
	return false
}

// tab moves to the next or previous table cell, or indents or outdents
// the list item that holds the caret.
func (v *View) tab(path []*mdsyntax.Node, caret int, back bool) bool {
	if table, _ := innermost(path, mdsyntax.Table); table != nil {
		return v.tableTab(table, caret, back)
	}
	if code, _ := innermost(path, mdsyntax.CodeBlock); code != nil {
		return false
	}
	item, _ := innermost(path, mdsyntax.ListItem)
	if item == nil {
		return false
	}
	// A nested item starts where its parent's text starts.
	width := item.Marker.End - item.Marker.Start + 1
	var edits []document.Edit
	moved := 0
	for ls := lineStart(v.src, item.Start); ls <= item.End; {
		le := lineEnd(v.src, ls)
		// Indent inside, not before, an enclosing quote. Keep the
		// descendants of this item at the same relative depth.
		at := ls
		for i := ls; i < le; i++ {
			if v.src[i] == '>' {
				at = i + 1
				if at < le && v.src[at] == ' ' {
					at++
				}
			} else if v.src[i] != ' ' && v.src[i] != '\t' {
				break
			}
		}
		if back {
			n := 0
			for n < width && at+n < le && v.src[at+n] == ' ' {
				n++
			}
			if n > 0 {
				edits = append(edits, document.Edit{Start: at, End: at + n})
				if at <= caret {
					moved -= min(n, caret-at)
				}
			}
		} else if le > at {
			edits = append(edits, document.Edit{Start: at, End: at, Text: strings.Repeat(" ", width)})
			if at <= caret {
				moved += width
			}
		}
		if le >= len(v.src) {
			break
		}
		ls = le + 1
	}
	if len(edits) == 0 {
		return true
	}
	v.edits(edits, caret+moved)
	return true
}

// tableCells returns the cells of a table in reading order.
func tableCells(table *mdsyntax.Node) []*mdsyntax.Node {
	var cells []*mdsyntax.Node
	for _, r := range table.Children {
		cells = append(cells, r.Children...)
	}
	return cells
}

// cellIndex returns the cell that holds offset.
func cellIndex(cells []*mdsyntax.Node, offset int) int {
	// The initial caret can be on the outer pipe, before the first cell.
	if len(cells) > 0 && offset < cells[0].Start {
		return 0
	}
	best := -1
	for i, c := range cells {
		if c.Start <= offset && offset <= c.End {
			return i
		}
		if c.Start <= offset {
			best = i
		}
	}
	return best
}

// tableTab moves the caret to the end of the next or previous cell's text;
// Tab in the last cell adds a row.
func (v *View) tableTab(table *mdsyntax.Node, caret int, back bool) bool {
	cells := tableCells(table)
	i := cellIndex(cells, caret)
	switch {
	case i < 0:
		return true
	case back && i == 0:
		return true
	case back:
		v.moveCaret(cells[i-1].Content.End, false, false)
	case i+1 < len(cells):
		v.moveCaret(cells[i+1].Content.End, false, false)
	default:
		v.addTableRow(table, len(table.Children)-1, 0)
	}
	return true
}

// tableEnter moves the caret to the same column of the next row; Enter in
// the last row adds a row.
func (v *View) tableEnter(table *mdsyntax.Node, caret int) bool {
	cols := len(table.Aligns)
	cells := tableCells(table)
	i := cellIndex(cells, caret)
	if i < 0 || cols == 0 {
		return true
	}
	if i+cols < len(cells) {
		v.moveCaret(cells[i+cols].Content.End, false, false)
		return true
	}
	v.addTableRow(table, len(table.Children)-1, i%cols)
	return true
}

// expandTable inserts a row or column as one transaction. Use parser spans
// rather than splitting on pipes: cells may contain escaped separators,
// optional outer pipes and container prefixes that must survive unchanged.
func (v *View) expandTable(table *mdsyntax.Node, caret int, row bool) {
	cols := len(table.Aligns)
	at := cellIndex(tableCells(table), caret)
	if cols == 0 || at < 0 {
		return
	}
	if row {
		v.addTableRow(table, at/cols, at%cols)
		return
	}
	var edits []document.Edit
	target, shift := 0, 0
	add := func(span mdsyntax.Span, body string, selected bool) {
		cells := mdsyntax.TableCellSpans(v.src[span.Start:span.End])
		col := at % cols
		i := min(col, len(cells)-1)
		pos := span.Start + cells[i].End
		prefix := strings.Repeat("|   ", col-i) + "| "
		if selected {
			target = pos + shift + len(prefix)
		}
		text := prefix + body + " "
		if i == len(cells)-1 && (pos == span.End || v.src[pos] != '|') {
			text += "|"
		}
		edits = append(edits, document.Edit{Start: pos, End: pos, Text: text})
		shift += len(text)
	}
	for i, r := range table.Children {
		add(r.Span, " ", i == at/cols)
		if i == 0 {
			add(table.Marker, "---", false)
		}
	}
	v.edits(edits, target)
}

// addTableRow adds an empty row below the specified row and puts the caret in its
// column col.
func (v *View) addTableRow(table *mdsyntax.Node, after, col int) {
	cols := len(table.Aligns)
	last := table.Children[after]
	// A table with only a header ends on the delimiter line. Its header
	// can start with a list marker that must not be repeated in a body row.
	row := last.Span
	if table.Marker.End > row.End {
		row = table.Marker
	}
	prefix := v.src[lineStart(v.src, row.Start):row.Start]
	var b strings.Builder
	b.WriteString("\n")
	b.WriteString(prefix)
	b.WriteString("|")
	caret := 0
	for j := range cols {
		b.WriteString(" ")
		if j == col {
			caret = b.Len()
		}
		b.WriteString("  |")
	}
	end := lineEnd(v.src, row.End)
	v.replace(end, end, b.String(), end+caret)
}

// toggleTask checks or clears the task box at offset.
func (v *View) toggleTask(box int, res ui.EventResult) ui.EventResult {
	if v.ed.ReadOnly() || box < 0 || box+3 > len(v.src) || v.src[box] != '[' {
		return res
	}
	mark := "x"
	if v.src[box+1] == 'x' || v.src[box+1] == 'X' {
		mark = " "
	}
	_, caret := v.ed.CaretOffsets()
	v.replace(box+1, box+2, mark, caret)
	res.Handled = true
	res.Invalidate |= ui.InvalidatePaint
	return res
}

// linkAction does what a click on a link does: a link to a heading of this
// document moves the caret there; others open as every link in Crude opens,
// by the returned action. It reports whether the click did anything.
func (v *View) linkAction(dest string) (*ui.Action, bool) {
	if frag, ok := strings.CutPrefix(dest, "#"); ok {
		at := v.headingOffset(frag)
		if at >= 0 {
			v.moveCaret(at, false, false)
		}
		return nil, at >= 0
	}
	act := ui.LinkAction(cell.NewLink(rendering.ResolveMarkdownLink(dest, v.links), ""))
	return act, act != nil
}

// headingOffset finds the heading whose anchor is slug, as GitHub writes
// anchors: lower case, spaces as hyphens, punctuation dropped.
func (v *View) headingOffset(slug string) int {
	for i := range v.tree.Len() {
		n := v.tree.Block(i)
		if n.Kind != mdsyntax.Heading {
			continue
		}
		if anchorOf(v.src[n.Content.Start:n.Content.End]) == strings.ToLower(slug) {
			return n.Content.Start
		}
	}
	return -1
}

func anchorOf(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}
