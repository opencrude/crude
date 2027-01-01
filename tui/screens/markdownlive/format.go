package markdownlive

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/text/mdsyntax"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/workspace/document"
)

// One command table drives both sizes of document and both input paths.
type formatCommand struct {
	id, name, icon, plain string
	key                   rune // Alt+Shift
	kind                  mdsyntax.Kind
	marker                string
}

var formats = [...]formatCommand{
	{"heading", "Cycle heading level", "\uf1dc", "H", 'h', mdsyntax.Heading, "# "},
	{"bold", "Bold", "\uf032", "B", 'b', mdsyntax.Strong, "**"},
	{"italic", "Italic", "\uf033", "I", 'e', mdsyntax.Emphasis, "*"},
	{"strike", "Strikethrough", "\uf0cc", "S", 's', mdsyntax.Strikethrough, "~~"},
	{"code", "Inline code", "\U000f0174", "`", 'c', mdsyntax.CodeSpan, "`"},
	{"link", "Link", "\uf0c1", "@", 'k', mdsyntax.Link, "["},
	{"quote", "Quote", "\uf10d", ">", 'q', mdsyntax.BlockQuote, "> "},
	{"bullet", "Bullet list", "\uf0ca", "-", 'l', mdsyntax.ListItem, "- "},
	{"number", "Numbered list", "\uf0cb", "1", 'n', mdsyntax.ListItem, "1. "},
	{"task", "Task list", "\uf14a", "x", 't', mdsyntax.ListItem, "- [ ] "},
	{"block", "Code block", "\U000f018d", "{}", 'd', mdsyntax.CodeBlock, "```"},
	{"table", "Insert table", "\uf0ce", "|", 'a', mdsyntax.Table, ""},
	{"row", "Insert row below", "\U000f04f3", "+R", 'r', mdsyntax.TableRow, ""},
	{"column", "Insert column after this cell", "\U000f04ec", "+C", 'j', mdsyntax.TableCell, ""},
}

const formatPrefix = "markdown.format."

type formatTool struct {
	*panelchrome.ViewerButton
	command formatCommand
}

// FormatButtons returns the actions for the current editing context. The
// same controls keep their IDs when a table replaces the block actions.
func (v *View) FormatButtons() []panelchrome.ViewerTool {
	if v.syntax != Markdown || !v.ready() || v.ed.ReadOnly() {
		return nil
	}
	v.sync()
	lo, hi, _ := v.selection()
	path := v.formatPath(lo, hi)
	table, _ := innermost(path, mdsyntax.Table)
	protected, _ := innermost(path, mdsyntax.CodeBlock, mdsyntax.MathBlock, mdsyntax.FrontMatter)
	if v.tools == nil {
		for _, cmd := range formats {
			id := ui.NewID(ui.NewID(v.ID(), "format"), cmd.id)
			b := &formatTool{panelchrome.NewViewerButton(id, v.ID(), formatPrefix+cmd.id, cmd.name, "Alt+Shift+"+strings.ToUpper(string(cmd.key)), cmd.icon, cmd.plain), cmd}
			if cmd.kind == mdsyntax.TableRow || cmd.kind == mdsyntax.TableCell {
				v.tableTools = append(v.tableTools, b)
			} else {
				v.tools = append(v.tools, b)
			}
		}
		for i, cmd := range formats {
			if !cmd.kind.IsBlock() && cmd.kind != mdsyntax.TableCell && cmd.kind != mdsyntax.TableRow {
				v.tableTools = append(v.tableTools, v.tools[i])
			}
		}
	}
	buttons := v.tools
	if table != nil {
		buttons = v.tableTools
	}
	for _, b := range buttons {
		tool := b.(*formatTool)
		tool.SetTokens(v.tokens)
		cmd := tool.command
		n, _ := innermost(path, cmd.kind)
		active := n != nil
		switch cmd.kind {
		case mdsyntax.TableCell, mdsyntax.TableRow, mdsyntax.Table, mdsyntax.CodeBlock:
			active = false
		case mdsyntax.ListItem:
			active = n != nil && (n.Task != 0 && cmd.id == "task" || n.Task == 0 && (n.Ordered && cmd.id == "number" || !n.Ordered && cmd.id == "bullet"))
		default:
			if !cmd.kind.IsBlock() {
				active = n != nil && n.Content.Contains(lo) && n.Content.Contains(hi)
			}
		}
		tool.SetSelected(active && protected == nil)
		tool.SetDisabled(protected != nil || table != nil && hi > table.End)
	}
	return buttons
}

