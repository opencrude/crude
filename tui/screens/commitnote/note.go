package commitnote

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

const timeFormat = "Jan 2, 2006 15:04"

// Commit is what a note says. Everything but Summary can be unknown.
type Commit struct {
	Summary          gitrepo.CommitSummary
	Message          string
	Email, Committer string
	Committed        time.Time
	Refs             []string
}

type line struct {
	text string
	role ui.SemanticColor
	attr cell.Attrs
	lead int // the first bytes, in the accent ink
}

// Note puts the facts over the message. The facts stay; the message scrolls.
type Note struct {
	reader  *ui.TextReader
	tokens  *ui.TokenSet
	commit  Commit
	subject bool
	lines   []line
	width   int
	facts   ui.Rect
}

// New creates an empty note. id names the reader of the message.
func New(id ui.ComponentID, tokens *ui.TokenSet) *Note {
	n := &Note{reader: ui.NewTextReader(id, tokens), subject: true}
	n.SetTokens(tokens)
	return n
}

// SetTokens updates the theme.
func (n *Note) SetTokens(tokens *ui.TokenSet) {
	n.tokens = tokens
	n.reader.SetTokens(tokens)
	n.reader.SetSurface(ui.ColorBg)
}

// Reader is the control of the message.
func (n *Note) Reader() *ui.TextReader { return n.reader }

// Show replaces the commit.
func (n *Note) Show(commit Commit) {
	n.commit, n.width = commit, -1
	_, body, _ := strings.Cut(strings.ReplaceAll(commit.Message, "\r\n", "\n"), "\n")
	body = unwrap(strings.Trim(body, "\n"))
	if area := n.reader.TextArea(); area.Value() != body {
		area.SetValue(body)
		area.SetCursorFlat(0)
		area.Scroll().ScrollTo(0)
	}
}

// unwrap joins the lines of a paragraph that its author broke at a fixed
// width, so that the text breaks at the width of the note only. A line that
// had room for the next word ends where the author wanted it.
func unwrap(body string) string {
	lines := strings.Split(body, "\n")
	var out []string
	for i := 0; i < len(lines); {
		end, longest := i, 0
		for end < len(lines) && (end == i || flows(lines[end])) {
			longest = max(longest, rendering.VisibleWidth(lines[end]))
			end++
		}
		if longest < minHardWrap || !flows(lines[i]) && !listItem(lines[i]) {
			out = append(out, lines[i:end]...)
			i = end
			continue
		}
		joined := lines[i]
		for at := i + 1; at < end; at++ {
			word, _, _ := strings.Cut(lines[at], " ")
			if rendering.VisibleWidth(lines[at-1])+1+rendering.VisibleWidth(word) > longest {
				joined += " " + lines[at]
				continue
			}
			out = append(out, joined)
			joined = lines[at]
		}
		out = append(out, joined)
		i = end
	}
	return strings.Join(out, "\n")
}

// minHardWrap is the least width at which people break the lines of a message.
const minHardWrap = 50

// flows reports a line that can continue the text of the line before it.
func flows(line string) bool {
	return line != "" && line == strings.TrimLeft(line, " \t>|#") && !listItem(line)
}

func listItem(line string) bool {
	mark, _, ok := strings.Cut(line, " ")
	number := strings.TrimLeft(mark, "0123456789")
	return ok && (slices.Contains([]string{"-", "*", "+"}, mark) || len(number) < len(mark) && (number == "." || number == ")"))
}

// SetRefs names the branches and tags that have the commit.
func (n *Note) SetRefs(refs []string) { n.commit.Refs, n.width = refs, -1 }

// SetSubject leaves out the subject and the hash where the owner already shows
// all of them.
func (n *Note) SetSubject(show bool) {
	if n.subject != show {
		n.subject, n.width = show, -1
	}
}

// Rows is the height that shows everything in width columns.
func (n *Note) Rows(width int) int {
	rows := len(n.factLines(width - ui.ScrollbarWidth))
	if n.reader.TextArea().Value() != "" {
		rows += 1 + n.reader.TextArea().VisualLineCount(width)
	}
	return rows
}

