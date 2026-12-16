package markdownlive

import (
	"slices"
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
		var next *mdsyntax.Node
		for _, ch := range n.Children {
			if ch.Kind.IsBlock() && ch.Start <= offset && offset <= max(ch.End, lineEnd(v.src, ch.End)) {
				next = ch
				break
			}
		}
		if next == nil {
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
		// Inside code, keep the line's indent and containers.
		ls := lineStart(v.src, caret)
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
		// An empty item ends the list: its line becomes blank, keeping
		// the containers around the list.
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
		if back {
			n := 0
			for n < width && ls+n < le && v.src[ls+n] == ' ' {
				n++
			}
			if n > 0 {
				edits = append(edits, document.Edit{Start: ls, End: ls + n})
				if ls <= caret {
					moved -= min(n, caret-ls)
				}
			}
		} else if le > ls {
			edits = append(edits, document.Edit{Start: ls, End: ls, Text: strings.Repeat(" ", width)})
			if ls <= caret {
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
		v.addTableRow(table, 0)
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
	v.addTableRow(table, i%cols)
	return true
}

// addTableRow adds an empty row after the table and puts the caret in its
// column col.
func (v *View) addTableRow(table *mdsyntax.Node, col int) {
	cols := len(table.Aligns)
	last := table.Children[len(table.Children)-1]
	ls := lineStart(v.src, last.Start)
	prefix := v.src[ls:min(last.Start, len(v.src))]
	if i := strings.IndexByte(prefix, '|'); i >= 0 {
		prefix = prefix[:i]
	}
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
	end := lineEnd(v.src, last.End)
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