// FormatAction applies a toolbar action through the text owner's undo path.
func (v *View) FormatAction(action ui.Action) ui.EventResult {
	if id, ok := strings.CutPrefix(action.ID, formatPrefix); ok {
		for _, cmd := range formats {
			if cmd.id == id {
				v.format(cmd)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
			}
		}
	}
	return ui.EventResult{Action: &action}
}

func (v *View) formatKey(msg tea.KeyPressMsg) bool {
	if v.syntax == Markdown && msg.Mod == tea.ModAlt|tea.ModShift {
		for _, cmd := range formats {
			if unicode.ToLower(msg.Code) == cmd.key {
				v.format(cmd)
				return true
			}
		}
	}
	return false
}

// format never changes a clipped part of a cross-window selection.
func (v *View) format(cmd formatCommand) {
	if !v.ready() || v.ed.ReadOnly() || v.syntax != Markdown {
		return
	}
	v.prepare()
	lo, hi, caret := v.selection()
	if w, ok := v.window(); ok {
		a, b := w.Caret()
		if min(a, b) < v.winStart || max(a, b) > v.winStart+int64(len(v.src)) {
			return
		}
	}
	path := v.pathAt(lo)
	if block, _ := innermost(path, mdsyntax.CodeBlock, mdsyntax.MathBlock, mdsyntax.FrontMatter); block != nil {
		return
	}
	if cmd.kind == mdsyntax.TableRow || cmd.kind == mdsyntax.TableCell {
		table, _ := innermost(path, mdsyntax.Table)
		if table != nil && hi <= table.End {
			v.expandTable(table, caret, cmd.kind == mdsyntax.TableRow)
		}
		return
	}
	if !cmd.kind.IsBlock() {
		v.inlineFormat(cmd, lo, hi, caret)
		return
	}
	if table, _ := innermost(path, mdsyntax.Table); table != nil {
		return
	}
	if cmd.kind == mdsyntax.CodeBlock || cmd.kind == mdsyntax.Table {
		v.insertBlock(cmd, lo, hi, path)
		return
	}
	var edits []document.Edit
	for ls := lineStart(v.src, lo); ; {
		le := lineEnd(v.src, ls)
		if ls != le || lo == hi {
			p := v.pathAt(le)
			if bad, _ := innermost(p, mdsyntax.Table, mdsyntax.CodeBlock, mdsyntax.FrontMatter, mdsyntax.MathBlock); bad != nil {
				return
			}
			edit := v.prefixEdit(cmd, p, ls, le)
			edits = append(edits, edit)
		}
		if le+1 >= hi {
			break
		}
		ls = le + 1
	}
	mapPos := func(at int) int {
		delta := 0
		for _, e := range edits {
			if at < e.Start {
				break
			}
			delta += len(e.Text) - (min(at, e.End) - e.Start)
		}
		return at + delta
	}
	v.applyFormat(edits, mapPos(lo), mapPos(hi), caret == lo)
}

func (v *View) applyFormat(edits []document.Edit, lo, hi int, backward bool) {
	if backward {
		lo, hi = hi, lo
	}
	if len(edits) == 0 || v.ed.ReplaceSources(edits, hi) != nil {
		return
	}
	if lo != hi {
		v.ed.SelectOffsets(lo, hi)
	}
	v.goal = -1
	v.blink.MarkActivity()
	v.RevealCaret()
	v.prepare()
}