// Layout places the note in area. The last column belongs to the scrollbar.
func (n *Note) Layout(ctx ui.LayoutContext, area ui.Rect) {
	n.facts = ui.Rect{}
	n.reader.Layout(ctx, ui.Rect{})
	if area.Empty() {
		return
	}
	n.facts = ui.Rect{X: area.X, Y: area.Y, W: area.W - ui.ScrollbarWidth, H: min(len(n.factLines(area.W-ui.ScrollbarWidth)), area.H)}
	top, left := n.facts.H, area.H-n.facts.H
	if n.reader.TextArea().Value() == "" || left <= 0 {
		return
	}
	if left >= 3 {
		top, left = top+1, left-1 // a blank row above the text
	}
	n.reader.Layout(ctx, ui.Rect{X: area.X, Y: area.Y + top, W: area.W, H: left})
}

func (n *Note) factLines(width int) []line {
	if width == n.width {
		return n.lines
	}
	n.width, n.lines = width, nil
	summary := n.commit.Summary
	if width <= 0 || summary.Hash == "" {
		return nil
	}
	if n.subject {
		for _, text := range rendering.WrapText(Label(summary.Subject), width) {
			n.lines = append(n.lines, line{text: text, role: ui.ColorFg, attr: cell.AttrBold})
		}
	}
	quiet := func(text string, lead int) {
		for i, part := range rendering.WrapText(text, width) {
			if i > 0 {
				lead = 0
			}
			n.lines = append(n.lines, line{text: part, role: ui.ColorMuted, lead: min(lead, len(part))})
		}
	}
	hash, author, when := summary.ShortHash, Label(summary.Author), summary.When.Local().Format(timeFormat)
	who := author
	if n.commit.Email != "" {
		who += " <" + Label(n.commit.Email) + ">"
	}
	lead := hash + "  "
	if !n.subject {
		lead, hash = "", ""
	}
	if author == "" {
		lead = strings.TrimSuffix(lead, "  ") // a range has many authors
	}
	if summary.When.IsZero() {
		when = ""
	}
	text := strings.TrimRight(lead+who+"  "+when, " ")
	if rendering.VisibleWidth(text) > width {
		// The address gives way before the time takes a row of its own.
		text = strings.TrimRight(lead+author+"  "+when, " ")
	}
	quiet(text, len(hash))
	if by := n.commit.Committer; by != "" && by != summary.Author {
		quiet("Committed by "+Label(by)+"  "+n.commit.Committed.Local().Format(timeFormat), 0)
	}
	if text := refsText(n.commit.Refs, width); text != "" {
		quiet(text, 0)
	}
	return n.lines
}

// refsText names as many branches as one row has room for and counts the rest.
func refsText(refs []string, width int) string {
	for named := len(refs); named > 0; named-- {
		text := "On " + strings.Join(refs[:named], ", ")
		if rest := len(refs) - named; rest > 0 {
			text += fmt.Sprintf(" and %d more", rest)
		}
		if named == 1 || rendering.VisibleWidth(text) <= width {
			return Label(text)
		}
	}
	return ""
}

// Paint draws the facts; the host paints the reader.
func (n *Note) Paint(buf *surface.CellBuffer, x, y int) {
	bg := n.tokens.Color(ui.ColorBg)
	for i, line := range n.lines[:min(len(n.lines), n.facts.H)] {
		row := y + n.facts.Y + i
		col := buf.WriteString(x+n.facts.X, row, line.text[:line.lead], n.tokens.Color(ui.ColorAccent), bg, 0)
		buf.WriteString(col, row, line.text[line.lead:], n.tokens.Color(line.role), bg, line.attr)
	}
}

// Label is a text from Git as one safe line.
func Label(text string) string {
	return rendering.SanitizeForTerminal(strings.Join(strings.Fields(text), " "))
}