func (v *View) prefixEdit(cmd formatCommand, path []*mdsyntax.Node, ls, le int) document.Edit {
	at, ok := v.contentStart(path, le)
	if !ok {
		at = ls
	}
	e := document.Edit{Start: at, End: at, Text: cmd.marker}
	n, _ := innermost(path, cmd.kind)
	if n == nil || n.Marker.Start < ls || n.Marker.Start > le {
		return e
	}
	switch cmd.kind {
	case mdsyntax.Heading:
		if n.Setext {
			return document.Edit{Start: ls, End: ls}
		}
		e.Start, e.End = n.Marker.Start, n.Content.Start
		e.Text = strings.Repeat("#", n.Level+1) + " "
		if n.Level == 6 {
			e.Text = ""
		}
	case mdsyntax.BlockQuote:
		e.Start, e.End, e.Text = n.Marker.Start, n.Marker.End, ""
		if e.End < le && v.src[e.End] == ' ' {
			e.End++
		}
	case mdsyntax.ListItem:
		e.Start, e.End = n.Marker.Start, max(n.Marker.End, n.TaskBox.End)
		if e.End < le && v.src[e.End] == ' ' {
			e.End++
		}
		if cmd.id == "task" && n.Task != 0 || n.Task == 0 && (cmd.id == "number" && n.Ordered || cmd.id == "bullet" && !n.Ordered) {
			e.Text = ""
		}
	}
	return e
}

// Only descend into the branch under the selection. The strip and the
// edit use the same path, even for nested or alternate delimiters.
func (v *View) formatPath(lo, hi int) []*mdsyntax.Node {
	path := v.pathAt(lo)
	if len(path) == 0 {
		return nil
	}
	n := path[len(path)-1]
	for len(n.Children) > 0 {
		i := sort.Search(len(n.Children), func(i int) bool { return n.Children[i].Start > lo }) - 1
		if i < 0 || n.Children[i].End < hi {
			break
		}
		n = n.Children[i]
		path = append(path, n)
	}
	return path
}

func (v *View) inlineFormat(cmd formatCommand, lo, hi, caret int) {
	for _, n := range v.formatPath(lo, hi) {
		if n.Kind == cmd.kind && n.Content.Contains(lo) && n.Content.Contains(hi) {
			edits := []document.Edit{{Start: n.Start, End: n.Content.Start}, {Start: n.Content.End, End: n.End}}
			delta := n.Content.Start - n.Start
			v.applyFormat(edits, lo-delta, hi-delta, caret == lo)
			return
		}
	}
	if lo == hi {
		a, b := wordAt(v.src, lo)
		r, _ := utf8.DecodeRuneInString(v.src[a:b])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			lo, hi = a, b
		}
	}
	text := v.src[lo:hi]
	if strings.ContainsRune(text, '\n') {
		return
	}
	trimmed := strings.TrimSpace(text)
	if trimmed != "" {
		lo += strings.Index(text, trimmed)
		hi = lo + len(trimmed)
		text = trimmed
	} else if lo == hi {
		text = "text"
	} else {
		return
	}
	left, right := cmd.marker, cmd.marker
	if cmd.kind == mdsyntax.CodeSpan {
		left = fenceFor(text, 1)
		right = left
		if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
			left += " "
			right = " " + right
		}
	}
	a := lo + len(left)
	b := a + len(text)
	if cmd.kind == mdsyntax.Link {
		right = "](https://)"
		a = b + 2
		b = a + len("https://")
	}
	v.applyFormat([]document.Edit{{Start: lo, End: hi, Text: left + text + right}}, a, b, caret == lo && lo != hi)
}

func fenceFor(body string, size int) string {
	run := 0
	for _, r := range body {
		if r == '`' {
			run++
			size = max(size, run+1)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", size)
}

func (v *View) insertBlock(cmd formatCommand, lo, hi int, path []*mdsyntax.Node) {
	ls, le := lineStart(v.src, lo), lineEnd(v.src, hi)
	at, ok := v.contentStart(path, lo)
	if !ok {
		at = ls
	}
	prefix := v.linePrefix(path, lo, at)
	nl := "\n" + prefix
	if cmd.kind == mdsyntax.Table {
		start := ""
		if le != at {
			start = nl + nl
		}
		table := start + "| Column | Value |" + nl + "| --- | --- |" + nl + "|   |   |"
		a := le + len(start) + 2
		v.applyFormat([]document.Edit{{Start: le, End: le, Text: table}}, a, a+len("Column"), false)
		return
	}
	body := v.src[at:le]
	fence := fenceFor(body, 3)
	text := fence + nl + body + nl + fence
	a := at + len(fence) + len(nl)
	v.applyFormat([]document.Edit{{Start: at, End: le, Text: text}}, a, a+len(body), false)
}
